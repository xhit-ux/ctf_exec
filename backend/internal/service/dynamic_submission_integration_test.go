//go:build integration

package service

import (
	"database/sql"
	"errors"
	"net"
	"os"
	"testing"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/utils"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestDynamicSubmissionRequiresActiveInstance(t *testing.T) {
	dsn, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || dsn.Net != "tcp" || dsn.DBName != "ctf_exec" {
		t.Fatal("请配置独立 MySQL")
	}
	redisAddress := os.Getenv("CTF_TEST_REDIS")
	for _, address := range []string{dsn.Addr, redisAddress} {
		host, _, err := net.SplitHostPort(address)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			t.Fatal("测试服务必须绑定本机回环地址")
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
	defer db.Close()
	cache := redis.NewClient(&redis.Options{Addr: redisAddress})
	defer cache.Close()
	exec := func(query string, params ...any) {
		t.Helper()
		_, err := db.ExecContext(t.Context(), query, params...)
		must(err)
	}
	users := repository.NewUserRepository(db)
	hash, err := utils.HashPassword(uuid.NewString())
	must(err)
	account := func() string {
		t.Helper()
		username := "dynamic_" + uuid.NewString()[:8]
		user, err := users.CreateUser(&models.RegisterRequest{Username: username, Email: username + "@example.invalid"}, hash, "127.0.0.1")
		must(err)
		return user.ID
	}
	a, b := account(), account()
	problemID := uuid.NewString()
	exec(`INSERT INTO problems (id, title, category, difficulty, type, status)
		VALUES (?, '动态判题有效期验收', 'misc', 'easy', 'container_web', 'ready')`, problemID)
	exec(`INSERT INTO problem_flags (problem_id, flag_type, flag_rule) VALUES (?, 'dynamic', 'exact')`, problemID)
	problems := repository.NewProblemRepository(db, nil, nil, nil, nil)
	svc := NewSubmissionService(repository.NewSubmissionRepository(db), problems, nil, cache, 20, 60)
	first, replacement, other := uuid.NewString(), uuid.NewString(), uuid.NewString()
	check := func(userID, value string, allowed, correct bool) {
		t.Helper()
		result, err := svc.SubmitFlag(userID, problemID, value, nil, "127.0.0.1")
		if !allowed {
			if result != nil || !errors.Is(err, apperr.ErrBadRequest) {
				t.Fatalf("实例无效时应该拒绝判题: %v", err)
			}
			return
		}
		if err != nil || result == nil || result.IsCorrect != correct {
			t.Fatalf("实例答案校验结果不符: %v", err)
		}
	}
	check(a, first, false, false)
	must(problems.UpsertChallengeInstancePending(uuid.NewString(), a, problemID, "qa-a", "qa", first, 3600))
	check(a, first, false, false)
	must(problems.MarkChallengeInstanceRunning(a, problemID, "https://example.invalid", nil))
	exec(`UPDATE challenge_instances SET expired_at = CURRENT_TIMESTAMP WHERE user_id = ? AND problem_id = ?`, a, problemID)
	check(a, first, false, false)
	exec(`UPDATE challenge_instances SET expired_at = NULL WHERE user_id = ? AND problem_id = ?`, a, problemID)
	check(a, first, false, false)
	must(problems.UpsertChallengeInstancePending(uuid.NewString(), a, problemID, "qa-a", "qa", replacement, 3600))
	must(problems.MarkChallengeInstanceRunning(a, problemID, "https://example.invalid", nil))
	must(problems.UpsertChallengeInstancePending(uuid.NewString(), b, problemID, "qa-b", "qa", other, 3600))
	must(problems.MarkChallengeInstanceRunning(b, problemID, "https://example.invalid", nil))
	check(a, first, true, false)
	check(a, other, true, false)
	check(b, replacement, true, false)
	check(a, replacement, true, true)
	check(b, other, true, true)
}
