package repository

import (
	"database/sql"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
)

func (r *TeamRepository) CanReactivateTeam(teamID, userID string) (bool, error) {
	var allowed bool
	err := r.db.QueryRow(`SELECT EXISTS (
		SELECT 1 FROM teams t JOIN users u ON u.id = ?
		WHERE t.id = ? AND t.dissolved_at IS NOT NULL AND u.is_active
		AND u.id IN (t.creator_id, t.last_dissolved_leader_id)
		AND NOT EXISTS (SELECT 1 FROM team_members WHERE user_id = u.id)
	)`, userID, teamID).Scan(&allowed)
	return allowed, err
}

func (r *TeamRepository) ReactivateTeam(teamID, userID, name string) error {
	tx, err := beginProfileUpdate(r.db, teamProfileContests, teamID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var active bool
	err = tx.QueryRow("SELECT is_active FROM users WHERE id = ? FOR UPDATE", userID).Scan(&active)
	if err == sql.ErrNoRows || err == nil && !active {
		return apperr.New(apperr.ErrForbidden, "账号无法重新激活队伍")
	}
	if err != nil {
		return err
	}
	var creator, lastLeader, leader sql.NullString
	var dissolved bool
	var originalName string
	err = tx.QueryRow(`SELECT creator_id, last_dissolved_leader_id, leader_id, dissolved_at IS NOT NULL, name
		FROM teams WHERE id = ? FOR UPDATE`, teamID).Scan(&creator, &lastLeader, &leader, &dissolved, &originalName)
	if err == sql.ErrNoRows {
		return apperr.New(apperr.ErrNotFound, "队伍不存在")
	}
	if err != nil {
		return err
	}
	if creator.String != userID && lastLeader.String != userID {
		return apperr.New(apperr.ErrForbidden, "只有首任队长或最近一次解散时的队长可以重新激活")
	}
	if !dissolved {
		if leader.String == userID {
			return nil
		}
		return apperr.New(apperr.ErrConflict, "队伍已重新激活")
	}
	if err := r.restoreDissolvedTeam(tx, teamID, userID, name, originalName); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *TeamRepository) restoreDissolvedTeam(tx *sql.Tx, teamID, userID, name, originalName string) error {
	var hasTeam bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM team_members WHERE user_id = ?)", userID).Scan(&hasTeam); err != nil {
		return err
	}
	if hasTeam {
		return apperr.New(apperr.ErrConflict, "请先退出当前队伍")
	}
	if name != "" && name != originalName {
		if err := changeTeamName(tx, teamID, name); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("UPDATE teams SET leader_id = ?, dissolved_at = NULL WHERE id = ?", userID, teamID); err != nil {
		return teamNameWriteError(err)
	}
	if err := addTeamMember(tx, teamID, userID, "leader", time.Now(), nil); err != nil {
		return err
	}
	return r.rotateTeamInviteCode(tx, teamID, false)
}
