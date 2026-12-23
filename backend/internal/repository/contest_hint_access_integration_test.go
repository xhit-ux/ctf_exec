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

func TestContestHintUsesOfficialTeamScope(t *testing.T) {
	dsn := os.Getenv("CTF_TEST_MYSQL")
	if dsn == "" {
		t.Fatal("请配置独立 MySQL 测试库")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(t.Context(), query, args...)
		must(err)
	}
	captain, member, spectator := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, userID := range []string{captain, member, spectator} {
		exec("INSERT INTO users (id, username, password_hash) VALUES (?, ?, ?)", userID, "hint_scope_"+userID[:8], uuid.NewString())
		exec("INSERT INTO team_creation_eligibility (user_id, first_membership_status, created_count_verified) VALUES (?, 'available', 1)", userID)
	}
	teamRepo, contestRepo := NewTeamRepository(db), NewContestRepository(db)
	team, err := teamRepo.CreateTeam(captain, uuid.NewString())
	must(err)
	_, err = teamRepo.JoinTeam(member, team.InviteCode)
	must(err)
	contestID, problemID, outside := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec("INSERT INTO contests (id, title, start_time) VALUES (?, 'Hint scope', CURRENT_TIMESTAMP + INTERVAL 1 HOUR)", contestID)
	must(contestRepo.JoinContest(contestID, captain, &team.ID))
	for _, id := range []string{problemID, outside} {
		exec("INSERT INTO problems (id, title, category, difficulty, status) VALUES (?, 'Hint scope', 'misc', 'easy', 'ready')", id)
	}
	points := 100
	must(contestRepo.AddChallengeToContest(contestID, problemID, &models.ContestChallengeBindRequest{ContestScore: &points}))
	repo := &ProblemRepository{db: db}
	hint, err := repo.CreateHint(problemID, &models.CreateHintRequest{Content: "赛事提示正文", Cost: 15})
	must(err)
	if _, _, err := repo.UnlockHint(captain, hint.ID, &contestID); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("开赛前应拒绝解锁: %v", err)
	}
	exec("UPDATE contests SET start_time = CURRENT_TIMESTAMP - INTERVAL 1 MINUTE WHERE id = ?", contestID)
	if _, _, err := repo.UnlockHint(spectator, hint.ID, &contestID); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("未报名用户应被拒绝: %v", err)
	}
	if _, err := repo.ListProblemHints(outside, captain, &contestID); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("赛事外的题目应被拒绝: %v", err)
	}
	outsideHint, err := repo.CreateHint(outside, &models.CreateHintRequest{Content: "其他题的提示", Cost: 1})
	must(err)
	if _, _, err := repo.UnlockHint(captain, outsideHint.ID, &contestID); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("赛事外提示应拒绝解锁: %v", err)
	}
	start := make(chan struct{})
	type result struct {
		created bool
		err     error
	}
	results := make(chan result, 2)
	for _, userID := range []string{captain, member} {
		go func() {
			<-start
			_, created, err := repo.UnlockHint(userID, hint.ID, &contestID)
			results <- result{created, err}
		}()
	}
	close(start)
	var created int
	for range cap(results) {
		result := <-results
		must(result.err)
		if result.created {
			created++
		}
	}
	if created != 1 {
		t.Fatalf("两位队员同时操作应只产生一条解锁记录，实际新增 %d 条", created)
	}
	for _, userID := range []string{captain, member} {
		hints, err := repo.ListProblemHints(problemID, userID, &contestID)
		must(err)
		if len(hints) != 1 || !hints[0].IsUnlocked || hints[0].Content != hint.Content {
			t.Fatalf("队员应看到队伍解锁的提示: %+v", hints)
		}
	}
	practice, err := repo.ListProblemHints(problemID, captain, nil)
	must(err)
	if len(practice) != 1 || practice[0].IsUnlocked || practice[0].Content != "" {
		t.Fatalf("赛内解锁不应开启练习提示: %+v", practice)
	}
	hidden := false
	must(repo.UpdateHint(hint.ID, &models.UpdateHintRequest{Content: hint.Content, Cost: hint.Cost, IsVisible: &hidden}))
	practice, err = repo.ListProblemHints(problemID, captain, nil)
	must(err)
	if len(practice) != 0 {
		t.Fatalf("未解锁的隐藏提示不应在列表中出现: %+v", practice)
	}
	hints, err := repo.ListProblemHints(problemID, member, &contestID)
	must(err)
	if len(hints) != 1 || hints[0].Content != hint.Content {
		t.Fatalf("队员应继续看到已解锁的隐藏提示: %+v", hints)
	}
}
