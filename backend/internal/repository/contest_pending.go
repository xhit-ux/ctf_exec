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

type pendingContestSubmission struct {
	id           string
	requestID    string
	roundID      string
	submissionID string
	contestID    string
	userID       string
	problemID    string
	teamID       sql.NullString
	instanceID   sql.NullString
	ipAddress    sql.NullString
	correct      bool
	checkedAt    time.Time
	processedAt  sql.NullTime
	cfg          models.ContestChallenge
}

func (r *SubmissionRepository) ProcessNextContestSubmission(ctx context.Context) (bool, error) {
	var id, contestID, roundID string
	err := r.db.QueryRowContext(ctx, `SELECT t.id,r.contest_id,r.round_id FROM contest_pending_submissions t
		JOIN contest_submission_requests r ON r.pending_task_id=t.id WHERE t.processed_at IS NULL
		ORDER BY r.checked_at,r.contest_id,r.accepted_event_sequence LIMIT 1`).Scan(&id, &contestID, &roundID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	contests := NewContestRepository(r.db)
	check, err := contests.LockContestRoundTx(ctx, tx, contestID, roundID)
	if err != nil {
		return false, err
	}
	if err := contests.recordContestRoundBoundariesTx(ctx, tx, *check); err != nil {
		return false, err
	}
	pending, err := readPendingContestSubmissionTx(ctx, tx, id)
	if err != nil {
		return false, err
	}
	if !pending.processedAt.Valid {
		if err := r.completeContestSubmissionTx(ctx, tx, *check, pending); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func readPendingContestSubmissionTx(ctx context.Context, tx *sql.Tx, id string) (*pendingContestSubmission, error) {
	p := &pendingContestSubmission{id: id}
	var checkedAt string
	err := tx.QueryRowContext(ctx, `SELECT r.request_key,r.round_id,r.submission_id,r.contest_id,r.user_id,r.problem_id,r.team_id,
		t.instance_id,t.ip_address,t.is_correct,DATE_FORMAT(r.checked_at,'%Y-%m-%d %H:%i:%s.%f'),t.processed_at,
		t.contest_score,t.is_dynamic_score,t.initial_score,t.min_score,t.decay_constant
		FROM contest_pending_submissions t JOIN contest_submission_requests r ON r.pending_task_id=t.id
		WHERE t.id=? FOR UPDATE`, id).Scan(&p.requestID, &p.roundID, &p.submissionID, &p.contestID, &p.userID, &p.problemID,
		&p.teamID, &p.instanceID, &p.ipAddress, &p.correct, &checkedAt, &p.processedAt,
		&p.cfg.ContestScore, &p.cfg.IsDynamicScore, &p.cfg.InitialScore, &p.cfg.MinScore, &p.cfg.DecayConstant)
	if err != nil {
		return nil, err
	}
	p.checkedAt, err = parseDatabaseUTC(checkedAt)
	return p, err
}

func (r *SubmissionRepository) completeContestSubmissionTx(ctx context.Context, tx *sql.Tx, check ContestRoundCheck, p *pendingContestSubmission) error {
	if check.Cancelled {
		return r.finishContestSubmissionTx(ctx, tx, check, p, "submission_cancelled", map[string]any{
			"submission_id": p.submissionID, "contest_cancelled": true,
		})
	}
	req := &models.CreateSubmissionRequest{ContestID: &p.contestID, ProblemID: p.problemID, IsCorrect: p.correct}
	user := sql.NullString{String: p.userID, Valid: !p.teamID.Valid}
	if p.teamID.Valid {
		req.TeamID = &p.teamID.String
	}
	awarded := 0
	if p.correct {
		var err error
		awarded, err = awardContestSolveTx(tx, req, p.checkedAt, &p.cfg, user, p.teamID)
		if err != nil && !errors.Is(err, apperr.ErrConflict) {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO submissions(id,user_id,team_id,problem_id,contest_id,instance_id,
		is_correct,score_awarded,ip_address,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		p.submissionID, p.userID, p.teamID, p.problemID, p.contestID, p.instanceID, p.correct, awarded, p.ipAddress, p.checkedAt)
	if err != nil {
		return err
	}
	eventData := map[string]any{"submission_id": p.submissionID, "is_correct": p.correct, "score_awarded": awarded}
	return r.finishContestSubmissionTx(ctx, tx, check, p, "submission_judged", eventData)
}

func (r *SubmissionRepository) finishContestSubmissionTx(ctx context.Context, tx *sql.Tx, check ContestRoundCheck, p *pendingContestSubmission, eventType string, eventData map[string]any) error {
	data, err := json.Marshal(eventData)
	if err != nil {
		return err
	}
	sequence, err := NewContestRepository(r.db).AppendContestEventTx(ctx, tx, ContestEvent{
		ContestID: p.contestID, EventKey: "submission-judged:" + p.submissionID, RoundID: &p.roundID,
		EventType: eventType, Visibility: "participant", EventAt: check.CheckedAt, Data: data,
	})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE contest_pending_submissions SET processed_at=?,completed_event_sequence=? WHERE id=?`,
		check.CheckedAt.UTC().Format(contestPublicationTimeLayout), sequence, p.id)
	return err
}

func (r *SubmissionRepository) CloseDueContestRounds(ctx context.Context) error {
	return NewContestRepository(r.db).CloseDueContestRounds(ctx)
}
