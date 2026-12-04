//go:build integration

package repository

import (
	"database/sql"
	"errors"
	"os"
	"testing"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/utils"
	_ "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func TestPracticePrerequisitesIgnoreContestSolves(t *testing.T) {
	dsn := os.Getenv("CTF_TEST_MYSQL")
	if dsn == "" {
		t.Fatal("请为独立测试数据库配置 CTF_TEST_MYSQL")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	execute := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}

	username := "prereq_" + uuid.NewString()[:8]
	hash, err := utils.HashPassword(uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	user, err := NewUserRepository(db).CreateUser(
		&models.RegisterRequest{Username: username, Email: username + "@example.invalid"}, hash, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	training, previous, contest := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, id := range []string{training, previous} {
		execute("INSERT INTO problems (id, title, category, difficulty, status) VALUES (?, ?, 'misc', 'easy', 'ready')", id, id)
	}
	execute("INSERT INTO contests (id, title) VALUES (?, ?)", contest, "Prerequisite scope")
	execute("INSERT INTO problem_prerequisites (problem_id, prerequisite_id) VALUES (?, ?)", training, previous)

	repo := &ProblemRepository{db: db}
	assertLocked := func(want bool) {
		t.Helper()
		refs, err := repo.ListProblemPrerequisites(training, user.ID)
		if err != nil || len(refs) != 1 || refs[0].ID != previous || refs[0].IsSolved == want {
			t.Fatalf("前置题状态不符合预期 %v %v", refs, err)
		}
		err = repo.RequirePracticeProblemAccess(training, user.ID, true)
		if (want && !errors.Is(err, apperr.ErrForbidden)) || (!want && err != nil) {
			t.Fatalf("练习题操作授权不符合预期 %v", err)
		}
	}
	assertLocked(true)
	execute("INSERT INTO submissions (id, user_id, problem_id, contest_id, is_correct) VALUES (?, ?, ?, ?, 1)",
		uuid.NewString(), user.ID, previous, contest)
	assertLocked(true)
	execute("INSERT INTO submissions (id, user_id, problem_id, is_correct) VALUES (?, ?, ?, 1)",
		uuid.NewString(), user.ID, previous)
	assertLocked(false)
	execute("UPDATE problems SET status = 'hidden' WHERE id = ?", training)
	if err := repo.RequirePracticeProblemAccess(training, user.ID, true); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("下架题应拒绝新增参与 %v", err)
	}
	if err := repo.RequirePracticeProblemAccess(previous, "", true); err != nil {
		t.Fatalf("无前置题的公开练习不应改变匿名访问行为 %v", err)
	}
}
