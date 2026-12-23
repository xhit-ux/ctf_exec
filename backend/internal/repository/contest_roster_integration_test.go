//go:build integration

package repository

import (
	"database/sql"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/utils"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func TestContestRosterFreeze(t *testing.T) {
	dsn, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || dsn.Net != "tcp" || dsn.DBName != "ctf_exec" {
		t.Fatal("请配置独立的 MySQL 测试数据库 CTF_TEST_MYSQL")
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
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	cleanup := func(query string, args ...any) {
		t.Cleanup(func() {
			if _, err := db.Exec(query, args...); err != nil {
				t.Error(err)
			}
		})
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	expect := func(err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("返回错误 %v，预期 %v", err, want)
		}
	}
	passwordHash, err := utils.HashPassword(uuid.NewString())
	must(err)
	users := NewUserRepository(db)
	createUser := func() string {
		name := "roster_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
		user, err := users.CreateUser(&models.RegisterRequest{Username: name, Email: name + "@example.invalid"}, passwordHash, "127.0.0.1")
		must(err)
		cleanup("DELETE FROM users WHERE id = ?", user.ID)
		return user.ID
	}
	captain, member, departing, newcomer, individual := createUser(), createUser(), createUser(), createUser(), createUser()
	teams, contests := NewTeamRepository(db), NewContestRepository(db)
	team, err := teams.CreateTeam(captain, uuid.NewString()[:16])
	must(err)
	cleanup("DELETE FROM teams WHERE id = ?", team.ID)
	currentInvite := func() string {
		t.Helper()
		current, err := teams.GetTeamByUserID(captain)
		must(err)
		return current.InviteCode
	}
	_, err = teams.JoinTeam(member, team.InviteCode)
	must(err)
	_, err = teams.JoinTeam(departing, currentInvite())
	must(err)

	contest := uuid.NewString()
	exec(`INSERT INTO contests (id, title, start_time, end_time)
		VALUES (?, ?, CURRENT_TIMESTAMP + INTERVAL 1 HOUR, CURRENT_TIMESTAMP + INTERVAL 2 HOUR)`, contest, "Roster integration")
	cleanup("DELETE FROM contests WHERE id = ?", contest)
	checkRoster := func(userID string, wantTeam *string) {
		t.Helper()
		got, err := contests.GetApprovedContestScope(contest, userID)
		must(err)
		if wantTeam == nil {
			if got != nil {
				t.Fatal("未列入正式名单的账号取得了参赛身份")
			}
			return
		}
		if got == nil || got.TeamID == nil || *got.TeamID != *wantTeam {
			t.Fatal("正式参赛团队与报名记录不一致")
		}
	}

	expect(contests.JoinContest(contest, member, &team.ID), apperr.ErrForbidden)
	must(contests.JoinContest(contest, captain, &team.ID))
	expect(contests.LeaveContest(contest, member, &team.ID), apperr.ErrForbidden)
	checkRoster(member, &team.ID)
	expect(contests.JoinContest(contest, member, nil), apperr.ErrConflict)
	must(contests.JoinContest(contest, individual, nil))
	_, err = teams.JoinTeam(individual, currentInvite())
	expect(err, apperr.ErrConflict)
	_, err = teams.GetTeamByUserID(individual)
	expect(err, apperr.ErrNotFound)
	must(teams.LeaveTeam(departing))
	checkRoster(departing, nil)
	expect(teams.LeaveTeam(member), apperr.ErrConflict)
	_, err = teams.JoinTeam(newcomer, currentInvite())
	must(err)
	checkRoster(newcomer, &team.ID)

	rename := &models.UpdateProfileRequest{DisplayName: "赛前名称"}
	must(users.UpdateProfile(member, rename))
	exec("UPDATE contests SET start_time = CURRENT_TIMESTAMP - INTERVAL 1 MINUTE WHERE id = ?", contest)
	rename.DisplayName = "新名称"
	expect(users.UpdateProfile(member, rename), apperr.ErrConflict)
	expect(users.UpdateProfile(individual, rename), apperr.ErrConflict)
	expect(users.UpdateAvatarURL(newcomer, "/static/avatars/blocked.png"), apperr.ErrConflict)
	expect(teams.UpdateTeam(team.ID, captain, "赛中改名"), apperr.ErrConflict)
	must(users.UpdateProfile(departing, rename))
	_, err = teams.JoinTeam(departing, currentInvite())
	expect(err, apperr.ErrConflict)
	expect(teams.LeaveTeam(member), apperr.ErrConflict)
	expect(teams.KickMember(team.ID, captain, member), apperr.ErrConflict)
	expect(teams.TransferTeamCaptain(team.ID, captain, member, "127.0.0.1", false), apperr.ErrConflict)
	expect(teams.DissolveTeam(captain), apperr.ErrConflict)
	expect(contests.LeaveContest(contest, captain, &team.ID), apperr.ErrConflict)
	expect(contests.JoinContest(contest, departing, nil), apperr.ErrConflict)
	checkRoster(member, &team.ID)
	checkRoster(departing, nil)
	problem := uuid.NewString()
	cleanup("DELETE FROM problems WHERE id = ?", problem)
	exec("INSERT INTO problems (id, title, category, difficulty, status) VALUES (?, ?, 'misc', 'easy', 'ready')", problem, "Roster problem")
	exec("INSERT INTO contest_challenges (contest_id, challenge_id, contest_score) VALUES (?, ?, 100)", contest, problem)
	submission := uuid.NewString()
	cleanup("DELETE FROM submissions WHERE id = ?", submission)
	exec(`INSERT INTO submissions (id, user_id, team_id, problem_id, contest_id, is_correct)
		VALUES (?, ?, ?, ?, ?, true)`, submission, captain, team.ID, problem, contest)
	challenges, err := contests.ListContestChallengesForUser(contest, member)
	must(err)
	if len(challenges) != 1 || !challenges[0].IsSolved {
		t.Fatal("正式成员未看到团队解题状态")
	}
	challenges, err = contests.ListContestChallengesForUser(contest, departing)
	must(err)
	if len(challenges) != 1 || challenges[0].IsSolved {
		t.Fatal("报名截止前离队的用户获得了团队解题状态")
	}

	exec("UPDATE contests SET end_time = CURRENT_TIMESTAMP WHERE id = ?", contest)
	expect(teams.UpdateTeam(team.ID, captain, "赛后改名"), apperr.ErrConflict)
	must(teams.DissolveTeam(captain))
	expect(teams.ReactivateTeam(team.ID, captain, "激活改名"), apperr.ErrConflict)
	must(teams.ReactivateTeam(team.ID, captain, ""))
	must(teams.DissolveTeam(captain))
	_, err = teams.GetTeamByUserID(member)
	expect(err, apperr.ErrNotFound)
	archived, err := teams.GetTeamByID(team.ID)
	must(err)
	if archived.DissolvedAt == nil || archived.ID != team.ID || archived.InviteCode != "" {
		t.Fatal("解散后的原队伍详情缺失，或仍显示邀请码")
	}
	checkRoster(member, &team.ID)
	count, err := users.GetContestsParticipatedCount(member)
	must(err)
	if count != 1 {
		t.Fatalf("解散后保留 %d 条参赛记录，期望 1 条", count)
	}
	exec("UPDATE contests SET start_time = CURRENT_TIMESTAMP - INTERVAL 2 HOUR, end_time = CURRENT_TIMESTAMP - INTERVAL 29 MINUTE WHERE id = ?", contest)
	expect(users.UpdateProfile(member, rename), apperr.ErrConflict)
	other := uuid.NewString()
	exec("INSERT INTO contests (id, title, start_time, end_time) VALUES (?, '重叠赛事', CURRENT_TIMESTAMP + INTERVAL 1 HOUR, CURRENT_TIMESTAMP + INTERVAL 2 HOUR)", other)
	cleanup("DELETE FROM contests WHERE id = ?", other)
	must(contests.JoinContest(other, member, nil))
	exec("UPDATE contests SET start_time = CURRENT_TIMESTAMP - INTERVAL 10 MINUTE WHERE id = ?", other)
	var latestEnd time.Time
	must(db.QueryRow("SELECT end_time FROM contests WHERE id = ?", other).Scan(&latestEnd))
	unlock, err := users.ProfileLockedUntil(member)
	must(err)
	if unlock == nil || !unlock.Equal(latestEnd.Add(30*time.Minute)) {
		t.Fatalf("多场赛事解锁时间为 %v，预期 %v", unlock, latestEnd.Add(30*time.Minute))
	}
	exec("UPDATE contests SET end_time = CURRENT_TIMESTAMP - INTERVAL 30 MINUTE WHERE id = ?", contest)
	expect(users.UpdateProfile(member, rename), apperr.ErrConflict)
	must(users.UpdateProfile(individual, rename))
	must(users.UpdateAvatarURL(newcomer, "/static/avatars/updated.png"))
	exec("UPDATE contests SET start_time = CURRENT_TIMESTAMP - INTERVAL 2 HOUR, end_time = CURRENT_TIMESTAMP - INTERVAL 30 MINUTE WHERE id = ?", other)
	must(users.UpdateProfile(member, rename))
	exec("UPDATE users SET score = 1000 WHERE id = ?", captain)
	replacement, err := teams.CreateTeam(captain, team.Name)
	must(err)
	cleanup("DELETE FROM teams WHERE id = ?", replacement.ID)
}
