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
	account := func() (id, token string) {
		t.Helper()
		name := "invite_" + uuid.NewString()[:8]
		user, err := users.CreateUser(&models.RegisterRequest{Username: name, Email: name + "@example.invalid"}, uuid.NewString(), "127.0.0.1")
		must(err)
		t.Cleanup(func() {
			if _, err := db.Exec("DELETE FROM users WHERE id = ?", user.ID); err != nil {
				t.Error(err)
			}
		})
		token, claims, err := utils.GenerateAccessToken(user.ID, name, models.RoleUser)
		must(err)
		must(sessions.CreateSession(t.Context(), claims))
		return user.ID, token
	}
	_, captainToken := account()
	memberID, memberToken := account()
	_, newcomerToken := account()

	handler := NewTeamHandler(teams, service.NewTeamService(teams))
	router := gin.New()
	api := router.Group("/api/teams", middleware.GinAuthMiddlewareWithRepo(users, sessions))
	api.POST("", handler.CreateTeamGin)
	api.GET("/my", handler.GetMyTeamGin)
	api.POST("/join", handler.JoinTeamGin)
	api.POST("/invite", handler.ResetTeamInviteCodeGin)
	router.GET("/api/teams/public", middleware.GinOptionalAuthMiddlewareWithRepo(users, sessions), handler.GetTeamPublicGin)

	request := func(method, path, token, body string, expectedCode int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/teams"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != expectedCode {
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
}
