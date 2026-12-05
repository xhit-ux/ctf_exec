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

func TestPracticeSubmissionAwardsOnce(t *testing.T) {
	dsn := os.Getenv("CTF_TEST_MYSQL")
	if dsn == "" {
		t.Fatal("请为独立测试数据库配置 CTF_TEST_MYSQL")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	username := "score_" + uuid.NewString()[:8]
	passwordHash, err := utils.HashPassword(uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	user, err := NewUserRepository(db).CreateUser(
		&models.RegisterRequest{Username: username, Email: username + "@example.invalid"}, passwordHash, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	const points = 100
	problemID, contestID := uuid.NewString(), uuid.NewString()
	if _, err := db.ExecContext(t.Context(), "INSERT INTO problems (id, title, category, difficulty, platform_score) VALUES (?, ?, ?, ?, ?)",
		problemID, "Practice score integration", "misc", "easy", points); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "INSERT INTO contests (id, title) VALUES (?, ?)", contestID, "Contest score integration"); err != nil {
		t.Fatal(err)
	}
	repo := NewSubmissionRepository(db)
	contests := NewContestRepository(db)
	if err := contests.JoinContest(contestID, user.ID, nil); err != nil {
		t.Fatal(err)
	}
	contestPoints := points
	if err := contests.AddChallengeToContest(contestID, problemID, &models.ContestChallengeBindRequest{ContestScore: &contestPoints}); err != nil {
		t.Fatal(err)
	}
	contest := models.CreateSubmissionRequest{ProblemID: problemID, ContestID: &contestID, IsCorrect: true}
	if _, err := repo.CreateSubmission(user.ID, &contest, points); err != nil {
		t.Fatal(err)
	}
	practice := models.CreateSubmissionRequest{ProblemID: problemID, IsCorrect: true}
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			result, err := repo.CreateSubmission(user.ID, &practice, points)
			if err == nil && result.ScoreAwarded != points {
				err = errors.New("练习提交的响应积分不正确")
			}
			results <- err
		}()
	}
	close(start)
	var succeeded, conflicts int
	for range 2 {
		switch err := <-results; {
		case err == nil:
			succeeded++
		case errors.Is(err, apperr.ErrConflict):
			conflicts++
		default:
			t.Fatal(err)
		}
	}
	if succeeded != 1 || conflicts != 1 {
		t.Fatalf("并发提交成功 %d 次，冲突 %d 次", succeeded, conflicts)
	}
	invalid := models.CreateSubmissionRequest{ProblemID: uuid.NewString(), IsCorrect: true}
	if _, err := repo.CreateSubmission(user.ID, &invalid, points); err == nil {
		t.Fatal("提交外键校验失败时应返回数据库错误")
	}

	var score, solvedCount int
	if err := db.QueryRowContext(t.Context(), "SELECT score, solved_count FROM users WHERE id = ?", user.ID).Scan(&score, &solvedCount); err != nil {
		t.Fatal(err)
	}
	if score != points || solvedCount != 1 {
		t.Fatalf("用户积分 %d，解题数 %d", score, solvedCount)
	}
	history, err := repo.GetSubmissionsByUserID(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 {
		t.Fatalf("预期两条提交记录，收到 %d 条", len(history))
	}
	for _, submission := range history {
		if submission.ContestID == nil && submission.ScoreAwarded != points {
			t.Fatalf("练习提交记录反映的积分不正确 %d", submission.ScoreAwarded)
		}
	}

	if _, err := db.ExecContext(t.Context(), "INSERT INTO problems (id, title, category, difficulty, platform_score) VALUES (?, ?, ?, ?, ?)",
		invalid.ProblemID, "Practice score recovery", "misc", "easy", points); err != nil {
		t.Fatal(err)
	}
	retried, err := repo.CreateSubmission(user.ID, &invalid, points)
	if err != nil || retried.ScoreAwarded != points {
		t.Fatalf("恢复后未正确授分 %v", err)
	}
	if _, err := repo.CreateSubmission(user.ID, &invalid, points); !errors.Is(err, apperr.ErrConflict) {
		t.Fatalf("恢复后重复提交应返回冲突 %v", err)
	}
	if err := db.QueryRowContext(t.Context(), "SELECT score, solved_count FROM users WHERE id = ?", user.ID).Scan(&score, &solvedCount); err != nil {
		t.Fatal(err)
	}
	history, err = repo.GetSubmissionsByUserID(user.ID)
	if err != nil || score != 2*points || solvedCount != 2 || len(history) != 3 {
		t.Fatalf("恢复后记录数 %d、积分 %d、解题数 %d、错误 %v", len(history), score, solvedCount, err)
	}
}
