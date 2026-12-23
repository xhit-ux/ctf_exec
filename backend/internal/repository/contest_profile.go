package repository

import (
	"context"
	"database/sql"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
)

const userProfileContests = `SELECT roster.contest_id FROM contest_roster_members roster
	JOIN contest_participants cp ON cp.id = roster.participant_id
	WHERE roster.user_id = ? AND cp.status = 'approved'`

const teamProfileContests = `SELECT contest_id FROM contest_participants WHERE team_id = ? AND status = 'approved'`

// 正式名单在解散后仍然有效，资料锁定不依赖当前成员关系和提交缓冲。
func profileLockedUntil(db teamQueryer, contests, subjectID string) (*time.Time, error) {
	rows, err := db.Query(`SELECT start_time, end_time, CAST(UTC_TIMESTAMP(6) AS CHAR), CAST(cancelled_at AS CHAR)
		FROM contests WHERE id IN (`+contests+`) AND start_time IS NOT NULL AND end_time IS NOT NULL`, subjectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var until *time.Time
	for rows.Next() {
		var start, end time.Time
		var raw string
		var cancelled sql.NullString
		if err := rows.Scan(&start, &end, &raw, &cancelled); err != nil {
			return nil, err
		}
		if cancelled.Valid {
			cancelledAt, err := parseDatabaseUTC(cancelled.String)
			if err != nil {
				return nil, err
			}
			if cancelledAt.Before(start) {
				continue
			}
		}
		now, err := parseDatabaseUTC(raw)
		if err != nil {
			return nil, err
		}
		unlock := end.Add(30 * time.Minute)
		if !now.Before(start) && now.Before(unlock) && (until == nil || unlock.After(*until)) {
			until = &unlock
		}
	}
	return until, rows.Err()
}

func (r *UserRepository) ProfileLockedUntil(userID string) (*time.Time, error) {
	return profileLockedUntil(r.db, userProfileContests, userID)
}

func (r *TeamRepository) ProfileLockedUntil(teamID string) (*time.Time, error) {
	return profileLockedUntil(r.db, teamProfileContests, teamID)
}

// 先按赛事 ID 加锁，调用方锁住主体行后再复核资格和时间。
func beginProfileUpdate(db *sql.DB, contests, subjectID string) (*sql.Tx, error) {
	tx, err := db.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(`SELECT id FROM contests WHERE id IN (`+contests+`) ORDER BY id FOR UPDATE`, subjectID)
	if err == nil {
		err = rows.Close()
	}
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	return tx, nil
}

func (r *UserRepository) beginUserProfileUpdate(userID string) (*sql.Tx, error) {
	tx, err := beginProfileUpdate(r.db, userProfileContests, userID)
	if err != nil {
		return nil, err
	}
	if err = lockTeamUser(tx, userID); err == nil {
		err = checkProfileUpdate(tx, userProfileContests, userID)
	}
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	return tx, nil
}

func checkProfileUpdate(tx *sql.Tx, contests, subjectID string) error {
	until, err := profileLockedUntil(tx, contests, subjectID)
	if err != nil {
		return err
	}
	if until != nil {
		return apperr.New(apperr.ErrConflict, "参赛资料已锁定，解锁时间为 "+until.Format(time.RFC3339))
	}
	return nil
}
