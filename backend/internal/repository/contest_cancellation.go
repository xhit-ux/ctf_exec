package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
)

func readContestCancellation(contest *models.Contest, raw sql.NullString) error {
	if !raw.Valid {
		return nil
	}
	at, err := time.Parse(contestPublicationTimeLayout, raw.String)
	if err != nil {
		return err
	}
	contest.CancelledAt = &at
	return nil
}

func (r *ContestRepository) CancelContest(ctx context.Context, contestID, operatorID, ip, reason string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var cancelled bool
	if err := tx.QueryRowContext(ctx, `SELECT cancelled_at IS NOT NULL FROM contests WHERE id=? FOR UPDATE`, contestID).Scan(&cancelled); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.New(apperr.ErrNotFound, "赛事不存在")
		}
		return err
	}
	if err := lockContestAdministrator(ctx, tx, contestID, operatorID); err != nil {
		return err
	}
	if cancelled {
		return nil
	}
	if err := restoreCancelledContestProblems(ctx, tx, contestID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE contests SET cancelled_at=UTC_TIMESTAMP(6), cancellation_reason=? WHERE id=?`, reason, contestID); err != nil {
		return err
	}
	details, err := json.Marshal(map[string]string{"reason": reason})
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_activity_logs (id, user_id, action_type, target_id, details, ip_address)
		VALUES (UUID(), ?, 'contest_cancelled', ?, ?, ?)`, operatorID, contestID, details, normalizeIPAddress(ip)); err != nil {
		return err
	}
	return tx.Commit()
}

func restoreCancelledContestProblems(ctx context.Context, tx *sql.Tx, contestID string) error {
	rows, err := tx.QueryContext(ctx, `SELECT active_problem_id FROM contest_challenge_archive
		WHERE contest_id=? AND association_status='active' AND source_type='platform' ORDER BY active_problem_id FOR UPDATE`, contestID)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var reused []string
	for rows.Next() {
		var problemID string
		if err := rows.Scan(&problemID); err != nil {
			return err
		}
		reused = append(reused, problemID)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, problemID := range reused {
		if err := restoreReusedProblem(ctx, tx, contestID, problemID, "removed"); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE contest_challenge_archive SET association_status='removed'
		WHERE contest_id=? AND association_status='active' AND source_type='original'`, contestID)
	return err
}
