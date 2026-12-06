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

func TestStaticSubmissionAndHistory(t *testing.T) {
	dsn, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || dsn.Net != "tcp" || dsn.DBName != "ctf_exec" {
		t.Fatal("请配置独立的 MySQL 测试数据库")
	}
	host, _, err := net.SplitHostPort(dsn.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("测试数据库必须绑定本机回环地址")
	}
	redisAddr := os.Getenv("CTF_TEST_REDIS")
	host, _, err = net.SplitHostPort(redisAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("测试 Redis 必须绑定本机回环地址")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("mysql", dsn.FormatDSN())
	must(err)
	defer db.Close()
	cache := redis.NewClient(&redis.Options{Addr: redisAddr})
	defer cache.Close()
	store := authsession.NewStore(cache, db)
	users := repository.NewUserRepository(db)
	contests := repository.NewContestRepository(db)
	admins := repository.NewContestAdminRepository(db)
	problems := repository.NewProblemRepository(db, nil, nil, nil, nil)
	submissions := repository.NewSubmissionRepository(db)
	contestService := service.NewContestService(contests, nil)
	submissionService := service.NewSubmissionService(submissions, problems, contestService, cache, 60, 60)
	handler := NewSubmissionHandler(submissions, problems, submissionService)
	router := gin.New()
	must(router.SetTrustedProxies(nil))
	group := router.Group("/api/submissions", middleware.GinAuthMiddlewareWithRepo(users, store))
	group.POST("", handler.SubmitFlagGin)
	group.GET("/me", handler.GetMySubmissionsGin)
	audit := NewContestHandler(contests, users, admins, contestService)
	router.GET("/api/admin/contests/:id/submissions", middleware.GinAuthMiddlewareWithRepo(users, store),
		middleware.RequireContestAdminView(users, admins), audit.ListContestSubmissionsGin)

	utils.InitJWTConfig(config.JWTConfig{Secret: uuid.NewString(), AccessExpiration: time.Minute})
	hash, err := utils.HashPassword(uuid.NewString())
	must(err)
	account := func() (*models.User, string) {
		t.Helper()
		name := "static_" + uuid.NewString()[:8]
		user, err := users.CreateUser(&models.RegisterRequest{Username: name, Email: name + "@example.invalid"}, hash, "127.0.0.1")
		must(err)
		token, claims, err := utils.GenerateAccessToken(user.ID, user.Username, user.Role)
		must(err)
		must(store.CreateSession(t.Context(), claims))
		return user, token
	}
	user, token := account()
	other, otherToken := account()
	execute := func(query string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(t.Context(), query, args...)
		must(err)
	}
	serve := func(method, path, token string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.AddCookie(&http.Cookie{Name: "ctf_access_token", Value: token})
		}
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		return resp
	}
	request := func(method, path, token string, data any, want int) []byte {
		t.Helper()
		body, err := json.Marshal(data)
		must(err)
		resp := serve(method, path, token, body)
		if resp.Code != want {
			t.Fatalf("%s %s 返回 %d，预期 %d，响应 %s", method, path, resp.Code, want, resp.Body)
		}
		return resp.Body.Bytes()
	}
	const path = "/api/submissions"
	request(http.MethodGet, path+"/me", "", nil, http.StatusUnauthorized)
	for _, credential := range []string{token, otherToken} {
		if body := request(http.MethodGet, path+"/me", credential, nil, http.StatusOK); string(body) != "[]" {
			t.Fatalf("无提交记录时应返回空数组，收到 %s", body)
		}
	}
	const points, fixedScore = 80, 100
	contestID := uuid.NewString()
	execute("INSERT INTO contests (id, title) VALUES (?, '静态题测试赛事')", contestID)
	must(contests.JoinContest(contestID, user.ID, nil))
	wantHistory := make(map[string]models.Submission)
	for _, test := range []struct {
		rule, preset, correct string
		wrong                 []string
	}{
		{utils.FlagRuleExact, "Match Value", "Match Value", []string{"match value", "MatchValue", " Match Value "}},
		{utils.FlagRuleCaseInsensitive, "Match Value", "MATCH VALUE", []string{"Other Value", "MatchValue", " MATCH VALUE "}},
		{utils.FlagRuleRegex, "^Match [0-9]{2}$", "Match 42", []string{"match 42", "Match42", " Match 42 ", "Match 4"}},
		{utils.FlagRuleContains, "Match Value", "prefix MATCH VALUE suffix", []string{"MatchValue", "Match Another Value"}},
	} {
		{
			id := uuid.NewString()
			execute("INSERT INTO problems (id, title, category, difficulty, status, platform_score) VALUES (?, ?, 'misc', 'easy', 'ready', ?)", id, test.rule, points)
			var hash, pattern any
			if test.rule == utils.FlagRuleExact || test.rule == utils.FlagRuleCaseInsensitive {
				prepared, err := utils.PrepareStaticFlagHash(test.rule, test.preset)
				must(err)
				hash = prepared
			} else {
				pattern = test.preset
			}
			execute("INSERT INTO problem_flags (problem_id, flag_rule, flag_hash, flag_pattern) VALUES (?, ?, ?, ?)", id, test.rule, hash, pattern)
			submit := func(flag string, contest *string, want int, awarded int, correct bool) {
				t.Helper()
				body := request(http.MethodPost, path, token, models.CreateSubmissionRequest{ProblemID: id, Flag: flag, ContestID: contest}, want)
				if want != http.StatusCreated {
					return
				}
				var got models.Submission
				must(json.Unmarshal(body, &got))
				if got.ID == "" || got.UserID == nil || *got.UserID != user.ID || got.ProblemID != id || got.ProblemTitle != test.rule ||
					got.IsCorrect != correct || got.ScoreAwarded != awarded || got.CreatedAt.IsZero() ||
					(contest == nil && got.ContestID != nil) || (contest != nil && (got.ContestID == nil || *got.ContestID != *contest)) {
					t.Fatalf("判题响应错误 %+v", got)
				}
				wantHistory[got.ID] = got
			}
			submit("   ", nil, http.StatusBadRequest, 0, false)
			for _, wrong := range test.wrong {
				submit(wrong, nil, http.StatusCreated, 0, false)
			}
			score := fixedScore
			if test.rule == utils.FlagRuleExact {
				submit(test.correct, &contestID, http.StatusBadRequest, 0, false)
			}
			must(contests.AddChallengeToContest(contestID, id, &models.ContestChallengeBindRequest{ContestScore: &score}))
			if test.rule == utils.FlagRuleExact {
				execute("UPDATE contests SET start_time = NOW() + INTERVAL 1 HOUR WHERE id = ?", contestID)
				submit(test.correct, &contestID, http.StatusBadRequest, 0, false)
				execute("UPDATE contests SET start_time = NOW() - INTERVAL 1 HOUR WHERE id = ?", contestID)
				request(http.MethodPost, path, otherToken, models.CreateSubmissionRequest{
					ProblemID: id, Flag: test.correct, ContestID: &contestID,
				}, http.StatusForbidden)
				submit(test.correct, &contestID, http.StatusCreated, fixedScore, true)
			}
			submit(test.correct, nil, http.StatusCreated, points, true)
			submit(test.correct, nil, http.StatusConflict, 0, false)
			if test.rule != utils.FlagRuleExact {
				submit(test.correct, &contestID, http.StatusCreated, fixedScore, true)
			}
			submit(test.correct, &contestID, http.StatusConflict, 0, false)
			if test.rule == utils.FlagRuleContains {
				execute("UPDATE contests SET end_time = NOW() - INTERVAL 1 SECOND WHERE id = ?", contestID)
				submit(test.correct, &contestID, http.StatusBadRequest, 0, false)
			}
		}
	}

	var history []models.Submission
	must(json.Unmarshal(request(http.MethodGet, path+"/me", token, nil, http.StatusOK), &history))
	if len(history) != len(wantHistory) {
		t.Fatalf("提交历史包含 %d 条记录，预期 %d 条", len(history), len(wantHistory))
	}
	for _, got := range history {
		want, exists := wantHistory[got.ID]
		flag := want.Flag
		if want.IsCorrect {
			flag = "flag{***}"
		}
		if !exists || got.UserID == nil || *got.UserID != user.ID || got.ProblemID != want.ProblemID || got.ProblemTitle != want.ProblemTitle ||
			got.IsCorrect != want.IsCorrect || got.ScoreAwarded != want.ScoreAwarded || got.Flag != flag || got.CreatedAt.IsZero() ||
			(want.ContestID == nil && got.ContestID != nil) || (want.ContestID != nil && (got.ContestID == nil || *got.ContestID != *want.ContestID)) {
			t.Fatalf("提交历史记录错误 %+v", got)
		}
		delete(wantHistory, got.ID)
	}
	if body := request(http.MethodGet, path+"/me", otherToken, nil, http.StatusOK); string(body) != "[]" {
		t.Fatalf("其他用户读到不属于自己的记录 %s", body)
	}
	var score, solved int
	must(db.QueryRowContext(t.Context(), "SELECT score, solved_count FROM users WHERE id = ?", user.ID).Scan(&score, &solved))
	if score != 4*points || solved != 4 {
		t.Fatalf("练习累计得分 %d，解出 %d 道", score, solved)
	}
	must(db.QueryRowContext(t.Context(), "SELECT score, solved_count FROM contest_scores WHERE contest_id = ? AND user_id = ?", contestID, user.ID).Scan(&score, &solved))
	if score != 4*fixedScore || solved != 4 {
		t.Fatalf("赛事累计得分 %d，解出 %d 道", score, solved)
	}

	auditPath := "/api/admin/contests/" + contestID + "/submissions"
	request(http.MethodGet, auditPath, "", nil, http.StatusUnauthorized)
	request(http.MethodGet, auditPath, otherToken, nil, http.StatusForbidden)
	must(admins.AddContestAdmin(other.ID, contestID, models.ContestAdminRoleObserver, user.ID))
	must(admins.AddContestAdmin(user.ID, contestID, models.ContestAdminRoleAdmin, user.ID))
	request(http.MethodGet, "/api/admin/contests/"+uuid.NewString()+"/submissions", otherToken, nil, http.StatusForbidden)
	request(http.MethodGet, auditPath+"?result=unknown", otherToken, nil, http.StatusBadRequest)
	observerBody := request(http.MethodGet, auditPath+"?page_size=2&result=correct&user_id="+user.ID, otherToken, nil, http.StatusOK)
	if strings.Contains(string(observerBody), `"ip_address"`) || strings.Contains(string(observerBody), `"flag"`) {
		t.Fatal("观察员响应包含提交来源或 Flag")
	}
	var page struct {
		Items []*models.ContestSubmissionItem `json:"items"`
		Total int                             `json:"total"`
	}
	must(json.Unmarshal(observerBody, &page))
	if page.Total != 4 || len(page.Items) != 2 {
		t.Fatalf("提交审计分页返回 %d 条，预期共 4 条且当前页有 2 条", page.Total)
	}
	problemID := page.Items[0].ProblemID
	must(json.Unmarshal(request(http.MethodGet, auditPath+"?problem_id="+problemID, token, nil, http.StatusOK), &page))
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].IPAddress == nil || page.Items[0].ProblemID != problemID {
		t.Fatalf("赛事管理员提交审计返回错误: %+v", page)
	}
	team, err := repository.NewTeamRepository(db).CreateTeam(other.ID, uuid.NewString()[:16])
	must(err)
	execute(`INSERT INTO submissions (id, user_id, team_id, problem_id, contest_id, flag, is_correct)
		VALUES (?, ?, ?, ?, ?, 'audit-test-value', 0)`, uuid.NewString(), other.ID, team.ID, problemID, contestID)
	must(json.Unmarshal(request(http.MethodGet, auditPath+"?result=wrong&team_id="+team.ID, token, nil, http.StatusOK), &page))
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].TeamID == nil || *page.Items[0].TeamID != team.ID {
		t.Fatalf("按参赛队伍筛选返回错误: %+v", page)
	}

	preview, _ := account()
	execute("UPDATE users SET role = 'site_admin' WHERE id = ?", preview.ID)
	previewToken, claims, err := utils.GenerateAccessToken(preview.ID, preview.Username, models.RoleSiteAdmin)
	must(err)
	must(store.CreateSession(t.Context(), claims))

	fixedContest, fixedProblem := uuid.NewString(), uuid.NewString()
	execute("INSERT INTO contests (id, title) VALUES (?, '个人赛固定计分验收')", fixedContest)
	must(contests.JoinContest(fixedContest, user.ID, nil))
	must(contests.JoinContest(fixedContest, other.ID, nil))
	execute("INSERT INTO problems (id, title, category, difficulty, status) VALUES (?, '固定计分题目', 'misc', 'easy', 'ready')", fixedProblem)
	execute("INSERT INTO problem_flags (problem_id, flag_rule, flag_hash) VALUES (?, 'exact', ?)", fixedProblem, utils.HashFlag("Fixed score"))
	fixed := fixedScore
	must(contests.AddChallengeToContest(fixedContest, fixedProblem, &models.ContestChallengeBindRequest{ContestScore: &fixed}))
	input := models.CreateSubmissionRequest{ProblemID: fixedProblem, ContestID: &fixedContest, Flag: "Fixed score"}
	request(http.MethodPost, path, previewToken, input, http.StatusForbidden)
	request(http.MethodPost, path, token, input, http.StatusCreated)

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	lock, err := db.BeginTx(ctx, nil)
	must(err)
	defer lock.Rollback()
	var connection int64
	must(lock.QueryRowContext(ctx, "SELECT CONNECTION_ID()").Scan(&connection))
	var challengeID string
	must(lock.QueryRowContext(ctx, "SELECT challenge_id FROM contest_challenges WHERE contest_id = ? AND challenge_id = ? FOR UPDATE", fixedContest, fixedProblem).Scan(&challengeID))
	body, err := json.Marshal(input)
	must(err)
	delayed := make(chan *httptest.ResponseRecorder, 1)
	go func() { delayed <- serve(http.MethodPost, path, otherToken, body) }()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	waiting := false
	for !waiting {
		select {
		case resp := <-delayed:
			t.Fatalf("计分事务提前返回 %d %s", resp.Code, resp.Body)
		case <-ctx.Done():
			t.Fatal("未检测到计分事务等待数据库操作")
		case <-ticker.C:
			must(db.QueryRowContext(ctx, `
				SELECT EXISTS (
					SELECT 1 FROM performance_schema.data_lock_waits w
					JOIN performance_schema.threads locker ON locker.THREAD_ID = w.BLOCKING_THREAD_ID
					WHERE locker.PROCESSLIST_ID = ?
				)
			`, connection).Scan(&waiting))
		}
	}
	execute("UPDATE contests SET end_time = CURRENT_TIMESTAMP - INTERVAL 1 SECOND WHERE id = ?", fixedContest)
	must(lock.Commit())
	select {
	case resp := <-delayed:
		var submission models.Submission
		if resp.Code != http.StatusCreated {
			t.Fatalf("截止前受理的提交在延迟处理后返回 %d %s", resp.Code, resp.Body)
		}
		must(json.Unmarshal(resp.Body.Bytes(), &submission))
		if submission.ScoreAwarded != fixedScore || submission.UserID == nil || *submission.UserID != other.ID {
			t.Fatalf("延迟提交的积分或操作者错误 %+v", submission)
		}
	case <-ctx.Done():
		t.Fatal("比赛结束后此前受理的提交未完成")
	}
	request(http.MethodPost, path, otherToken, input, http.StatusBadRequest)
	board, err := contests.GetContestScoreboardFromDB(fixedContest, false, 20)
	must(err)
	if len(board) != 2 || board[0].Score != fixedScore || board[1].Score != fixedScore {
		t.Fatalf("个人赛应只为两名正式选手各授予 100 分，实际榜单 %+v", board)
	}
}
