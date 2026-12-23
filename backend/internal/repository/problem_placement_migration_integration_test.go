//go:build integration

package repository

import (
	"database/sql"
	"os"
	"testing"

	"github.com/ctf_exec/backend/internal/db"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func TestProblemPlacementMigrationPreservesLegacyAssociations(t *testing.T) {
	cfg, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || cfg.DBName == "" {
		t.Fatal("请为独立测试数据库配置 CTF_TEST_MYSQL")
	}
	cfg.MultiStatements = true
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	database := sql.OpenDB(connector)
	defer database.Close()

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var actual int
		if err := database.QueryRowContext(t.Context(), query, args...).Scan(&actual); err != nil {
			t.Fatal(err)
		}
		return actual
	}

	firstProblem, secondProblem, draft := uuid.NewString(), uuid.NewString(), uuid.NewString()
	firstContest, secondContest := uuid.NewString(), uuid.NewString()
	for _, contestID := range []string{firstContest, secondContest} {
		exec(`INSERT INTO contests (id, title) VALUES (?, '历史赛事')`, contestID)
	}
	for _, problem := range []struct{ id, status string }{
		{firstProblem, "ready"}, {secondProblem, "hidden"}, {draft, "draft"},
	} {
		exec(`INSERT INTO problems (id, title, category, difficulty, platform_score, status)
			VALUES (?, '迁移题目', 'misc', 'easy', 100, ?)`, problem.id, problem.status)
	}
	for _, contestID := range []string{firstContest, secondContest} {
		exec(`INSERT INTO contest_challenges (contest_id, challenge_id)
			VALUES (?, ?)`, contestID, firstProblem)
	}

	migration, err := os.ReadFile("../../../db/migrations/20261211_03_problem_placement.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyMigrations(t.Context(), database, os.DirFS("../../../db/migrations")); err != nil {
		t.Fatal(err)
	}
	// 其他集成用例可能已经执行迁移，仍需为此用例新插入的历史数据回填。
	exec(string(migration))
	if got := count(`SELECT COUNT(*) FROM problem_placements WHERE scope='platform' AND problem_id IN (?, ?)`, firstProblem, secondProblem); got != 2 {
		t.Fatalf("原题投放条数为 %d，预期 2", got)
	}
	if got := count(`SELECT COUNT(*) FROM problem_placements WHERE problem_id=?`, draft); got != 0 {
		t.Fatalf("草稿创建了 %d 条投放", got)
	}
	if got := count(`SELECT COUNT(*) FROM contest_challenge_archive
		WHERE problem_id=? AND association_status='legacy' AND review_required=1`, firstProblem); got != 2 {
		t.Fatalf("同题两场赛事保留 %d 条待核对历史，预期 2", got)
	}

	var firstVersion, secondVersion string
	if err := database.QueryRowContext(t.Context(), `SELECT problem_version_id FROM problem_placements WHERE problem_id=?`,
		firstProblem).Scan(&firstVersion); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRowContext(t.Context(), `SELECT problem_version_id FROM problem_placements WHERE problem_id=?`,
		secondProblem).Scan(&secondVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(t.Context(), `UPDATE problem_placements SET problem_version_id=? WHERE problem_id=?`,
		secondVersion, firstProblem); err == nil {
		t.Fatal("跨题版本被错误地用作当前投放")
	}
	if _, err := database.ExecContext(t.Context(), `UPDATE contest_challenge_archive SET problem_version_id=?
		WHERE contest_id=? AND problem_id=?`, secondVersion, firstContest, firstProblem); err == nil {
		t.Fatal("跨题版本被错误地用作赛事历史")
	}

	exec(`UPDATE problem_placements SET scope='contest', contest_id=?, platform_version_before_contest=?,
		platform_status_before_contest='ready', platform_score_before_contest=100, revision=2
		WHERE problem_id=?`, firstContest, firstVersion, firstProblem)
	exec(`UPDATE problem_placements SET scope='contest', contest_id=?, revision=2
		WHERE problem_id=?`, firstContest, secondProblem)
	if _, err := database.ExecContext(t.Context(), `UPDATE problem_placements
		SET platform_score_before_contest=100 WHERE problem_id=?`, secondProblem); err == nil {
		t.Fatal("原创赛题不能出现不完整的原平台投放")
	}
	if _, err := database.ExecContext(t.Context(), `UPDATE problem_placements
		SET platform_status_before_contest=NULL WHERE problem_id=?`, firstProblem); err == nil {
		t.Fatal("复用题不能丢失原平台投放状态")
	}
	exec(string(migration))
	scopeMigration, err := os.ReadFile("../../../db/migrations/20261211_03b_problem_placement_scope.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(scopeMigration))
	var currentVersion, scope, currentContest string
	var revision int
	if err := database.QueryRowContext(t.Context(), `SELECT problem_version_id, scope, contest_id, revision
		FROM problem_placements WHERE problem_id=?`, firstProblem).Scan(
		&currentVersion, &scope, &currentContest, &revision); err != nil {
		t.Fatal(err)
	}
	if currentVersion != firstVersion || scope != "contest" || currentContest != firstContest || revision != 2 {
		t.Fatalf("重复迁移改写现有投放：版本 %s、范围 %s、赛事 %s、修订 %d",
			currentVersion, scope, currentContest, revision)
	}
	if got := count(`SELECT COUNT(*) FROM contest_challenge_archive WHERE problem_id=?`, firstProblem); got != 2 {
		t.Fatalf("重复迁移产生 %d 条历史，预期 2", got)
	}

	exec(`DELETE FROM problems WHERE id=?`, firstProblem)
	if got := count(`SELECT COUNT(*) FROM contest_challenge_archive WHERE problem_id=?`, firstProblem); got != 2 {
		t.Fatalf("题目回收后历史关联仅剩 %d 条", got)
	}
	var recorded string
	if err := database.QueryRowContext(t.Context(), `SELECT id FROM problem_versions WHERE id=?`, firstVersion).Scan(&recorded); err != nil {
		t.Fatalf("题目回收后发布版本标识丢失：%v", err)
	}
	if recorded != firstVersion {
		t.Fatal("题目回收后版本标识改变")
	}
	exec(`DELETE FROM problems WHERE id=?`, secondProblem)
	for _, contestID := range []string{firstContest, secondContest} {
		if err := NewContestRepository(database).DeleteContest(t.Context(), contestID); err != nil {
			t.Fatalf("没有参赛记录的赛事应允许删除：%v", err)
		}
	}
}

func TestProblemVersionPreservesContainerConfig(t *testing.T) {
	dsn := os.Getenv("CTF_TEST_MYSQL")
	if dsn == "" {
		t.Fatal("请为独立测试数据库配置 CTF_TEST_MYSQL")
	}
	database, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	tx, err := database.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	problemID := uuid.NewString()
	if _, err := tx.ExecContext(t.Context(), `INSERT INTO problems (id, title, category, type, difficulty, status)
		VALUES (?, '容器题版本', 'web', 'container_web', 'easy', 'ready')`, problemID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(t.Context(), `INSERT INTO problem_containers
		(problem_id, image_name, image_tag, challenge_port, sidecar_image, sidecar_port, env)
		VALUES (?, 'registry.example.invalid/ctf/version', 'contest-test', 8080, 'registry.example.invalid/ctf/sidecar:tag', 9000,
			JSON_OBJECT('TEST_MODE', 'snapshot'))`, problemID); err != nil {
		t.Fatal(err)
	}
	versionID, err := preserveProblemVersion(t.Context(), tx, problemID)
	if err != nil {
		t.Fatal(err)
	}
	var image, tag, sidecar, mode string
	var port, sidecarPort int
	if err := tx.QueryRowContext(t.Context(), `SELECT
		content_snapshot->>'$.container.image_name', content_snapshot->>'$.container.image_tag',
		content_snapshot->>'$.container.sidecar_image', content_snapshot->>'$.container.env.TEST_MODE',
		content_snapshot->>'$.container.challenge_port', content_snapshot->>'$.container.sidecar_port'
		FROM problem_versions WHERE id=?`, versionID).Scan(&image, &tag, &sidecar, &mode, &port, &sidecarPort); err != nil {
		t.Fatal(err)
	}
	if image != "registry.example.invalid/ctf/version" || tag != "contest-test" || sidecar != "registry.example.invalid/ctf/sidecar:tag" ||
		mode != "snapshot" || port != 8080 || sidecarPort != 9000 {
		t.Fatal("归档版本中的运行配置与绑定时的配置不一致")
	}
}
