package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/google/uuid"
)

const contestPublicationTimeLayout = "2006-01-02 15:04:05.999999"

type ContestPublicationPlan struct {
	ProblemID string     `json:"problem_id"`
	PublicAt  *time.Time `json:"public_at"`
}

func (r *ContestRepository) ListContestPublicationPlans(ctx context.Context, contestID string) ([]ContestPublicationPlan, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT cc.challenge_id, CAST(cc.public_at AS CHAR), c.end_time
		FROM contest_challenges cc JOIN contests c ON c.id=cc.contest_id
		WHERE cc.contest_id=? ORDER BY cc.sort_order, cc.challenge_id`, contestID)
	if err != nil {
		return nil, fmt.Errorf("查询赛事题目公开时间失败: %w", err)
	}
	defer func() { _ = rows.Close() }()
	plans := make([]ContestPublicationPlan, 0)
	for rows.Next() {
		var plan ContestPublicationPlan
		var publicAt sql.NullString
		var endAt sql.NullTime
		if err := rows.Scan(&plan.ProblemID, &publicAt, &endAt); err != nil {
			return nil, err
		}
		if endAt.Valid || publicAt.Valid {
			effective, err := effectiveContestPublicationTime(publicAt, endAt.Time)
			if err != nil {
				return nil, err
			}
			plan.PublicAt = &effective
		}
		plans = append(plans, plan)
	}
	return plans, rows.Err()
}

func (r *ContestRepository) SetContestPublicationPlans(ctx context.Context, contestID, operatorID, ip string, plans []ContestPublicationPlan) error {
	if err := normalizeContestPublicationPlans(plans); err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var endAt sql.NullTime
	var cancelled bool
	if err := tx.QueryRowContext(ctx, `SELECT end_time, cancelled_at IS NOT NULL FROM contests WHERE id=? FOR UPDATE`, contestID).Scan(&endAt, &cancelled); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.New(apperr.ErrNotFound, "赛事不存在")
		}
		return err
	}
	if err := lockContestAdministrator(ctx, tx, contestID, operatorID); err != nil {
		return err
	}
	if cancelled {
		return apperr.New(apperr.ErrConflict, "赛事已取消，无法设置题目公开时间")
	}
	now, err := contestPublicationClock(ctx, tx)
	if err != nil {
		return err
	}
	if !endAt.Valid || !now.Before(endAt.Time) {
		return apperr.New(apperr.ErrConflict, "赛事已结束或未设置结束时间")
	}
	for _, plan := range plans {
		if err := setContestPublicationPlan(ctx, tx, contestID, operatorID, ip, plan, endAt.Time); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func normalizeContestPublicationPlans(plans []ContestPublicationPlan) error {
	if len(plans) == 0 {
		return apperr.New(apperr.ErrBadRequest, "请提供赛事题目公开时间")
	}
	seen := make(map[string]bool, len(plans))
	for i, plan := range plans {
		id, err := uuid.Parse(plan.ProblemID)
		if err != nil {
			return apperr.New(apperr.ErrBadRequest, "题目 ID 无效："+plan.ProblemID)
		}
		if plan.PublicAt == nil || plan.PublicAt.UTC().Year() < 1000 || plan.PublicAt.UTC().Year() > 9999 {
			return apperr.New(apperr.ErrBadRequest, "题目 "+plan.ProblemID+" 的公开时间无效")
		}
		problemID := id.String()
		if seen[problemID] {
			return apperr.New(apperr.ErrBadRequest, "题目 "+problemID+" 重复")
		}
		seen[problemID] = true
		plans[i].ProblemID = problemID
	}
	sort.Slice(plans, func(i, j int) bool { return plans[i].ProblemID < plans[j].ProblemID })
	return nil
}

func setContestPublicationPlan(ctx context.Context, tx *sql.Tx, contestID, operatorID, ip string, plan ContestPublicationPlan, endAt time.Time) error {
	var previous sql.NullString
	var problemStatus string
	var placementScope, placementContest sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT CAST(cc.public_at AS CHAR), p.status, placement.scope, placement.contest_id
		FROM contest_challenges cc JOIN problems p ON p.id=cc.challenge_id
		LEFT JOIN problem_placements placement ON placement.problem_id=p.id
		WHERE cc.contest_id=? AND cc.challenge_id=? FOR UPDATE`, contestID, plan.ProblemID).Scan(
		&previous, &problemStatus, &placementScope, &placementContest)
	if errors.Is(err, sql.ErrNoRows) {
		return apperr.New(apperr.ErrBadRequest, "题目 "+plan.ProblemID+" 不属于本场赛事")
	}
	if err != nil {
		return err
	}
	if problemStatus != "ready" || (placementScope.Valid && placementScope.String == "contest" &&
		(!placementContest.Valid || placementContest.String != contestID)) {
		return apperr.New(apperr.ErrConflict, "题目 "+plan.ProblemID+" 的范围或发布状态无效")
	}
	publicAt := plan.PublicAt.UTC().Truncate(time.Microsecond)
	if publicAt.Before(endAt) {
		return apperr.New(apperr.ErrBadRequest, "题目 "+plan.ProblemID+" 的公开时间早于赛事结束时间")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE contest_challenges SET public_at=?
		WHERE contest_id=? AND challenge_id=?`, publicAt.Format(contestPublicationTimeLayout), contestID, plan.ProblemID); err != nil {
		return err
	}
	before, err := effectiveContestPublicationTime(previous, endAt)
	if err != nil {
		return err
	}
	return auditContestPublication(ctx, tx, "contest_publication_plan", contestID, plan.ProblemID, operatorID, ip, before, publicAt)
}

func lockContestAdministrator(ctx context.Context, tx *sql.Tx, contestID, operatorID string) error {
	var role string
	var active bool
	err := tx.QueryRowContext(ctx, `SELECT role, is_active FROM users WHERE id=? FOR UPDATE`, operatorID).Scan(&role, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return apperr.New(apperr.ErrForbidden, "无权操作该赛事")
	}
	if err != nil {
		return err
	}
	if !active {
		return apperr.New(apperr.ErrForbidden, "无权操作该赛事")
	}
	role = models.NormalizeRole(role)
	if role == models.RoleRoot || role == models.RoleSiteAdmin {
		return nil
	}
	var adminRole string
	err = tx.QueryRowContext(ctx, `SELECT role FROM contest_admins WHERE contest_id=? AND user_id=? FOR UPDATE`, contestID, operatorID).Scan(&adminRole)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if adminRole != models.ContestAdminRoleAdmin {
		return apperr.New(apperr.ErrForbidden, "无权操作该赛事")
	}
	return nil
}

func rescheduleContestPublication(ctx context.Context, tx *sql.Tx, contestID, operatorID, ip string, previousEnd, endAt time.Time) error {
	switch {
	case endAt.Equal(previousEnd):
		return nil
	case endAt.Before(previousEnd):
		// 提前结束时，将默认公开时间固定在原赛事结束时刻。
		_, err := tx.ExecContext(ctx, `UPDATE contest_challenges SET public_at=? WHERE contest_id=? AND public_at IS NULL`,
			previousEnd.UTC().Format(contestPublicationTimeLayout), contestID)
		return err
	}

	publicAt := endAt.UTC().Format(contestPublicationTimeLayout)
	rows, err := tx.QueryContext(ctx, `SELECT challenge_id, CAST(public_at AS CHAR) FROM contest_challenges
		WHERE contest_id=? AND (public_at IS NULL OR public_at < ?) ORDER BY challenge_id FOR UPDATE`, contestID, publicAt)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var affected []ContestPublicationPlan
	for rows.Next() {
		var problemID string
		var raw sql.NullString
		if err := rows.Scan(&problemID, &raw); err != nil {
			return err
		}
		previous, err := effectiveContestPublicationTime(raw, previousEnd)
		if err != nil {
			return err
		}
		affected = append(affected, ContestPublicationPlan{ProblemID: problemID, PublicAt: &previous})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE contest_challenges SET public_at=?
		WHERE contest_id=? AND (public_at IS NULL OR public_at < ?)`, publicAt, contestID, publicAt); err != nil {
		return err
	}
	for _, plan := range affected {
		if err := auditContestPublication(ctx, tx, "contest_publication_reschedule", contestID, plan.ProblemID, operatorID, ip, *plan.PublicAt, endAt); err != nil {
			return err
		}
	}
	return nil
}

func contestPublicationClock(ctx context.Context, tx *sql.Tx) (time.Time, error) {
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT CAST(UTC_TIMESTAMP(6) AS CHAR)`).Scan(&raw); err != nil {
		return time.Time{}, err
	}
	return time.Parse(contestPublicationTimeLayout, raw)
}

func effectiveContestPublicationTime(publicAt sql.NullString, endAt time.Time) (time.Time, error) {
	if !publicAt.Valid {
		return endAt.UTC(), nil
	}
	// DATETIME 会由驱动按 DSN 时区解读。公开时间以 UTC 存储，读取时按文本解析。
	return time.Parse(contestPublicationTimeLayout, publicAt.String)
}

func auditContestPublication(ctx context.Context, tx *sql.Tx, action, contestID, problemID, operatorID, ip string, before, after time.Time) error {
	details, err := json.Marshal(map[string]any{"contest_id": contestID, "before": before.UTC(), "after": after.UTC()})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO user_activity_logs
		(id, user_id, action_type, target_id, details, ip_address)
		VALUES (UUID(), ?, ?, ?, ?, ?)`, operatorID, action, problemID, details, normalizeIPAddress(ip))
	return err
}
