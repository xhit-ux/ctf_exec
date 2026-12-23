package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/google/uuid"
)

type platformProblemBinding struct {
	title, status, problemType                string
	platformScore                             int
	sourceID, scope, placedContest, versionID sql.NullString
	contentLocked                             bool
}

func (r *ContestRepository) BindPlatformProblem(ctx context.Context, contestID, problemID string, req *models.ContestChallengeBindRequest) error {
	scoring, err := contestChallengeBindingScore(req)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var startAt, endAt sql.NullTime
	var cancelled bool
	if err := tx.QueryRowContext(ctx, `SELECT start_time, end_time, cancelled_at IS NOT NULL FROM contests WHERE id=? FOR UPDATE`, contestID).
		Scan(&startAt, &endAt, &cancelled); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.New(apperr.ErrNotFound, "赛事不存在")
		}
		return err
	}
	if cancelled {
		return apperr.New(apperr.ErrConflict, "赛事已取消，无法选择平台题目")
	}

	problem, err := lockPlatformProblemForBinding(ctx, tx, problemID)
	if err != nil {
		return err
	}
	if problem.scope.String == "contest" {
		return checkExistingPlatformProblemBinding(ctx, tx, contestID, problemID, problem.placedContest.String, scoring)
	}
	if err := validatePlatformProblemBinding(ctx, tx, problemID, problem, startAt, endAt); err != nil {
		return err
	}
	if err := savePlatformProblemBinding(ctx, tx, contestID, problemID, problem, scoring); err != nil {
		return err
	}
	return tx.Commit()
}

func lockPlatformProblemForBinding(ctx context.Context, tx *sql.Tx, problemID string) (platformProblemBinding, error) {
	var problem platformProblemBinding
	err := tx.QueryRowContext(ctx, `SELECT p.title, p.status, p.type, p.platform_score, p.source_problem_id,
		placement.scope, placement.contest_id, placement.problem_version_id, COALESCE(placement.content_locked, FALSE)
		FROM problems p LEFT JOIN problem_placements placement ON placement.problem_id=p.id WHERE p.id=? FOR UPDATE`, problemID).Scan(
		&problem.title, &problem.status, &problem.problemType, &problem.platformScore, &problem.sourceID,
		&problem.scope, &problem.placedContest, &problem.versionID, &problem.contentLocked)
	if errors.Is(err, sql.ErrNoRows) {
		return problem, apperr.New(apperr.ErrNotFound, "题目不存在")
	}
	return problem, err
}

func checkExistingPlatformProblemBinding(ctx context.Context, tx *sql.Tx, contestID, problemID, placedContest string, scoring models.ContestChallenge) error {
	var bound bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM contest_challenge_archive
		WHERE contest_id=? AND active_problem_id=? AND source_type='platform')`, contestID, problemID).Scan(&bound); err != nil {
		return err
	}
	if placedContest != contestID || !bound {
		return apperr.New(apperr.ErrConflict, "题目已被赛事占用")
	}
	current, err := readContestChallengeScoringConfig(contestID, problemID,
		tx.QueryRowContext(ctx, contestChallengeScoringQuery+" FOR UPDATE", contestID, problemID))
	if err != nil {
		return err
	}
	if current.ContestScore == scoring.ContestScore && current.IsDynamicScore == scoring.IsDynamicScore &&
		current.SortOrder == scoring.SortOrder && (!scoring.IsDynamicScore ||
		(*current.InitialScore == *scoring.InitialScore && *current.MinScore == *scoring.MinScore &&
			*current.DecayConstant == *scoring.DecayConstant)) {
		return nil
	}
	return apperr.New(apperr.ErrConflict, "题目已加入本场赛事，请通过计分配置修改分值或排序")
}

func validatePlatformProblemBinding(ctx context.Context, tx *sql.Tx, problemID string, problem platformProblemBinding, startAt, endAt sql.NullTime) error {
	if problem.status != "ready" || problem.sourceID.Valid {
		return apperr.New(apperr.ErrConflict, "只能选择已发布且可用的平台题目")
	}
	now, err := contestPublicationClock(ctx, tx)
	if err != nil {
		return err
	}
	if !startAt.Valid || !now.Before(startAt.Time) || (endAt.Valid && !now.Before(endAt.Time)) {
		return apperr.New(apperr.ErrConflict, "只能在已设置开赛时间且尚未开始的赛事中选择平台题目")
	}
	if err := requireNoLiveLegacyProblemBinding(ctx, tx, problemID, now); err != nil {
		return err
	}
	if problem.problemType != "static" {
		var buildStatus string
		err := tx.QueryRowContext(ctx, `SELECT status FROM image_build_tasks WHERE problem_id=?
			ORDER BY started_at DESC, id DESC LIMIT 1 FOR UPDATE`, problemID).Scan(&buildStatus)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if buildStatus != "success" {
			return apperr.New(apperr.ErrConflict, "题目的容器镜像尚未完成构建")
		}
	}
	return nil
}

func savePlatformProblemBinding(ctx context.Context, tx *sql.Tx, contestID, problemID string, problem platformProblemBinding, scoring models.ContestChallenge) error {
	versionID := problem.versionID.String
	if !problem.contentLocked {
		id := uuid.NewString()
		if _, err := tx.ExecContext(ctx, `INSERT INTO problem_versions
			(id, problem_id, revision, title_at_publication, platform_score_at_publication, problem_status_at_publication)
			SELECT ?, ?, COALESCE(MAX(revision), 0) + 1, ?, ?, ? FROM problem_versions WHERE problem_id=?`,
			id, problemID, problem.title, problem.platformScore, problem.status, problemID); err != nil {
			return err
		}
		versionID = id
	}
	if err := saveContestChallenge(tx.Exec, contestID, problemID, scoring); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO contest_challenge_archive
		(id, contest_id, problem_id, problem_version_id, title_at_binding, sort_order, source_type, association_status, review_required)
		SELECT ?, contest_id, challenge_id, ?, ?, sort_order, 'platform', 'active', FALSE
		FROM contest_challenges WHERE contest_id=? AND challenge_id=?`, uuid.NewString(), versionID, problem.title, contestID, problemID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO problem_placements
		(problem_id, problem_version_id, scope, contest_id, platform_status_before_contest, platform_score_before_contest, platform_version_before_contest, content_locked)
		VALUES (?, ?, 'contest', ?, ?, ?, ?, TRUE) AS selected
		ON DUPLICATE KEY UPDATE problem_version_id=selected.problem_version_id, scope='contest', contest_id=selected.contest_id,
			platform_status_before_contest=selected.platform_status_before_contest, platform_score_before_contest=selected.platform_score_before_contest,
			platform_version_before_contest=selected.platform_version_before_contest, content_locked=TRUE, revision=revision + 1`,
		problemID, versionID, contestID, problem.status, problem.platformScore, versionID)
	return err
}

func requireNoLiveLegacyProblemBinding(ctx context.Context, tx *sql.Tx, problemID string, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT c.end_time FROM contest_challenges cc JOIN contests c ON c.id=cc.contest_id
		WHERE cc.challenge_id=? AND c.cancelled_at IS NULL AND NOT EXISTS(SELECT 1 FROM contest_challenge_archive archive
			WHERE archive.contest_id=c.id AND archive.problem_id=cc.challenge_id AND archive.source_type<>'legacy')`, problemID)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var endAt sql.NullTime
		if err := rows.Scan(&endAt); err != nil {
			return err
		}
		if !endAt.Valid || now.Before(endAt.Time) {
			return apperr.New(apperr.ErrConflict, "题目仍与历史编排中的赛事关联，需要先核对归属")
		}
	}
	return rows.Err()
}

func restoreReusedProblem(ctx context.Context, tx *sql.Tx, contestID, problemID, archiveStatus string) error {
	var originalVersion string
	var originalScore int
	err := tx.QueryRowContext(ctx, `SELECT placement.platform_version_before_contest, placement.platform_score_before_contest
		FROM problems p JOIN problem_placements placement ON placement.problem_id=p.id
		WHERE p.id=? AND placement.scope='contest' AND placement.contest_id=? AND placement.content_locked FOR UPDATE`,
		problemID, contestID).Scan(&originalVersion, &originalScore)
	if errors.Is(err, sql.ErrNoRows) {
		return apperr.New(apperr.ErrConflict, "题目投放已变更")
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE problems SET platform_score=? WHERE id=?`, originalScore, problemID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE problem_placements SET
		problem_version_id=?, scope='platform', contest_id=NULL, platform_status_before_contest=NULL,
		platform_score_before_contest=NULL, platform_version_before_contest=NULL, revision=revision + 1 WHERE problem_id=?`,
		originalVersion, problemID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE contest_challenge_archive SET association_status=?
		WHERE contest_id=? AND active_problem_id=? AND source_type='platform'`, archiveStatus, contestID, problemID)
	return err
}
