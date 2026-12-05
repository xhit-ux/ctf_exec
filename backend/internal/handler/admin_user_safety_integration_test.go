//go:build integration

package handler

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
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

func TestAdminUserSafety(t *testing.T) {
	dsn, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || dsn.Net != "tcp" || dsn.DBName != "ctf_exec" {
		t.Fatal("需要通过 CTF_TEST_MYSQL 配置独立 MySQL")
	}
	redisAddress := os.Getenv("CTF_TEST_REDIS")
	for _, address := range []string{dsn.Addr, redisAddress} {
		host, _, err := net.SplitHostPort(address)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			t.Fatal("测试服务必须监听本机回环地址")
		}
	}
	db, err := sql.Open("mysql", dsn.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	redisClient := redis.NewClient(&redis.Options{Addr: redisAddress})
	t.Cleanup(func() { _ = redisClient.Close() })
	if err := redisClient.Ping(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		JWT: config.JWTConfig{
			Secret:                      uuid.NewString() + uuid.NewString(),
			AccessExpiration:            10 * time.Minute,
			RefreshExpiration:           time.Hour,
			RememberMeRefreshExpiration: 24 * time.Hour,
		},
		Session: config.SessionConfig{UserMaxActiveSessions: 4},
		AuthCookie: config.AuthCookieConfig{
			AccessTokenName:  "ctf_access_token",
			RefreshTokenName: "ctf_refresh_token",
		},
	}
	utils.InitJWTConfig(cfg.JWT)
	users := repository.NewUserRepository(db)
	sessions := authsession.NewStore(redisClient, db)
	auth := service.NewAuthService(users, repository.NewSiteConfigRepository(db), redisClient, sessions, &cfg)
	accountHandler := NewUserHandler(users, auth, redisClient, sessions)
	authHandler := NewAuthHandler(auth, service.NewUserService(users), cfg.AuthCookie)
	router := gin.New()
	required := middleware.GinAuthMiddlewareWithRepo(users, sessions)
	router.GET("/api/auth/me", required, authHandler.GetCurrentUserGin)
	router.GET("/api/admin/users", required, middleware.RequireSiteAdminOrRoot(), accountHandler.ListAdminUsersGin)
	router.PATCH("/api/admin/users/:id/active", required, middleware.RequireSiteAdminOrRoot(), accountHandler.PatchUserActiveGin)
	router.PATCH("/api/admin/users/:id/role", required, middleware.RequireRoot(), accountHandler.PatchUserRoleGin)
	router.GET("/api/admin/users/role-change-logs", required, middleware.RequireRoot(), accountHandler.ListRoleChangeLogsGin)

	type account struct {
		user     *models.User
		password string
	}
	addAccount := func(role string) account {
		t.Helper()
		username := "account_" + uuid.NewString()[:8]
		password := uuid.NewString() + "A9!"
		hash, err := utils.HashPassword(password)
		if err != nil {
			t.Fatal(err)
		}
		user, err := users.CreateUser(&models.RegisterRequest{Username: username, Email: username + "@example.invalid"}, hash, "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), "UPDATE users SET role = ? WHERE id = ?", role, user.ID); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DELETE FROM users WHERE id = ?", user.ID); err != nil {
				t.Error(err)
			}
		})
		return account{user, password}
	}
	login := func(a account) *models.AuthResponse {
		t.Helper()
		response, err := auth.Login(&models.LoginRequest{Identifier: a.user.Username, Password: a.password}, "127.0.0.1", "account-safety")
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	request := func(method, path, token, body string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != want {
			t.Fatalf("%s %s 返回 %d，预期 %d", method, path, response.Code, want)
		}
		return response.Body.Bytes()
	}
	assertRevoked := func(session *models.AuthResponse) {
		t.Helper()
		request(http.MethodGet, "/api/auth/me", session.Token, "", http.StatusUnauthorized)
		if _, err := auth.Refresh(session.RefreshToken, "127.0.0.1", "account-safety"); err == nil {
			t.Fatal("已撤销的刷新凭证仍然有效")
		}
	}

	root := addAccount(models.RoleRoot)
	admin := addAccount(models.RoleSiteAdmin)
	peer := addAccount(models.RoleSiteAdmin)
	user := addAccount(models.RoleUser)
	rootSession, adminSession := login(root), login(admin)
	first, second := login(user), login(user)
	base := "/api/admin/users/"
	list := func(token, filters string, total int, ids ...string) {
		t.Helper()
		body := request(http.MethodGet, "/api/admin/users?"+filters, token, "", http.StatusOK)
		var result struct {
			Items []models.AdminUserListItem `json:"items"`
			Total int                        `json:"total"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			t.Fatal(err)
		}
		if result.Items == nil || result.Total != total || len(result.Items) != len(ids) {
			t.Fatalf("用户筛选返回错误 %+v", result)
		}
		for i, id := range ids {
			if result.Items[i].ID != id {
				t.Fatalf("用户分页在第 %d 条返回了错误的账号", i+1)
			}
		}
	}
	request(http.MethodGet, "/api/admin/users", first.Token, "", http.StatusForbidden)
	request(http.MethodGet, "/api/admin/users?role=invalid", rootSession.Token, "", http.StatusBadRequest)
	request(http.MethodGet, "/api/admin/users?is_active=invalid", rootSession.Token, "", http.StatusBadRequest)
	list(adminSession.Token, "keyword="+root.user.Username+"&role=root", 0)
	list(adminSession.Token, "keyword="+peer.user.Username+"&role=site_admin&is_active=true", 1, peer.user.ID)
	list(adminSession.Token, "keyword="+peer.user.Username+"&role=user", 0)
	pageQuery := "keyword=account_&role=site_admin&is_active=true&page_size=1"
	firstAdmin, secondAdmin := admin.user.ID, peer.user.ID
	if firstAdmin < secondAdmin {
		firstAdmin, secondAdmin = secondAdmin, firstAdmin
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE users SET created_at = '2026-01-01 00:00:00' WHERE id IN (?, ?)", firstAdmin, secondAdmin); err != nil {
		t.Fatal(err)
	}
	list(rootSession.Token, pageQuery+"&page=1", 2, firstAdmin)
	list(rootSession.Token, pageQuery+"&page=2", 2, secondAdmin)
	activePath := base + user.user.ID + "/active"
	for _, protected := range []account{root, admin, peer} {
		request(http.MethodPatch, base+protected.user.ID+"/active", adminSession.Token, `{"is_active":false,"reason":"验证权限"}`, http.StatusForbidden)
		if _, err := users.GetUserByID(protected.user.ID); err != nil {
			t.Fatal("被拒绝的操作修改了目标帐号状态", err)
		}
	}
	request(http.MethodPatch, activePath, first.Token, `{"is_active":false,"reason":"验证权限"}`, http.StatusForbidden)
	request(http.MethodPatch, activePath, adminSession.Token, `{"reason":"缺少状态"}`, http.StatusBadRequest)
	request(http.MethodPatch, activePath, adminSession.Token, `{"is_active":false,"reason":"  "}`, http.StatusBadRequest)
	request(http.MethodGet, "/api/auth/me", first.Token, "", http.StatusOK)

	request(http.MethodPatch, activePath, adminSession.Token, `{"is_active":false,"reason":"行为复核"}`, http.StatusOK)
	list(adminSession.Token, "keyword="+user.user.Username+"&role=user&is_active=false", 1, user.user.ID)
	list(adminSession.Token, "keyword="+user.user.Username+"&role=user&is_active=true", 0)
	assertRevoked(first)
	assertRevoked(second)
	request(http.MethodPatch, activePath, adminSession.Token, `{"is_active":true,"reason":"复核结束"}`, http.StatusOK)
	assertRevoked(first)
	userSession := login(user)

	rolePath := base + user.user.ID + "/role"
	request(http.MethodPatch, rolePath, adminSession.Token, `{"role":"site_admin","reason":"验证权限"}`, http.StatusForbidden)
	request(http.MethodPatch, rolePath, rootSession.Token, `{"role":"unknown","reason":"验证非法角色"}`, http.StatusBadRequest)
	request(http.MethodPatch, rolePath, rootSession.Token, `{"role":"contest_admin","reason":"验证赛事角色限制"}`, http.StatusBadRequest)
	request(http.MethodPatch, rolePath, rootSession.Token, `{"role":"root","reason":"验证最高角色限制"}`, http.StatusForbidden)
	request(http.MethodPatch, base+root.user.ID+"/role", rootSession.Token, `{"role":"user","reason":"验证禁止降级"}`, http.StatusBadRequest)
	request(http.MethodPatch, rolePath, rootSession.Token, `{"role":"site_admin","reason":"  "}`, http.StatusBadRequest)
	request(http.MethodGet, "/api/auth/me", userSession.Token, "", http.StatusOK)
	request(http.MethodPatch, rolePath, rootSession.Token, `{"role":"site_admin","reason":"站点管理授权"}`, http.StatusOK)
	assertRevoked(userSession)
	maintainer := login(user)
	if maintainer.User.Role != models.RoleSiteAdmin {
		t.Fatal("重新登录后未取得站点管理角色")
	}
	request(http.MethodPatch, rolePath, rootSession.Token, `{"role":"user","reason":"站点管理权限撤回"}`, http.StatusOK)
	assertRevoked(maintainer)

	logPath := base + "role-change-logs?page_size=100"
	request(http.MethodGet, logPath, adminSession.Token, "", http.StatusForbidden)
	var audit struct {
		Items []models.AdminRoleChangeLogItem
	}
	if err := json.Unmarshal(request(http.MethodGet, logPath, rootSession.Token, "", http.StatusOK), &audit); err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, item := range audit.Items {
		if item.TargetUserID != user.user.ID {
			continue
		}
		if item.OperatorUserID != root.user.ID || item.OperatorUsername != root.user.Username || item.TargetUsername != user.user.Username || item.CreatedAt.IsZero() {
			t.Fatal("角色审计的主体或时间不准确")
		}
		switch item.Reason {
		case "站点管理授权":
			if item.OldRole != models.RoleUser || item.NewRole != models.RoleSiteAdmin {
				t.Fatal("授权审计的前后角色不准确")
			}
		case "站点管理权限撤回":
			if item.OldRole != models.RoleSiteAdmin || item.NewRole != models.RoleUser {
				t.Fatal("撤权审计的前后角色不准确")
			}
		default:
			t.Fatal("被拒绝的操作产生了角色变更审计")
		}
		found++
	}
	if found != 2 {
		t.Fatalf("角色审计记录 %d 条，预期 2 条", found)
	}
}
