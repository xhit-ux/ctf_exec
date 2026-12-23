package repository

import (
	"context"
	"database/sql"
	"time"
)

func (r *ContestRepository) recordContestRoundBoundariesTx(ctx context.Context, tx *sql.Tx, check ContestRoundCheck) error {
	for _, boundary := range []struct {
		at         time.Time
		key        string
		eventType  string
		visibility string
	}{
		{check.Round.EndsAt, "round-cutoff:", "answering_ended", "public"},
		{check.Round.EndsAt.Add(time.Duration(check.Round.SubmissionGraceSeconds) * time.Second), "round-close:", "reception_closed", "internal"},
	} {
		if check.CheckedAt.Before(boundary.at) {
			continue
		}
		if _, err := r.AppendContestEventTx(ctx, tx, ContestEvent{
			ContestID: check.Round.ContestID, EventKey: boundary.key + check.Round.ID, RoundID: &check.Round.ID,
			EventType: boundary.eventType, Visibility: boundary.visibility, EventAt: boundary.at, Data: []byte(`{}`),
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *ContestRepository) CloseDueContestRounds(ctx context.Context) error {
	rows, err := r.db.QueryContext(ctx, `SELECT contest_id,id FROM contest_rounds r
		WHERE ends_at <= UTC_TIMESTAMP(6) AND NOT EXISTS(
			SELECT 1 FROM contest_events e WHERE e.contest_id=r.contest_id AND e.event_key=CONCAT('round-close:',r.id))
		ORDER BY ends_at,id LIMIT 100`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var rounds []struct{ contestID, roundID string }
	for rows.Next() {
		var round struct{ contestID, roundID string }
		if err := rows.Scan(&round.contestID, &round.roundID); err != nil {
			return err
		}
		rounds = append(rounds, round)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, round := range rounds {
		if err := r.closeContestRound(ctx, round.contestID, round.roundID); err != nil {
			return err
		}
	}
	return nil
}

func (r *ContestRepository) closeContestRound(ctx context.Context, contestID, roundID string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	check, err := r.LockContestRoundTx(ctx, tx, contestID, roundID)
	if err != nil {
		return err
	}
	if err := r.recordContestRoundBoundariesTx(ctx, tx, *check); err != nil {
		return err
	}
	return tx.Commit()
}
