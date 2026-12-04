//go:build integration

package service

import (
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/authsession"
	"github.com/ctf_exec/backend/internal/cache"
	"github.com/ctf_exec/backend/internal/config"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/utils"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestEmailCodesConsumeOnce(t *testing.T) {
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
	client := redis.NewClient(&redis.Options{Addr: redisAddress})
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Ping(t.Context()).Err(); err != nil {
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
		Email:   config.EmailConfig{VerifyFailLimit: 3},
	}
	utils.InitJWTConfig(cfg.JWT)
	users := repository.NewUserRepository(db)
	sessions := authsession.NewStore(client, db)
	auth := NewAuthService(users, repository.NewSiteConfigRepository(db), client, sessions, &cfg)

	const distributedIP = "127.0.0.1"
	const userAgent = "email-code-integration"
	const attempts = 12
	seedCode := func(t *testing.T, key, email string, hash func(string, string) string) string {
		t.Helper()
		code, err := generateNumericCode(6)
		if err != nil {
			t.Fatal(err)
		}
		if err := client.Set(t.Context(), key, hash(email, code), time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
		return code
	}
	runOnce := func(t *testing.T, run func(int) error) int {
		t.Helper()
		type result struct {
			index int
			err   error
		}
		start := make(chan struct{})
		results := make(chan result, attempts)
		for index := range attempts {
			go func() {
				<-start
				results <- result{index, run(index)}
			}()
		}
		close(start)
		winner := -1
		for range attempts {
			result := <-results
			if result.err == nil {
				if winner != -1 {
					t.Error("多个请求使用了同一个验证码")
				}
				winner = result.index
			} else if !errors.Is(result.err, apperr.ErrBadRequest) {
				t.Errorf("重复验证码返回了错误的响应类型: %v", result.err)
			}
		}
		if winner == -1 {
			t.Fatal("没有请求成功消费有效验证码")
		}
		return winner
	}

	t.Run("注册", func(t *testing.T) {
		prefix := "verify_" + uuid.NewString()[:8]
		email := prefix + "@example.invalid"
		code := seedCode(t, cache.GetEmailVerifyCodeKey(email), email, auth.hashEmailCode)
		runOnce(t, func(index int) error {
			response, err := auth.Register(&models.RegisterRequest{
				Username: fmt.Sprintf("%s_%d", prefix, index), Email: strings.ToUpper(email),
				Password: uuid.NewString() + "A9!", EmailCode: code,
			}, distributedIP, userAgent)
			if err == nil && (response.User.Email != email || response.SessionID == "") {
				return errors.New("注册响应缺少已验证的邮箱或登录会话")
			}
			return err
		})
		var count int
		if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM users WHERE email = ?", email).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("注册写入了 %d 个账号，预期 1 个", count)
		}
	})

	t.Run("密码重置", func(t *testing.T) {
		name := "reset_" + uuid.NewString()[:8]
		email := name + "@example.invalid"
		oldPassword := uuid.NewString() + "A9!"
		passwordHash, err := utils.HashPassword(oldPassword)
		if err != nil {
			t.Fatal(err)
		}
		user, err := users.CreateUser(&models.RegisterRequest{Username: name, Email: email}, passwordHash, distributedIP)
		if err != nil {
			t.Fatal(err)
		}
		var oldSessions []*models.AuthResponse
		for range 2 {
			response, err := auth.Login(&models.LoginRequest{Identifier: email, Password: oldPassword}, distributedIP, userAgent)
			if err != nil {
				t.Fatal(err)
			}
			oldSessions = append(oldSessions, response)
		}
		codeKey, failKey := cache.GetPasswordResetCodeKey(email), cache.GetPasswordResetVerifyFailKey(email)
		code := seedCode(t, codeKey, email, auth.hashPasswordResetCode)
		wrongCode := "000000"
		if wrongCode == code {
			wrongCode = "111111"
		}
		if err := auth.verifyPasswordResetCode(email, wrongCode); !errors.Is(err, apperr.ErrBadRequest) {
			t.Fatalf("错误验证码未被拒绝: %v", err)
		}
		failTTL, err := client.PTTL(t.Context(), failKey).Result()
		if err != nil || failTTL <= 0 || failTTL > time.Minute {
			t.Fatalf("失败计数没有继承验证码有效期: %v，%v", failTTL, err)
		}
		for attempt := 2; attempt <= cfg.Email.VerifyFailLimit; attempt++ {
			want := apperr.ErrBadRequest
			if attempt == cfg.Email.VerifyFailLimit {
				want = apperr.ErrTooManyRequests
			}
			if err := auth.verifyPasswordResetCode(email, wrongCode); !errors.Is(err, want) {
				t.Fatalf("第 %d 次输入错误得到 %v，预期 %v", attempt, err, want)
			}
		}
		if err := auth.verifyPasswordResetCode(email, code); !errors.Is(err, apperr.ErrBadRequest) {
			t.Fatalf("达到错误次数上限的验证码仍然有效: %v", err)
		}
		code = seedCode(t, codeKey, email, auth.hashPasswordResetCode)
		if err := client.PExpireAt(t.Context(), codeKey, time.Unix(1, 0)).Err(); err != nil {
			t.Fatal(err)
		}
		if err := auth.verifyPasswordResetCode(email, code); !errors.Is(err, apperr.ErrBadRequest) {
			t.Fatalf("过期验证码仍然有效: %v", err)
		}
		code = seedCode(t, codeKey, email, auth.hashPasswordResetCode)
		newPasswords := make([]string, attempts)
		for index := range newPasswords {
			newPasswords[index] = uuid.NewString() + "A9!"
		}
		winner := runOnce(t, func(index int) error {
			return auth.ResetPasswordWithEmailCode(&models.ResetPasswordWithCodeRequest{Email: email, EmailCode: code, NewPassword: newPasswords[index]})
		})
		for _, session := range oldSessions {
			active, err := sessions.IsSessionActive(t.Context(), user.ID, session.SessionID)
			if err != nil || active {
				t.Fatalf("密码重置后旧登录会话未撤销: %v", err)
			}
			if _, err := auth.Refresh(session.RefreshToken, distributedIP, userAgent); !errors.Is(err, apperr.ErrUnauthorized) {
				t.Fatalf("密码重置后旧的刷新凭证未撤销: %v", err)
			}
		}
		if _, err := auth.Login(&models.LoginRequest{Identifier: email, Password: oldPassword}, distributedIP, userAgent); !errors.Is(err, apperr.ErrUnauthorized) {
			t.Fatalf("旧密码还能登录: %v", err)
		}
		if _, err := auth.Login(&models.LoginRequest{Identifier: email, Password: newPasswords[winner]}, distributedIP, userAgent); err != nil {
			t.Fatal(err)
		}
	})
}
