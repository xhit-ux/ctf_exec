package repository

import (
	"context"
	"fmt"

	"github.com/ctf_exec/backend/internal/models"
)

func (r *ContestRepository) ListContestHistory(ctx context.Context, subjectID string, team, includePrivate bool, offset, limit int) ([]models.ContestHistoryEntry, bool, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT c.id, c.title, c.end_time, cp.user_id, cp.team_id
		FROM contests c
		JOIN contest_participants cp ON cp.contest_id = c.id AND cp.status = 'approved'
		WHERE c.end_time <= NOW() AND (? OR c.visibility = 'public')
		  AND CASE WHEN ? THEN cp.team_id = ? ELSE EXISTS (
		       SELECT 1 FROM contest_roster_members roster
		       WHERE roster.contest_id = c.id AND roster.participant_id = cp.id AND roster.user_id = ?
		  ) END
		ORDER BY c.end_time DESC, c.id ASC
		LIMIT ? OFFSET ?
	`, includePrivate, team, subjectID, subjectID, limit+1, offset)
	if err != nil {
		return nil, false, fmt.Errorf("读取赛事履历失败: %w", err)
	}
	defer rows.Close()
	type record struct {
		models.ContestHistoryEntry
		userID *string
		teamID *string
	}
	records := make([]record, 0, limit+1)
	for rows.Next() {
		var candidate record
		if err := rows.Scan(&candidate.ContestID, &candidate.Title, &candidate.EndTime, &candidate.userID, &candidate.teamID); err != nil {
			return nil, false, fmt.Errorf("读取赛事记录失败: %w", err)
		}
		records = append(records, candidate)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("读取赛事记录失败: %w", err)
	}
	hasMore := len(records) > limit
	if hasMore {
		records = records[:limit]
	}
	items := make([]models.ContestHistoryEntry, 0, len(records))
	for _, candidate := range records {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		board, err := r.GetContestScoreboardFromDB(candidate.ContestID, candidate.teamID != nil, 0)
		if err != nil {
			return nil, false, err
		}
		for _, entry := range board {
			if candidate.teamID != nil {
				if entry.TeamID == nil || *entry.TeamID != *candidate.teamID {
					continue
				}
			} else if candidate.userID == nil || entry.UserID == nil || *entry.UserID != *candidate.userID {
				continue
			}
			candidate.Team = candidate.teamID != nil
			candidate.Rank = entry.Rank
			candidate.Score = entry.Score
			candidate.ParticipantCount = len(board)
			items = append(items, candidate.ContestHistoryEntry)
			break
		}
	}
	return items, hasMore, nil
}
