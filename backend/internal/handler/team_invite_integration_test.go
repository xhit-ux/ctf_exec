//go:build integration

package handler

import (
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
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

func TestTeamInviteManagementAPI(t *testing.T) {
	dsn, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || dsn.Net != "tcp" || dsn.DBName != "ctf_exec" {
		t.Fatal("请配置独立 MySQL 测试数据库")
	}
	redisAddress := os.Getenv("CTF_TEST_REDIS")
	for _, address := range []string{dsn.Addr, redisAddress} {
		host, _, err := net.SplitHostPort(address)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			t.Fatal("测试服务必须监听本机回环地址")
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("mysql", dsn.FormatDSN())
	must(err)
	t.Cleanup(func() { _ = db.Close() })
	cache := redis.NewClient(&redis.Options{Addr: redisAddress})
	t.Cleanup(func() { _ = cache.Close() })
	sessions := authsession.NewStore(cache, db)
	utils.InitJWTConfig(config.JWTConfig{Secret: uuid.NewString() + uuid.NewString(), AccessExpiration: time.Minute})
	users, teams := repository.NewUserRepository(db), repository.NewTeamRepository(db)
	account := func(role string) (id, token string) {
		t.Helper()
		name := "invite_" + uuid.NewString()[:8]
		user, err := users.CreateUser(&models.RegisterRequest{Username: name, Email: name + "@example.invalid"}, uuid.NewString(), "127.0.0.1")
		must(err)
		if role != models.RoleUser {
			_, err := db.Exec("UPDATE users SET role = ? WHERE id = ?", role, user.ID)
			must(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DELETE FROM users WHERE id = ?", user.ID); err != nil {
				t.Error(err)
			}
		})
		token, claims, err := utils.GenerateAccessToken(user.ID, name, role)
		must(err)
		must(sessions.CreateSession(t.Context(), claims))
		return user.ID, token
	}
	captainID, captainToken := account(models.RoleUser)
	memberID, memberToken := account(models.RoleUser)
	newcomerID, newcomerToken := account(models.RoleUser)
	_, adminToken := account(models.RoleSiteAdmin)
	_, replacementToken := account(models.RoleUser)

	handler := NewTeamHandler(teams, service.NewTeamService(teams))
	router := gin.New()
	api := router.Group("/api/teams", middleware.GinAuthMiddlewareWithRepo(users, sessions))
	api.POST("", handler.CreateTeamGin)
	api.GET("/my", handler.GetMyTeamGin)
	api.POST("/join", handler.JoinTeamGin)
	api.POST("/invite", handler.ResetTeamInviteCodeGin)
	api.PUT("/:id/leader", handler.TransferTeamCaptainGin)
	api.DELETE("/leave", handler.LeaveTeamGin)
	api.DELETE("/dissolve", handler.DissolveTeamGin)
	api.POST("/:id/reactivate", handler.ReactivateTeamGin)
	api.PUT("/:id/introduction", handler.UpdateTeamIntroductionGin)
	router.GET("/api/teams/public", middleware.GinOptionalAuthMiddlewareWithRepo(users, sessions), handler.GetTeamPublicGin)
	userHandler := NewUserHandler(users, nil, cache, sessions)
	router.GET("/api/users/profile/:username", middleware.GinOptionalAuthMiddlewareWithRepo(users, sessions), userHandler.GetProfileGin)

	request := func(method, path, token, body string, expectedCode int) *httptest.ResponseRecorder {
		t.Helper()
		if !strings.HasPrefix(path, "/api/") {
			path = "/api/teams" + path
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if expectedCode != 0 && response.Code != expectedCode {
			t.Fatalf("%s %s 返回 %d，预期 %d", method, path, response.Code, expectedCode)
		}
		return response
	}
	readTeam := func(response *httptest.ResponseRecorder) models.Team {
		t.Helper()
		var team models.Team
		must(json.Unmarshal(response.Body.Bytes(), &team))
		return team
	}
	joinBody := func(code string) string { return `{"invite_code":"` + code + `"}` }
	created := readTeam(request(http.MethodPost, "", captainToken, `{"name":"`+uuid.NewString()[:16]+`"}`, http.StatusOK))
	t.Cleanup(func() {
		if _, err := db.Exec("DELETE FROM teams WHERE id = ?", created.ID); err != nil {
			t.Error(err)
		}
	})
	if created.InviteCode == "" {
		t.Fatal("创建队伍未生成邀请")
	}
	joined := readTeam(request(http.MethodPost, "/join", memberToken, joinBody(created.InviteCode), http.StatusOK))
	if joined.ID != created.ID || joined.InviteCode != "" {
		t.Fatal("加入响应缺少队伍或包含邀请码")
	}
	request(http.MethodPost, "/join", memberToken, joinBody(created.InviteCode), http.StatusOK)
	expired := request(http.MethodPost, "/join", newcomerToken, joinBody(created.InviteCode), http.StatusBadRequest)
	if !strings.Contains(expired.Body.String(), "邀请已失效，请联系队长获取新邀请") {
		t.Fatal("失效邀请响应缺少获取新邀请的说明")
	}
	refreshed := readTeam(request(http.MethodGet, "/my", captainToken, "", http.StatusOK))
	if refreshed.InviteCode == "" || refreshed.InviteCode == created.InviteCode || !refreshed.InviteMemberJoined ||
		len(refreshed.Members) != 2 || !slices.ContainsFunc(refreshed.Members, func(member *models.TeamMemberUser) bool {
		return member.ID == memberID
	}) {
		t.Fatal("队长刷新未读到刚加入的队友与新的邀请码")
	}
	private := request(http.MethodGet, "/my", memberToken, "", http.StatusOK)
	public := request(http.MethodGet, "/public?id="+created.ID, captainToken, "", http.StatusOK)
	for _, response := range []*httptest.ResponseRecorder{private, public} {
		var data struct {
			Members []map[string]json.RawMessage `json:"members"`
		}
		must(json.Unmarshal(response.Body.Bytes(), &data))
		if readTeam(response).InviteCode != "" || len(data.Members) != 2 {
			t.Fatal("普通成员或公开页响应包含邀请码，或未返回团队成员")
		}
		for _, member := range data.Members {
			for _, key := range []string{"email", "password_hash", "last_login_at", "preferences", "is_active", "is_verified"} {
				if _, present := member[key]; present {
					t.Fatalf("响应包含非公开成员字段 %s", key)
				}
			}
		}
	}
	request(http.MethodPost, "/invite", memberToken, "", http.StatusForbidden)
	reset := readTeam(request(http.MethodPost, "/invite", captainToken, "", http.StatusOK))
	if reset.InviteCode == "" || reset.InviteCode == refreshed.InviteCode {
		t.Fatal("主动生成未作废上一个邀请码")
	}
	request(http.MethodPost, "/join", newcomerToken, joinBody(refreshed.InviteCode), http.StatusBadRequest)
	request(http.MethodPost, "/join", newcomerToken, joinBody(reset.InviteCode), http.StatusOK)

	request(http.MethodDelete, "/leave", memberToken, "", http.StatusOK)
	replayed := readTeam(request(http.MethodPost, "/join", memberToken, joinBody(created.InviteCode), http.StatusOK))
	if replayed.ID != created.ID || replayed.InviteCode != "" {
		t.Fatal("离队后重试未返回原队伍，或返回了邀请码")
	}
	request(http.MethodGet, "/my", memberToken, "", http.StatusNotFound)

	leaderPath := "/" + created.ID + "/leader"
	leaderBody := func(userID string) string { return `{"user_id":"` + userID + `"}` }
	beforeTransfer := readTeam(request(http.MethodGet, "/my", captainToken, "", http.StatusOK))
	request(http.MethodPut, leaderPath, newcomerToken, leaderBody(newcomerID), http.StatusForbidden)
	request(http.MethodPut, leaderPath, captainToken, leaderBody(captainID), http.StatusOK)
	if got := readTeam(request(http.MethodGet, "/my", captainToken, "", http.StatusOK)); got.InviteCode != beforeTransfer.InviteCode {
		t.Fatal("未改变角色的请求更新了邀请码")
	}
	request(http.MethodPut, leaderPath, captainToken, leaderBody(newcomerID), http.StatusOK)
	newCaptain := readTeam(request(http.MethodGet, "/my", newcomerToken, "", http.StatusOK))
	if newCaptain.LeaderID != newcomerID || newCaptain.InviteCode == "" || newCaptain.InviteCode == beforeTransfer.InviteCode {
		t.Fatal("交接未转移队长权限或未生成新邀请码")
	}
	if former := readTeam(request(http.MethodGet, "/my", captainToken, "", http.StatusOK)); former.InviteCode != "" {
		t.Fatal("原队长仍可读取邀请码")
	}
	request(http.MethodPost, "/join", memberToken, joinBody(beforeTransfer.InviteCode), http.StatusBadRequest)
	request(http.MethodPut, leaderPath, adminToken, leaderBody(captainID), http.StatusOK)
	newCaptainAgain := readTeam(request(http.MethodGet, "/my", captainToken, "", http.StatusOK))
	if newCaptainAgain.LeaderID != captainID || newCaptainAgain.InviteCode == "" || newCaptainAgain.InviteCode == newCaptain.InviteCode {
		t.Fatal("站点管理员更换队长后未生成新邀请码")
	}
	request(http.MethodPost, "/join", memberToken, joinBody(newCaptain.InviteCode), http.StatusBadRequest)
	teamHistory := readTeam(request(http.MethodGet, "/public?id="+created.ID, adminToken, "", http.StatusOK))
	activePeriods := 0
	for _, period := range teamHistory.MembershipHistory {
		if period.EndedAt == nil {
			activePeriods++
		}
	}
	if len(teamHistory.MembershipHistory) != 7 || activePeriods != 2 {
		t.Fatalf("两次交接及离队后返回 %d 个历史区间，其中 %d 个当前区间", len(teamHistory.MembershipHistory), activePeriods)
	}
	formerMember, err := users.GetUserByID(memberID)
	must(err)
	var profile models.UserProfileResponse
	response := request(http.MethodGet, "/api/users/profile/"+formerMember.Username, newcomerToken, "", http.StatusOK)
	must(json.Unmarshal(response.Body.Bytes(), &profile))
	if len(profile.TeamMemberships) != 1 || profile.TeamMemberships[0].TeamID != created.ID ||
		profile.TeamMemberships[0].RoleInTeam != "member" || profile.TeamMemberships[0].EndedAt == nil {
		t.Fatal("个人履历未显示离队后的成员区间")
	}

	request(http.MethodPut, leaderPath, captainToken, leaderBody(newcomerID), http.StatusOK)
	beforeDissolving := readTeam(request(http.MethodGet, "/my", newcomerToken, "", http.StatusOK))
	request(http.MethodDelete, "/dissolve", newcomerToken, "", http.StatusOK)
	request(http.MethodGet, "/my", newcomerToken, "", http.StatusNotFound)
	for _, token := range []string{captainToken, newcomerToken} {
		archived := readTeam(request(http.MethodGet, "/public?id="+created.ID, token, "", http.StatusOK))
		if archived.ID != created.ID || archived.DissolvedAt == nil || !archived.CanReactivate ||
			archived.InviteCode != "" || len(archived.MembershipHistory) != 9 {
			t.Fatal("首任或解散时的队长未读到解散档案和激活入口")
		}
	}
	archived := readTeam(request(http.MethodGet, "/public?id="+created.ID, memberToken, "", http.StatusOK))
	if archived.CanReactivate {
		t.Fatal("旧成员获得重新激活资格")
	}
	reactivatePath := "/" + created.ID + "/reactivate"
	request(http.MethodPost, reactivatePath, memberToken, `{}`, http.StatusForbidden)
	replacement := readTeam(request(http.MethodPost, "", replacementToken, `{"name":"`+created.Name+`"}`, http.StatusOK))
	t.Cleanup(func() {
		if _, err := db.Exec("DELETE FROM teams WHERE id = ?", replacement.ID); err != nil {
			t.Error(err)
		}
	})
	request(http.MethodPost, reactivatePath, captainToken, `{}`, http.StatusConflict)
	request(http.MethodPost, "/join", newcomerToken, joinBody(replacement.InviteCode), http.StatusOK)
	request(http.MethodPost, reactivatePath, newcomerToken, `{"name":"Recovered team"}`, http.StatusConflict)
	request(http.MethodDelete, "/leave", newcomerToken, "", http.StatusOK)

	name := "Recovered " + uuid.NewString()[:8]
	body := `{"name":"` + name + `"}`
	results := make(chan int, 2)
	for _, token := range []string{captainToken, newcomerToken} {
		go func() {
			results <- request(http.MethodPost, reactivatePath, token, body, 0).Code
		}()
	}
	first, second := <-results, <-results
	if !((first == http.StatusOK && second == http.StatusConflict) || (first == http.StatusConflict && second == http.StatusOK)) {
		t.Fatalf("并发激活应有一次成功和一次冲突，收到 %d 和 %d", first, second)
	}
	reopened := readTeam(request(http.MethodGet, "/public?id="+created.ID, "", "", http.StatusOK))
	if reopened.ID != created.ID || reopened.Name != name || reopened.DissolvedAt != nil ||
		len(reopened.Members) != 1 || len(reopened.MembershipHistory) != 10 {
		t.Fatal("重新激活未保留原队伍 ID、历史或唯一现任队长")
	}
	winnerToken, remaining := captainToken, 2
	if reopened.LeaderID == newcomerID {
		winnerToken, remaining = newcomerToken, 3
	} else if reopened.LeaderID != captainID {
		t.Fatal("重新激活人不具备资格")
	}
	activated := readTeam(request(http.MethodGet, "/my", winnerToken, "", http.StatusOK))
	if activated.InviteCode == "" || activated.InviteCode == beforeDissolving.InviteCode {
		t.Fatal("激活后未生成新邀请码")
	}
	request(http.MethodPost, reactivatePath, winnerToken, body, http.StatusOK)
	retry := readTeam(request(http.MethodGet, "/my", winnerToken, "", http.StatusOK))
	if retry.InviteCode != activated.InviteCode {
		t.Fatal("重复激活使新邀请码失效")
	}
	eligibility, err := teams.GetTeamCreationEligibility(reopened.LeaderID)
	must(err)
	if eligibility.PlatformScore != 0 || eligibility.RemainingCreations == nil || *eligibility.RemainingCreations != remaining {
		t.Fatal("激活应允许 0 分账号，且不消耗建队额度")
	}
	request(http.MethodPost, "/join", memberToken, joinBody(beforeDissolving.InviteCode), http.StatusBadRequest)
	request(http.MethodPost, "/join", memberToken, joinBody(activated.InviteCode), http.StatusOK)

	t.Run("队伍介绍", func(t *testing.T) {
		introPath := "/" + created.ID + "/introduction"
		publicPath := "/public?id=" + created.ID
		body := func(body string, revision int) string {
			encoded, err := json.Marshal(map[string]any{"introduction": body, "revision": revision})
			must(err)
			return string(encoded)
		}
		exec := func(query string, args ...any) {
			t.Helper()
			_, err := db.Exec(query, args...)
			must(err)
		}
		initial := readTeam(request(http.MethodGet, publicPath, winnerToken, "", http.StatusOK))
		if initial.Introduction != "oh!flag!!" || initial.IntroductionRevision != 1 || !initial.CanEditIntroduction {
			t.Fatal("队伍默认介绍或首日编辑权限不正确")
		}
		ordinary := readTeam(request(http.MethodGet, publicPath, memberToken, "", http.StatusOK))
		if ordinary.CanEditIntroduction {
			t.Fatal("普通成员可编辑队伍介绍")
		}
		request(http.MethodPut, introPath, memberToken, body("普通成员", 1), http.StatusForbidden)
		request(http.MethodPut, introPath, winnerToken, `{"revision":1}`, http.StatusBadRequest)
		request(http.MethodPut, introPath, winnerToken, body(initial.Introduction, 1), http.StatusNoContent)

		updates := make(chan int, 2)
		for _, text := range []string{"# 第一项介绍", "# 第二项介绍"} {
			go func() { updates <- request(http.MethodPut, introPath, winnerToken, body(text, 1), 0).Code }()
		}
		first, second := <-updates, <-updates
		if !((first == http.StatusNoContent && second == http.StatusConflict) ||
			(first == http.StatusConflict && second == http.StatusNoContent)) {
			t.Fatalf("同日并发保存返回 %d 和 %d", first, second)
		}
		afterLeader := readTeam(request(http.MethodGet, publicPath, winnerToken, "", http.StatusOK))
		if afterLeader.IntroductionRevision != 2 || afterLeader.CanEditIntroduction {
			t.Fatal("成功保存后未更新修订号或队长仍有当日额度")
		}
		request(http.MethodPut, introPath, winnerToken, body("超过当日额度", 2), http.StatusConflict)

		rootCreated, err := users.EnsureRootUser(uuid.NewString())
		must(err)
		var rootID, rootName string
		must(db.QueryRow("SELECT id, username FROM users WHERE role = 'root'").Scan(&rootID, &rootName))
		if rootCreated {
			t.Cleanup(func() {
				if _, err := db.Exec("DELETE FROM users WHERE id = ?", rootID); err != nil {
					t.Error(err)
				}
			})
		}
		rootToken, claims, err := utils.GenerateAccessToken(rootID, rootName, models.RoleRoot)
		must(err)
		must(sessions.CreateSession(t.Context(), claims))
		request(http.MethodPut, introPath, adminToken, body("站点管理员修改", 2), http.StatusNoContent)
		request(http.MethodPut, introPath, rootToken, body("Root 修改", 3), http.StatusNoContent)
		request(http.MethodPut, leaderPath, winnerToken, leaderBody(memberID), http.StatusOK)
		sameDay := readTeam(request(http.MethodGet, publicPath, memberToken, "", http.StatusOK))
		if sameDay.IntroductionRevision != 4 || sameDay.CanEditIntroduction {
			t.Fatal("站点级编辑或队长交接改变了队伍当天的额度")
		}
		request(http.MethodPut, introPath, memberToken, body("交接后的同日保存", 4), http.StatusConflict)
		exec("UPDATE teams SET leader_introduction_edit_date = DATE_SUB(leader_introduction_edit_date, INTERVAL 1 DAY) WHERE id = ?", created.ID)
		if next := readTeam(request(http.MethodGet, publicPath, memberToken, "", http.StatusOK)); !next.CanEditIntroduction {
			t.Fatal("旧日期的额度限制影响到今天")
		}
		request(http.MethodPut, introPath, memberToken, body("下一个自然日", 4), http.StatusNoContent)

		contest := uuid.NewString()
		exec(`INSERT INTO contests (id, title, start_time, end_time)
			VALUES (?, '队伍资料锁测试', UTC_TIMESTAMP() - INTERVAL 2 HOUR, UTC_TIMESTAMP() - INTERVAL 29 MINUTE)`, contest)
		t.Cleanup(func() {
			if _, err := db.Exec("DELETE FROM contests WHERE id = ?", contest); err != nil {
				t.Error(err)
			}
		})
		exec("INSERT INTO contest_participants (id, contest_id, team_id) VALUES (?, ?, ?)", uuid.NewString(), contest, created.ID)
		locked := readTeam(request(http.MethodGet, publicPath, adminToken, "", http.StatusOK))
		if locked.ProfileLockedUntil == nil || locked.CanEditIntroduction {
			t.Fatal("赛后 29 分钟未返回解锁时间或仍可编辑")
		}
		lockResult := request(http.MethodPut, introPath, memberToken, body("锁定中", 5), http.StatusConflict)
		if !strings.Contains(lockResult.Body.String(), "参赛资料已锁定") {
			t.Fatal("队长保存未通过统一资料锁检查")
		}
		request(http.MethodDelete, "/dissolve", memberToken, "", http.StatusOK)
		request(http.MethodPut, introPath, rootToken, body("解散后的锁期", 5), http.StatusConflict)
		exec("UPDATE contests SET end_time = UTC_TIMESTAMP() - INTERVAL 30 MINUTE WHERE id = ?", contest)
		afterUnlock := readTeam(request(http.MethodGet, publicPath, adminToken, "", http.StatusOK))
		if afterUnlock.ProfileLockedUntil != nil || !afterUnlock.CanEditIntroduction || afterUnlock.DissolvedAt == nil {
			t.Fatal("期满后站点管理员无法编辑解散队伍")
		}
		request(http.MethodPut, introPath, memberToken, body("解散后的队长编辑", 5), http.StatusForbidden)
		request(http.MethodPut, introPath, adminToken, body("解散队伍当前介绍", 5), http.StatusNoContent)
		archive := request(http.MethodGet, publicPath, "", "", http.StatusOK)
		public := readTeam(archive)
		if public.Introduction != "解散队伍当前介绍" || public.IntroductionRevision != 6 ||
			public.InviteCode != "" || strings.Contains(archive.Body.String(), "下一个自然日") {
			t.Fatal("公开档案未按最新修订读取介绍，或暴露旧正文、邀请码")
		}
		var notes, bodies int
		must(db.QueryRow(`SELECT COUNT(*), COUNT(details) FROM user_activity_logs
			WHERE action_type = 'team_introduction_update' AND target_id = ?`, created.ID).Scan(&notes, &bodies))
		if notes != 5 || bodies != 0 {
			t.Fatalf("介绍审计有 %d 条记录、%d 条含正文详情", notes, bodies)
		}
	})
}
