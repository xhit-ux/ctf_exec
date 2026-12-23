package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

// ContestRepository 赛事数据访问层。
type ContestRepository struct {
	db *sql.DB
}

func NewContestRepository(db *sql.DB) *ContestRepository {
	return &ContestRepository{db: db}
}

func (r *ContestRepository) CreateContest(req *models.CreateContestRequest, createdBy string) (*models.Contest, error) {
	if req.StartTime != nil && req.EndTime != nil && !req.EndTime.Truncate(time.Second).After(req.StartTime.Truncate(time.Second)) {
		return nil, apperr.New(apperr.ErrBadRequest, "结束时间必须晚于开始时间")
	}
	contestID := uuid.New().String()
	now := time.Now()
	scoringType := req.ScoringType
	if scoringType == "" {
		scoringType = "jeopardy"
	}
	visibility := strings.ToLower(strings.TrimSpace(req.Visibility))
	if visibility == "" {
		visibility = "public"
	}

	query := `
		INSERT INTO contests (
			id, title, description, cover_image, visibility, created_by, start_time, end_time, scoring_type, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`

	var createdByVal interface{}
	if strings.TrimSpace(createdBy) == "" {
		createdByVal = nil
	} else {
		createdByVal = strings.TrimSpace(createdBy)
	}

	_, err := r.db.Exec(
		query,
		contestID,
		req.Title,
		req.Description,
		req.CoverImage,
		visibility,
		createdByVal,
		req.StartTime,
		req.EndTime,
		scoringType,
		now,
		now,
	)
	if err != nil {
		return nil, fmt.Errorf("创建赛事失败: %w", err)
	}

	return r.GetContestByID(contestID)
}

func (r *ContestRepository) GetContestByID(contestID string) (*models.Contest, error) {
	contest := &models.Contest{}
	var cancelledAt sql.NullString
	query := `
		SELECT id, title, COALESCE(description, ''), COALESCE(cover_image, ''), visibility, created_by, start_time, end_time,
		       scoring_type, created_at, updated_at, CAST(cancelled_at AS CHAR), COALESCE(cancellation_reason, '')
		FROM contests
		WHERE id = ?
	`

	err := r.db.QueryRow(query, contestID).Scan(
		&contest.ID,
		&contest.Title,
		&contest.Description,
		&contest.CoverImage,
		&contest.Visibility,
		&contest.CreatedBy,
		&contest.StartTime,
		&contest.EndTime,
		&contest.ScoringType,
		&contest.CreatedAt,
		&contest.UpdatedAt,
		&cancelledAt,
		&contest.CancellationReason,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, apperr.New(apperr.ErrNotFound, "赛事不存在")
		}
		return nil, fmt.Errorf("查询赛事失败: %w", err)
	}

	return contest, readContestCancellation(contest, cancelledAt)
}

func (r *ContestRepository) GetServerTime() (string, error) {
	var current string
	if err := r.db.QueryRow(`SELECT DATE_FORMAT(UTC_TIMESTAMP(6), '%Y-%m-%dT%H:%i:%s.%fZ')`).Scan(&current); err != nil {
		return "", fmt.Errorf("读取服务器时间失败: %w", err)
	}
	return current, nil
}

func (r *ContestRepository) UpdateContest(ctx context.Context, contestID string, req *models.UpdateContestRequest, operatorID, ip string) error {
	if req.StartTime != nil && req.EndTime != nil && !req.EndTime.Truncate(time.Second).After(req.StartTime.Truncate(time.Second)) {
		return apperr.New(apperr.ErrBadRequest, "结束时间必须晚于开始时间")
	}
	existingRound, err := r.latestContestRound(ctx, contestID)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启赛事更新事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if existingRound == nil {
		if _, err := NewSiteConfigRepository(r.db).GetContestRulesForUpdate(tx); err != nil {
			return err
		}
	}
	schedule, err := lockContestScheduleTx(ctx, tx, contestID)
	if err != nil {
		return err
	}
	if err := validateContestScheduleUpdate(schedule, req); err != nil {
		return err
	}
	round, err := r.EnsureContestRoundTx(ctx, tx, contestID)
	if err != nil {
		return err
	}
	query := `
		UPDATE contests
		SET title = ?, description = ?, cover_image = ?, visibility = ?, start_time = ?, end_time = ?, scoring_type = ?, updated_at = NOW()
		WHERE id = ?
	`
	visibility := strings.ToLower(strings.TrimSpace(req.Visibility))
	if visibility == "" {
		visibility = "public"
	}

	_, err = tx.ExecContext(
		ctx,
		query,
		req.Title,
		req.Description,
		req.CoverImage,
		visibility,
		req.StartTime,
		req.EndTime,
		req.ScoringType,
		contestID,
	)
	if err != nil {
		return fmt.Errorf("更新赛事失败: %w", err)
	}

	if err := r.syncContestEndTimeTx(ctx, tx, round, contestID, operatorID, ip, schedule.endsAt, req.EndTime); err != nil {
		return err
	}

	return tx.Commit()
}

func validateContestScheduleUpdate(schedule *contestSchedule, req *models.UpdateContestRequest) error {
	if schedule.cancelled {
		return apperr.New(apperr.ErrConflict, "赛事已取消，无法修改赛事信息")
	}
	if schedule.endsAt != nil && !schedule.now.Before(*schedule.endsAt) {
		return apperr.New(apperr.ErrForbidden, "赛事已结束，无法修改赛事信息")
	}
	if schedule.startsAt == nil || schedule.now.Before(*schedule.startsAt) {
		return nil
	}
	if req.StartTime == nil || !req.StartTime.Truncate(time.Second).Equal(*schedule.startsAt) {
		return apperr.New(apperr.ErrForbidden, "赛事已开赛，无法修改开始时间")
	}
	if schedule.endsAt != nil && req.EndTime == nil {
		return apperr.New(apperr.ErrForbidden, "赛事已开赛，无法移除结束时间")
	}
	return nil
}

func (r *ContestRepository) syncContestEndTimeTx(ctx context.Context, tx *sql.Tx, round *ContestRound, contestID, operatorID, ip string, previousEnd, requestedEnd *time.Time) error {
	if previousEnd == nil || requestedEnd == nil || requestedEnd.Truncate(time.Second).Equal(*previousEnd) {
		return nil
	}
	updated, err := lockContestScheduleTx(ctx, tx, contestID)
	if err != nil {
		return err
	}
	if round != nil {
		if err := r.updateContestRoundEndTx(ctx, tx, round, *updated.endsAt, updated.now, operatorID); err != nil {
			return err
		}
	}
	return rescheduleContestPublication(ctx, tx, contestID, operatorID, ip, *previousEnd, *updated.endsAt)
}

func (r *ContestRepository) DeleteContest(ctx context.Context, contestID string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启赛事删除事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var lockedID string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM contests WHERE id = ? FOR UPDATE`, contestID).Scan(&lockedID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.New(apperr.ErrNotFound, "赛事不存在")
		}
		return fmt.Errorf("锁定待删除赛事失败: %w", err)
	}
	var hasHistory bool
	if err := tx.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM contest_participants WHERE contest_id = ?) OR
		EXISTS(SELECT 1 FROM submissions WHERE contest_id = ?) OR
		EXISTS(SELECT 1 FROM contest_scores WHERE contest_id = ?) OR
		EXISTS(SELECT 1 FROM contest_challenge_archive WHERE contest_id = ? AND source_type <> 'legacy') OR
		EXISTS(SELECT 1 FROM contests WHERE id = ? AND cancelled_at IS NOT NULL)`,
		contestID, contestID, contestID, contestID, contestID).Scan(&hasHistory); err != nil {
		return fmt.Errorf("检查赛事历史失败: %w", err)
	}
	if hasHistory {
		return apperr.New(apperr.ErrConflict, "赛事已有题目、报名、提交或成绩记录，无法删除")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM contests WHERE id = ?`, contestID); err != nil {
		return fmt.Errorf("删除赛事失败: %w", err)
	}
	return tx.Commit()
}

// AddChallengeToContest 编排题目入赛事，写入 contest_challenges 全部 5 个计分字段。
func (r *ContestRepository) AddChallengeToContest(contestID, challengeID string, req *models.ContestChallengeBindRequest) error {
	scoring, err := contestChallengeBindingScore(req)
	if err != nil {
		return err
	}
	return saveContestChallenge(r.db.Exec, contestID, challengeID, scoring)
}

func contestChallengeBindingScore(req *models.ContestChallengeBindRequest) (models.ContestChallenge, error) {
	if req == nil {
		return models.ContestChallenge{}, apperr.New(apperr.ErrBadRequest, "绑定参数为空")
	}
	scoring := models.ContestChallenge{ContestScore: 500, IsDynamicScore: req.IsDynamicScore}
	if req.ContestScore != nil {
		scoring.ContestScore = *req.ContestScore
	}
	if scoring.ContestScore <= 0 || (!req.IsDynamicScore && req.ContestScore == nil) {
		return models.ContestChallenge{}, apperr.New(apperr.ErrBadRequest, "contest_score 必须大于 0，固定计分时必填")
	}
	if req.SortOrder != nil {
		scoring.SortOrder = *req.SortOrder
	}
	if req.IsDynamicScore {
		if err := validateDynamicContestScores(req.InitialScore, req.MinScore, req.DecayConstant); err != nil {
			return models.ContestChallenge{}, err
		}
		scoring.InitialScore, scoring.MinScore, scoring.DecayConstant = req.InitialScore, req.MinScore, req.DecayConstant
	}
	return scoring, nil
}

func saveContestChallenge(exec func(string, ...any) (sql.Result, error), contestID, challengeID string, scoring models.ContestChallenge) error {
	query := `
		INSERT INTO contest_challenges (
			contest_id, challenge_id,
			contest_score, is_dynamic_score, initial_score, min_score, decay_constant,
			sort_order
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			contest_score    = VALUES(contest_score),
			is_dynamic_score = VALUES(is_dynamic_score),
			initial_score    = VALUES(initial_score),
			min_score        = VALUES(min_score),
			decay_constant   = VALUES(decay_constant),
			sort_order       = VALUES(sort_order)
	`

	if _, err := exec(query, contestID, challengeID, scoring.ContestScore, scoring.IsDynamicScore,
		scoring.InitialScore, scoring.MinScore, scoring.DecayConstant, scoring.SortOrder); err != nil {
		var mysqlErr *mysql.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == 1452 {
			return apperr.New(apperr.ErrNotFound, "赛事或题目不存在")
		}
		return fmt.Errorf("添加赛事题目失败: %w", err)
	}

	return nil
}

// UpdateContestChallenge 更新已绑定的赛事题目计分配置。
func (r *ContestRepository) UpdateContestChallenge(contestID, challengeID string, req *models.UpdateContestChallengeRequest) error {
	if req == nil {
		return apperr.New(apperr.ErrBadRequest, "更新参数为空")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("开启赛事题目计分更新失败: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var cancelled, activePlacement bool
	var startAt sql.NullTime
	if err := tx.QueryRow(`SELECT c.cancelled_at IS NOT NULL, c.start_time, EXISTS(
		SELECT 1 FROM contest_challenge_archive archive WHERE archive.contest_id=c.id AND archive.active_problem_id=?
	) FROM contests c WHERE c.id=? FOR UPDATE`, challengeID, contestID).Scan(&cancelled, &startAt, &activePlacement); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.New(apperr.ErrNotFound, "赛事不存在")
		}
		return err
	}
	if cancelled {
		return apperr.New(apperr.ErrConflict, "赛事已取消，无法修改题目计分")
	}
	if activePlacement && startAt.Valid {
		now, err := contestPublicationClock(context.Background(), tx)
		if err != nil {
			return err
		}
		if !now.Before(startAt.Time) {
			return apperr.New(apperr.ErrConflict, "赛事已开始，无法修改题目计分")
		}
	}
	current, err := readContestChallengeScoringConfig(contestID, challengeID, tx.QueryRow(contestChallengeScoringQuery+" FOR UPDATE", contestID, challengeID))
	if err != nil {
		return err
	}
	if req.ContestScore != nil {
		current.ContestScore = *req.ContestScore
	}
	if req.IsDynamicScore != nil {
		current.IsDynamicScore = *req.IsDynamicScore
	}
	if req.InitialScore != nil {
		current.InitialScore = req.InitialScore
	}
	if req.MinScore != nil {
		current.MinScore = req.MinScore
	}
	if req.DecayConstant != nil {
		current.DecayConstant = req.DecayConstant
	}
	if req.SortOrder != nil {
		current.SortOrder = *req.SortOrder
	}
	if current.ContestScore <= 0 {
		return apperr.New(apperr.ErrBadRequest, "contest_score 必须大于 0")
	}
	if current.IsDynamicScore {
		if err := validateDynamicContestScores(current.InitialScore, current.MinScore, current.DecayConstant); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`
		UPDATE contest_challenges
		SET contest_score = ?, is_dynamic_score = ?, initial_score = ?, min_score = ?, decay_constant = ?, sort_order = ?
		WHERE contest_id = ? AND challenge_id = ?
	`, current.ContestScore, current.IsDynamicScore, current.InitialScore, current.MinScore, current.DecayConstant, current.SortOrder, contestID, challengeID)
	if err != nil {
		return fmt.Errorf("更新赛事题目计分失败: %w", err)
	}
	return tx.Commit()
}

func validateDynamicContestScores(initial, minimum, decay *int) error {
	if initial == nil || minimum == nil || decay == nil {
		return apperr.New(apperr.ErrBadRequest, "启用动态计分需提供初始分、最低分和衰减系数")
	}
	if *initial <= 0 || *minimum < 0 || *minimum >= *initial || *decay <= 0 {
		return apperr.New(apperr.ErrBadRequest, "初始分与衰减系数必须大于 0，最低分必须大于或等于 0 且小于初始分")
	}
	return nil
}

func (r *ContestRepository) RemoveChallengeFromContest(ctx context.Context, contestID, challengeID string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启赛题移除事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var startAt sql.NullTime
	var cancelled bool
	if err := tx.QueryRowContext(ctx, `SELECT start_time, cancelled_at IS NOT NULL FROM contests WHERE id=? FOR UPDATE`, contestID).Scan(&startAt, &cancelled); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.New(apperr.ErrNotFound, "赛事不存在")
		}
		return err
	}
	if cancelled {
		return apperr.New(apperr.ErrConflict, "赛事已取消，无法移除赛题")
	}
	var lockedID string
	if err := tx.QueryRowContext(ctx, `SELECT challenge_id FROM contest_challenges
		WHERE contest_id = ? AND challenge_id = ? FOR UPDATE`, contestID, challengeID).Scan(&lockedID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.New(apperr.ErrNotFound, "赛事题目关联不存在")
		}
		return fmt.Errorf("锁定待移除赛题失败: %w", err)
	}
	var solved bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM submissions
		WHERE contest_id = ? AND problem_id = ? AND is_correct = 1)`, contestID, challengeID).Scan(&solved); err != nil {
		return fmt.Errorf("检查赛题解题记录失败: %w", err)
	}
	if solved {
		return apperr.New(apperr.ErrConflict, "赛题已有正确提交，无法移除")
	}
	var reused bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM contest_challenge_archive
		WHERE contest_id=? AND active_problem_id=? AND source_type='platform')`, contestID, challengeID).Scan(&reused); err != nil {
		return err
	}
	if reused {
		now, err := contestPublicationClock(ctx, tx)
		if err != nil {
			return err
		}
		if startAt.Valid && !now.Before(startAt.Time) {
			return apperr.New(apperr.ErrConflict, "赛事已开始，无法移除复用题")
		}
		if err := restoreReusedProblem(ctx, tx, contestID, challengeID, "removed"); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM contest_challenges WHERE contest_id = ? AND challenge_id = ?`, contestID, challengeID); err != nil {
		return fmt.Errorf("移除赛事题目失败: %w", err)
	}
	return tx.Commit()
}

// ListContestChallengesForUser 返回赛事题目（user 视角）。
// current_score 由 service 层根据 solve_count + 动态参数计算并覆盖。
func (r *ContestRepository) ListContestChallengesForUser(contestID, userID string) ([]*models.ContestChallengeView, error) {
	return r.listContestChallengesForUser(contestID, userID, "")
}

func (r *ContestRepository) listContestChallengesForUser(contestID, userID, problemID string) ([]*models.ContestChallengeView, error) {
	query := `WITH solves AS (` + approvedContestSolvesQuery + `)
		SELECT p.id, p.title, p.category, p.difficulty,
		       cc.contest_score, cc.is_dynamic_score, cc.initial_score, cc.min_score, cc.decay_constant,
		       cc.sort_order,
		       (
		           SELECT COUNT(*) FROM solves WHERE solves.problem_id = p.id
		       ) AS solve_count,
		       (
		           SELECT COUNT(1)
		           FROM submissions s3
		           WHERE s3.problem_id = p.id AND s3.contest_id = cc.contest_id
		             AND s3.is_correct = 1
		             AND ((viewer.team_id IS NOT NULL AND s3.team_id = viewer.team_id)
		               OR (viewer.user_id IS NOT NULL AND s3.team_id IS NULL AND s3.user_id = viewer.user_id))
		       ) AS my_solve
		FROM contest_challenges cc
		JOIN problems p ON p.id = cc.challenge_id
		LEFT JOIN contest_roster_members roster ON roster.contest_id = cc.contest_id AND roster.user_id = ?
		LEFT JOIN contest_participants viewer ON viewer.id = roster.participant_id AND viewer.status = 'approved'
		WHERE cc.contest_id = ? AND p.status = 'ready' AND (? = '' OR p.id = ?)
		ORDER BY cc.sort_order ASC, p.id ASC
	`

	rows, err := r.db.Query(query, contestID, userID, contestID, problemID, problemID)
	if err != nil {
		return nil, fmt.Errorf("查询赛事题目失败: %w", err)
	}
	defer func() { _ = rows.Close() }()

	list := make([]*models.ContestChallengeView, 0)
	for rows.Next() {
		item := &models.ContestChallengeView{}
		var initial, minScore, decay sql.NullInt64
		var mySolve int
		var problemIDVal sql.NullString
		if err := rows.Scan(
			&problemIDVal,
			&item.Title,
			&item.Category,
			&item.Difficulty,
			&item.ContestScore,
			&item.IsDynamicScore,
			&initial,
			&minScore,
			&decay,
			&item.SortOrder,
			&item.SolveCount,
			&mySolve,
		); err != nil {
			return nil, fmt.Errorf("扫描赛事题目失败: %w", err)
		}
		if problemIDVal.Valid {
			item.ProblemID = problemIDVal.String
		}
		item.ID = item.ProblemID
		item.CurrentScore = item.ContestScore
		if initial.Valid {
			v := int(initial.Int64)
			item.InitialScore = &v
		}
		if minScore.Valid {
			v := int(minScore.Int64)
			item.MinScore = &v
		}
		if decay.Valid {
			v := int(decay.Int64)
			item.DecayConstant = &v
		}
		item.IsSolved = mySolve > 0
		list = append(list, item)
	}

	return list, rows.Err()
}

// IsProblemInContest 校验题目是否编排在赛事中。
func (r *ContestRepository) IsProblemInContest(contestID string, problemID string) (bool, error) {
	var cnt int
	err := r.db.QueryRow(`SELECT COUNT(1) FROM contest_challenges WHERE contest_id = ? AND challenge_id = ?`, contestID, problemID).Scan(&cnt)
	if err != nil {
		return false, fmt.Errorf("校验赛事题目归属失败: %w", err)
	}
	return cnt > 0, nil
}

const contestChallengeScoringQuery = `
	SELECT contest_score, is_dynamic_score, initial_score, min_score, decay_constant, sort_order
	FROM contest_challenges
	WHERE contest_id = ? AND challenge_id = ?
`

func readContestChallengeScoringConfig(contestID, problemID string, row *sql.Row) (*models.ContestChallenge, error) {
	cc := &models.ContestChallenge{
		ContestID: contestID,
		ProblemID: problemID,
	}
	var initial, minScore, decay sql.NullInt64
	err := row.Scan(
		&cc.ContestScore,
		&cc.IsDynamicScore,
		&initial,
		&minScore,
		&decay,
		&cc.SortOrder,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, apperr.New(apperr.ErrNotFound, "赛事题目不存在")
		}
		return nil, fmt.Errorf("获取赛事题目分值配置失败: %w", err)
	}
	if initial.Valid {
		v := int(initial.Int64)
		cc.InitialScore = &v
	}
	if minScore.Valid {
		v := int(minScore.Int64)
		cc.MinScore = &v
	}
	if decay.Valid {
		v := int(decay.Int64)
		cc.DecayConstant = &v
	}
	return cc, nil
}

// 赛事成绩以已批准的参赛主体为准，团队提交使用提交时记录的团队。
const approvedContestSolvesQuery = `
	SELECT cp.id AS participant_id, s.problem_id, MIN(s.created_at) AS solved_at
	FROM submissions s
	JOIN contest_challenges cc ON cc.contest_id = s.contest_id AND cc.challenge_id = s.problem_id
	JOIN contest_participants cp ON cp.contest_id = s.contest_id AND cp.status = 'approved'
		AND (cp.team_id = s.team_id OR (s.team_id IS NULL AND cp.team_id IS NULL AND cp.user_id = s.user_id))
	WHERE s.contest_id = ? AND s.is_correct = 1
	GROUP BY cp.id, s.problem_id
`

const contestSolveCountQuery = `WITH solves AS (` + approvedContestSolvesQuery + `)
	SELECT COUNT(*) FROM solves WHERE problem_id = ?`

func readContestSolveCount(row *sql.Row) (int, error) {
	var cnt int
	if err := row.Scan(&cnt); err != nil {
		return 0, fmt.Errorf("统计赛事解题数失败: %w", err)
	}
	return cnt, nil
}

// EnsureContestUserScore 初始化个人赛分数行。
func (r *ContestRepository) EnsureContestUserScore(contestID, userID string) error {
	query := `
		INSERT INTO contest_scores (id, contest_id, user_id, score, solved_count, updated_at)
		VALUES (?, ?, ?, 0, 0, NOW())
		ON DUPLICATE KEY UPDATE updated_at = NOW()
	`
	_, err := r.db.Exec(query, uuid.New().String(), contestID, userID)
	if err != nil {
		return fmt.Errorf("初始化赛事个人分数失败: %w", err)
	}
	return nil
}

// EnsureContestTeamScore 初始化团队赛分数行。
func (r *ContestRepository) EnsureContestTeamScore(contestID, teamID string) error {
	query := `
		INSERT INTO contest_scores (id, contest_id, team_id, score, solved_count, updated_at)
		VALUES (?, ?, ?, 0, 0, NOW())
		ON DUPLICATE KEY UPDATE updated_at = NOW()
	`
	_, err := r.db.Exec(query, uuid.New().String(), contestID, teamID)
	if err != nil {
		return fmt.Errorf("初始化赛事团队分数失败: %w", err)
	}
	return nil
}

// GetContestScoreboardFromDB 按当前题分汇总所有正式参赛主体的有效解题。
func (r *ContestRepository) GetContestScoreboardFromDB(contestID string, teamBoard bool, limit int) ([]*models.ContestScoreboardEntry, error) {
	query := `WITH solves AS (` + approvedContestSolvesQuery + `),
		counted_solves AS (
			SELECT participant_id, problem_id, solved_at, COUNT(*) OVER (PARTITION BY problem_id) AS solve_count
			FROM solves
		)
		SELECT cp.id, cp.user_id, cp.team_id, u.username, u.display_name, t.name,
		       sc.problem_id, sc.solved_at, sc.solve_count,
		       cc.contest_score, cc.is_dynamic_score, cc.initial_score, cc.min_score, cc.decay_constant
		FROM contest_participants cp
		LEFT JOIN users u ON u.id = cp.user_id
		LEFT JOIN teams t ON t.id = cp.team_id
		LEFT JOIN counted_solves sc ON sc.participant_id = cp.id
		LEFT JOIN contest_challenges cc ON cc.contest_id = cp.contest_id AND cc.challenge_id = sc.problem_id
		WHERE cp.contest_id = ? AND cp.status = 'approved'
		  AND (cp.team_id IS NOT NULL) = ? AND (cp.team_id IS NOT NULL OR cp.user_id IS NOT NULL)
		ORDER BY cp.registered_at, COALESCE(cp.team_id, cp.user_id)
	`
	rows, err := r.db.Query(query, contestID, contestID, teamBoard)
	if err != nil {
		return nil, fmt.Errorf("查询赛事榜单失败: %w", err)
	}
	defer func() { _ = rows.Close() }()

	result := make([]*models.ContestScoreboardEntry, 0)
	entries := make(map[string]*models.ContestScoreboardEntry)
	pointsByProblem := make(map[string]int)
	for rows.Next() {
		var participantID string
		var problemID *string
		var solvedAt *time.Time
		var solveCount, contestScore *int
		var isDynamic *bool
		var cfg models.ContestChallenge
		var participant models.ContestScoreboardEntry
		if err := rows.Scan(
			&participantID, &participant.UserID, &participant.TeamID, &participant.Username, &participant.DisplayName,
			&participant.Name, &problemID, &solvedAt, &solveCount, &contestScore, &isDynamic,
			&cfg.InitialScore, &cfg.MinScore, &cfg.DecayConstant,
		); err != nil {
			return nil, fmt.Errorf("扫描赛事榜单失败: %w", err)
		}
		entry := entries[participantID]
		if entry == nil {
			entry = &participant
			entries[participantID] = entry
			result = append(result, entry)
		}
		if problemID == nil {
			continue
		}
		points, ok := pointsByProblem[*problemID]
		if !ok {
			cfg.ContestScore, cfg.IsDynamicScore = *contestScore, *isDynamic
			points = cfg.ScoreForSolveCount(*solveCount)
			pointsByProblem[*problemID] = points
		}
		entry.Score += points
		entry.SolvedCount++
		if entry.LastSolveTime == nil || solvedAt.After(*entry.LastSolveTime) {
			entry.LastSolveTime = solvedAt
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("读取赛事榜单失败: %w", err)
	}
	sort.SliceStable(result, func(i, j int) bool {
		left, right := result[i], result[j]
		if left.Score != right.Score {
			return left.Score > right.Score
		}
		return left.LastSolveTime != nil && (right.LastSolveTime == nil || left.LastSolveTime.Before(*right.LastSolveTime))
	})
	if limit > 0 && len(result) > limit {
		result = result[:limit]
	}
	for i, entry := range result {
		entry.Rank = i + 1
	}
	return result, nil
}

// ListAdminContests 管理端分页查询赛事列表。
func (r *ContestRepository) ListAdminContests(offset, limit int, keyword, visibility string) ([]*models.Contest, int, error) {
	filters := make([]string, 0, 2)
	args := make([]interface{}, 0, 4)

	if strings.TrimSpace(keyword) != "" {
		filters = append(filters, "(c.title LIKE ? OR c.description LIKE ?)")
		kw := "%" + strings.TrimSpace(keyword) + "%"
		args = append(args, kw, kw)
	}
	if strings.TrimSpace(visibility) != "" {
		filters = append(filters, "c.visibility = ?")
		args = append(args, strings.ToLower(strings.TrimSpace(visibility)))
	}

	whereSQL := ""
	if len(filters) > 0 {
		whereSQL = " WHERE " + strings.Join(filters, " AND ")
	}

	countQuery := "SELECT COUNT(1) FROM contests c" + whereSQL
	var total int
	if err := r.db.QueryRow(countQuery, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("统计赛事总数失败: %w", err)
	}

	query := `
		SELECT c.id, c.title, COALESCE(c.description, ''), COALESCE(c.cover_image, ''), c.visibility,
		       c.created_by, c.start_time, c.end_time, c.scoring_type, c.created_at, c.updated_at,
		       CAST(c.cancelled_at AS CHAR), COALESCE(c.cancellation_reason, '')
		FROM contests c
	` + whereSQL + `
		ORDER BY c.created_at DESC
		LIMIT ? OFFSET ?
	`

	listArgs := make([]interface{}, 0, len(args)+2)
	listArgs = append(listArgs, args...)
	listArgs = append(listArgs, limit, offset)

	rows, err := r.db.Query(query, listArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("查询赛事列表失败: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]*models.Contest, 0, limit)
	for rows.Next() {
		item := &models.Contest{}
		var cancelledAt sql.NullString
		if err := rows.Scan(
			&item.ID,
			&item.Title,
			&item.Description,
			&item.CoverImage,
			&item.Visibility,
			&item.CreatedBy,
			&item.StartTime,
			&item.EndTime,
			&item.ScoringType,
			&item.CreatedAt,
			&item.UpdatedAt,
			&cancelledAt,
			&item.CancellationReason,
		); err != nil {
			return nil, 0, fmt.Errorf("扫描赛事数据失败: %w", err)
		}
		if err := readContestCancellation(item, cancelledAt); err != nil {
			return nil, 0, err
		}
		items = append(items, item)
	}

	return items, total, nil
}

// IsUserContestParticipant 校验用户是否已报名指定赛事（包含团队报名）。
func (r *ContestRepository) IsUserContestParticipant(contestID, userID string) (bool, error) {
	scope, err := r.GetApprovedContestScope(contestID, userID)
	return scope != nil, err
}

// ListContestParticipants 查询赛事参赛者列表。
func (r *ContestRepository) ListContestParticipants(contestID string, includeUnapproved bool, offset, limit int) ([]*models.ContestParticipantItem, int, error) {
	countQuery := `
		SELECT COUNT(1)
		FROM contest_participants cp
		WHERE cp.contest_id = ? AND (? OR cp.status = 'approved')
	`
	var total int
	if err := r.db.QueryRow(countQuery, contestID, includeUnapproved).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("统计参赛者失败: %w", err)
	}

	query := `
		SELECT cp.id, cp.contest_id, cp.user_id, cp.team_id, cp.status, cp.registered_at,
		       u.username, u.display_name, t.name
		FROM contest_participants cp
		LEFT JOIN users u ON cp.user_id = u.id
		LEFT JOIN teams t ON cp.team_id = t.id
		WHERE cp.contest_id = ? AND (? OR cp.status = 'approved')
		ORDER BY cp.registered_at DESC, cp.id DESC
		LIMIT ? OFFSET ?
	`

	rows, err := r.db.Query(query, contestID, includeUnapproved, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("查询参赛者列表失败: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]*models.ContestParticipantItem, 0, limit)
	for rows.Next() {
		item := &models.ContestParticipantItem{}
		var userID sql.NullString
		var teamID sql.NullString
		var username sql.NullString
		var displayName sql.NullString
		var teamName sql.NullString
		if err := rows.Scan(
			&item.ID,
			&item.ContestID,
			&userID,
			&teamID,
			&item.Status,
			&item.RegisteredAt,
			&username,
			&displayName,
			&teamName,
		); err != nil {
			return nil, 0, fmt.Errorf("扫描参赛者失败: %w", err)
		}

		if userID.Valid {
			v := userID.String
			item.UserID = &v
		}
		if teamID.Valid {
			v := teamID.String
			item.TeamID = &v
		}
		if username.Valid {
			v := username.String
			item.Username = &v
		}
		if displayName.Valid {
			v := displayName.String
			item.DisplayName = &v
		}
		if teamName.Valid {
			v := teamName.String
			item.TeamName = &v
		}

		items = append(items, item)
	}

	return items, total, nil
}

// ListContestMySubmissions 查询正式参赛主体在指定赛事中的提交记录。
func (r *ContestRepository) ListContestMySubmissions(contestID, userID, result string, offset, limit int) ([]*models.ContestSubmissionItem, int, error) {
	where := `
		WHERE s.contest_id = ?
		AND EXISTS (
			SELECT 1 FROM contest_roster_members roster
			JOIN contest_participants cp ON cp.id = roster.participant_id AND cp.contest_id = roster.contest_id
			WHERE roster.contest_id = s.contest_id AND roster.user_id = ? AND cp.status = 'approved'
			AND (cp.team_id = s.team_id OR (s.team_id IS NULL AND cp.user_id = s.user_id))
		)
	`
	args := []any{contestID, userID}
	if result != "" {
		where += " AND s.is_correct = ?"
		args = append(args, result == "correct")
	}
	var total int
	if err := r.db.QueryRow("SELECT COUNT(1) FROM submissions s"+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("统计赛事提交失败: %w", err)
	}

	query := `
		SELECT s.id, s.user_id, s.team_id, s.problem_id, s.contest_id, s.is_correct, s.score_awarded,
		       CASE WHEN s.user_id = ? THEN s.ip_address END, s.created_at,
		       u.username, u.display_name, t.name, p.title
		FROM submissions s
		LEFT JOIN users u ON s.user_id = u.id
		LEFT JOIN teams t ON s.team_id = t.id
		LEFT JOIN problems p ON s.problem_id = p.id
	` + where + `
		ORDER BY s.created_at DESC, s.id DESC
		LIMIT ? OFFSET ?
	`

	queryArgs := append([]any{userID}, args...)
	rows, err := r.db.Query(query, append(queryArgs, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("查询赛事提交失败: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]*models.ContestSubmissionItem, 0, limit)
	for rows.Next() {
		item := &models.ContestSubmissionItem{}
		var userIDVal sql.NullString
		var teamID sql.NullString
		var problemIDVal sql.NullString
		var contestIDVal sql.NullString
		var ipAddress sql.NullString
		var username sql.NullString
		var displayName sql.NullString
		var teamName sql.NullString
		var problemTitle sql.NullString

		if err := rows.Scan(
			&item.ID,
			&userIDVal,
			&teamID,
			&problemIDVal,
			&contestIDVal,
			&item.IsCorrect,
			&item.ScoreAwarded,
			&ipAddress,
			&item.CreatedAt,
			&username,
			&displayName,
			&teamName,
			&problemTitle,
		); err != nil {
			return nil, 0, fmt.Errorf("扫描赛事提交失败: %w", err)
		}

		if problemIDVal.Valid {
			item.ProblemID = problemIDVal.String
		}
		if userIDVal.Valid {
			v := userIDVal.String
			item.UserID = &v
		}
		if teamID.Valid {
			v := teamID.String
			item.TeamID = &v
		}
		if contestIDVal.Valid {
			v := contestIDVal.String
			item.ContestID = &v
		}
		if ipAddress.Valid {
			v := ipAddress.String
			item.IPAddress = &v
		}
		if username.Valid {
			v := username.String
			item.Username = &v
		}
		if displayName.Valid {
			v := displayName.String
			item.DisplayName = &v
		}
		if teamName.Valid {
			v := teamName.String
			item.TeamName = &v
		}
		if problemTitle.Valid {
			v := problemTitle.String
			item.ProblemTitle = &v
		}

		items = append(items, item)
	}

	return items, total, rows.Err()
}

type ContestSubmissionFilter struct {
	UserID    string
	TeamID    string
	ProblemID string
	Result    string
	IncludeIP bool
}

// ListContestSubmissions 查询赛事提交审计记录。
func (r *ContestRepository) ListContestSubmissions(contestID string, offset, limit int, filter ContestSubmissionFilter) ([]*models.ContestSubmissionItem, int, error) {
	filters := []string{"s.contest_id = ?"}
	args := []interface{}{contestID}

	if filter.UserID != "" {
		filters = append(filters, "s.user_id = ?")
		args = append(args, filter.UserID)
	}
	if filter.TeamID != "" {
		filters = append(filters, "s.team_id = ?")
		args = append(args, filter.TeamID)
	}
	if filter.ProblemID != "" {
		filters = append(filters, "s.problem_id = ?")
		args = append(args, filter.ProblemID)
	}
	if filter.Result == "correct" {
		filters = append(filters, "s.is_correct = 1")
	}
	if filter.Result == "wrong" {
		filters = append(filters, "s.is_correct = 0")
	}

	whereSQL := " WHERE " + strings.Join(filters, " AND ")

	countQuery := `SELECT COUNT(1) FROM submissions s` + whereSQL
	var total int
	if err := r.db.QueryRow(countQuery, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("统计赛事提交审计失败: %w", err)
	}

	query := `
		SELECT s.id, s.user_id, s.team_id, s.problem_id, s.contest_id, s.is_correct, s.score_awarded,
		       CASE WHEN ? THEN s.ip_address END, s.created_at,
		       u.username, u.display_name, t.name, p.title
		FROM submissions s
		LEFT JOIN users u ON s.user_id = u.id
		LEFT JOIN teams t ON s.team_id = t.id
		LEFT JOIN problems p ON s.problem_id = p.id
	` + whereSQL + `
		ORDER BY s.created_at DESC, s.id DESC
		LIMIT ? OFFSET ?
	`

	queryArgs := make([]interface{}, 0, len(args)+3)
	queryArgs = append(queryArgs, filter.IncludeIP)
	queryArgs = append(queryArgs, args...)
	queryArgs = append(queryArgs, limit, offset)

	rows, err := r.db.Query(query, queryArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("查询赛事提交审计失败: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]*models.ContestSubmissionItem, 0, limit)
	for rows.Next() {
		item := &models.ContestSubmissionItem{}
		var userIDVal sql.NullString
		var teamID sql.NullString
		var problemIDVal sql.NullString
		var contestIDVal sql.NullString
		var ipAddress sql.NullString
		var username sql.NullString
		var displayName sql.NullString
		var teamName sql.NullString
		var problemTitle sql.NullString

		if err := rows.Scan(
			&item.ID,
			&userIDVal,
			&teamID,
			&problemIDVal,
			&contestIDVal,
			&item.IsCorrect,
			&item.ScoreAwarded,
			&ipAddress,
			&item.CreatedAt,
			&username,
			&displayName,
			&teamName,
			&problemTitle,
		); err != nil {
			return nil, 0, fmt.Errorf("扫描赛事提交审计失败: %w", err)
		}

		if problemIDVal.Valid {
			item.ProblemID = problemIDVal.String
		}
		if userIDVal.Valid {
			v := userIDVal.String
			item.UserID = &v
		}
		if teamID.Valid {
			v := teamID.String
			item.TeamID = &v
		}
		if contestIDVal.Valid {
			v := contestIDVal.String
			item.ContestID = &v
		}
		if ipAddress.Valid {
			v := ipAddress.String
			item.IPAddress = &v
		}
		if username.Valid {
			v := username.String
			item.Username = &v
		}
		if displayName.Valid {
			v := displayName.String
			item.DisplayName = &v
		}
		if teamName.Valid {
			v := teamName.String
			item.TeamName = &v
		}
		if problemTitle.Valid {
			v := problemTitle.String
			item.ProblemTitle = &v
		}

		items = append(items, item)
	}

	return items, total, rows.Err()
}
