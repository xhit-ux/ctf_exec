//go:build integration

package repository

import (
	"database/sql"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/db"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func TestContestPublicationPlans(t *testing.T) {
	cfg, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || cfg.DBName != "ctf_exec" {
		t.Fatal("需要独立 MySQL 测试数据库")
	}
	cfg.MultiStatements = true
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	database := sql.OpenDB(connector)
	defer database.Close()
	if err := db.ApplyMigrations(t.Context(), database, os.DirFS("../../../db/migrations")); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	admin, observer, outsider, siteAdmin := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, user := range []string{admin, observer, outsider, siteAdmin} {
		exec(`INSERT INTO users (id, username, password_hash) VALUES (?, ?, 'test-value')`, user, strings.ReplaceAll(user, "-", ""))
	}
	exec(`UPDATE users SET role='site_admin' WHERE id=?`, siteAdmin)
	contestID, otherContestID := uuid.NewString(), uuid.NewString()
	start := time.Date(2099, 1, 1, 10, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Hour)
	exec(`INSERT INTO contests (id, title, start_time, end_time) VALUES (?, '公开排期测试', ?, ?)`, contestID, start, end)
	exec(`INSERT INTO contests (id, title, start_time, end_time) VALUES (?, '其他赛事', ?, ?)`, otherContestID, start, end)
	exec(`INSERT INTO contest_admins (id, contest_id, user_id, role) VALUES (?, ?, ?, 'admin')`, uuid.NewString(), contestID, admin)
	exec(`INSERT INTO contest_admins (id, contest_id, user_id, role) VALUES (?, ?, ?, 'observer')`, uuid.NewString(), contestID, observer)
	exec(`INSERT INTO contest_admins (id, contest_id, user_id, role) VALUES (?, ?, ?, 'admin')`, uuid.NewString(), otherContestID, outsider)
	order := []string{uuid.NewString(), uuid.NewString()}
	slices.Sort(order)
	first, foreign := order[0], order[1]
	second, defaultProblem, lateAddition := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, problem := range []string{first, second, defaultProblem, lateAddition, foreign} {
		exec(`INSERT INTO problems (id, title, category, difficulty, status)
			VALUES (?, '公开排期测试题', 'misc', 'easy', 'ready')`, problem)
	}
	for _, problem := range []string{first, second, defaultProblem} {
		exec(`INSERT INTO contest_challenges (contest_id, challenge_id) VALUES (?, ?)`, contestID, problem)
	}
	exec(`INSERT INTO contest_challenges (contest_id, challenge_id) VALUES (?, ?)`, otherContestID, foreign)
	repo := NewContestRepository(database)
	assertPlans := func(expected map[string]time.Time) {
		t.Helper()
		plans, err := repo.ListContestPublicationPlans(t.Context(), contestID)
		if err != nil || len(plans) != len(expected) {
			t.Fatalf("读取公开时间错误：%v, %v", plans, err)
		}
		for _, plan := range plans {
			want := expected[plan.ProblemID]
			if plan.PublicAt == nil || !plan.PublicAt.Equal(want) || plan.PublicAt.Location() != time.UTC {
				t.Errorf("题目 %s 的公开时间为 %v，预期 %v UTC", plan.ProblemID, plan.PublicAt, want.UTC())
			}
		}
	}
	assertPlans(map[string]time.Time{first: end, second: end, defaultProblem: end})
	firstAt := end.Add(time.Hour + 123456*time.Microsecond).In(time.FixedZone("test", 5*3600+30*60))
	secondAt := end.Add(6 * time.Hour)
	save := func(actor string, plans ...ContestPublicationPlan) error {
		return repo.SetContestPublicationPlans(t.Context(), contestID, actor, "127.0.0.1", plans)
	}
	if err := save(admin, ContestPublicationPlan{ProblemID: first, PublicAt: &firstAt}); err != nil {
		t.Fatal(err)
	}
	invalid := []struct {
		actor string
		id    string
		at    time.Time
		want  error
	}{
		{admin, foreign, secondAt, apperr.ErrBadRequest},
		{admin, second, end.Add(-time.Second), apperr.ErrBadRequest},
		{admin, strings.ToUpper(first), secondAt, apperr.ErrBadRequest},
		{observer, second, secondAt, apperr.ErrForbidden},
		{outsider, second, secondAt, apperr.ErrForbidden},
	}
	for _, item := range invalid {
		err := save(item.actor,
			ContestPublicationPlan{ProblemID: first, PublicAt: &secondAt},
			ContestPublicationPlan{ProblemID: item.id, PublicAt: &item.at})
		if !errors.Is(err, item.want) || (item.want == apperr.ErrBadRequest && !strings.Contains(err.Error(), strings.ToLower(item.id))) {
			t.Fatalf("题目 %s 的排期错误为 %v，预期 %v", item.id, err, item.want)
		}
	}
	assertPlans(map[string]time.Time{first: firstAt, second: end, defaultProblem: end})
	var stored string
	if err := database.QueryRowContext(t.Context(), `SELECT CAST(public_at AS CHAR) FROM contest_challenges
		WHERE contest_id=? AND challenge_id=?`, contestID, first).Scan(&stored); err != nil || stored != "2099-01-01 13:00:00.123456" {
		t.Fatalf("公开时间的 UTC 存储错误：%q, %v", stored, err)
	}
	if err := save(siteAdmin,
		ContestPublicationPlan{ProblemID: first, PublicAt: &firstAt},
		ContestPublicationPlan{ProblemID: second, PublicAt: &secondAt}); err != nil {
		t.Fatal(err)
	}
	assertPlans(map[string]time.Time{first: firstAt, second: secondAt, defaultProblem: end})
	updateEnd := func(endTime time.Time) error {
		update := &models.UpdateContestRequest{Title: "公开排期测试", Visibility: "public", StartTime: &start, EndTime: &endTime, ScoringType: "jeopardy"}
		return repo.UpdateContest(t.Context(), contestID, update, admin, "127.0.0.1")
	}
	early := end.Add(-time.Hour)
	if err := updateEnd(early); err != nil {
		t.Fatal(err)
	}
	assertPlans(map[string]time.Time{first: firstAt, second: secondAt, defaultProblem: end})
	exec(`INSERT INTO contest_challenges (contest_id, challenge_id) VALUES (?, ?)`, contestID, lateAddition)
	later := end.Add(2 * time.Hour)
	if err := updateEnd(later); err != nil {
		t.Fatal(err)
	}
	assertPlans(map[string]time.Time{first: later, second: secondAt, defaultProblem: later, lateAddition: later})
	var audits int
	if err := database.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM user_activity_logs
		WHERE target_id=? AND action_type IN ('contest_publication_plan','contest_publication_reschedule')`, first).Scan(&audits); err != nil || audits != 3 {
		t.Fatalf("公开时间审计数量错误：%d, %v", audits, err)
	}
	var before, after string
	if err := database.QueryRowContext(t.Context(), `SELECT details->>'$.before', details->>'$.after' FROM user_activity_logs
		WHERE target_id=? AND action_type='contest_publication_reschedule' AND user_id=?`, lateAddition, admin).Scan(&before, &after); err != nil ||
		before != early.Format(time.RFC3339) || after != later.Format(time.RFC3339) {
		t.Fatalf("默认公开时间调整的审计错误：%q → %q，%v", before, after, err)
	}
	closed := time.Now().Add(-time.Hour).Truncate(time.Second)
	exec(`UPDATE contests SET end_time=? WHERE id=?`, closed, contestID)
	if err := save(admin, ContestPublicationPlan{ProblemID: first, PublicAt: &later}); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("已结束的赛事仍可修改排期：%v", err)
	}
	if err := updateEnd(later.Add(time.Hour)); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("赛事结束后可以通过延期重新开放作答：%v", err)
	}
	contest, err := repo.GetContestByID(contestID)
	if err != nil || !contest.EndTime.Equal(closed) {
		t.Fatalf("失败的延期改变了截止时间：%v, %v", contest, err)
	}
	assertPlans(map[string]time.Time{first: later, second: secondAt, defaultProblem: later, lateAddition: later})
}
