//go:build integration

package repository

import (
	"crypto/sha256"
	"database/sql"
	"net"
	"os"
	"testing"
	"time"

	"github.com/ctf_exec/backend/internal/db"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func TestContestRoundRecords(t *testing.T) {
	config, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || config.Net != "tcp" || config.DBName != "ctf_exec" {
		t.Fatal("请配置独立的 MySQL 测试数据库 CTF_TEST_MYSQL")
	}
	host, _, err := net.SplitHostPort(config.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() || !config.ParseTime {
		t.Fatal("测试数据库必须使用本机回环地址并启用 parseTime")
	}
	config.Loc, err = time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	config.MultiStatements = true
	database, err := sql.Open("mysql", config.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	contestID, userID, problemID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	_, err = database.ExecContext(t.Context(), `INSERT INTO users (id, username, password_hash) VALUES (?, ?, ?)`,
		userID, "round_"+uuid.NewString()[:8], "test-only")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = database.Exec(`DELETE FROM users WHERE id = ?`, userID)
	})
	_, err = database.ExecContext(t.Context(), `INSERT INTO problems (id, title, category, difficulty) VALUES (?, ?, 'misc', 'easy')`,
		problemID, "Round record fixture")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = database.Exec(`DELETE FROM problems WHERE id = ?`, problemID)
	})
	_, err = database.ExecContext(t.Context(), `INSERT INTO contests (id, title) VALUES (?, ?)`, contestID, "Round record fixture")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = database.Exec(`DELETE FROM contest_submission_requests WHERE contest_id = ?`, contestID)
		_, _ = database.Exec(`DELETE FROM contest_events WHERE contest_id = ?`, contestID)
		_, _ = database.Exec(`DELETE FROM contest_rounds WHERE contest_id = ?`, contestID)
		_, _ = database.Exec(`DELETE FROM submissions WHERE contest_id = ?`, contestID)
		_, _ = database.Exec(`DELETE FROM contests WHERE id = ?`, contestID)
	})
	if err := db.ApplyMigrations(t.Context(), database, os.DirFS("../../../db/migrations")); err != nil {
		t.Fatal(err)
	}
	if err := db.ApplyMigrations(t.Context(), database, os.DirFS("../../../db/migrations")); err != nil {
		t.Fatal(err)
	}
	var preserved int
	if err := database.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM contests WHERE id = ?`, contestID).Scan(&preserved); err != nil || preserved != 1 {
		t.Fatalf("既有赛事迁移后缺失: %d, %v", preserved, err)
	}

	repository := NewContestRepository(database)
	now := time.Now().UTC().Truncate(time.Microsecond)
	round := ContestRound{ID: uuid.NewString(), ContestID: contestID, ScheduleVersion: 1,
		StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour), SubmissionGraceSeconds: 30, SiteConfigVersion: 1}
	tx, err := database.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	created, err := repository.CreateContestRoundTx(t.Context(), tx, round)
	if err != nil || created.RoundNumber != 1 {
		t.Fatalf("创建首轮失败: %+v, %v", created, err)
	}
	again, err := repository.CreateContestRoundTx(t.Context(), tx, round)
	if err != nil || again.RoundNumber != 1 {
		t.Fatalf("重复创建首轮失败: %+v, %v", again, err)
	}
	check, err := repository.LockContestRoundTx(t.Context(), tx, contestID, round.ID)
	if err != nil || check.CheckedAt.Before(round.StartsAt) || !check.CheckedAt.Before(round.EndsAt) {
		t.Fatalf("数据库受理检查时刻错误: %+v, %v", check, err)
	}
	startKey := "round-start-" + round.ID
	startEvent := ContestEvent{ContestID: contestID, EventKey: startKey, RoundID: &round.ID,
		EventType: "round_started", Visibility: "internal", EventAt: round.StartsAt, Data: []byte(`{"round":1}`)}
	first, err := repository.AppendContestEventTx(t.Context(), tx, startEvent)
	if err != nil || first != 1 {
		t.Fatalf("首个赛事事件错误: %d, %v", first, err)
	}
	firstAgain, err := repository.AppendContestEventTx(t.Context(), tx, startEvent)
	if err != nil || firstAgain != first {
		t.Fatalf("赛事事件重复登记错误: %d, %v", firstAgain, err)
	}
	startEvent.Data = []byte(`{"round":2}`)
	if _, err := repository.AppendContestEventTx(t.Context(), tx, startEvent); err == nil {
		t.Fatal("同一事件标识不能换用内容")
	}
	submissionID, taskID, requestKey := uuid.NewString(), uuid.NewString(), uuid.NewString()
	acceptedEvent := ContestEvent{ContestID: contestID, EventKey: "request-" + requestKey,
		RoundID: &round.ID, EventType: "submission_accepted", Visibility: "internal",
		EventAt: check.CheckedAt, Data: []byte(`{"pending":true}`)}
	second, err := repository.AppendContestEventTx(t.Context(), tx, acceptedEvent)
	if err != nil || second != 2 {
		t.Fatalf("受理事件序号错误: %d, %v", second, err)
	}
	request := ContestSubmissionRequest{ContestID: contestID, UserID: userID, RequestKey: requestKey,
		RoundID: round.ID, ProblemID: problemID, ProblemVersionID: problemID,
		ContentDigest: sha256.Sum256([]byte("test")), ReceivedAt: now,
		CheckedAt: check.CheckedAt, Decision: "accepted", AcceptedEventSequence: &second,
		SubmissionID: &submissionID, PendingTaskID: &taskID}
	if _, err := repository.RecordContestSubmissionRequestTx(t.Context(), tx, *check, request); err != nil {
		t.Fatal(err)
	}
	boundaryCheck := *check
	boundaryCheck.CheckedAt = round.EndsAt.Add(30 * time.Second)
	boundaryRequest := request
	boundaryRequest.RequestKey = uuid.NewString()
	boundaryRequest.CheckedAt = boundaryCheck.CheckedAt
	if _, err := repository.RecordContestSubmissionRequestTx(t.Context(), tx, boundaryCheck, boundaryRequest); err == nil {
		t.Fatal("接收上界时刻不得首次受理")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	retryTx, err := database.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer retryTx.Rollback()
	retryCheck, err := repository.LockContestRoundTx(t.Context(), retryTx, contestID, round.ID)
	if err != nil {
		t.Fatal(err)
	}
	retryRequest := request
	retryRequest.CheckedAt = retryCheck.CheckedAt
	recovered, err := repository.RecordContestSubmissionRequestTx(t.Context(), retryTx, *retryCheck, retryRequest)
	if err != nil || recovered.SubmissionID == nil || *recovered.SubmissionID != submissionID ||
		recovered.PendingTaskID == nil || *recovered.PendingTaskID != taskID {
		t.Fatalf("重复请求未取得原提交: %+v, %v", recovered, err)
	}
	changed := retryRequest
	changed.ContentDigest = sha256.Sum256([]byte("changed"))
	if _, err := repository.RecordContestSubmissionRequestTx(t.Context(), retryTx, *retryCheck, changed); err == nil {
		t.Fatal("请求标识不能换用答案")
	}
	changed = retryRequest
	changed.TeamID = &userID
	if _, err := repository.RecordContestSubmissionRequestTx(t.Context(), retryTx, *retryCheck, changed); err == nil {
		t.Fatal("请求标识不能换用参赛战队")
	}
	duplicate := retryRequest
	duplicate.RequestKey = uuid.NewString()
	if _, err := repository.RecordContestSubmissionRequestTx(t.Context(), retryTx, *retryCheck, duplicate); err == nil {
		t.Fatal("两次受理不能共用提交或待判任务编号")
	}
	if err := retryTx.Commit(); err != nil {
		t.Fatal(err)
	}
	staleEventTx, err := database.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer staleEventTx.Rollback()
	var oldCount int
	if err := staleEventTx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM contest_events WHERE contest_id = ?`, contestID).Scan(&oldCount); err != nil || oldCount != 2 {
		t.Fatalf("建立旧事件快照失败: %d, %v", oldCount, err)
	}
	newEventTx, err := database.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	third, err := repository.AppendContestEventTx(t.Context(), newEventTx, ContestEvent{
		ContestID: contestID, EventKey: "later-" + uuid.NewString(), RoundID: &round.ID,
		EventType: "submission_judged", Visibility: "internal", EventAt: time.Now().UTC(), Data: []byte(`{"correct":true}`),
	})
	if err != nil || third != 3 {
		t.Fatalf("另一连接追加事件失败: %d, %v", third, err)
	}
	if err := newEventTx.Commit(); err != nil {
		t.Fatal(err)
	}
	fourth, err := repository.AppendContestEventTx(t.Context(), staleEventTx, ContestEvent{
		ContestID: contestID, EventKey: "after-" + uuid.NewString(), RoundID: &round.ID,
		EventType: "submission_judged", Visibility: "internal", EventAt: time.Now().UTC(), Data: []byte(`{"correct":false}`),
	})
	if err != nil || fourth != 4 {
		t.Fatalf("旧事务快照后的事件序号错误: %d, %v", fourth, err)
	}
	if err := staleEventTx.Commit(); err != nil {
		t.Fatal(err)
	}
	staleRoundTx, err := database.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer staleRoundTx.Rollback()
	if err := staleRoundTx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM contest_rounds WHERE contest_id = ?`, contestID).Scan(&oldCount); err != nil || oldCount != 1 {
		t.Fatalf("建立旧轮次快照失败: %d, %v", oldCount, err)
	}

	expired := ContestRound{ID: uuid.NewString(), ContestID: contestID, ScheduleVersion: 2,
		StartsAt: now.Add(-2 * time.Hour), EndsAt: now.Add(-time.Hour),
		SubmissionGraceSeconds: 0, SiteConfigVersion: 1}
	lateTx, err := database.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lateTx.Rollback()
	created, err = repository.CreateContestRoundTx(t.Context(), lateTx, expired)
	if err != nil || created.RoundNumber != 2 {
		t.Fatalf("创建新轮次失败: %+v, %v", created, err)
	}
	lateCheck, err := repository.LockContestRoundTx(t.Context(), lateTx, contestID, expired.ID)
	if err != nil {
		t.Fatal(err)
	}
	late := request
	late.RequestKey, late.RoundID = uuid.NewString(), expired.ID
	late.CheckedAt, late.Decision = lateCheck.CheckedAt, "accepted"
	if _, err := repository.RecordContestSubmissionRequestTx(t.Context(), lateTx, *lateCheck, late); err == nil {
		t.Fatal("接收上界之后不得首次受理")
	}
	reason := "receive_window_closed"
	late.Decision, late.Reason = "rejected", &reason
	late.AcceptedEventSequence, late.SubmissionID, late.PendingTaskID = nil, nil, nil
	if _, err := repository.RecordContestSubmissionRequestTx(t.Context(), lateTx, *lateCheck, late); err != nil {
		t.Fatal(err)
	}
	if err := lateTx.Commit(); err != nil {
		t.Fatal(err)
	}
	newRound := ContestRound{ID: uuid.NewString(), ContestID: contestID, ScheduleVersion: 3,
		StartsAt: now.Add(2 * time.Hour), EndsAt: now.Add(3 * time.Hour), SiteConfigVersion: 1}
	created, err = repository.CreateContestRoundTx(t.Context(), staleRoundTx, newRound)
	if err != nil || created.RoundNumber != 3 {
		t.Fatalf("旧事务快照后的轮次编号错误: %+v, %v", created, err)
	}
	if err := staleRoundTx.Commit(); err != nil {
		t.Fatal(err)
	}
	_, err = database.ExecContext(t.Context(), `INSERT INTO contest_submission_requests
		(contest_id, user_id, request_key, round_id, problem_id, problem_version_id,
		content_digest, received_at, checked_at, decision, accepted_event_sequence, pending_task_id, submission_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'accepted', ?, ?, ?)`,
		contestID, userID, uuid.NewString(), newRound.ID, problemID, problemID,
		request.ContentDigest[:], now.Add(-time.Second).Format("2006-01-02 15:04:05.999999"),
		now.Format("2006-01-02 15:04:05.999999"), first, uuid.NewString(), uuid.NewString())
	if err == nil {
		t.Fatal("受理记录不能引用同一赛事其他轮次的事件")
	}
	otherContestID := uuid.NewString()
	if _, err := database.ExecContext(t.Context(), `INSERT INTO contests (id, title) VALUES (?, ?)`, otherContestID, "Other round fixture"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = database.Exec(`DELETE FROM contests WHERE id = ?`, otherContestID) })
	otherTx, err := database.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer otherTx.Rollback()
	if _, err := repository.AppendContestEventTx(t.Context(), otherTx, ContestEvent{
		ContestID: otherContestID, EventKey: "foreign-" + uuid.NewString(), RoundID: &round.ID,
		EventType: "round_started", Visibility: "internal", EventAt: now, Data: []byte(`{"round":1}`),
	}); err == nil {
		t.Fatal("事件不能引用其他赛事的轮次")
	}
	if err := otherTx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var decision, savedReason string
	if err := database.QueryRowContext(t.Context(), `SELECT decision, reason FROM contest_submission_requests
		WHERE contest_id = ? AND user_id = ? AND request_key = ?`, contestID, userID, late.RequestKey).Scan(
		&decision, &savedReason); err != nil || decision != "rejected" || savedReason != reason {
		t.Fatalf("拒绝请求核查记录错误: %s, %s, %v", decision, savedReason, err)
	}
	clockTx, err := database.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clockTx.Rollback()
	clockCheck, err := repository.LockContestRoundTx(t.Context(), clockTx, contestID, round.ID)
	if err != nil {
		t.Fatal(err)
	}
	clockKey := uuid.NewString()
	clockEvent, err := repository.AppendContestEventTx(t.Context(), clockTx, ContestEvent{
		ContestID: contestID, EventKey: "clock-" + clockKey, RoundID: &round.ID,
		EventType: "submission_accepted", Visibility: "internal", EventAt: clockCheck.CheckedAt,
		Data: []byte(`{"pending":true}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	clockRequest := request
	clockRequest.RequestKey = clockKey
	clockRequest.ReceivedAt = clockCheck.CheckedAt.Add(2 * time.Second)
	clockRequest.CheckedAt = clockCheck.CheckedAt
	clockRequest.AcceptedEventSequence = &clockEvent
	clockRequest.SubmissionID, clockRequest.PendingTaskID = new(string), new(string)
	*clockRequest.SubmissionID, *clockRequest.PendingTaskID = uuid.NewString(), uuid.NewString()
	if _, err := repository.RecordContestSubmissionRequestTx(t.Context(), clockTx, *clockCheck, clockRequest); err != nil {
		t.Fatalf("应用节点时钟快于数据库时仍应按数据库检查时刻受理: %v", err)
	}
	if err := clockTx.Commit(); err != nil {
		t.Fatal(err)
	}
	var receivedAt, checkedAt string
	if err := database.QueryRowContext(t.Context(), `SELECT
		DATE_FORMAT(received_at, '%Y-%m-%d %H:%i:%s.%f'),
		DATE_FORMAT(checked_at, '%Y-%m-%d %H:%i:%s.%f')
		FROM contest_submission_requests WHERE contest_id = ? AND user_id = ? AND request_key = ?`,
		contestID, userID, clockKey).Scan(&receivedAt, &checkedAt); err != nil || receivedAt <= checkedAt {
		t.Fatalf("原始接收与数据库检查时刻未保存: %s, %s, %v", receivedAt, checkedAt, err)
	}
}

func TestContestRoundDatabaseTimeIgnoresLocalDaylightSaving(t *testing.T) {
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	clock, err := parseDatabaseUTC("2026-03-08 02:30:00.000000")
	if err != nil {
		t.Fatal(err)
	}
	if clock.Location() != time.UTC || clock.Hour() != 2 ||
		!sameDatabaseInstant(clock, clock.In(location)) {
		t.Fatal("数据库 UTC 时间受本地夏令时变化影响")
	}
}
