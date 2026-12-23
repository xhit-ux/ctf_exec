//go:build integration

package repository

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func TestContestStartsAndScheduleUpdates(t *testing.T) {
	cfg, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || cfg.DBName != "ctf_exec" || cfg.Net != "tcp" || !cfg.ParseTime {
		t.Fatal("需要独立 MySQL 测试数据库并启用 parseTime")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("测试数据库必须绑定本机回环地址")
	}
	shared, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer shared.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	schema := "contest_start_" + uuid.NewString()[:8]
	_, err = shared.ExecContext(t.Context(), "CREATE DATABASE "+schema+" CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci")
	must(err)
	defer func() {
		_, err := shared.Exec("DROP DATABASE " + schema)
		if err != nil {
			t.Error(err)
		}
	}()
	cfg.DBName = schema
	cfg.Loc, err = time.LoadLocation("America/New_York")
	must(err)
	database, err := sql.Open("mysql", cfg.FormatDSN())
	must(err)
	defer database.Close()
	for _, table := range []string{"users", "site_settings", "contest_rule_history", "user_activity_logs", "contests", "problems", "contest_challenges", "contest_rounds", "contest_events"} {
		var name, ddl string
		must(shared.QueryRowContext(t.Context(), "SHOW CREATE TABLE "+table).Scan(&name, &ddl))
		_, err := database.ExecContext(t.Context(), ddl)
		must(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(t.Context(), query, args...)
		must(err)
	}
	exec("INSERT INTO site_settings(config_key,config_value) SELECT config_key,config_value FROM ctf_exec.site_settings")
	exec("INSERT INTO contest_rule_history SELECT * FROM ctf_exec.contest_rule_history")
	adminID := uuid.NewString()
	exec("INSERT INTO users(id,username,password_hash,role) VALUES(?,?,'test-only','root')", adminID, "start_"+uuid.NewString()[:8])
	repo := NewContestRepository(database)
	settings := NewSiteConfigRepository(database)
	start := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	end := start.Add(2 * time.Hour)
	newContest := func(startAt, endAt *time.Time) string {
		t.Helper()
		contest, err := repo.CreateContest(&models.CreateContestRequest{Title: "Round start", Visibility: "public", StartTime: startAt, EndTime: endAt}, adminID)
		must(err)
		return contest.ID
	}
	invalidEnd := start.Add(900 * time.Millisecond)
	if _, err := repo.CreateContest(&models.CreateContestRequest{Title: "Invalid", StartTime: &start, EndTime: &invalidEnd}, adminID); !errors.Is(err, apperr.ErrBadRequest) {
		t.Fatalf("同秒起止时间未被拒绝: %v", err)
	}
	openID := newContest(&start, nil)
	if round, err := repo.EnsureContestRound(t.Context(), openID); err != nil || round != nil {
		t.Fatalf("无结束时间的既有赛事被创建轮次: %+v, %v", round, err)
	}
	futureStart, futureEnd := end.Add(time.Hour), end.Add(2*time.Hour)
	futureID := newContest(&futureStart, &futureEnd)
	if round, err := repo.EnsureContestRound(t.Context(), futureID); err != nil || round != nil {
		t.Fatalf("赛前建立了正式轮次: %+v, %v", round, err)
	}
	closedEnd := start.Add(time.Minute)
	closedID := newContest(&start, &closedEnd)
	if round, err := repo.EnsureContestRound(t.Context(), closedID); err != nil || round != nil {
		t.Fatalf("已结束的旧赛事被补建轮次: %+v, %v", round, err)
	}
	tx, err := database.BeginTx(t.Context(), nil)
	must(err)
	_, err = settings.GetContestRulesForUpdate(tx)
	must(err)
	expected, err := settings.GetContestRulesAtTx(t.Context(), tx, start)
	must(err)
	must(tx.Rollback())
	if expected.SubmissionGraceSeconds > 0 {
		graceEnd := time.Now().UTC().Add(-time.Second).Truncate(time.Second)
		graceID := newContest(&start, &graceEnd)
		if round, err := repo.EnsureContestRound(t.Context(), graceID); err != nil || round == nil || !round.EndsAt.Equal(graceEnd) {
			t.Fatalf("缓冲内首次访问未建立原轮次: %+v, %v", round, err)
		}
	}
	current, err := settings.GetSiteConfig()
	must(err)
	must(settings.UpdateSiteConfig(adminID, *current, models.UpdateSiteConfigRequest{
		ContestSubmissionGraceSeconds: models.OptionalSiteConfigInteger{Present: true, Value: int64((expected.SubmissionGraceSeconds + 1) % 61)},
	}, "127.0.0.1"))
	contestID := newContest(&start, &end)
	beforeConcurrentUpdate, err := settings.GetSiteConfig()
	must(err)
	concurrentGrace := (expected.SubmissionGraceSeconds + 2) % 61
	writerDB, err := sql.Open("mysql", cfg.FormatDSN())
	must(err)
	defer func() { _ = writerDB.Close() }()
	configGate, err := database.BeginTx(t.Context(), nil)
	must(err)
	defer func() { _ = configGate.Rollback() }()
	_, err = settings.GetContestRulesForUpdate(configGate)
	must(err)

	type outcome struct {
		round *ContestRound
		err   error
	}
	startTogether := make(chan struct{})
	updateResult := make(chan error, 1)
	go func() {
		<-startTogether
		updateResult <- NewSiteConfigRepository(writerDB).UpdateSiteConfig(adminID, *beforeConcurrentUpdate, models.UpdateSiteConfigRequest{
			ContestSubmissionGraceSeconds: models.OptionalSiteConfigInteger{Present: true, Value: int64(concurrentGrace)},
		}, "127.0.0.1")
	}()
	results := make(chan outcome, 8)
	for range 8 {
		go func() {
			<-startTogether
			round, err := repo.EnsureContestRound(t.Context(), contestID)
			results <- outcome{round, err}
		}()
	}
	close(startTogether)
	waitForRace, cancelRace := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancelRace()
	// 配置锁在两个路径都取得连接后才释放，两个连接池可分别观察建轮和修改。
	for writerDB.Stats().InUse == 0 || database.Stats().InUse < 2 {
		if err := waitForRace.Err(); err != nil {
			t.Fatalf("建轮和修改配置未同时取得数据库连接: %v", err)
		}
		runtime.Gosched()
	}
	must(configGate.Rollback())
	must(<-updateResult)
	afterConcurrentUpdate, err := settings.GetSiteConfig()
	must(err)
	if afterConcurrentUpdate.ConfigVersion != beforeConcurrentUpdate.ConfigVersion+1 ||
		afterConcurrentUpdate.ContestSubmissionGraceSeconds != concurrentGrace {
		t.Fatalf("并发配置修改未生效: 版本 %d，缓冲 %d 秒", afterConcurrentUpdate.ConfigVersion, afterConcurrentUpdate.ContestSubmissionGraceSeconds)
	}
	var first *ContestRound
	for range 8 {
		result := <-results
		must(result.err)
		if result.round == nil {
			t.Fatal("已开赛赛事没有轮次")
		}
		if first == nil {
			first = result.round
		}
		if result.round.ID != first.ID || result.round.ScheduleVersion != 1 || result.round.SiteConfigVersion != uint64(expected.ConfigVersion) ||
			int(result.round.SubmissionGraceSeconds) != expected.SubmissionGraceSeconds || !result.round.StartsAt.Equal(start) {
			t.Fatalf("并发或延迟建轮改变了开赛参数: %+v，预期 %+v", result.round, expected)
		}
	}
	var rounds, events int
	must(database.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM contest_rounds WHERE contest_id=?", contestID).Scan(&rounds))
	must(database.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM contest_events WHERE contest_id=? AND event_type='round_started' AND event_at=?", contestID, start.Format(contestPublicationTimeLayout)).Scan(&events))
	if rounds != 1 || events != 1 {
		t.Fatalf("并发建轮产生重复记录: rounds=%d events=%d", rounds, events)
	}
	locked, err := database.BeginTx(t.Context(), nil)
	must(err)
	defer locked.Rollback()
	_, err = settings.GetContestRulesForUpdate(locked)
	must(err)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if round, err := repo.EnsureContestRound(ctx, contestID); err != nil || round.ID != first.ID {
		t.Fatalf("已有轮次仍等待全局配置锁: %+v, %v", round, err)
	}
	must(locked.Rollback())
	problemID := uuid.NewString()
	exec("INSERT INTO problems(id,title,category,difficulty) VALUES(?,'Schedule','misc','easy')", problemID)
	exec("INSERT INTO contest_challenges(contest_id,challenge_id) VALUES(?,?)", contestID, problemID)
	later := end.Add(time.Hour)
	update := &models.UpdateContestRequest{Title: "Round extension", Visibility: "public", StartTime: &start, EndTime: &later, ScoringType: "jeopardy"}
	must(repo.UpdateContest(t.Context(), contestID, update, adminID, "127.0.0.1"))
	round, err := repo.EnsureContestRound(t.Context(), contestID)
	must(err)
	if round.ID != first.ID || round.ScheduleVersion != 2 || !round.EndsAt.Equal(later) || round.SubmissionGraceSeconds != first.SubmissionGraceSeconds || round.SiteConfigVersion != first.SiteConfigVersion {
		t.Fatalf("同轮延期改变了固定参数或未更新赛程: %+v", round)
	}
	var publicAt string
	must(database.QueryRowContext(t.Context(), "SELECT CAST(public_at AS CHAR) FROM contest_challenges WHERE contest_id=? AND challenge_id=?", contestID, problemID).Scan(&publicAt))
	if publicAt != later.Format("2006-01-02 15:04:05.000000") {
		t.Fatalf("延期没有同步公开时间: %s", publicAt)
	}
	failedEnd := later.Add(time.Hour)
	update.EndTime = &failedEnd
	if err := repo.UpdateContest(t.Context(), contestID, update, uuid.NewString(), "127.0.0.1"); err == nil {
		t.Fatal("无有效审计账号的延期意外成功")
	}
	round, err = repo.EnsureContestRound(t.Context(), contestID)
	must(err)
	if round.ScheduleVersion != 2 || !round.EndsAt.Equal(later) {
		t.Fatalf("公开排期审计失败没有回滚轮次: %+v", round)
	}
	changedStart := start.Add(time.Second)
	update.StartTime = &changedStart
	if err := repo.UpdateContest(t.Context(), contestID, update, adminID, "127.0.0.1"); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("开赛后仍能改开始时间: %v", err)
	}
	update.StartTime, update.EndTime = &start, nil
	if err := repo.UpdateContest(t.Context(), contestID, update, adminID, "127.0.0.1"); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("开赛后仍能移除截止: %v", err)
	}
	update.EndTime = &invalidEnd
	if err := repo.UpdateContest(t.Context(), contestID, update, adminID, "127.0.0.1"); !errors.Is(err, apperr.ErrBadRequest) {
		t.Fatalf("同秒结束时间更新未被拒绝: %v", err)
	}
	exec("UPDATE contests SET end_time=? WHERE id=?", time.Now().UTC().Add(-time.Second), contestID)
	update.EndTime = &failedEnd
	if err := repo.UpdateContest(t.Context(), contestID, update, adminID, "127.0.0.1"); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("截止后仍可通过延期重开: %v", err)
	}
}
