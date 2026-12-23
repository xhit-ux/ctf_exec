//go:build integration

package handler

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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

func TestContestVisibility(t *testing.T) {
	dsn, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	redisAddr := os.Getenv("CTF_TEST_REDIS")
	if err != nil || dsn.Net != "tcp" || dsn.DBName != "ctf_exec" || redisAddr == "" {
		t.Fatal("请配置独立的 MySQL 和 Redis 测试服务")
	}
	for _, addr := range []string{dsn.Addr, redisAddr} {
		host, _, err := net.SplitHostPort(addr)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			t.Fatal("测试服务必须绑定本机回环地址")
		}
	}
	db, err := sql.Open("mysql", dsn.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	redisClient := redis.NewClient(&redis.Options{Addr: redisAddr})
	defer redisClient.Close()
	sessions := authsession.NewStore(redisClient, db)
	utils.InitJWTConfig(config.JWTConfig{Secret: uuid.NewString() + uuid.NewString(), AccessExpiration: time.Minute})

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(t.Context(), query, args...)
		must(err)
	}
	users := repository.NewUserRepository(db)
	contests := repository.NewContestRepository(db)
	admins := repository.NewContestAdminRepository(db)
	teams := repository.NewTeamRepository(db)
	passwordHash, err := utils.HashPassword(uuid.NewString())
	must(err)
	newAccount := func(role string) (id, token string) {
		t.Helper()
		username := "access_" + uuid.NewString()[:8]
		user, err := users.CreateUser(&models.RegisterRequest{Username: username, Email: username + "@example.invalid"}, passwordHash, "127.0.0.1")
		must(err)
		exec("UPDATE users SET role = ? WHERE id = ?", role, user.ID)
		token, claims, err := utils.GenerateAccessToken(user.ID, user.Username, role)
		must(err)
		must(sessions.CreateSession(t.Context(), claims))
		return user.ID, token
	}

	adminID, adminToken := newAccount(models.RoleSiteAdmin)
	observerID, observerToken := newAccount(models.RoleUser)
	otherAdminID, otherAdminToken := newAccount(models.RoleUser)
	playerID, playerToken := newAccount(models.RoleUser)
	pendingID, pendingToken := newAccount(models.RoleUser)
	captainID, captainToken := newAccount(models.RoleUser)
	outsiderID, outsiderToken := newAccount(models.RoleUser)
	prefix := "Contest access " + uuid.NewString()[:8]
	start := time.Now().Add(time.Hour).Truncate(time.Second)
	end := start.Add(time.Hour)
	newContest := func(title, visibility string) string {
		t.Helper()
		contest, err := contests.CreateContest(&models.CreateContestRequest{
			Title: prefix + " " + title, Visibility: visibility, Description: prefix + " " + title + " description",
			CoverImage: "/uploads/test-cover.png", StartTime: &start, EndTime: &end, ScoringType: "dynamic",
		}, adminID)
		must(err)
		return contest.ID
	}
	publicID := newContest("public", "public")
	inviteID := newContest("invite", "invite_only")
	privateID := newContest("private", "public")
	problemID, prerequisiteID := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO problems (id, title, category, difficulty, status)
		VALUES (?, '参赛提交范围', 'misc', 'easy', 'ready'), (?, '练习前置', 'misc', 'easy', 'ready')`, problemID, prerequisiteID)
	exec("INSERT INTO problem_prerequisites (problem_id, prerequisite_id) VALUES (?, ?)", problemID, prerequisiteID)
	points := 100
	for _, id := range []string{inviteID, privateID} {
		must(contests.AddChallengeToContest(id, problemID, &models.ContestChallengeBindRequest{ContestScore: &points}))
	}
	staticPath := t.TempDir()
	file := []byte("测试赛事附件\n")
	const fileName = "contest-file.txt"
	must(os.WriteFile(filepath.Join(staticPath, fileName), file, 0600))
	problemConfig := &config.Config{Upload: config.UploadConfig{StaticPath: staticPath}}
	problems := repository.NewProblemRepository(db, nil, problemConfig, nil, nil)
	_, err = problems.ReplaceProblemAttachment(problemID, fileName, "local", fileName, int64(len(file)), fmt.Sprintf("%x", sha256.Sum256(file)))
	must(err)
	must(admins.AddContestAdmin(observerID, inviteID, models.ContestAdminRoleObserver, adminID))
	must(admins.AddContestAdmin(otherAdminID, publicID, models.ContestAdminRoleAdmin, adminID))
	team, err := teams.CreateTeam(captainID, uuid.NewString()[:16])
	must(err)
	_, err = teams.JoinTeam(playerID, team.InviteCode)
	must(err)
	must(contests.JoinContest(privateID, captainID, &team.ID))
	exec("UPDATE contests SET visibility = 'private' WHERE id = ?", privateID)
	pendingParticipant := uuid.NewString()
	exec("INSERT INTO contest_participants (id, contest_id, user_id, status) VALUES (?, ?, ?, 'pending')", pendingParticipant, inviteID, pendingID)
	exec("INSERT INTO contest_roster_members (contest_id, user_id, participant_id) VALUES (?, ?, ?)", inviteID, pendingID, pendingParticipant)

	const origin = "http://localhost:5173"
	router := gin.New()
	router.Use(middleware.GinCORSMiddleware([]string{origin}))
	handler := NewContestHandler(contests, users, admins, service.NewContestService(contests, admins))
	routes := router.Group("/api/contests")
	routes.Use(middleware.GinOptionalAuthMiddlewareWithRepo(users, sessions))
	routes.GET("", handler.ListContestsGin)
	routes.GET("/:id", handler.GetContestDetailGin)
	routes.GET("/:id/scoreboard", handler.GetContestScoreboardGin)
	authenticated := routes.Group("", middleware.GinAuthMiddlewareWithRepo(users, sessions))
	authenticated.GET("/:id/challenges", handler.GetContestChallengesGin)
	authenticated.GET("/:id/participants", handler.GetContestParticipantsGin)
	authenticated.GET("/:id/my-submissions", handler.GetContestMySubmissionsGin)
	authenticated.GET("/:id/enrollment", handler.GetContestEnrollmentGin)
	authenticated.POST("/:id/join", handler.JoinContestGin)
	authenticated.POST("/:id/leave", handler.LeaveContestGin)
	management := router.Group("/api/admin/contests/:id", middleware.GinAuthMiddlewareWithRepo(users, sessions), middleware.RequireContestAdmin(users, admins))
	management.POST("/challenges", handler.AddChallengeToContestGin)
	management.POST("/cancel", handler.CancelContestGin)
	management.PUT("", handler.UpdateContestGin)
	management.DELETE("/challenges/:challengeID", handler.RemoveChallengeFromContestGin)
	management.PUT("/challenges/publication-plans", handler.SetContestPublicationPlansGin)
	router.GET("/api/admin/contests/:id/challenges/publication-plans", middleware.GinAuthMiddlewareWithRepo(users, sessions), middleware.RequireContestAdminView(users, admins), handler.ListContestPublicationPlansGin)
	router.DELETE("/api/admin/contests/:id", middleware.GinAuthMiddlewareWithRepo(users, sessions), middleware.RequireSiteAdminOrRoot(), handler.DeleteContestGin)
	management.GET("/enrollment-policy", handler.GetContestReviewPolicyGin)
	management.PUT("/enrollment-policy", handler.SetContestReviewPolicyGin)
	management.PATCH("/enrollments/:participantID", handler.ReviewContestEnrollmentGin)
	management.GET("/invitations", handler.ListContestInvitationsGin)
	management.POST("/invitations", handler.CreateContestInvitationGin)
	management.DELETE("/invitations/:inviteID", handler.RevokeContestInvitationGin)
	problemHandler := NewProblemHandler(problems, service.NewProblemService(problems, nil, nil, ""), nil, problemConfig)
	problemRoutes := router.Group("/api/problems", middleware.GinOptionalAuthMiddlewareWithRepo(users, sessions))
	problemRoutes.GET("", problemHandler.GetProblemsGin)
	problemRoutes.GET("/detail", problemHandler.GetProblemDetailGin)
	problemRoutes.GET("/:id", problemHandler.GetProblemDetailGin)
	problemRoutes.GET("/:id/attachment", problemHandler.GetProblemAttachmentDownloadGin)
	adminProblems := router.Group("/api/admin/problems", middleware.GinAuthMiddlewareWithRepo(users, sessions), middleware.RequireSiteAdminOrRoot())
	adminProblems.PATCH("/:id/basic", problemHandler.SaveProblemBasicGin)
	adminProblems.PATCH("/:id/visibility", problemHandler.ToggleProblemVisibilityGin)
	adminProblems.POST("/:id/publish", problemHandler.PublishProblemGin)
	adminProblems.POST("/:id/attachment", problemHandler.SaveProblemAttachmentGin)
	adminProblems.DELETE("/:id", problemHandler.DeleteProblemGin)
	perform := func(method, path, token, body string) *httptest.ResponseRecorder {
		endpoint := "/api/contests" + path
		if strings.HasPrefix(path, "/admin/") || strings.HasPrefix(path, "/problems/") || strings.HasPrefix(path, "/problems?") {
			endpoint = "/api" + path
		}
		req := httptest.NewRequest(method, endpoint, strings.NewReader(body))
		req.Header.Set("Origin", origin)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.AddCookie(&http.Cookie{Name: "ctf_access_token", Value: token})
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}
	request := func(method, path, token string, want int, payload ...string) *httptest.ResponseRecorder {
		t.Helper()
		body := ""
		if len(payload) != 0 {
			body = payload[0]
		}
		response := perform(method, path, token, body)
		if response.Code != want {
			t.Fatalf("%s %s 返回 HTTP %d，预期 %d，响应 %s", method, path, response.Code, want, response.Body)
		}
		return response
	}
	list := func(token, keyword, extra string) ([]models.ContestView, bool) {
		t.Helper()
		response := request(http.MethodGet, "?keyword="+url.QueryEscape(keyword)+extra, token, http.StatusOK)
		if !strings.Contains(response.Header().Get("Access-Control-Expose-Headers"), "X-Has-More") ||
			response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("列表响应头缺少分页或缓存控制")
		}
		var views []models.ContestView
		must(json.Unmarshal(response.Body.Bytes(), &views))
		return views, response.Header().Get("X-Has-More") == "true"
	}
	detail := func(token, contestID string) models.ContestView {
		t.Helper()
		response := request(http.MethodGet, "/"+contestID, token, http.StatusOK)
		var view models.ContestView
		must(json.Unmarshal(response.Body.Bytes(), &view))
		return view
	}

	{
		left, right := uuid.NewString(), uuid.NewString()
		for _, target := range []string{left, right} {
			exec(`INSERT INTO contests (id, title, start_time, end_time) VALUES (?, '并行选题', ?, ?)`, target, start, end)
		}
		reused, oldDraft := uuid.NewString(), uuid.NewString()
		title := "reuse-" + reused
		exec(`INSERT INTO problems (id, title, description, category, difficulty, status, platform_score)
			VALUES (?, ?, '冻结的题面', 'misc', 'easy', 'ready', 110)`, reused, title)
		exec(`INSERT INTO problems (id, title, category, difficulty, source_problem_id) VALUES (?, '编辑草稿', 'misc', 'easy', ?)`, oldDraft, reused)
		exec(`INSERT INTO problem_flags (problem_id, flag_type, flag_rule, flag_pattern) VALUES (?, 'static', 'contains', 'fixture-flag')`, reused)
		exec(`INSERT INTO problem_hints (id, problem_id, content, cost) VALUES (?, ?, '冻结的提示', 10)`, uuid.NewString(), reused)
		exec(`INSERT INTO problem_tags (problem_id, tag) VALUES (?, 'misc')`, reused)
		exec(`INSERT INTO problem_prerequisites (problem_id, prerequisite_id) VALUES (?, ?)`, reused, prerequisiteID)
		_, err := problems.ReplaceProblemAttachment(reused, fileName, "local", fileName, int64(len(file)), fmt.Sprintf("%x", sha256.Sum256(file)))
		must(err)
		platformPath := "/problems/" + reused
		bindBody := fmt.Sprintf(`{"challenge_id":%q,"contest_score":250}`, reused)
		bindPath := func(contest string) string { return "/admin/contests/" + contest + "/challenges" }
		request(http.MethodPost, bindPath(left), observerToken, http.StatusForbidden, bindBody)
		request(http.MethodPatch, "/admin/problems/"+oldDraft+"/visibility", adminToken, http.StatusNotFound, `{"status":"ready"}`)
		request(http.MethodGet, platformPath, "", http.StatusOK)
		type bindResult struct {
			contest  string
			response *httptest.ResponseRecorder
		}
		results := make(chan bindResult, 2)
		for _, target := range []string{left, right} {
			go func() {
				results <- bindResult{target, perform(http.MethodPost, bindPath(target), adminToken, bindBody)}
			}()
		}
		winner, loser := <-results, <-results
		if winner.response.Code != http.StatusOK {
			winner, loser = loser, winner
		}
		if winner.response.Code != http.StatusOK || loser.response.Code != http.StatusConflict {
			t.Fatalf("并行选题状态为 %d / %d，回执 %s / %s", winner.response.Code, loser.response.Code, winner.response.Body, loser.response.Body)
		}
		request(http.MethodPost, bindPath(winner.contest), adminToken, http.StatusOK, bindBody)
		request(http.MethodPost, bindPath(winner.contest), adminToken, http.StatusConflict,
			fmt.Sprintf(`{"challenge_id":%q,"contest_score":300}`, reused))
		request(http.MethodPost, bindPath(winner.contest), adminToken, http.StatusBadRequest,
			fmt.Sprintf(`{"challenge_id":%q}`, reused))
		var version, snapshotTitle string
		var savedScore, archivedScore, contestScore int
		must(db.QueryRow(`SELECT placement.platform_version_before_contest, placement.platform_score_before_contest,
			archive.title_at_binding, version.platform_score_at_publication, cc.contest_score
			FROM problem_placements placement JOIN contest_challenge_archive archive ON archive.active_problem_id=placement.problem_id
			JOIN problem_versions version ON version.id=archive.problem_version_id
			JOIN contest_challenges cc ON cc.contest_id=archive.contest_id AND cc.challenge_id=archive.problem_id
			WHERE placement.problem_id=? AND placement.contest_id=?`, reused, winner.contest).Scan(&version, &savedScore, &snapshotTitle, &archivedScore, &contestScore))
		if version == "" || snapshotTitle != title || savedScore != 110 || archivedScore != 110 || contestScore != 250 {
			t.Fatalf("选题版本或分值不符：%s，%s，%d，%d，%d", version, snapshotTitle, savedScore, archivedScore, contestScore)
		}
		var snapshotState, snapshotBody, snapshotHint, snapshotFlag, snapshotAttachment, snapshotPrerequisite string
		must(db.QueryRow(`SELECT content_state, content_snapshot->>'$.description', content_snapshot->>'$.hints[0].content',
			content_snapshot->>'$.flag.pattern', content_snapshot->>'$.attachments[0].file_name', content_snapshot->>'$.prerequisites[0]'
			FROM problem_versions WHERE id=?`, version).Scan(&snapshotState, &snapshotBody, &snapshotHint, &snapshotFlag, &snapshotAttachment, &snapshotPrerequisite))
		if snapshotState != "preserved" || snapshotBody != "冻结的题面" || snapshotHint != "冻结的提示" ||
			snapshotFlag != "fixture-flag" || snapshotAttachment != fileName || snapshotPrerequisite != prerequisiteID {
			t.Fatal("发布版本没有完整保存赛题与素材引用")
		}
		request(http.MethodGet, platformPath, "", http.StatusNotFound)
		catalog := request(http.MethodGet, "/problems?page=1&page_size=10&q="+title, "", http.StatusOK)
		if strings.Contains(catalog.Body.String(), reused) {
			t.Fatal("平台题目列表仍显示已转入赛事的题目")
		}
		preview := request(http.MethodGet, platformPath+"?contest_id="+winner.contest, adminToken, http.StatusOK)
		if strings.Contains(preview.Body.String(), "fixture-flag") || strings.Contains(preview.Body.String(), "content_snapshot") {
			t.Fatal("赛题预览返回了版本快照或内部判题依据")
		}
		request(http.MethodGet, platformPath+"?contest_id="+loser.contest, adminToken, http.StatusNotFound)
		adminPath := "/admin/problems/" + reused
		basicEdit := `{"title":"修改标题","category":"misc","type":"static","difficulty":"easy","platform_score":120,"deploy_mode":"shared"}`
		request(http.MethodPatch, adminPath+"/basic", adminToken, http.StatusConflict, basicEdit)
		request(http.MethodPost, adminPath+"/attachment", adminToken, http.StatusConflict)
		request(http.MethodPost, "/admin/problems/"+oldDraft+"/publish", adminToken, http.StatusConflict)
		request(http.MethodDelete, adminPath, adminToken, http.StatusConflict)
		request(http.MethodDelete, "/admin/problems/"+prerequisiteID, adminToken, http.StatusConflict)
		request(http.MethodDelete, "/admin/contests/"+winner.contest, adminToken, http.StatusConflict)
		request(http.MethodDelete, bindPath(winner.contest)+"/"+reused, adminToken, http.StatusOK)
		request(http.MethodGet, platformPath, "", http.StatusOK)
		request(http.MethodPatch, adminPath+"/basic", adminToken, http.StatusConflict, basicEdit)
		var restoredVersion, archiveStatus string
		var restoredScore int
		must(db.QueryRow(`SELECT placement.problem_version_id, p.platform_score, archive.association_status
			FROM problem_placements placement JOIN problems p ON p.id=placement.problem_id
			JOIN contest_challenge_archive archive ON archive.problem_id=p.id AND archive.contest_id=?
			WHERE p.id=? AND placement.scope='platform'`, winner.contest, reused).Scan(&restoredVersion, &restoredScore, &archiveStatus))
		if restoredVersion != version || restoredScore != 110 || archiveStatus != "removed" {
			t.Fatalf("撤下题目后版本、平台分或历史异常：%s，%d，%s", restoredVersion, restoredScore, archiveStatus)
		}
		cancelContestID := loser.contest
		request(http.MethodPost, bindPath(cancelContestID), adminToken, http.StatusOK, bindBody)
		request(http.MethodPost, "/"+cancelContestID+"/join", outsiderToken, http.StatusOK)
		originalID, originalVersion := uuid.NewString(), uuid.NewString()
		exec(`INSERT INTO problems (id, title, category, difficulty, status, platform_score) VALUES (?, '原创赛题', 'misc', 'easy', 'ready', 120)`, originalID)
		exec(`INSERT INTO problem_versions (id, problem_id, revision, title_at_publication, platform_score_at_publication, problem_status_at_publication)
			VALUES (?, ?, 1, '原创赛题', 120, 'ready')`, originalVersion, originalID)
		exec(`INSERT INTO problem_placements (problem_id, problem_version_id, scope, contest_id) VALUES (?, ?, 'contest', ?)`,
			originalID, originalVersion, cancelContestID)
		exec(`INSERT INTO contest_challenge_archive (id, contest_id, problem_id, problem_version_id, title_at_binding, sort_order, source_type, association_status)
			VALUES (?, ?, ?, ?, '原创赛题', 0, 'original', 'active')`, uuid.NewString(), cancelContestID, originalID, originalVersion)
		must(contests.AddChallengeToContest(cancelContestID, originalID, &models.ContestChallengeBindRequest{ContestScore: &points}))
		cancelPath := "/admin/contests/" + cancelContestID + "/cancel"
		request(http.MethodPost, cancelPath, observerToken, http.StatusForbidden, `{"reason":"活动取消"}`)
		request(http.MethodPost, cancelPath, adminToken, http.StatusBadRequest, `{"reason":" "}`)
		request(http.MethodGet, platformPath, "", http.StatusNotFound)
		request(http.MethodPost, cancelPath, adminToken, http.StatusOK, `{"reason":"活动取消"}`)
		request(http.MethodPost, cancelPath, adminToken, http.StatusOK, `{"reason":"重复提交"}`)
		cancelled := detail(outsiderToken, cancelContestID)
		if cancelled.CancelledAt == nil || cancelled.CancellationReason != "活动取消" || !cancelled.IsParticipant {
			t.Fatalf("取消公告或报名历史错误：%+v", cancelled)
		}
		request(http.MethodGet, platformPath, "", http.StatusOK)
		request(http.MethodGet, "/problems/"+originalID, "", http.StatusNotFound)
		request(http.MethodGet, "/"+cancelContestID+"/challenges", outsiderToken, http.StatusForbidden)
		request(http.MethodPost, "/"+cancelContestID+"/join", playerToken, http.StatusConflict)
		request(http.MethodPost, bindPath(cancelContestID), adminToken, http.StatusForbidden, bindBody)
		request(http.MethodPut, bindPath(cancelContestID)+"/publication-plans", adminToken, http.StatusConflict,
			fmt.Sprintf(`{"items":[{"problem_id":%q,"public_at":%q}]}`, reused, end.Format(time.RFC3339)))
		request(http.MethodPut, "/admin/contests/"+cancelContestID, adminToken, http.StatusConflict, `{"title":"重新发布"}`)
		request(http.MethodDelete, "/admin/contests/"+cancelContestID, adminToken, http.StatusConflict)
		var audits, histories int
		must(db.QueryRow(`SELECT COUNT(*) FROM user_activity_logs WHERE target_id=? AND action_type='contest_cancelled'
			AND details->>'$.reason'='活动取消'`, cancelContestID).Scan(&audits))
		must(db.QueryRow(`SELECT COUNT(*) FROM contest_challenge_archive WHERE contest_id=? AND association_status='removed'`,
			cancelContestID).Scan(&histories))
		if audits != 1 || histories != 2 {
			t.Fatalf("取消赛事审计或赛题历史错误：%d，%d", audits, histories)
		}
	}

	anonymous, more := list("", prefix, "&status=upcoming&limit=1")
	second, secondMore := list("", prefix, "&status=upcoming&limit=1&page=2")
	if len(anonymous) != 1 || len(second) != 1 || !more || secondMore || anonymous[0].ID == second[0].ID {
		t.Fatalf("匿名分页错误，第 1 页 %+v，第 2 页 %+v", anonymous, second)
	}
	for _, view := range []models.ContestView{anonymous[0], second[0]} {
		if view.ID != publicID && view.ID != inviteID {
			t.Fatal("匿名列表展示了私有赛事")
		}
	}
	results, _ := list("", prefix, "&status=running")
	if len(results) != 0 {
		t.Fatal("未开始赛事出现在进行中列表")
	}
	results, _ = list(outsiderToken, prefix+" invite description", "")
	if len(results) != 0 {
		t.Fatal("未授权用户可以搜索邀请制赛事的描述")
	}
	results, _ = list(observerToken, prefix+" invite description", "")
	if len(results) != 1 || results[0].ID != inviteID {
		t.Fatal("赛事观察员无法搜索已获授权的邀请制赛事")
	}
	for _, token := range []string{"", outsiderToken, pendingToken, otherAdminToken} {
		view := detail(token, inviteID)
		if !view.SummaryOnly || view.Description != "" || view.CoverImage != "" || view.ScoringType != "" ||
			view.CreatedBy != nil || view.IsParticipant || view.AdminRole != "" {
			t.Fatalf("邀请制赛事摘要公开了受限内容 %+v", view)
		}
		request(http.MethodGet, "/"+privateID, token, http.StatusForbidden)
		request(http.MethodGet, "/"+inviteID+"/scoreboard", token, http.StatusForbidden)
	}
	if view := detail(observerToken, inviteID); view.SummaryOnly || view.AdminRole != models.ContestAdminRoleObserver || view.Description == "" {
		t.Fatalf("赛事观察员访问状态错误 %+v", view)
	}
	if view := detail(adminToken, privateID); view.AdminRole != models.ContestAdminRoleAdmin {
		t.Fatalf("站点管理员访问状态错误 %+v", view)
	}
	if view := detail(playerToken, privateID); !view.IsParticipant {
		t.Fatal("赛前已报名选手缺少参赛身份")
	}
	clock := detail(playerToken, privateID).ServerTime
	serverTime, err := time.Parse(time.RFC3339Nano, clock)
	if err != nil || time.Since(serverTime) > 10*time.Second || time.Until(serverTime) > 10*time.Second {
		t.Fatalf("赛事详情返回的服务器时间无效: %q, %v", clock, err)
	}
	openContest, err := contests.CreateContest(&models.CreateContestRequest{
		Title: "Open ended " + uuid.NewString(), Visibility: "public",
	}, adminID)
	must(err)
	if view := detail(playerToken, openContest.ID); view.EndTime != nil || view.ServerTime == "" {
		t.Fatalf("未设置结束时间的赛事详情无效: %+v", view)
	}
	request(http.MethodGet, "/"+privateID+"/challenges", playerToken, http.StatusForbidden)
	request(http.MethodGet, "/"+inviteID+"/challenges", observerToken, http.StatusOK)
	publicationPath := "/admin/contests/" + inviteID + "/challenges/publication-plans"
	request(http.MethodGet, publicationPath, otherAdminToken, http.StatusForbidden)
	request(http.MethodGet, publicationPath, observerToken, http.StatusOK)
	request(http.MethodPut, publicationPath, observerToken, http.StatusForbidden, `{"items":[]}`)
	pubTime := end.Add(time.Hour)
	invalidBatch := fmt.Sprintf(`{"items":[{"problem_id":%q,"public_at":%q},{"problem_id":%q,"public_at":%q}]}`,
		problemID, pubTime.Format(time.RFC3339), prerequisiteID, pubTime.Format(time.RFC3339))
	rejected := request(http.MethodPut, publicationPath, adminToken, http.StatusBadRequest, invalidBatch)
	if !strings.Contains(rejected.Body.String(), prerequisiteID) {
		t.Fatalf("批量排期错误缺少题目标识：%s", rejected.Body)
	}
	readPublication := func(expected time.Time) {
		t.Helper()
		var plans []repository.ContestPublicationPlan
		response := request(http.MethodGet, publicationPath, observerToken, http.StatusOK)
		must(json.Unmarshal(response.Body.Bytes(), &plans))
		if len(plans) != 1 || plans[0].ProblemID != problemID || plans[0].PublicAt == nil || !plans[0].PublicAt.Equal(expected) {
			t.Fatalf("赛事题目公开时间返回错误：%s", response.Body)
		}
	}
	readPublication(end)
	validBatch := fmt.Sprintf(`{"items":[{"problem_id":%q,"public_at":%q}]}`, problemID, pubTime.Format(time.RFC3339))
	request(http.MethodPut, publicationPath, adminToken, http.StatusOK, validBatch)
	readPublication(pubTime)
	request(http.MethodGet, "/"+inviteID+"/participants", pendingToken, http.StatusForbidden)
	request(http.MethodGet, "/"+inviteID+"/my-submissions", pendingToken, http.StatusForbidden)
	request(http.MethodGet, "/"+publicID+"/scoreboard", "", http.StatusOK)
	request(http.MethodPost, "/"+inviteID+"/join", outsiderToken, http.StatusForbidden)
	request(http.MethodPost, "/"+privateID+"/join", outsiderToken, http.StatusForbidden)
	request(http.MethodPost, "/"+publicID+"/join", outsiderToken, http.StatusOK)
	request(http.MethodPost, "/"+publicID+"/leave", outsiderToken, http.StatusOK)
	request(http.MethodPost, "/"+inviteID+"/leave", pendingToken, http.StatusOK)
	request(http.MethodDelete, "/admin/contests/"+privateID, adminToken, http.StatusConflict)
	request(http.MethodDelete, "/admin/contests/"+privateID, otherAdminToken, http.StatusForbidden)

	problemPath := "/problems/" + problemID
	privateQuery := "?contest_id=" + privateID
	privateAsset := problemPath + "/attachment" + privateQuery
	request(http.MethodGet, problemPath+privateQuery, "", http.StatusUnauthorized)
	request(http.MethodGet, privateAsset, "", http.StatusUnauthorized)
	request(http.MethodGet, problemPath+privateQuery, playerToken, http.StatusForbidden)
	request(http.MethodGet, privateAsset, playerToken, http.StatusForbidden)
	request(http.MethodGet, problemPath+"?contest_id="+inviteID, observerToken, http.StatusOK)
	request(http.MethodGet, problemPath+"/attachment", playerToken, http.StatusForbidden)

	exec("UPDATE contests SET start_time = CURRENT_TIMESTAMP - INTERVAL 1 MINUTE WHERE id = ?", privateID)
	request(http.MethodGet, "/"+privateID+"/challenges", playerToken, http.StatusOK)
	request(http.MethodGet, "/"+privateID+"/challenges", outsiderToken, http.StatusForbidden)
	request(http.MethodGet, "/"+privateID+"/participants", playerToken, http.StatusOK)
	submissionPath := "/" + privateID + "/my-submissions"
	captainSubmission, playerSubmission := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO submissions (id, user_id, team_id, problem_id, contest_id, is_correct, score_awarded, ip_address)
		VALUES (?, ?, ?, ?, ?, TRUE, 100, '192.0.2.11'), (?, ?, ?, ?, ?, FALSE, 0, '192.0.2.12'),
		       (?, ?, NULL, ?, NULL, TRUE, 50, NULL), (?, ?, ?, ?, ?, TRUE, 75, NULL),
		       (?, ?, NULL, ?, ?, TRUE, 25, NULL)`,
		captainSubmission, captainID, team.ID, problemID, privateID, playerSubmission, playerID, team.ID, problemID, privateID,
		uuid.NewString(), playerID, problemID, uuid.NewString(), playerID, team.ID, problemID, publicID,
		uuid.NewString(), outsiderID, problemID, privateID)
	for _, endpoint := range []string{problemPath + privateQuery, "/problems/detail" + privateQuery + "&id=" + problemID} {
		request(http.MethodGet, endpoint, otherAdminToken, http.StatusForbidden)
		response := request(http.MethodGet, endpoint, playerToken, http.StatusOK)
		var item models.Problem
		must(json.Unmarshal(response.Body.Bytes(), &item))
		if !item.IsSolved || item.Attachment == nil || item.Attachment.DownloadURL != "/api"+privateAsset ||
			item.Attachment.ObjectKey != "" || item.Attachment.BucketName != "" || len(item.Prerequisites) != 0 {
			t.Fatalf("赛事题目详情的范围或附件信息错误: %+v", item)
		}
	}
	request(http.MethodGet, privateAsset, otherAdminToken, http.StatusForbidden)
	download := request(http.MethodGet, privateAsset, playerToken, http.StatusOK)
	if string(file) != download.Body.String() || download.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("赛事附件内容或缓存设置错误")
	}
	exec("UPDATE problems SET status = 'hidden' WHERE id = ?", problemID)
	request(http.MethodGet, problemPath+privateQuery, playerToken, http.StatusNotFound)
	request(http.MethodGet, privateAsset, playerToken, http.StatusNotFound)
	if hidden := request(http.MethodGet, "/"+privateID+"/challenges", playerToken, http.StatusOK); hidden.Body.String() != "[]" {
		t.Fatal("下架题目仍在赛事列表中显示")
	}
	exec("UPDATE problems SET status = 'ready' WHERE id = ?", problemID)
	readSubmissions := func(token, query string) ([]models.ContestSubmissionItem, int) {
		t.Helper()
		var data struct {
			Items []models.ContestSubmissionItem `json:"items"`
			Total int                            `json:"total"`
		}
		response := request(http.MethodGet, submissionPath+query, token, http.StatusOK)
		must(json.Unmarshal(response.Body.Bytes(), &data))
		return data.Items, data.Total
	}
	for _, identity := range []struct{ id, token string }{{captainID, captainToken}, {playerID, playerToken}} {
		seen := map[string]bool{}
		for _, page := range []string{"1", "2"} {
			items, total := readSubmissions(identity.token, "?page_size=1&page="+page)
			if total != 2 || len(items) != 1 || items[0].UserID == nil || items[0].Username == nil {
				t.Fatalf("赛事历史的提交范围或操作者错误：%+v %d", items, total)
			}
			item := items[0]
			if seen[item.ID] || (item.ID != captainSubmission && item.ID != playerSubmission) ||
				(item.IPAddress != nil) != (*item.UserID == identity.id) {
				t.Fatalf("赛事历史分页或来源地址权限错误：%+v", item)
			}
			seen[item.ID] = true
		}
		items, total := readSubmissions(identity.token, "?result=correct")
		if total != 1 || len(items) != 1 || items[0].ID != captainSubmission || items[0].ScoreAwarded != 100 {
			t.Fatalf("赛事提交的筛选或得分错误：%+v", items)
		}
	}
	request(http.MethodGet, submissionPath, outsiderToken, http.StatusForbidden)
	request(http.MethodGet, submissionPath+"?result=invalid", playerToken, http.StatusBadRequest)
	historyScore := 100
	bound := models.ContestChallengeBindRequest{ContestScore: &historyScore}
	emptyID := newContest("可删除赛事", "private")
	must(contests.AddChallengeToContest(privateID, problemID, &bound))
	must(contests.AddChallengeToContest(emptyID, problemID, &bound))
	request(http.MethodDelete, "/admin/contests/"+publicID+"/challenges/"+problemID, adminToken, http.StatusNotFound)
	request(http.MethodDelete, "/admin/contests/"+privateID+"/challenges/"+problemID, adminToken, http.StatusConflict)
	request(http.MethodDelete, "/admin/contests/"+privateID, adminToken, http.StatusConflict)
	request(http.MethodDelete, "/admin/contests/"+emptyID+"/challenges/"+problemID, adminToken, http.StatusOK)
	request(http.MethodDelete, "/admin/contests/"+emptyID, adminToken, http.StatusOK)
	request(http.MethodGet, "/"+emptyID, adminToken, http.StatusNotFound)
	if persists, err := contests.IsProblemInContest(privateID, problemID); err != nil || !persists {
		t.Fatalf("已计分赛题的关联应保留：%v", err)
	}

	exec("UPDATE contests SET end_time = CURRENT_TIMESTAMP WHERE id = ?", privateID)
	must(teams.DissolveTeam(captainID))
	if view := detail(playerToken, privateID); !view.IsParticipant {
		t.Fatal("队伍解散后冻结名单丢失了参赛身份")
	}
	request(http.MethodGet, "/"+privateID+"/challenges", playerToken, http.StatusForbidden)
	request(http.MethodGet, "/"+privateID+"/scoreboard?type=team", playerToken, http.StatusOK)
	items, total := readSubmissions(playerToken, "")
	if total != 2 || len(items) != 2 {
		t.Fatalf("解散后的正式参赛主体缺少提交记录：%+v", items)
	}

	manualID := newContest("审核与私有邀请", "private")
	managementPath := "/admin/contests/" + manualID
	request(http.MethodPut, managementPath+"/enrollment-policy", outsiderToken, http.StatusForbidden, `{"review_required":true}`)
	request(http.MethodPut, managementPath+"/enrollment-policy", adminToken, http.StatusOK, `{"review_required":true}`)
	request(http.MethodGet, managementPath+"/enrollment-policy", adminToken, http.StatusOK)
	request(http.MethodGet, "/"+manualID, pendingToken, http.StatusForbidden)
	request(http.MethodGet, "/"+manualID+"/enrollment", "", http.StatusUnauthorized)

	type invitationResponse struct {
		Invitation models.ContestInvitation `json:"invitation"`
		Code       string                   `json:"code"`
	}
	createInvitation := func(uses string) invitationResponse {
		t.Helper()
		payload := `{"uses":` + uses + `,"expires_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`
		response := request(http.MethodPost, managementPath+"/invitations", adminToken, http.StatusCreated, payload)
		var data invitationResponse
		must(json.Unmarshal(response.Body.Bytes(), &data))
		if data.Code == "" || data.Invitation.ID == "" || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("创建邀请响应缺失凭据或缓存控制")
		}
		return data
	}
	single := createInvitation("1")
	joinBody := func(code string) string { return `{"invite_code":"` + code + `"}` }
	request(http.MethodPost, "/"+inviteID+"/join", pendingToken, http.StatusForbidden, joinBody(single.Code))
	redeemResults := make(chan int, 2)
	for _, token := range []string{pendingToken, outsiderToken} {
		go func() {
			redeemResults <- perform(http.MethodPost, "/"+manualID+"/join", token, joinBody(single.Code)).Code
		}()
	}
	responses := map[int]int{<-redeemResults: 1}
	responses[<-redeemResults]++
	if responses[http.StatusOK] != 1 || responses[http.StatusForbidden] != 1 {
		t.Fatalf("邀请并发使用结果错误：%v", responses)
	}
	status := func(token string) string {
		t.Helper()
		var result models.ContestEnrollment
		response := request(http.MethodGet, "/"+manualID+"/enrollment", token, http.StatusOK)
		must(json.Unmarshal(response.Body.Bytes(), &result))
		return result.Status
	}
	approvedSubject, rejectedSubject := pendingToken, outsiderToken
	if status(approvedSubject) == "" {
		approvedSubject, rejectedSubject = rejectedSubject, approvedSubject
	}
	if status(approvedSubject) != "pending" || status(rejectedSubject) != "" {
		t.Fatal("仅有效邀请可以建立待审核报名")
	}
	request(http.MethodGet, "/"+manualID, approvedSubject, http.StatusForbidden)
	request(http.MethodGet, "/"+manualID+"/scoreboard", approvedSubject, http.StatusForbidden)

	expired := createInvitation("1")
	exec("UPDATE contest_invitations SET expires_at = CURRENT_TIMESTAMP - INTERVAL 1 SECOND WHERE id = ?", expired.Invitation.ID)
	request(http.MethodPost, "/"+manualID+"/join", rejectedSubject, http.StatusForbidden, joinBody(expired.Code))
	revoked := createInvitation("1")
	request(http.MethodDelete, managementPath+"/invitations/"+revoked.Invitation.ID, adminToken, http.StatusNoContent)
	request(http.MethodPost, "/"+manualID+"/join", rejectedSubject, http.StatusForbidden, joinBody(revoked.Code))
	request(http.MethodPost, "/"+manualID+"/join", rejectedSubject, http.StatusOK, joinBody(createInvitation("1").Code))
	if status(rejectedSubject) != "pending" {
		t.Fatal("第二名选手的报名应等待审核")
	}
	invites := request(http.MethodGet, managementPath+"/invitations", adminToken, http.StatusOK)
	if strings.Contains(invites.Body.String(), single.Code) || strings.Contains(invites.Body.String(), "code_digest") {
		t.Fatal("邀请列表不应包含邀请码或摘要")
	}

	var entries struct {
		Items []models.ContestParticipantItem `json:"items"`
	}
	adminEntries := request(http.MethodGet, "/"+manualID+"/participants", adminToken, http.StatusOK)
	must(json.Unmarshal(adminEntries.Body.Bytes(), &entries))
	if len(entries.Items) != 2 {
		t.Fatalf("管理员应看到两份待审核报名：%+v", entries)
	}
	firstID := pendingID
	if approvedSubject == outsiderToken {
		for _, item := range entries.Items {
			if item.UserID != nil && *item.UserID != pendingID {
				firstID = *item.UserID
			}
		}
	}
	for _, item := range entries.Items {
		if item.UserID == nil {
			t.Fatal("个人报名缺少账号")
		}
		outcome := "rejected"
		if *item.UserID == firstID {
			outcome = "approved"
		}
		path := managementPath + "/enrollments/" + item.ID
		payload := `{"status":"` + outcome + `","reason":"验收审核结果"}`
		request(http.MethodPatch, path, observerToken, http.StatusForbidden, payload)
		request(http.MethodPatch, path, adminToken, http.StatusOK, payload)
		request(http.MethodPatch, path, adminToken, http.StatusConflict, payload)
	}
	if status(approvedSubject) != "approved" || status(rejectedSubject) != "rejected" {
		t.Fatal("审核结果没有同步到报名状态")
	}
	request(http.MethodGet, "/"+manualID+"/scoreboard", approvedSubject, http.StatusOK)
	request(http.MethodGet, "/"+manualID+"/scoreboard", rejectedSubject, http.StatusForbidden)
	request(http.MethodGet, "/"+manualID+"/challenges", approvedSubject, http.StatusForbidden)
	exec("UPDATE contests SET start_time = CURRENT_TIMESTAMP - INTERVAL 1 MINUTE WHERE id = ?", manualID)
	request(http.MethodGet, "/"+manualID+"/challenges", approvedSubject, http.StatusOK)
	request(http.MethodGet, "/"+manualID+"/challenges", rejectedSubject, http.StatusForbidden)
	players := request(http.MethodGet, "/"+manualID+"/participants", approvedSubject, http.StatusOK)
	must(json.Unmarshal(players.Body.Bytes(), &entries))
	if len(entries.Items) != 1 || entries.Items[0].Status != "approved" {
		t.Fatalf("参赛者名单应只公开正式报名：%+v", entries)
	}

	capacityID := newContest("报名容量", "public")
	request(http.MethodPut, "/admin/contests/"+capacityID+"/enrollment-policy", adminToken, http.StatusOK,
		`{"review_required":true,"max_entries":1}`)
	capacityResults := make(chan int, 2)
	for _, token := range []string{pendingToken, outsiderToken} {
		go func() {
			capacityResults <- perform(http.MethodPost, "/"+capacityID+"/join", token, "{}").Code
		}()
	}
	capacityResponses := map[int]int{<-capacityResults: 1}
	capacityResponses[<-capacityResults]++
	if capacityResponses[http.StatusOK] != 1 || capacityResponses[http.StatusConflict] != 1 {
		t.Fatalf("最后一个报名名额只能受理一个并发申请：%v", capacityResponses)
	}
}
