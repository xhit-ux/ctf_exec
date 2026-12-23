package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
)

func (r *SubmissionRepository) GetContestSubmissionReceipt(ctx context.Context, contestID, userID, requestID string) (*models.ContestSubmissionReceipt, error) {
	receipt := &models.ContestSubmissionReceipt{RequestID: requestID}
	var processed sql.NullTime
	var submissionID, teamID, title, eventType sql.NullString
	var correct sql.NullBool
	var score sql.NullInt64
	var createdAt sql.NullTime
	var problemID string
	err := r.db.QueryRowContext(ctx, `SELECT r.round_id, r.decision, r.reason, r.submission_id,
		t.processed_at, r.problem_id, r.team_id, t.problem_title,
		s.is_correct, s.score_awarded, s.created_at, e.event_type
		FROM contest_submission_requests r
		LEFT JOIN contest_pending_submissions t ON t.id=r.pending_task_id
		LEFT JOIN submissions s ON s.id=r.submission_id
		LEFT JOIN contest_events e ON e.contest_id=r.contest_id AND e.event_sequence=t.completed_event_sequence
		WHERE r.contest_id=? AND r.user_id=? AND r.request_key=?`, contestID, userID, requestID).Scan(
		&receipt.RoundID, &receipt.Decision, &receipt.Reason, &submissionID, &processed, &problemID,
		&teamID, &title, &correct, &score, &createdAt, &eventType)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperr.New(apperr.ErrNotFound, "未查到该提交请求")
	}
	if err != nil {
		return nil, fmt.Errorf("查询赛事提交回执失败: %w", err)
	}
	receipt.Status = receipt.Decision
	if submissionID.Valid {
		receipt.SubmissionID = &submissionID.String
	}
	if receipt.Decision == "accepted" {
		receipt.Status = "pending"
		if processed.Valid && eventType.String == "submission_cancelled" {
			receipt.Status = "cancelled"
			reason := "赛事已取消，本次已受理提交不计分"
			receipt.Reason = &reason
			return receipt, nil
		}
		if processed.Valid && correct.Valid && createdAt.Valid {
			receipt.Status = "completed"
			receipt.Submission = &models.Submission{
				ID: submissionID.String, UserID: &userID, ContestID: &contestID,
				ProblemID: problemID, ProblemTitle: title.String, IsCorrect: correct.Bool,
				ScoreAwarded: int(score.Int64), CreatedAt: createdAt.Time,
			}
			if teamID.Valid {
				receipt.Submission.TeamID = &teamID.String
			}
		}
	}
	return receipt, nil
}
