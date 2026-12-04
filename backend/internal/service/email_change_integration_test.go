//go:build integration

package service

import (
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/config"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/utils"
	_ "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestEmailChangeVerificationAndNotice(t *testing.T) {
	dsn, address := os.Getenv("CTF_TEST_MYSQL"), os.Getenv("CTF_TEST_REDIS")
	if dsn == "" || address == "" {
		t.Fatal("请配置独立 MySQL 和 Redis")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	client := redis.NewClient(&redis.Options{Addr: address})
	defer client.Close()
	users := repository.NewUserRepository(db)
	svc := NewAuthService(users, nil, client, nil, &config.Config{
		JWT:   config.JWTConfig{Secret: uuid.NewString()},
		Email: config.EmailConfig{VerifyFailLimit: 5},
	})
	createUser := func() *models.User {
		t.Helper()
		name := "email_change_" + uuid.NewString()[:8]
		hash, err := utils.HashPassword(uuid.NewString())
		if err != nil {
			t.Fatal(err)
		}
		user, err := users.CreateUser(&models.RegisterRequest{Username: name, Email: name + "@example.invalid"}, hash, "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		return user
	}
	user, existing := createUser(), createUser()
	user, err = users.GetUserByID(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	originalEmail := user.Email
	newEmail := uuid.NewString() + "@example.invalid"
	sessionID := uuid.NewString()
	challenge := &models.ConfirmEmailChangeRequest{Email: newEmail, Code: "340716"}
	if err := svc.SendEmailChangeCode(t.Context(), user.ID, sessionID, "127.0.0.1", &models.SendEmailChangeCodeRequest{Email: newEmail}); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("邮件未配置时应保留原邮箱: %v", err)
	}
	codeKey := emailChangeKey(user.ID)
	setCode := func(user *models.User, email string) {
		t.Helper()
		if err := client.Set(t.Context(), codeKey, svc.emailChangeHash(user, sessionID, email, challenge.Code), time.Minute).Err(); err != nil {
			t.Fatal(err)
		}
	}
	setCode(user, newEmail)
	if err := svc.ConfirmEmailChange(t.Context(), user.ID, uuid.NewString(), challenge); !errors.Is(err, apperr.ErrBadRequest) {
		t.Fatalf("其他会话不能使用这份验证码: %v", err)
	}
	if err := svc.ConfirmEmailChange(t.Context(), user.ID, sessionID, &models.ConfirmEmailChangeRequest{Email: existing.Email, Code: challenge.Code}); !errors.Is(err, apperr.ErrBadRequest) {
		t.Fatalf("不能将验证码用于另一个邮箱: %v", err)
	}
	before, err := users.GetUserByID(user.ID)
	if err != nil || before.Email != originalEmail {
		t.Fatalf("验证失败后应保留原邮箱: %+v, %v", before, err)
	}
	start := make(chan struct{})
	results := make(chan error, 12)
	for range cap(results) {
		go func() {
			<-start
			results <- svc.ConfirmEmailChange(t.Context(), user.ID, sessionID, challenge)
		}()
	}
	close(start)
	var confirmed int
	for range cap(results) {
		err := <-results
		if err == nil {
			confirmed++
		} else if !errors.Is(err, apperr.ErrBadRequest) {
			t.Fatal(err)
		}
	}
	if confirmed != 1 {
		t.Fatalf("只应确认一次，实际确认 %d 次", confirmed)
	}
	current, err := users.GetUserByID(user.ID)
	if err != nil || current.Email != newEmail || !current.IsVerified {
		t.Fatalf("确认后应保存已验证的新邮箱: %+v, %v", current, err)
	}
	setCode(current, existing.Email)
	if err := svc.ConfirmEmailChange(t.Context(), user.ID, sessionID, &models.ConfirmEmailChangeRequest{Email: existing.Email, Code: challenge.Code}); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("重复邮箱应停止更换: %v", err)
	}
	otherEmail := uuid.NewString() + "@example.invalid"
	setCode(current, otherEmail)
	changedPassword, err := utils.HashPassword(uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	if err := users.UpdatePasswordHash(user.ID, changedPassword); err != nil {
		t.Fatal(err)
	}
	if err := svc.ConfirmEmailChange(t.Context(), user.ID, sessionID, &models.ConfirmEmailChangeRequest{Email: otherEmail, Code: challenge.Code}); !errors.Is(err, apperr.ErrBadRequest) {
		t.Fatalf("修改密码后应重新验证邮箱更换请求: %v", err)
	}
	var noticeCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM email_change_notices WHERE recipient = ?", originalEmail).Scan(&noticeCount); err != nil || noticeCount != 1 {
		t.Fatalf("应保留一条待发送的原邮箱通知，实际 %d 条: %v", noticeCount, err)
	}
	notice, err := users.ClaimEmailChangeNotice(t.Context())
	if err != nil || notice == nil || notice.Recipient != originalEmail {
		t.Fatalf("可领取原邮箱通知: %+v, %v", notice, err)
	}
	if next, err := users.ClaimEmailChangeNotice(t.Context()); err != nil || next != nil {
		t.Fatalf("通知锁定期间不应被重复领取: %+v, %v", next, err)
	}
}
