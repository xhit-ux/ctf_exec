//go:build integration

package service

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestSubmissionRateLimit(t *testing.T) {
	address := os.Getenv("CTF_TEST_REDIS")
	if address == "" {
		t.Fatal("请为独立 Redis 配置 CTF_TEST_REDIS")
	}
	client := redis.NewClient(&redis.Options{Addr: address})
	defer client.Close()
	svc := NewSubmissionService(nil, nil, nil, client, 20, 60)
	contestID, teamID := uuid.NewString(), uuid.NewString()
	start := make(chan struct{})
	results := make(chan error, 40)
	for range cap(results) {
		go func() {
			key := contestSubmissionRateKey(contestID, uuid.NewString(), &teamID)
			<-start
			results <- svc.reserveSubmission(key)
		}()
	}
	close(start)
	var accepted, limited int
	for range cap(results) {
		err := <-results
		if err == nil {
			accepted++
			continue
		}
		var appErr *apperr.AppError
		if !errors.Is(err, apperr.ErrTooManyRequests) || !errors.As(err, &appErr) ||
			appErr.RetryAfterSeconds < 1 || appErr.RetryAfterSeconds > 60 {
			t.Fatalf("限流应返回有效的重试时间: %v", err)
		}
		limited++
	}
	if accepted != 20 || limited != 20 {
		t.Fatalf("同队 40 次并发应放行 20 次并拒绝 20 次，实际放行 %d 次并拒绝 %d 次", accepted, limited)
	}
	individual := contestSubmissionRateKey(contestID, uuid.NewString(), nil)
	if err := svc.reserveSubmission(individual); err != nil {
		t.Fatalf("独立参赛者应有自己的额度: %v", err)
	}
	if err := svc.reserveSubmission(contestSubmissionRateKey(uuid.NewString(), "", &teamID)); err != nil {
		t.Fatalf("队伍在另一场赛事中应有独立额度: %v", err)
	}
}

func TestSubmissionRateLimitExpires(t *testing.T) {
	address := os.Getenv("CTF_TEST_REDIS")
	if address == "" {
		t.Fatal("请为独立 Redis 配置 CTF_TEST_REDIS")
	}
	client := redis.NewClient(&redis.Options{Addr: address})
	defer client.Close()
	svc := NewSubmissionService(nil, nil, nil, client, 1, 1)
	key := "submission:rate_limit:" + uuid.NewString()
	if err := svc.reserveSubmission(key); err != nil {
		t.Fatal(err)
	}
	if err := svc.reserveSubmission(key); !errors.Is(err, apperr.ErrTooManyRequests) {
		t.Fatalf("窗口内应拒绝第二次请求: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		err := svc.reserveSubmission(key)
		if err == nil {
			return
		}
		if !errors.Is(err, apperr.ErrTooManyRequests) {
			t.Fatal(err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("限流窗口结束后应恢复提交")
}

func TestSubmissionFlagLength(t *testing.T) {
	for _, flag := range []string{"", "  ", strings.Repeat("旗", 1025)} {
		if err := validateSubmissionInput("problem", flag); !errors.Is(err, apperr.ErrBadRequest) {
			t.Fatalf("无效 Flag 应返回输入错误: %v", err)
		}
	}
	if err := validateSubmissionInput("problem", strings.Repeat("旗", 1024)); err != nil {
		t.Fatalf("应接受 1024 个字符的 Flag: %v", err)
	}
}
