//go:build integration

package repository

import (
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/utils"
	_ "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func TestContestFirstSolveMatchesOfficialTeam(t *testing.T) {
	dsn := os.Getenv("CTF_TEST_MYSQL")
	if dsn == "" {
		t.Fatal("请配置独立的 MySQL 测试数据库 CTF_TEST_MYSQL")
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
	execute := func(query string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(t.Context(), query, args...)
		must(err)
	}
	passwordHash, err := utils.HashPassword(uuid.NewString())
	must(err)
	users := NewUserRepository(db)
	account := func() string {
		t.Helper()
		name := "scorer_" + uuid.NewString()[:8]
		user, err := users.CreateUser(&models.RegisterRequest{Username: name, Email: name + "@example.invalid"}, passwordHash, "127.0.0.1")
		must(err)
		return user.ID
	}
	captain, member, other, otherMember := account(), account(), account(), account()
	contests, teams, subs := NewContestRepository(db), NewTeamRepository(db), NewSubmissionRepository(db)
	team, err := teams.CreateTeam(captain, uuid.NewString())
	must(err)
	_, err = teams.JoinTeam(member, team.InviteCode)
	must(err)
	otherTeam, err := teams.CreateTeam(other, uuid.NewString())
	must(err)
	_, err = teams.JoinTeam(otherMember, otherTeam.InviteCode)
	must(err)
	contestID, problemID, recoveryProblemID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	execute("INSERT INTO contests (id, title) VALUES (?, 'Concurrent contest scoring')", contestID)
	must(contests.JoinContest(contestID, captain, &team.ID))
	must(contests.JoinContest(contestID, other, &otherTeam.ID))
	for _, id := range []string{problemID, recoveryProblemID} {
		execute("INSERT INTO problems (id, title, category, difficulty) VALUES (?, 'Score fixture', 'misc', 'easy')", id)
		initial, minimum, decay := 100, 0, 3
		must(contests.AddChallengeToContest(contestID, id, &models.ContestChallengeBindRequest{
			IsDynamicScore: true, InitialScore: &initial, MinScore: &minimum, DecayConstant: &decay,
		}))
	}

	request := models.CreateSubmissionRequest{ProblemID: problemID, ContestID: &contestID, TeamID: &team.ID, IsCorrect: true}
	type result struct {
		submission *models.Submission
		err        error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for _, userID := range []string{captain, member} {
		go func() {
			<-start
			got, err := subs.CreateSubmission(userID, &request, 0)
			results <- result{got, err}
		}()
	}
	close(start)
	var successes, conflicts int
	for range 2 {
		got := <-results
		switch {
		case errors.Is(got.err, apperr.ErrConflict):
			conflicts++
		case got.err != nil:
			t.Fatal(got.err)
		default:
			successes++
			if got.submission.ScoreAwarded != 89 {
				t.Fatalf("赛事第一解当时题分为 %d，预期 89", got.submission.ScoreAwarded)
			}
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("并发提交成功 %d 次，冲突 %d 次", successes, conflicts)
	}

	otherRequest := request
	otherRequest.TeamID = &otherTeam.ID
	submission, err := subs.CreateSubmission(other, &otherRequest, 0)
	must(err)
	if submission.ScoreAwarded != 56 {
		t.Fatalf("赛事第二解当时题分为 %d，预期 56", submission.ScoreAwarded)
	}
	if _, err := subs.CreateSubmission(other, &request, 0); !errors.Is(err, apperr.ErrForbidden) {
		t.Fatalf("越过正式团队范围的提交应拒绝 %v", err)
	}

	failure := request
	failure.ProblemID = recoveryProblemID
	failure.Flag = strings.Repeat("A", 1025)
	if _, err := subs.CreateSubmission(captain, &failure, 0); err == nil {
		t.Fatal("预期提交写入因数据库字段长度限制失败")
	}
	board, err := contests.GetContestScoreboardFromDB(contestID, true, 20)
	must(err)
	if len(board) != 2 || board[0].Score != 56 || board[1].Score != 56 || board[0].SolvedCount != 1 || board[1].SolvedCount != 1 {
		t.Fatalf("已有解题主体均应为 56 分和 1 次解题 %+v", board)
	}

	var score, solves, correct int
	must(db.QueryRowContext(t.Context(), "SELECT score, solved_count FROM contest_scores WHERE contest_id=? AND team_id=?",
		contestID, team.ID).Scan(&score, &solves))
	must(db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM submissions WHERE contest_id=? AND team_id=? AND is_correct=1",
		contestID, team.ID).Scan(&correct))
	if score != 89 || solves != 1 || correct != 1 {
		t.Fatalf("同队提交和积分状态不一致 %d %d %d", score, solves, correct)
	}

	execute("UPDATE contests SET end_time = NOW() - INTERVAL 1 SECOND WHERE id = ?", contestID)
	records, hasMore, err := contests.ListContestHistory(t.Context(), member, false, false, 0, 6)
	must(err)
	wantRank := board[1].Rank
	if *board[0].TeamID == team.ID {
		wantRank = board[0].Rank
	}
	if len(records) != 1 || hasMore || !records[0].Team || records[0].Score != 56 || records[0].Rank != wantRank || records[0].ParticipantCount != 2 {
		t.Fatalf("队员的历史成绩应与赛事榜单一致: %+v", records)
	}
	teamRecords, _, err := contests.ListContestHistory(t.Context(), team.ID, true, false, 0, 6)
	must(err)
	if len(teamRecords) != 1 || teamRecords[0] != records[0] {
		t.Fatalf("队伍与参赛队员的履历不一致: %+v", teamRecords)
	}
	execute("UPDATE contests SET visibility = 'private' WHERE id = ?", contestID)
	records, _, err = contests.ListContestHistory(t.Context(), member, false, false, 0, 6)
	must(err)
	if len(records) != 0 {
		t.Fatalf("公开履历包含私有赛事: %+v", records)
	}
	records, _, err = contests.ListContestHistory(t.Context(), member, false, true, 0, 6)
	must(err)
	if len(records) != 1 {
		t.Fatalf("参赛队员未能读取自己的私有赛事记录: %+v", records)
	}

	fixedContest, fixedProblem := uuid.NewString(), uuid.NewString()
	execute("INSERT INTO contests (id, title) VALUES (?, 'Fixed score integration')", fixedContest)
	execute("INSERT INTO problems (id, title, category, difficulty) VALUES (?, 'Fixed score fixture', 'misc', 'easy')", fixedProblem)
	const fixedScore = 100
	points := fixedScore
	must(contests.AddChallengeToContest(fixedContest, fixedProblem, &models.ContestChallengeBindRequest{ContestScore: &points}))
	must(contests.JoinContest(fixedContest, captain, &team.ID))
	must(contests.JoinContest(fixedContest, other, &otherTeam.ID))

	fixed := models.CreateSubmissionRequest{ProblemID: fixedProblem, ContestID: &fixedContest, TeamID: &team.ID, IsCorrect: true}
	start = make(chan struct{})
	for _, actor := range []string{captain, member} {
		go func() {
			<-start
			saved, err := subs.CreateSubmission(actor, &fixed, 0)
			results <- result{saved, err}
		}()
	}
	close(start)
	successes, conflicts = 0, 0
	for range 2 {
		got := <-results
		if errors.Is(got.err, apperr.ErrConflict) {
			conflicts++
			continue
		}
		must(got.err)
		successes++
		if got.submission.ScoreAwarded != fixedScore || got.submission.UserID == nil ||
			(*got.submission.UserID != captain && *got.submission.UserID != member) {
			t.Fatalf("固定分值或操作者错误 %+v", got.submission)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("固定计分下同队成功 %d 次，冲突 %d 次", successes, conflicts)
	}
	otherFixed := fixed
	otherFixed.TeamID = &otherTeam.ID
	saved, err := subs.CreateSubmission(other, &otherFixed, 0)
	must(err)
	if saved.ScoreAwarded != fixedScore || saved.UserID == nil || *saved.UserID != other {
		t.Fatalf("另一队的固定分值或操作者错误 %+v", saved)
	}
	fixedBoard, err := contests.GetContestScoreboardFromDB(fixedContest, true, 20)
	must(err)
	if len(fixedBoard) != 2 || fixedBoard[0].Score != fixedScore || fixedBoard[1].Score != fixedScore {
		t.Fatalf("两队固定计分应各为 100 分 %+v", fixedBoard)
	}
}
