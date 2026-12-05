package repository

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/google/uuid"
)

func contestEnrollmentPolicy(db interface {
	QueryRow(string, ...any) *sql.Row
}, contestID string) (models.ContestEnrollmentPolicy, error) {
	var policy models.ContestEnrollmentPolicy
	err := db.QueryRow(`
		SELECT COALESCE(p.review_required, FALSE), COALESCE(p.max_entries, 0)
		FROM contests c LEFT JOIN contest_enrollment_policy p ON p.contest_id = c.id
		WHERE c.id = ?
	`, contestID).Scan(&policy.ReviewRequired, &policy.MaxEntries)
	if err == sql.ErrNoRows {
		return policy, apperr.New(apperr.ErrNotFound, "赛事不存在")
	}
	return policy, err
}

func (r *ContestRepository) GetContestReviewPolicy(contestID string) (models.ContestEnrollmentPolicy, error) {
	return contestEnrollmentPolicy(r.db, contestID)
}

func (r *ContestRepository) SetContestReviewPolicy(contestID string, policy models.ContestEnrollmentPolicy) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = lockOpenContestRegistration(tx, contestID); err != nil {
		return err
	}
	if policy.MaxEntries > 0 {
		count, err := countActiveContestEnrollments(tx, contestID)
		if err != nil {
			return err
		}
		if count > int64(policy.MaxEntries) {
			return apperr.New(apperr.ErrConflict, "容量不能低于已批准和待审核的报名数量")
		}
	}
	if _, err := tx.Exec(`
		INSERT INTO contest_enrollment_policy (contest_id, review_required, max_entries) VALUES (?, ?, ?)
		ON DUPLICATE KEY UPDATE review_required = VALUES(review_required), max_entries = VALUES(max_entries)
	`, contestID, policy.ReviewRequired, policy.MaxEntries); err != nil {
		return fmt.Errorf("保存报名审核策略失败: %w", err)
	}
	return tx.Commit()
}

func countActiveContestEnrollments(tx *sql.Tx, contestID string) (int64, error) {
	var count int64
	err := tx.QueryRow(`SELECT COUNT(*) FROM contest_participants WHERE contest_id = ? AND status IN ('pending', 'approved')`, contestID).Scan(&count)
	return count, err
}

func (r *ContestRepository) GetContestEnrollment(contestID, userID string) (models.ContestEnrollment, error) {
	var status models.ContestEnrollment
	var team sql.NullString
	err := r.db.QueryRow(`
		SELECT cp.status, cp.team_id
		FROM contest_roster_members roster
		JOIN contest_participants cp ON cp.id = roster.participant_id AND cp.contest_id = roster.contest_id
		WHERE roster.contest_id = ? AND roster.user_id = ?
	`, contestID, userID).Scan(&status.Status, &team)
	if err == sql.ErrNoRows {
		return status, nil
	}
	if err != nil {
		return status, fmt.Errorf("读取报名状态失败: %w", err)
	}
	if team.Valid {
		status.TeamID = &team.String
	}
	return status, nil
}

func (r *ContestRepository) ReviewContestEnrollment(contestID, participantID, operatorID, status, reason, ip string) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = lockOpenContestRegistration(tx, contestID); err != nil {
		return err
	}
	var current string
	var user, team sql.NullString
	err = tx.QueryRow(`
		SELECT status, user_id, team_id FROM contest_participants WHERE id = ? AND contest_id = ? FOR UPDATE
	`, participantID, contestID).Scan(&current, &user, &team)
	if err == sql.ErrNoRows {
		return apperr.New(apperr.ErrNotFound, "报名记录不存在")
	}
	if err != nil {
		return fmt.Errorf("读取待审核报名失败: %w", err)
	}
	if current != "pending" {
		return apperr.New(apperr.ErrConflict, "仅可审核待审核报名")
	}
	if status == "approved" {
		if err := initializeContestScore(tx, contestID, user, team); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("UPDATE contest_participants SET status = ? WHERE id = ?", status, participantID); err != nil {
		return fmt.Errorf("保存报名审核结果失败: %w", err)
	}
	details, err := json.Marshal(map[string]string{"contest_id": contestID, "status": status, "reason": reason})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT INTO user_activity_logs (id, user_id, action_type, target_id, details, ip_address)
		VALUES (?, ?, 'contest_enrollment_review', ?, ?, ?)
	`, uuid.NewString(), operatorID, participantID, details, normalizeIPAddress(ip)); err != nil {
		return fmt.Errorf("保存报名审核日志失败: %w", err)
	}
	return tx.Commit()
}

func (r *ContestRepository) CreateContestInvitation(contestID, code string, uses int, expires time.Time) (models.ContestInvitation, error) {
	invite := models.ContestInvitation{ID: uuid.NewString(), ExpiresAt: expires, UsesRemaining: uses}
	tx, err := r.db.Begin()
	if err != nil {
		return invite, err
	}
	defer tx.Rollback()
	if _, err = lockOpenContestRegistration(tx, contestID); err != nil {
		return invite, err
	}
	digest := sha256.Sum256([]byte(code))
	if _, err := tx.Exec(`
		INSERT INTO contest_invitations (id, contest_id, code_digest, uses_remaining, expires_at)
		VALUES (?, ?, ?, ?, ?)
	`, invite.ID, contestID, digest[:], uses, expires.UTC()); err != nil {
		return invite, fmt.Errorf("创建赛事邀请失败: %w", err)
	}
	return invite, tx.Commit()
}

func (r *ContestRepository) ListContestInvitations(contestID string, offset, limit int) ([]models.ContestInvitation, int, error) {
	var total int
	if err := r.db.QueryRow("SELECT COUNT(*) FROM contest_invitations WHERE contest_id = ?", contestID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.db.Query(`
		SELECT id, expires_at, uses_remaining, revoked_at
		FROM contest_invitations WHERE contest_id = ? ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?
	`, contestID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("查询赛事邀请失败: %w", err)
	}
	defer rows.Close()
	items := make([]models.ContestInvitation, 0)
	for rows.Next() {
		var invite models.ContestInvitation
		if err := rows.Scan(&invite.ID, &invite.ExpiresAt, &invite.UsesRemaining, &invite.RevokedAt); err != nil {
			return nil, 0, err
		}
		items = append(items, invite)
	}
	return items, total, rows.Err()
}

func (r *ContestRepository) RevokeContestInvitation(contestID, inviteID string) error {
	result, err := r.db.Exec(`
		UPDATE contest_invitations SET revoked_at = CURRENT_TIMESTAMP
		WHERE id = ? AND contest_id = ? AND revoked_at IS NULL
	`, inviteID, contestID)
	if err != nil {
		return fmt.Errorf("撤销赛事邀请失败: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return apperr.New(apperr.ErrNotFound, "邀请不存在或已撤销")
	}
	return nil
}
