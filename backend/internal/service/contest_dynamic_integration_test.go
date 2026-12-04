//go:build integration

package service_test

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/cache"
	"github.com/ctf_exec/backend/internal/handler"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestContestDynamicScoring(t *testing.T) {
	dsn, redisAddr := os.Getenv("CTF_TEST_MYSQL"), os.Getenv("CTF_TEST_REDIS")
	if dsn == "" || redisAddr == "" {
		t.Fatal("请为独立测试环境配置 CTF_TEST_MYSQL 和 CTF_TEST_REDIS")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	redisClient := redis.NewClient(&redis.Options{Addr: redisAddr})
	defer redisClient.Close()

	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	contestID, problemID := uuid.NewString(), uuid.NewString()
	exec("INSERT INTO contests (id, title) VALUES (?, 'Dynamic scoring')", contestID)
	exec("INSERT INTO problems (id, title, category, difficulty) VALUES (?, 'Decaying problem', 'misc', 'easy')", problemID)

	userA, userB, userC := uuid.NewString(), uuid.NewString(), uuid.NewString()
	teamA, teamB := uuid.NewString(), uuid.NewString()
	rejectedUser := uuid.NewString()
	for _, id := range []string{userA, userB, userC, rejectedUser} {
		exec("INSERT INTO users (id, username, password_hash) VALUES (?, ?, ?)", id, "score_"+id[:8], uuid.NewString())
	}
	for _, id := range []string{teamA, teamB} {
		exec("INSERT INTO teams (id, name, invite_code) VALUES (?, ?, ?)", id, "Score "+id, id[:16])
		exec("INSERT INTO contest_participants (id, contest_id, team_id) VALUES (?, ?, ?)", uuid.NewString(), contestID, id)
	}
	exec("INSERT INTO contest_participants (id, contest_id, user_id, status) VALUES (?, ?, ?, 'rejected')",
		uuid.NewString(), contestID, rejectedUser)

	contestRepo := repository.NewContestRepository(db)
	leaderboard := service.NewLeaderboardService(redisClient, nil, nil, nil)
	scores := service.NewContestService(contestRepo, nil, nil, leaderboard)
	initial, minimum, decay := 100, 0, 3
	if err := contestRepo.AddChallengeToContest(contestID, problemID, &models.ContestChallengeBindRequest{
		IsDynamicScore: true,
		InitialScore:   &initial,
		MinScore:       &minimum,
		DecayConstant:  &decay,
	}); err != nil {
		t.Fatal(err)
	}

	recordSolve := func(userID string, teamID *string, at time.Time) {
		t.Helper()
		exec("INSERT INTO submissions (id, contest_id, problem_id, user_id, team_id, is_correct, created_at) VALUES (?, ?, ?, ?, ?, 1, ?)",
			uuid.NewString(), contestID, problemID, userID, teamID, at)
	}
	first := time.Date(2026, time.January, 3, 10, 0, 0, 0, time.UTC)
	recordSolve(userA, &teamA, first)
	recordSolve(userB, &teamA, first.Add(time.Minute))
	recordSolve(rejectedUser, nil, first.Add(time.Minute))
	assertBoard := func(wantA, wantB int) {
		t.Helper()
		board, err := scores.GetContestScoreboard(contestID, "team", 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(board) != 2 || board[0].TeamID == nil || *board[0].TeamID != teamA ||
			board[1].TeamID == nil || *board[1].TeamID != teamB || board[0].Score != wantA ||
			board[1].Score != wantB || board[0].SolvedCount != 1 || board[0].Rank != 1 ||
			board[0].LastSolveTime == nil || !board[0].LastSolveTime.Equal(first) {
			t.Fatalf("榜单与预期分数 %d、%d 及首解时间不一致: %+v", wantA, wantB, board)
		}
	}
	assertBoard(89, 0)

	if err := leaderboard.UpdateContestTeamScore(contestID, teamB, 999); err != nil {
		t.Fatal(err)
	}
	assertBoard(89, 0)
	recordSolve(userC, &teamB, first.Add(2*time.Minute))
	assertBoard(56, 56)
	if err := redisClient.Del(t.Context(), cache.GetContestTeamLeaderboardKey(contestID)).Err(); err != nil {
		t.Fatal(err)
	}
	assertBoard(56, 56)

	challenges, err := scores.GetContestChallengesForUser(contestID, userA, "user")
	if err != nil {
		t.Fatal(err)
	}
	if len(challenges) != 1 || challenges[0].SolveCount != 2 || challenges[0].CurrentScore != 56 || challenges[0].ContestScore != 500 {
		t.Fatalf("赛事题目列表应显示两个正式解题主体、当前分值 56 和基础分值 500: %+v", challenges)
	}
	invalid := -1
	err = contestRepo.UpdateContestChallenge(contestID, problemID, &models.UpdateContestChallengeRequest{MinScore: &invalid})
	if !errors.Is(err, apperr.ErrBadRequest) {
		t.Fatalf("最低分为负数应被拒绝: %v", err)
	}
	assertBoard(56, 56)
	newDecay := 4
	update := &models.UpdateContestChallengeRequest{DecayConstant: &newDecay}
	for range 2 {
		if err := contestRepo.UpdateContestChallenge(contestID, problemID, update); err != nil {
			t.Fatal(err)
		}
	}
	assertBoard(75, 75)
	exec("UPDATE contest_participants SET status = 'rejected' WHERE contest_id = ? AND team_id = ?", contestID, teamB)
	board, err := scores.GetContestScoreboard(contestID, "team", 2)
	if err != nil || len(board) != 1 || board[0].Score != 94 {
		t.Fatalf("失去资格的队伍不应占据排名或衰减人数: %+v, %v", board, err)
	}

	individualContest := uuid.NewString()
	exec("INSERT INTO contests (id, title) VALUES (?, 'Individual contest')", individualContest)
	fixedPoints := 100
	if err := contestRepo.AddChallengeToContest(individualContest, problemID,
		&models.ContestChallengeBindRequest{ContestScore: &fixedPoints}); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{userB, userA, userC} {
		exec("INSERT INTO contest_participants (id, contest_id, user_id, registered_at) VALUES (?, ?, ?, ?)",
			uuid.NewString(), individualContest, id, first.Add(time.Duration(i)*time.Minute))
	}
	for _, id := range []string{userA, userB} {
		exec("INSERT INTO submissions (id, contest_id, problem_id, user_id, is_correct, created_at) VALUES (?, ?, ?, ?, 1, ?)",
			uuid.NewString(), individualContest, problemID, id, first.Add(10*time.Minute))
	}
	board, err = scores.GetContestScoreboard(individualContest, "user", 2)
	if err != nil || len(board) != 2 || board[0].UserID == nil || *board[0].UserID != userB ||
		board[1].UserID == nil || *board[1].UserID != userA || board[0].Score != 100 || board[1].Score != 100 {
		t.Fatalf("固定计分榜单应按报名时间处理同分同解题时间的主体，并遵循上限: %+v, %v", board, err)
	}

	r := gin.New()
	contestHandler := handler.NewContestHandler(contestRepo, nil, nil, scores)
	r.GET("/contests/:id/scoreboard", contestHandler.GetContestScoreboardGin)
	url := "/contests/" + individualContest + "/scoreboard"
	public := httptest.NewRecorder()
	r.ServeHTTP(public, httptest.NewRequest(http.MethodGet, url, nil))
	if public.Code != http.StatusOK {
		t.Fatalf("公开赛事榜单请求失败: %d", public.Code)
	}
	exec("UPDATE contests SET visibility = 'private' WHERE id = ?", individualContest)
	private := httptest.NewRecorder()
	r.ServeHTTP(private, httptest.NewRequest(http.MethodGet, url, nil))
	if private.Code != http.StatusForbidden {
		t.Fatalf("匿名访问私有赛事榜单得到 %d，预期 403", private.Code)
	}
}
