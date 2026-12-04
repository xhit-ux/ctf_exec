//go:build integration

package repository

import (
	"database/sql"
	"errors"
	"os"
	"testing"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/google/uuid"
)

func TestPracticeHintCosts(t *testing.T) {
	dsn := os.Getenv("CTF_TEST_MYSQL")
	if dsn == "" {
		t.Fatal("请为独立测试数据库配置 CTF_TEST_MYSQL")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	userID, problemID, zeroPointProblem := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec("INSERT INTO users (id, username, password_hash) VALUES (?, ?, ?)", userID, "hint_"+userID[:8], uuid.NewString())
	for _, id := range []string{problemID, zeroPointProblem} {
		exec("INSERT INTO problems (id, title, category, difficulty, status) VALUES (?, ?, 'misc', 'easy', 'ready')", id, id)
	}
	repo := &ProblemRepository{db: db}
	createHint := func(id string, cost int) string {
		t.Helper()
		hint, err := repo.CreateHint(id, &models.CreateHintRequest{Content: "练习提示", Cost: cost})
		if err != nil {
			t.Fatal(err)
		}
		return hint.ID
	}
	first := createHint(problemID, 20)
	second := createHint(problemID, 30)
	start := make(chan struct{})
	created := make(chan bool, 8)
	errorsFound := make(chan error, cap(created))
	for range cap(created) {
		go func() {
			<-start
			_, inserted, err := repo.UnlockHint(userID, first, nil)
			created <- inserted
			errorsFound <- err
		}()
	}
	close(start)
	var newUnlocks int
	for range cap(created) {
		if err := <-errorsFound; err != nil {
			t.Fatal(err)
		}
		if <-created {
			newUnlocks++
		}
	}
	if newUnlocks != 1 {
		t.Fatalf("并发解锁应只有一条新记录，实际创建 %d 条", newUnlocks)
	}
	if _, _, err := repo.UnlockHint(userID, second, nil); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateHint(first, &models.UpdateHintRequest{Content: "更新后的提示", Cost: 90}); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteHint(first); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("删除已解锁提示应保留历史记录: %v", err)
	}
	if _, _, err := repo.UnlockHint(userID, createHint(zeroPointProblem, 120), nil); err != nil {
		t.Fatal(err)
	}
	// 兼容旧版本可能并发写入的重复行。
	exec("INSERT INTO hint_unlocks (id, user_id, hint_id, cost_at_unlock, unlocked_at) VALUES (?, ?, ?, 90, '2099-01-01')",
		uuid.NewString(), userID, first)
	submissions := NewSubmissionRepository(db)
	for _, scenario := range []struct {
		id   string
		want int
	}{{problemID, 50}, {zeroPointProblem, 0}} {
		result, err := submissions.CreateSubmission(userID, &models.CreateSubmissionRequest{ProblemID: scenario.id, IsCorrect: true}, 100)
		if err != nil {
			t.Fatal(err)
		}
		if result.ScoreAwarded != scenario.want {
			t.Fatalf("预期授分 %d，实际授分 %d", scenario.want, result.ScoreAwarded)
		}
	}
	free, newUnlock, err := repo.UnlockHint(userID, createHint(problemID, 35), nil)
	if err != nil || !newUnlock || free.Cost != 0 {
		t.Fatalf("解题后应免费解锁提示: %+v, %v", free, err)
	}
	var score, solved int
	if err := db.QueryRow("SELECT score, solved_count FROM users WHERE id = ?", userID).Scan(&score, &solved); err != nil {
		t.Fatal(err)
	}
	if score != 50 || solved != 2 {
		t.Fatalf("预期总分 50、解题数 2，实际总分 %d、解题数 %d", score, solved)
	}
}
