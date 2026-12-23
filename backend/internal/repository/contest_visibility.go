package repository

import (
	"database/sql"
	"fmt"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
)

const contestViewerQuery = `
	SELECT c.id, c.title, COALESCE(c.description, '') AS description, COALESCE(c.cover_image, '') AS cover_image,
	       c.visibility, c.created_by, c.start_time, c.end_time, c.scoring_type, c.created_at, c.updated_at,
	       c.cancelled_at, COALESCE(c.cancellation_reason, '') AS cancellation_reason,
	       EXISTS (SELECT 1 ` + approvedContestRosterQuery + ` AND roster.contest_id = c.id) AS is_participant,
	       CASE WHEN ? THEN 'admin' ELSE COALESCE(ca.role, '') END AS admin_role
	FROM contests c
	LEFT JOIN contest_admins ca ON ca.contest_id = c.id AND ca.user_id = ?
`

func contestViewerArgs(userID, role string) []any {
	globalAdmin := userID != "" && (role == models.RoleRoot || role == models.RoleSiteAdmin)
	return []any{userID, globalAdmin, userID}
}

func scanContestView(row interface{ Scan(...any) error }) (*models.ContestView, error) {
	view := &models.ContestView{}
	var cancelledAt sql.NullString
	if err := row.Scan(
		&view.ID, &view.Title, &view.Description, &view.CoverImage, &view.Visibility, &view.CreatedBy,
		&view.StartTime, &view.EndTime, &view.ScoringType, &view.CreatedAt, &view.UpdatedAt,
		&cancelledAt, &view.CancellationReason,
		&view.IsParticipant, &view.AdminRole,
	); err != nil {
		return nil, err
	}
	return view, readContestCancellation(&view.Contest, cancelledAt)
}

// GetContestView 获取赛事和当前用户的有效身份。
func (r *ContestRepository) GetContestView(contestID, userID, role string) (*models.ContestView, error) {
	args := append(contestViewerArgs(userID, role), contestID)
	view, err := scanContestView(r.db.QueryRow("WITH viewer_contest AS ("+contestViewerQuery+" WHERE c.id = ?) "+contestViewColumns+" FROM viewer_contest", args...))
	if err == sql.ErrNoRows {
		return nil, apperr.New(apperr.ErrNotFound, "赛事不存在")
	}
	if err != nil {
		return nil, fmt.Errorf("读取赛事访问状态失败: %w", err)
	}
	return view, nil
}

const contestViewColumns = `SELECT id, title, description, cover_image, visibility, created_by, start_time, end_time,
	scoring_type, created_at, updated_at, CAST(cancelled_at AS CHAR), cancellation_reason, is_participant, admin_role`

// ListContestViews 按当前用户可以访问的范围过滤，并在过滤后分页。
func (r *ContestRepository) ListContestViews(userID, role, keyword, status string, offset, limit int) ([]*models.ContestView, error) {
	query := `WITH viewer_contests AS (` + contestViewerQuery + `) ` + contestViewColumns + `
		FROM viewer_contests
		WHERE (visibility <> 'private' OR is_participant OR admin_role IN ('admin', 'observer'))
		  AND (
			LOCATE(?, title) > 0
			OR ((visibility = 'public' OR is_participant OR admin_role IN ('admin', 'observer'))
			    AND LOCATE(?, description) > 0)
		  )
		  AND (? = '' OR ? = CASE
			WHEN cancelled_at IS NOT NULL THEN 'cancelled'
			WHEN end_time <= CURRENT_TIMESTAMP THEN 'ended'
			WHEN start_time > CURRENT_TIMESTAMP THEN 'upcoming'
			ELSE 'running' END)
		ORDER BY created_at DESC, id DESC
		LIMIT ? OFFSET ?
	`
	args := append(contestViewerArgs(userID, role), keyword, keyword, status, status, limit, offset)
	rows, err := r.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("读取赛事列表失败: %w", err)
	}
	defer rows.Close()

	list := make([]*models.ContestView, 0, limit)
	for rows.Next() {
		view, err := scanContestView(rows)
		if err != nil {
			return nil, fmt.Errorf("扫描赛事访问状态失败: %w", err)
		}
		list = append(list, view.PublicView())
	}
	return list, rows.Err()
}
