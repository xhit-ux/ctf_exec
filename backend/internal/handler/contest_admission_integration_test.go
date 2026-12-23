//go:build integration

package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ctf_exec/backend/internal/authsession"
	"github.com/ctf_exec/backend/internal/config"
	"github.com/ctf_exec/backend/internal/middleware"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/service"
	"github.com/ctf_exec/backend/internal/utils"
	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestContestAdmissionAndReceipts(t *testing.T) {
	cfg, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || cfg.DBName != "ctf_exec" || cfg.Net != "tcp" || !cfg.ParseTime || os.Getenv("CTF_TEST_REDIS") == "" {
		t.Fatal("需要独立 MySQL 和 Redis 测试服务")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("测试数据库必须绑定本机回环地址")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	shared, err := sql.Open("mysql", cfg.FormatDSN())
	must(err)
	defer func() { _ = shared.Close() }()
	schema := "contest_admission_" + uuid.NewString()[:8]
	_, err = shared.Exec("CREATE DATABASE " + schema + " CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci")
	must(err)
	defer func() {
		_, err := shared.Exec("DROP DATABASE " + schema)
		if err != nil {
			t.Error(err)
		}
	}()
	cfg.DBName = schema
	database, err := sql.Open("mysql", cfg.FormatDSN())
	must(err)
	defer func() { _ = database.Close() }()
	database.SetMaxOpenConns(1)
	_, err = database.Exec("SET FOREIGN_KEY_CHECKS=0")
	must(err)
	rows, err := shared.Query("SHOW TABLES")
	must(err)
	var tables []string
	for rows.Next() {
		var table string
		must(rows.Scan(&table))
		tables = append(tables, table)
	}
	must(rows.Err())
	must(rows.Close())
	for _, table := range tables {
		var name, ddl string
		must(shared.QueryRow("SHOW CREATE TABLE `"+table+"`").Scan(&name, &ddl))
		_, err = database.Exec(ddl)
		must(err)
	}
	_, err = database.Exec("SET FOREIGN_KEY_CHECKS=1")
	must(err)
	database.SetMaxOpenConns(10)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := database.ExecContext(t.Context(), query, args...)
		must(err)
	}
	exec("INSERT INTO site_settings(config_key,config_value) SELECT config_key,config_value FROM ctf_exec.site_settings")
	exec("INSERT INTO contest_rule_history SELECT * FROM ctf_exec.contest_rule_history")
	cache := redis.NewClient(&redis.Options{Addr: os.Getenv("CTF_TEST_REDIS")})
	defer func() { _ = cache.Close() }()
	users := repository.NewUserRepository(database)
	sessions := authsession.NewStore(cache, database)
	utils.InitJWTConfig(config.JWTConfig{Secret: uuid.NewString() + uuid.NewString(), AccessExpiration: time.Hour})
	account := func() (string, string) {
		t.Helper()
		name := "admit_" + uuid.NewString()[:8]
		user, err := users.CreateUser(&models.RegisterRequest{Username: name, Email: name + "@example.invalid"}, "test-only", "127.0.0.1")
		must(err)
		token, claims, err := utils.GenerateAccessToken(user.ID, user.Username, user.Role)
		must(err)
		must(sessions.CreateSession(t.Context(), claims))
		return user.ID, token
	}
	player, token := account()
	_, outsiderToken := account()
	contests := repository.NewContestRepository(database)
	start, end := time.Now().UTC().Add(-time.Hour).Truncate(time.Second), time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	contest, err := contests.CreateContest(&models.CreateContestRequest{Title: "Admission", Visibility: "public", StartTime: &start, EndTime: &end}, player)
	must(err)
	participant := uuid.NewString()
	exec("INSERT INTO contest_participants(id,contest_id,user_id,status) VALUES(?,?,?,'approved')", participant, contest.ID, player)
	exec("INSERT INTO contest_roster_members(contest_id,user_id,participant_id) VALUES(?,?,?)", contest.ID, player, participant)
	const answer = "FLAG{durable-admission-test}"
	problemID, versionID := uuid.NewString(), uuid.NewString()
	hash, err := utils.PrepareStaticFlagHash(utils.FlagRuleExact, answer)
	must(err)
	exec("INSERT INTO problems(id,title,category,difficulty,status) VALUES(?,'Admission','misc','easy','ready')", problemID)
	exec("INSERT INTO problem_flags(problem_id,flag_type,flag_rule,flag_hash) VALUES(?,'static','exact',?)", problemID, hash)
	exec(`INSERT INTO problem_versions(id,problem_id,revision,title_at_publication,platform_score_at_publication,problem_status_at_publication)
		VALUES(?,?,1,'Admission',100,'ready')`, versionID, problemID)
	exec(`INSERT INTO problem_placements(problem_id,problem_version_id,scope,contest_id)
		VALUES(?,?,'contest',?)`, problemID, versionID, contest.ID)
	exec("INSERT INTO contest_challenges(contest_id,challenge_id,contest_score) VALUES(?,?,100)", contest.ID, problemID)
	exec(`INSERT INTO contest_challenge_archive(id,contest_id,problem_id,problem_version_id,title_at_binding,sort_order,source_type,association_status,review_required)
		VALUES(?,?,?,?,'Admission',0,'original','active',0)`, uuid.NewString(), contest.ID, problemID, versionID)
	round, err := contests.EnsureContestRound(t.Context(), contest.ID)
	must(err)
	if round == nil || round.SubmissionGraceSeconds == 0 {
		t.Fatal("测试轮次需要非零缓冲")
	}
	problems := repository.NewProblemRepository(database, nil, &config.Config{}, nil, nil)
	subs := repository.NewSubmissionRepository(database)
	svc := service.NewSubmissionService(subs, problems, service.NewContestService(contests, nil), cache, 20, 1)
	handler := NewSubmissionHandler(subs, problems, svc)
	router := gin.New()
	router.Use(middleware.GinAuthMiddlewareWithRepo(users, sessions))
	router.POST("/api/submissions", handler.SubmitFlagGin)
	router.GET("/api/submissions/me", handler.GetMySubmissionsGin)
	router.GET("/api/submissions/requests/:requestID", handler.GetContestSubmissionReceiptGin)
	call := func(method, path, token string, body any, expected int) *httptest.ResponseRecorder {
		t.Helper()
		encoded, err := json.Marshal(body)
		must(err)
		req := httptest.NewRequest(method, path, bytes.NewReader(encoded))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "ctf_access_token", Value: token})
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != expected {
			t.Fatalf("%s %s: %d expected %d: %s", method, path, response.Code, expected, response.Body)
		}
		return response
	}
	request := models.CreateSubmissionRequest{RequestID: uuid.NewString(), RoundID: round.ID, ProblemID: problemID, ContestID: &contest.ID, Flag: answer}
	call(http.MethodPost, "/api/submissions", token, models.CreateSubmissionRequest{ProblemID: problemID, ContestID: &contest.ID, Flag: answer}, http.StatusBadRequest)
	var accepted models.ContestSubmissionReceipt
	must(json.Unmarshal(call(http.MethodPost, "/api/submissions", token, request, http.StatusAccepted).Body.Bytes(), &accepted))
	if accepted.Status != "pending" || accepted.SubmissionID == nil {
		t.Fatalf("没有持久化待处理回执: %+v", accepted)
	}
	call(http.MethodPost, "/api/submissions", token, request, http.StatusAccepted)
	changed := request
	changed.Flag = "FLAG{changed}"
	call(http.MethodPost, "/api/submissions", token, changed, http.StatusConflict)
	path := "/api/submissions/requests/" + request.RequestID + "?contest_id=" + contest.ID
	call(http.MethodGet, path, outsiderToken, nil, http.StatusNotFound)
	exec("UPDATE contest_participants SET status='rejected' WHERE id=?", participant)
	exec("UPDATE contest_rounds SET ends_at=DATE_SUB(UTC_TIMESTAMP(6),INTERVAL 60 SECOND) WHERE id=?", round.ID)
	restarted := repository.NewSubmissionRepository(database)
	processed, err := restarted.ProcessNextContestSubmission(t.Context())
	must(err)
	if !processed {
		t.Fatal("重启后没有处理持久任务")
	}
	processed, err = restarted.ProcessNextContestSubmission(t.Context())
	must(err)
	if processed {
		t.Fatal("同一任务被重复处理")
	}
	var completed models.ContestSubmissionReceipt
	response := call(http.MethodGet, path, token, nil, http.StatusOK)
	must(json.Unmarshal(response.Body.Bytes(), &completed))
	if completed.Status != "completed" || completed.Submission == nil || !completed.Submission.IsCorrect || completed.Submission.ScoreAwarded != 100 || *completed.SubmissionID != *accepted.SubmissionID {
		t.Fatalf("原编号没有恢复同一结果或稳定参赛主体: %+v", completed)
	}
	if strings.Contains(response.Body.String(), answer) || strings.Contains(response.Body.String(), "grace") {
		t.Fatal("回执泄露答案或内部缓冲")
	}
	call(http.MethodPost, "/api/submissions", token, request, http.StatusOK)
	call(http.MethodGet, "/api/submissions/me", token, nil, http.StatusOK)
	var submissionCount, rawAnswers, eventAnswers int
	must(database.QueryRow("SELECT COUNT(*),COUNT(flag) FROM submissions WHERE contest_id=?", contest.ID).Scan(&submissionCount, &rawAnswers))
	must(database.QueryRow("SELECT COUNT(*) FROM contest_events WHERE contest_id=? AND CAST(event_data AS CHAR) LIKE ?", contest.ID, "%"+answer+"%").Scan(&eventAnswers))
	if submissionCount != 1 || rawAnswers != 0 || eventAnswers != 0 {
		t.Fatalf("重复提交或答案被持久化: count=%d answers=%d events=%d", submissionCount, rawAnswers, eventAnswers)
	}
	expired := request
	expired.RequestID = uuid.NewString()
	call(http.MethodPost, "/api/submissions", token, expired, http.StatusForbidden)
	var refused models.ContestSubmissionReceipt
	refusedPath := "/api/submissions/requests/" + expired.RequestID + "?contest_id=" + contest.ID
	must(json.Unmarshal(call(http.MethodGet, refusedPath, token, nil, http.StatusOK).Body.Bytes(), &refused))
	if refused.Decision != "rejected" || refused.SubmissionID != nil {
		t.Fatalf("超时请求没有独立拒绝记录: %+v", refused)
	}
	exec("UPDATE contest_participants SET status='approved' WHERE id=?", participant)
	graceTx, err := database.BeginTx(t.Context(), nil)
	must(err)
	defer func() { _ = graceTx.Rollback() }()
	_, err = repository.NewSiteConfigRepository(database).GetContestRulesForUpdate(graceTx)
	must(err)
	graceRound, err := contests.CreateContestRoundTx(t.Context(), graceTx, repository.ContestRound{
		ID: uuid.NewString(), ContestID: contest.ID, ScheduleVersion: 2, StartsAt: start,
		EndsAt: time.Now().UTC().Add(-time.Second), SubmissionGraceSeconds: 30, SiteConfigVersion: round.SiteConfigVersion,
	})
	must(err)
	must(graceTx.Commit())
	withinGrace := request
	withinGrace.RequestID = uuid.NewString()
	withinGrace.Flag = "FLAG{incorrect}"
	withinGrace.RoundID = graceRound.ID
	call(http.MethodPost, "/api/submissions", token, withinGrace, http.StatusAccepted)
	unknown := request
	unknown.RequestID = uuid.NewString()
	unknown.ProblemID = uuid.NewString()
	unknown.RoundID = graceRound.ID
	call(http.MethodPost, "/api/submissions", token, unknown, http.StatusForbidden)
	var version sql.NullString
	must(database.QueryRow("SELECT problem_version_id FROM contest_submission_requests WHERE request_key=?", unknown.RequestID).Scan(&version))
	if version.Valid {
		t.Fatal("无版本的拒绝请求编造了题目版本")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	workerDone := make(chan struct{})
	go func() { svc.ProcessPendingContestSubmissions(ctx); close(workerDone) }()
	for {
		var done int
		must(database.QueryRow("SELECT COUNT(*) FROM contest_pending_submissions WHERE request_key=? AND processed_at IS NOT NULL", withinGrace.RequestID).Scan(&done))
		if done == 1 {
			break
		}
		select {
		case <-time.After(10 * time.Millisecond):
		case <-ctx.Done():
			t.Fatal("持久处理器没有完成任务")
		}
	}
	cancel()
	<-workerDone

	newRoundTx, err := database.BeginTx(t.Context(), nil)
	must(err)
	defer func() { _ = newRoundTx.Rollback() }()
	_, err = repository.NewSiteConfigRepository(database).GetContestRulesForUpdate(newRoundTx)
	must(err)
	freshRound, err := contests.CreateContestRoundTx(t.Context(), newRoundTx, repository.ContestRound{
		ID: uuid.NewString(), ContestID: contest.ID, ScheduleVersion: 3, StartsAt: start,
		EndsAt: time.Now().UTC().Add(time.Hour), SubmissionGraceSeconds: 30, SiteConfigVersion: round.SiteConfigVersion,
	})
	must(err)
	must(newRoundTx.Commit())
	boundProblem, legacyVersion := addContestAdmissionProblem(t, database, contest.ID, hash)
	legacyRequest := request
	legacyRequest.RequestID, legacyRequest.RoundID, legacyRequest.ProblemID = uuid.NewString(), freshRound.ID, boundProblem
	call(http.MethodPost, "/api/submissions", token, legacyRequest, http.StatusAccepted)
	var legacyCorrect bool
	must(database.QueryRow("SELECT is_correct FROM contest_pending_submissions WHERE request_key=?", legacyRequest.RequestID).Scan(&legacyCorrect))
	if !legacyCorrect {
		t.Fatal("无内容快照的有效旧版本没有沿用原判定")
	}
	snapshotVersion := uuid.NewString()
	snapshot, err := json.Marshal(map[string]any{
		"deploy_mode": "per_user", "prerequisites": []string{},
		"flag": map[string]any{"type": "static", "rule": "exact", "hash": hash, "pattern": nil},
	})
	must(err)
	exec(`INSERT INTO problem_versions(id,problem_id,revision,title_at_publication,platform_score_at_publication,
		problem_status_at_publication,content_state,content_snapshot) VALUES(?,?,2,'Bound snapshot',100,'ready','preserved',?)`, snapshotVersion, boundProblem, snapshot)
	exec("UPDATE contest_challenge_archive SET problem_version_id=? WHERE contest_id=? AND problem_id=?", snapshotVersion, contest.ID, boundProblem)
	exec("UPDATE problem_placements SET problem_version_id=? WHERE problem_id=?", snapshotVersion, boundProblem)
	liveAnswer := "FLAG{current-content-must-not-override-bound-version}"
	liveHash, err := utils.PrepareStaticFlagHash(utils.FlagRuleExact, liveAnswer)
	must(err)
	exec("UPDATE problem_flags SET flag_hash=? WHERE problem_id=?", liveHash, boundProblem)
	unsolvedPrerequisite := uuid.NewString()
	exec("INSERT INTO problems(id,title,category,difficulty) VALUES(?,'Unsolved prerequisite','misc','easy')", unsolvedPrerequisite)
	exec("INSERT INTO problem_prerequisites(problem_id,prerequisite_id) VALUES(?,?)", boundProblem, unsolvedPrerequisite)
	snapshotRequest := legacyRequest
	snapshotRequest.RequestID = uuid.NewString()
	call(http.MethodPost, "/api/submissions", token, snapshotRequest, http.StatusAccepted)
	var snapshotCorrect bool
	var acceptedVersion string
	must(database.QueryRow(`SELECT t.is_correct,r.problem_version_id FROM contest_pending_submissions t
		JOIN contest_submission_requests r ON r.pending_task_id=t.id WHERE r.request_key=?`, snapshotRequest.RequestID).Scan(&snapshotCorrect, &acceptedVersion))
	if !snapshotCorrect || acceptedVersion != snapshotVersion {
		t.Fatal("判定没有沿用本场绑定版本的答案及前置关系")
	}
	liveRequest := snapshotRequest
	liveRequest.RequestID, liveRequest.Flag = uuid.NewString(), liveAnswer
	call(http.MethodPost, "/api/submissions", token, liveRequest, http.StatusAccepted)
	var liveCorrect bool
	must(database.QueryRow("SELECT is_correct FROM contest_pending_submissions WHERE request_key=?", liveRequest.RequestID).Scan(&liveCorrect))
	if liveCorrect {
		t.Fatal("判定借用了当前题目版本的答案")
	}
	otherContest, err := contests.CreateContest(&models.CreateContestRequest{Title: "Other placement", Visibility: "public"}, player)
	must(err)
	exec("UPDATE problem_placements SET contest_id=? WHERE problem_id=?", otherContest.ID, boundProblem)
	foreignRequest := snapshotRequest
	foreignRequest.RequestID = uuid.NewString()
	call(http.MethodPost, "/api/submissions", token, foreignRequest, http.StatusForbidden)
	exec("UPDATE problem_placements SET contest_id=?,problem_version_id=? WHERE problem_id=?", contest.ID, legacyVersion, boundProblem)
	mismatchedRequest := snapshotRequest
	mismatchedRequest.RequestID = uuid.NewString()
	call(http.MethodPost, "/api/submissions", token, mismatchedRequest, http.StatusForbidden)
	exec("UPDATE problem_placements SET problem_version_id=? WHERE problem_id=?", snapshotVersion, boundProblem)
	exec(`UPDATE contest_challenge_archive SET source_type='legacy',association_status='legacy',problem_version_id=NULL,title_at_binding=NULL
		WHERE contest_id=? AND problem_id=?`, contest.ID, boundProblem)
	missingVersionRequest := snapshotRequest
	missingVersionRequest.RequestID = uuid.NewString()
	call(http.MethodPost, "/api/submissions", token, missingVersionRequest, http.StatusForbidden)
	exec(`UPDATE contest_challenge_archive SET source_type='original',association_status='active',problem_version_id=?,title_at_binding='Bound snapshot'
		WHERE contest_id=? AND problem_id=?`, snapshotVersion, contest.ID, boundProblem)

	tieProblem, _ := addContestAdmissionProblem(t, database, contest.ID, hash)
	firstTie, secondTie := request, request
	firstTie.RequestID, firstTie.RoundID, firstTie.ProblemID = uuid.NewString(), freshRound.ID, tieProblem
	secondTie.RequestID, secondTie.RoundID, secondTie.ProblemID = uuid.NewString(), freshRound.ID, tieProblem
	call(http.MethodPost, "/api/submissions", token, firstTie, http.StatusAccepted)
	call(http.MethodPost, "/api/submissions", token, secondTie, http.StatusAccepted)
	tieAt := time.Now().UTC().Truncate(time.Second).Format("2006-01-02 15:04:05.000000")
	for i, item := range []models.CreateSubmissionRequest{firstTie, secondTie} {
		taskID := []string{"00000000-0000-0000-0000-000000000002", "00000000-0000-0000-0000-000000000001"}[i]
		exec("UPDATE contest_pending_submissions SET id=? WHERE request_key=?", taskID, item.RequestID)
		exec("UPDATE contest_submission_requests SET checked_at=?,pending_task_id=? WHERE request_key=?", tieAt, taskID, item.RequestID)
	}
	for range 20 {
		processed, err := subs.ProcessNextContestSubmission(t.Context())
		must(err)
		if !processed {
			break
		}
	}
	firstReceipt, err := subs.GetContestSubmissionReceipt(t.Context(), contest.ID, player, firstTie.RequestID)
	must(err)
	secondReceipt, err := subs.GetContestSubmissionReceipt(t.Context(), contest.ID, player, secondTie.RequestID)
	must(err)
	if firstReceipt.Submission == nil || secondReceipt.Submission == nil || firstReceipt.Submission.ScoreAwarded != 100 || secondReceipt.Submission.ScoreAwarded != 0 {
		t.Fatal("同微秒受理没有按受理事件顺序判定首解")
	}

	cancelProblem, _ := addContestAdmissionProblem(t, database, contest.ID, hash)
	cancelRequest := request
	cancelRequest.RequestID, cancelRequest.RoundID, cancelRequest.ProblemID = uuid.NewString(), freshRound.ID, cancelProblem
	call(http.MethodPost, "/api/submissions", token, cancelRequest, http.StatusAccepted)
	var scoreBefore int
	must(database.QueryRow("SELECT score FROM contest_scores WHERE contest_id=? AND user_id=?", contest.ID, player).Scan(&scoreBefore))
	exec("INSERT INTO contest_admins(id,contest_id,user_id,role) VALUES(?,?,?,'admin')", uuid.NewString(), contest.ID, player)
	must(contests.CancelContest(t.Context(), contest.ID, player, "127.0.0.1", "Admission cancellation regression"))
	call(http.MethodPost, "/api/submissions", token, cancelRequest, http.StatusAccepted)
	newAfterCancel := cancelRequest
	newAfterCancel.RequestID = uuid.NewString()
	call(http.MethodPost, "/api/submissions", token, newAfterCancel, http.StatusForbidden)
	processed, err = subs.ProcessNextContestSubmission(t.Context())
	must(err)
	if !processed {
		t.Fatal("取消后没有保留已受理提交的终态")
	}
	cancelReceipt, err := subs.GetContestSubmissionReceipt(t.Context(), contest.ID, player, cancelRequest.RequestID)
	must(err)
	if cancelReceipt.Status != "cancelled" || cancelReceipt.Submission != nil || cancelReceipt.Reason == nil {
		t.Fatalf("取消后的原受理回执不正确: %+v", cancelReceipt)
	}
	var scoreAfter, cancelledSolves int
	must(database.QueryRow("SELECT score FROM contest_scores WHERE contest_id=? AND user_id=?", contest.ID, player).Scan(&scoreAfter))
	must(database.QueryRow("SELECT COUNT(*) FROM submissions WHERE contest_id=? AND problem_id=?", contest.ID, cancelProblem).Scan(&cancelledSolves))
	if scoreAfter != scoreBefore || cancelledSolves != 0 {
		t.Fatal("取消后新增了赛事分数或正式解题记录")
	}
	call(http.MethodPost, "/api/submissions", token, request, http.StatusOK)
}

func addContestAdmissionProblem(t *testing.T, database *sql.DB, contestID, hash string) (string, string) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	problemID, versionID := uuid.NewString(), uuid.NewString()
	exec("INSERT INTO problems(id,title,category,difficulty,status) VALUES(?,'Admission binding','misc','easy','ready')", problemID)
	exec("INSERT INTO problem_flags(problem_id,flag_type,flag_rule,flag_hash) VALUES(?,'static','exact',?)", problemID, hash)
	exec(`INSERT INTO problem_versions(id,problem_id,revision,title_at_publication,platform_score_at_publication,problem_status_at_publication)
		VALUES(?,?,1,'Admission binding',100,'ready')`, versionID, problemID)
	exec("INSERT INTO problem_placements(problem_id,problem_version_id,scope,contest_id) VALUES(?,?,'contest',?)", problemID, versionID, contestID)
	exec("INSERT INTO contest_challenges(contest_id,challenge_id,contest_score) VALUES(?,?,100)", contestID, problemID)
	exec(`INSERT INTO contest_challenge_archive(id,contest_id,problem_id,problem_version_id,title_at_binding,sort_order,source_type,association_status,review_required)
		VALUES(?,?,?,?,'Admission binding',0,'original','active',0)`, uuid.NewString(), contestID, problemID, versionID)
	return problemID, versionID
}
