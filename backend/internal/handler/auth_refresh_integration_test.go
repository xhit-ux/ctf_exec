//go:build integration

package handler

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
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

func TestRefreshRotation(t *testing.T) {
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
		LoginGuard: config.LoginGuardConfig{
			AccountFailLimit:    3,
			AccountFailWindow:   time.Minute,
			AccountLockDuration: 3 * time.Second,
			IPFailLimit:         20,
			IPFailWindow:        time.Minute,
			IPLockDuration:      time.Minute,
		},
		AuthCookie: config.AuthCookieConfig{
			AccessTokenName:  "ctf_access_token",
			RefreshTokenName: "ctf_refresh_token",
			Secure:           true,
			SameSite:         "strict",
		},
	}
	utils.InitJWTConfig(cfg.JWT)
	users := repository.NewUserRepository(db)
	store := authsession.NewStore(redisClient, db)
	auth := service.NewAuthService(users, repository.NewSiteConfigRepository(db), redisClient, store, &cfg)
	handler := NewAuthHandler(auth, service.NewUserService(users), cfg.AuthCookie)
	router := gin.New()
	router.POST("/api/auth/login", handler.LoginGin)
	router.POST("/api/auth/refresh", handler.RefreshGin)
	router.GET("/api/auth/me", middleware.GinAuthMiddlewareWithRepo(users, store), handler.GetCurrentUserGin)
	router.POST("/api/auth/logout", middleware.GinAuthMiddlewareWithRepo(users, store), handler.LogoutGin)

	request := func(method, path string, payload []byte, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://localhost"+path, bytes.NewReader(payload))
		if len(payload) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		result := httptest.NewRecorder()
		router.ServeHTTP(result, req)
		return result
	}
	readCookies := func(t *testing.T, result *httptest.ResponseRecorder) (access, refresh *http.Cookie) {
		t.Helper()
		response := result.Result()
		defer response.Body.Close()
		for _, cookie := range response.Cookies() {
			if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.MaxAge <= 0 {
				t.Fatalf("凭证 Cookie 属性无效 (%s)", cookie.Name)
			}
			switch cookie.Name {
			case cfg.AuthCookie.AccessTokenName:
				access = cookie
			case cfg.AuthCookie.RefreshTokenName:
				refresh = cookie
			}
		}
		if access == nil || refresh == nil {
			t.Fatal("成功响应缺少凭证 Cookie")
		}
		if access.Path != "/" || refresh.Path != "/api/auth" || access.Domain != "" || refresh.Domain != "" {
			t.Fatal("凭证 Cookie 作用范围不正确")
		}
		return access, refresh
	}
	requireStatus := func(t *testing.T, response *httptest.ResponseRecorder, want int) {
		t.Helper()
		if response.Code != want {
			t.Fatalf("HTTP 状态 %d，预期 %d", response.Code, want)
		}
	}

	for _, role := range []string{models.RoleUser, models.RoleSiteAdmin} {
		t.Run(role, func(t *testing.T) {
			username := "refresh_" + uuid.NewString()[:8]
			password := uuid.NewString() + "A9!"
			hash, err := utils.HashPassword(password)
			if err != nil {
				t.Fatal(err)
			}
			user, err := users.CreateUser(&models.RegisterRequest{Username: username, Email: username + "@example.invalid"}, hash, "127.0.0.1")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := db.Exec("DELETE FROM users WHERE id = ?", user.ID); err != nil {
					t.Error(err)
				}
			})
			if _, err := db.ExecContext(t.Context(), "UPDATE users SET role = ? WHERE id = ?", role, user.ID); err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal(models.LoginRequest{Identifier: username, Password: password, RememberMe: true})
			if err != nil {
				t.Fatal(err)
			}
			login := request(http.MethodPost, "/api/auth/login", body)
			requireStatus(t, login, http.StatusOK)
			oldAccess, oldRefresh := readCookies(t, login)

			const attempts = 12
			start := make(chan struct{})
			results := make(chan *httptest.ResponseRecorder, attempts)
			var workers sync.WaitGroup
			for range attempts {
				workers.Go(func() {
					<-start
					results <- request(http.MethodPost, "/api/auth/refresh", nil, oldRefresh)
				})
			}
			close(start)
			workers.Wait()
			close(results)

			var newAccess, newRefresh *http.Cookie
			for result := range results {
				if result.Code == http.StatusOK {
					if newAccess != nil {
						t.Fatal("同一凭证被成功消费多次")
					}
					newAccess, newRefresh = readCookies(t, result)
					continue
				}
				requireStatus(t, result, http.StatusUnauthorized)
				if result.Header().Get("Set-Cookie") != "" {
					t.Fatal("刷新失败改写了浏览器 Cookie")
				}
			}
			if newAccess == nil || newRefresh.Value == oldRefresh.Value {
				t.Fatal("刷新凭证未轮换")
			}
			requireStatus(t, request(http.MethodGet, "/api/auth/me", nil, oldAccess), http.StatusUnauthorized)
			requireStatus(t, request(http.MethodGet, "/api/auth/me", nil, newAccess), http.StatusOK)
			requireStatus(t, request(http.MethodPost, "/api/auth/refresh", nil, oldRefresh), http.StatusUnauthorized)
			active, err := store.CountActiveSessions(t.Context(), user.ID)
			if err != nil || active != 1 {
				t.Fatalf("活跃会话数为 %d，预期 1，错误 %v", active, err)
			}
			var retained int
			if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM refresh_tokens WHERE user_id = ? AND revoked = 0", user.ID).Scan(&retained); err != nil || retained != 1 {
				t.Fatalf("可用刷新凭证数为 %d，预期 1，错误 %v", retained, err)
			}

			closedRedis := redis.NewClient(&redis.Options{Addr: redisAddress})
			if err := closedRedis.Close(); err != nil {
				t.Fatal(err)
			}
			unavailable := service.NewAuthService(users, repository.NewSiteConfigRepository(db), closedRedis, authsession.NewStore(closedRedis, db), &cfg)
			if _, err := unavailable.Refresh(newRefresh.Value, "127.0.0.1", "refresh-test"); !errors.Is(err, apperr.ErrInternal) {
				t.Fatalf("Redis 不可用时的错误为 %v", err)
			}
			retry := request(http.MethodPost, "/api/auth/refresh", nil, newRefresh)
			requireStatus(t, retry, http.StatusOK)
			latestAccess, latestRefresh := readCookies(t, retry)
			requireStatus(t, request(http.MethodPost, "/api/auth/logout", nil, latestAccess, latestRefresh), http.StatusOK)
			requireStatus(t, request(http.MethodPost, "/api/auth/refresh", nil, latestRefresh), http.StatusUnauthorized)

			loginWith := func(identifier, supplied string, remember bool) *httptest.ResponseRecorder {
				t.Helper()
				body, err := json.Marshal(models.LoginRequest{Identifier: identifier, Password: supplied, RememberMe: remember})
				if err != nil {
					t.Fatal(err)
				}
				return request(http.MethodPost, "/api/auth/login", body)
			}
			unknown := loginWith("missing_"+uuid.NewString()[:8], password, false)
			wrong := loginWith(username, "incorrect", false)
			requireStatus(t, unknown, http.StatusUnauthorized)
			requireStatus(t, wrong, http.StatusUnauthorized)
			if !bytes.Equal(wrong.Body.Bytes(), unknown.Body.Bytes()) {
				t.Fatal("错误密码和未知账号的公开响应不同")
			}
			requireStatus(t, loginWith(user.Email, "incorrect", false), http.StatusUnauthorized)
			locked := loginWith(username, "incorrect", false)
			requireStatus(t, locked, http.StatusTooManyRequests)
			if seconds, err := strconv.Atoi(locked.Header().Get("Retry-After")); err != nil || seconds <= 0 {
				t.Fatal("登录频率限制缺少有效的 Retry-After")
			}
			requireStatus(t, loginWith(user.Email, password, false), http.StatusTooManyRequests)
			time.Sleep(cfg.LoginGuard.AccountLockDuration + 50*time.Millisecond)
			emailLogin := loginWith(user.Email, password, false)
			requireStatus(t, emailLogin, http.StatusOK)
			emailAccess, emailRefresh := readCookies(t, emailLogin)
			nameLogin := loginWith(username, password, true)
			requireStatus(t, nameLogin, http.StatusOK)
			nameAccess, nameRefresh := readCookies(t, nameLogin)
			wantEmailStatus := http.StatusOK
			if role == models.RoleSiteAdmin {
				wantEmailStatus = http.StatusUnauthorized
				if nameRefresh.MaxAge != emailRefresh.MaxAge {
					t.Fatal("管理员的记住登录选项延长了会话")
				}
			} else if nameRefresh.MaxAge <= emailRefresh.MaxAge {
				t.Fatal("普通用户的记住登录选项未延长会话")
			}
			requireStatus(t, request(http.MethodGet, "/api/auth/me", nil), http.StatusUnauthorized)
			expiredConfig := cfg.JWT
			expiredConfig.AccessExpiration = -time.Minute
			utils.InitJWTConfig(expiredConfig)
			expired, _, expiredErr := utils.GenerateAccessToken(user.ID, username, role)
			utils.InitJWTConfig(cfg.JWT)
			if expiredErr != nil {
				t.Fatal(expiredErr)
			}
			requireStatus(t, request(http.MethodGet, "/api/auth/me", nil, &http.Cookie{
				Name: cfg.AuthCookie.AccessTokenName, Value: expired,
			}), http.StatusUnauthorized)
			requireStatus(t, request(http.MethodGet, "/api/auth/me", nil, emailAccess), wantEmailStatus)
			me := request(http.MethodGet, "/api/auth/me", nil, nameAccess)
			requireStatus(t, me, http.StatusOK)
			var details map[string]json.RawMessage
			if err := json.Unmarshal(me.Body.Bytes(), &details); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"password", "password_hash", "token", "refresh_token"} {
				if _, found := details[field]; found {
					t.Fatalf("当前用户接口返回凭证字段 %s", field)
				}
			}
			signedOut := request(http.MethodPost, "/api/auth/logout", nil, nameAccess, nameRefresh)
			requireStatus(t, signedOut, http.StatusOK)
			cleared := signedOut.Result().Cookies()
			if len(cleared) != 2 || cleared[0].MaxAge >= 0 || cleared[1].MaxAge >= 0 {
				t.Fatal("注销响应未清除两个凭证 Cookie")
			}
			requireStatus(t, request(http.MethodGet, "/api/auth/me", nil, nameAccess), http.StatusUnauthorized)
			requireStatus(t, request(http.MethodGet, "/api/auth/me", nil, emailAccess), wantEmailStatus)
			if _, err := db.ExecContext(t.Context(), "UPDATE users SET is_active=0 WHERE id=?", user.ID); err != nil {
				t.Fatal(err)
			}
			requireStatus(t, loginWith(username, password, false), http.StatusUnauthorized)
			requireStatus(t, loginWith(user.Email, password, false), http.StatusUnauthorized)
		})
	}
}
