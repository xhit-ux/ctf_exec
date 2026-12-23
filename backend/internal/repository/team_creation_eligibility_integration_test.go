//go:build integration

package repository

import (
	"database/sql"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ctf_exec/backend/internal/apperr"
	migrationdb "github.com/ctf_exec/backend/internal/db"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func TestTeamCreationEligibility(t *testing.T) {
	dsn, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || dsn.Net != "tcp" || dsn.DBName != "ctf_exec" {
		t.Fatal("请配置独立 MySQL 测试数据库")
	}
	host, _, err := net.SplitHostPort(dsn.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("测试数据库必须绑定本机回环地址")
	}
	db, err := sql.Open("mysql", dsn.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	users, teams := NewUserRepository(db), NewTeamRepository(db)
	account := func(t *testing.T) string {
		t.Helper()
		name := "quota_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
		user, err := users.CreateUser(&models.RegisterRequest{Username: name, Email: name + "@example.invalid"}, uuid.NewString(), "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = db.Exec("DELETE FROM users WHERE id = ?", user.ID) })
		return user.ID
	}
	create := func(t *testing.T, userID string) *models.Team {
		t.Helper()
		team, err := teams.CreateTeam(userID, uuid.NewString()[:16])
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = db.Exec("DELETE FROM teams WHERE id = ?", team.ID) })
		return team
	}
	status := func(t *testing.T, userID string, remaining int, first string, canCreate bool) {
		t.Helper()
		got, err := teams.GetTeamCreationEligibility(userID)
		if err != nil {
			t.Fatal(err)
		}
		remainingMatches := got.RemainingCreations == nil && remaining < 0 ||
			got.RemainingCreations != nil && *got.RemainingCreations == remaining
		if !remainingMatches || got.FirstMembership != first || got.CanCreate != canCreate {
			t.Fatalf("建队资格 %+v，预期剩余 %d、首次状态 %s、可创建 %v", got, remaining, first, canCreate)
		}
	}

	t.Run("首次创建及累计三次", func(t *testing.T) {
		user := account(t)
		status(t, user, 3, "available", true)
		first := create(t, user)
		var creator string
		if err := db.QueryRow("SELECT creator_id FROM teams WHERE id = ?", first.ID).Scan(&creator); err != nil || creator != user {
			t.Fatalf("创立者 %s，错误 %v", creator, err)
		}
		if err := teams.DissolveTeam(user); err != nil {
			t.Fatal(err)
		}
		status(t, user, 2, "used", false)
		if _, err := db.Exec("UPDATE users SET score = 999 WHERE id = ?", user); err != nil {
			t.Fatal(err)
		}
		if _, err := teams.CreateTeam(user, uuid.NewString()[:16]); !errors.Is(err, apperr.ErrForbidden) {
			t.Fatalf("999 分建队错误 %v", err)
		}
		if _, err := db.Exec("UPDATE users SET score = 1000 WHERE id = ?", user); err != nil {
			t.Fatal(err)
		}
		create(t, user)
		if err := teams.DissolveTeam(user); err != nil {
			t.Fatal(err)
		}
		create(t, user)
		if err := teams.DissolveTeam(user); err != nil {
			t.Fatal(err)
		}
		status(t, user, 0, "used", false)
		if _, err := teams.CreateTeam(user, uuid.NewString()[:16]); !errors.Is(err, apperr.ErrConflict) {
			t.Fatalf("第四次建队错误 %v", err)
		}
	})

	t.Run("首次加入失去提前资格", func(t *testing.T) {
		captain, user := account(t), account(t)
		team := create(t, captain)
		if _, err := teams.JoinTeam(user, team.InviteCode); err != nil {
			t.Fatal(err)
		}
		if err := teams.LeaveTeam(user); err != nil {
			t.Fatal(err)
		}
		status(t, user, 3, "used", false)
		if _, err := db.Exec("UPDATE users SET score = 999 WHERE id = ?", user); err != nil {
			t.Fatal(err)
		}
		if _, err := teams.CreateTeam(user, uuid.NewString()[:16]); !errors.Is(err, apperr.ErrForbidden) {
			t.Fatalf("离队后 999 分建队错误 %v", err)
		}
		if _, err := db.Exec("UPDATE users SET score = 1000 WHERE id = ?", user); err != nil {
			t.Fatal(err)
		}
		create(t, user)
		status(t, user, 2, "used", false)
	})

	t.Run("失败申请保留资格", func(t *testing.T) {
		existing := create(t, account(t))
		user := account(t)
		if _, err := teams.JoinTeam(user, "expired"); err == nil {
			t.Fatal("无效邀请码加入成功")
		}
		if _, err := teams.CreateTeam(user, existing.Name); !errors.Is(err, apperr.ErrConflict) {
			t.Fatalf("重名建队错误 %v", err)
		}
		status(t, user, 3, "available", true)
	})

	t.Run("旧库升级及人工核对", func(t *testing.T) {
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		schema := "team_eligibility_" + uuid.NewString()[:8]
		_, err := db.Exec("CREATE DATABASE " + schema + " CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci")
		must(err)
		t.Cleanup(func() {
			if _, err := db.Exec("DROP DATABASE " + schema); err != nil {
				t.Error(err)
			}
		})
		oldDSN := *dsn
		oldDSN.DBName = schema
		oldDSN.MultiStatements = true
		oldDB, err := sql.Open("mysql", oldDSN.FormatDSN())
		must(err)
		t.Cleanup(func() { _ = oldDB.Close() })
		exec := func(query string, args ...any) {
			t.Helper()
			_, err := oldDB.Exec(query, args...)
			must(err)
		}
		for _, table := range []string{"users", "teams", "team_members", "contests", "contest_participants", "contest_roster_members", "contest_scores", "user_activity_logs", "site_settings"} {
			var name, ddl string
			must(db.QueryRow("SHOW CREATE TABLE "+table).Scan(&name, &ddl))
			exec(ddl)
		}
		exec(`ALTER TABLE teams DROP COLUMN creator_id, DROP COLUMN last_dissolved_leader_id,
			DROP COLUMN invite_member_joined, DROP COLUMN introduction, DROP COLUMN introduction_revision,
			DROP COLUMN leader_introduction_edit_date, MODIFY invite_code VARCHAR(32) NOT NULL`)
		exec("INSERT INTO site_settings SELECT * FROM ctf_exec.site_settings")
		legacy, teamRosterUser, individual, historicalCaptain := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
		for _, user := range []string{legacy, teamRosterUser, individual, historicalCaptain} {
			exec(`INSERT INTO users (id, username, password_hash, score) VALUES (?, ?, 'legacy', 1000)`, user, "legacy_"+user[:8])
		}
		teamID, teamContest, soloContest := uuid.NewString(), uuid.NewString(), uuid.NewString()
		teamParticipant, soloParticipant := uuid.NewString(), uuid.NewString()
		exec(`INSERT INTO teams (id, name, invite_code, leader_id) VALUES (?, 'Legacy team', ?, ?)`, teamID, teamID[:12], legacy)
		exec(`INSERT INTO team_members (team_id, user_id, role_in_team) VALUES (?, ?, 'leader')`, teamID, legacy)
		exec(`INSERT INTO contests (id, title) VALUES (?, 'Team contest'), (?, 'Solo contest')`, teamContest, soloContest)
		exec(`INSERT INTO contest_participants (id, contest_id, team_id) VALUES (?, ?, ?)`, teamParticipant, teamContest, teamID)
		exec(`INSERT INTO contest_participants (id, contest_id, user_id) VALUES (?, ?, ?)`, soloParticipant, soloContest, individual)
		exec(`INSERT INTO contest_roster_members (contest_id, user_id, participant_id) VALUES (?, ?, ?), (?, ?, ?)`,
			teamContest, teamRosterUser, teamParticipant, soloContest, individual, soloParticipant)

		migration, err := os.ReadFile("../../../db/migrations/20261211_04_team_creation_eligibility.sql")
		must(err)
		files := fstest.MapFS{"20261211_04_team_creation_eligibility.sql": &fstest.MapFile{Data: migration}}
		history, err := os.ReadFile("../../../db/migrations/20261211_06_contest_rule_history.sql")
		must(err)
		files["20261211_06_contest_rule_history.sql"] = &fstest.MapFile{Data: history}
		for range 2 {
			must(migrationdb.ApplyMigrations(t.Context(), oldDB, files))
		}
		dissolvedID := uuid.NewString()
		exec(`INSERT INTO teams (id, name, invite_code, dissolved_at, leader_id)
			VALUES (?, 'Dissolved legacy team', ?, NOW(), ?)`, dissolvedID, dissolvedID[:12], historicalCaptain)
		inviteMigration, err := os.ReadFile("../../../db/migrations/20261213_31_01_team_single_use_invites.sql")
		must(err)
		files["20261213_31_01_team_single_use_invites.sql"] = &fstest.MapFile{Data: inviteMigration}
		for range 2 {
			must(migrationdb.ApplyMigrations(t.Context(), oldDB, files))
		}
		var inactiveInvite, activeInvite sql.NullString
		must(oldDB.QueryRow("SELECT invite_code FROM teams WHERE id = ?", dissolvedID).Scan(&inactiveInvite))
		must(oldDB.QueryRow("SELECT invite_code FROM teams WHERE id = ?", teamID).Scan(&activeInvite))
		if inactiveInvite.Valid || activeInvite.String != teamID[:12] {
			t.Fatal("邀请码迁移未保留有效战队的邀请或未停用已解散战队的邀请")
		}
		membershipMigration, err := os.ReadFile("../../../db/migrations/20261213_31_02_team_membership_history.sql")
		must(err)
		files["20261213_31_02_team_membership_history.sql"] = &fstest.MapFile{Data: membershipMigration}
		exec(`UPDATE team_members SET joined_invite_digest = UNHEX(SHA2('OLDINVITE', 256)) WHERE user_id = ?`, legacy)
		for range 2 {
			must(migrationdb.ApplyMigrations(t.Context(), oldDB, files))
		}
		reactivationMigration, err := os.ReadFile("../../../db/migrations/20261213_31_03_team_reactivation.sql")
		must(err)
		files["20261213_31_03_team_reactivation.sql"] = &fstest.MapFile{Data: reactivationMigration}
		introductionMigration, err := os.ReadFile("../../../db/migrations/20261213_31_04_team_introduction.sql")
		must(err)
		files["20261213_31_04_team_introduction.sql"] = &fstest.MapFile{Data: introductionMigration}
		for range 2 {
			must(migrationdb.ApplyMigrations(t.Context(), oldDB, files))
		}
		oldTeams := NewTeamRepository(oldDB)
		archive, err := oldTeams.GetTeamByID(dissolvedID)
		must(err)
		if archive.Introduction != models.DefaultTeamIntroduction || archive.IntroductionRevision != 1 {
			t.Fatal("旧队伍未迁移默认介绍和初始修订号")
		}
		var periods int
		must(oldDB.QueryRow(`SELECT COUNT(*) FROM team_membership_history h
			JOIN team_members tm ON tm.team_id = h.team_id AND tm.user_id = h.user_id
			WHERE h.team_id = ? AND h.started_at = tm.joined_at AND h.role_in_team = tm.role_in_team
			AND joined_invite_digest = UNHEX(SHA2('OLDINVITE', 256)) AND h.ended_at IS NULL`, teamID).Scan(&periods))
		if periods != 1 {
			t.Fatalf("旧成员回填了 %d 个已知区间，预期 1 个", periods)
		}
		for userID, expected := range map[string]string{
			legacy: "used", teamRosterUser: "used", individual: "review_required", historicalCaptain: "used",
		} {
			got, err := oldTeams.GetTeamCreationEligibility(userID)
			if err != nil || got.FirstMembership != expected || got.CreationHistoryVerified || got.CanCreate ||
				got.RemainingCreations != nil {
				t.Fatalf("旧账号 %s 的迁移结果 %+v，错误 %v", userID, got, err)
			}
		}
		var creator, lastCaptain sql.NullString
		must(oldDB.QueryRow("SELECT creator_id, last_dissolved_leader_id FROM teams WHERE id = ?", dissolvedID).
			Scan(&creator, &lastCaptain))
		if creator.Valid || lastCaptain.String != historicalCaptain {
			t.Fatal("旧队伍迁移未保留最后队长，或推断了未知的创立者")
		}
		canReactivate, err := oldTeams.CanReactivateTeam(dissolvedID, historicalCaptain)
		must(err)
		if !canReactivate {
			t.Fatal("旧队伍最后队长缺少激活资格")
		}
		if err := oldTeams.ReactivateTeam(dissolvedID, individual, ""); !errors.Is(err, apperr.ErrForbidden) {
			t.Fatalf("无创立证据的旧账号重新激活返回 %v", err)
		}
		oldUsers := NewUserRepository(oldDB)
		rootCreated, err := oldUsers.EnsureRootUser(uuid.NewString())
		must(err)
		if !rootCreated {
			t.Fatal("空站点未创建 root")
		}
		var operator string
		must(oldDB.QueryRow(`SELECT id FROM users WHERE role = 'root'`).Scan(&operator))
		got, err := oldTeams.GetTeamCreationEligibility(operator)
		if err != nil || got.FirstMembership != "available" || !got.CanCreate {
			t.Fatalf("新 root 账号的建队资格 %+v，错误 %v", got, err)
		}
		zero := 0
		if err := oldTeams.ReviewTeamCreationEligibility(operator, legacy, "127.0.0.1",
			models.ReviewTeamCreationEligibilityRequest{CreatedCount: &zero, FirstMembershipStatus: "available", Reason: "旧队伍仍有成员关系"}); !errors.Is(err, apperr.ErrConflict) {
			t.Fatalf("与现有成员证据冲突的核对结果 %v", err)
		}
		must(oldTeams.ReviewTeamCreationEligibility(operator, legacy, "127.0.0.1",
			models.ReviewTeamCreationEligibilityRequest{CreatedCount: &zero, FirstMembershipStatus: "used", Reason: "人工核实该账号只曾加入原队"}))
		must(oldTeams.ReviewTeamCreationEligibility(operator, individual, "127.0.0.1",
			models.ReviewTeamCreationEligibilityRequest{CreatedCount: &zero, FirstMembershipStatus: "available", Reason: "人工核实该账号只参加过个人赛"}))
		got, err = oldTeams.GetTeamCreationEligibility(legacy)
		if err != nil || !got.CreationHistoryVerified {
			t.Fatalf("历史次数核对结果 %+v，错误 %v", got, err)
		}
		var auditCount int
		if err := oldDB.QueryRow(`SELECT COUNT(*) FROM user_activity_logs
			WHERE action_type = 'team_creation_eligibility_review' AND target_id = ?`, legacy).Scan(&auditCount); err != nil || auditCount != 1 {
			t.Fatalf("审核记录数 %d，错误 %v", auditCount, err)
		}

		settings := NewSiteConfigRepository(oldDB)
		config, err := settings.GetSiteConfig()
		must(err)
		must(settings.UpdateSiteConfig(operator, *config, models.UpdateSiteConfigRequest{
			TeamCreationMinPlatformScore: models.OptionalSiteConfigInteger{Value: 1200, Present: true},
		}, "127.0.0.1"))
		must(oldTeams.DissolveTeam(legacy))
		exec("UPDATE users SET score = 1199 WHERE id = ?", legacy)
		if _, err := oldTeams.CreateTeam(legacy, "At 1199"); !errors.Is(err, apperr.ErrForbidden) {
			t.Fatalf("调整门槛后 1199 分建队错误 %v", err)
		}
		exec("UPDATE users SET score = 1200 WHERE id = ?", legacy)
		_, err = oldTeams.CreateTeam(legacy, "At 1200")
		must(err)
		_, err = oldTeams.CreateTeam(operator, "First team at zero")
		must(err)
	})
}
