package repository

import (
	"context"
	"database/sql"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/google/uuid"
)

func (r *UserRepository) GetTeamMemberships(ctx context.Context, userID string) ([]models.UserTeamMembership, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT h.id, t.id, t.name, h.role_in_team, h.started_at, h.ended_at
		FROM team_membership_history h JOIN teams t ON t.id = h.team_id
		WHERE h.user_id = ?
		ORDER BY h.started_at DESC, h.id
	`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var memberships []models.UserTeamMembership
	for rows.Next() {
		var membership models.UserTeamMembership
		if err := rows.Scan(&membership.ID, &membership.TeamID, &membership.TeamName, &membership.RoleInTeam,
			&membership.StartedAt, &membership.EndedAt); err != nil {
			return nil, err
		}
		memberships = append(memberships, membership)
	}
	return memberships, rows.Err()
}

func addTeamMember(tx *sql.Tx, teamID, userID, role string, now time.Time, inviteDigest []byte) error {
	if _, err := tx.Exec(`INSERT INTO team_members (team_id, user_id, role_in_team, joined_at)
		VALUES (?, ?, ?, ?)`, teamID, userID, role, now); err != nil {
		return err
	}
	return startTeamMembershipPeriod(tx, teamID, userID, role, now, inviteDigest)
}

func startTeamMembershipPeriod(tx *sql.Tx, teamID, userID, role string, now time.Time, inviteDigest []byte) error {
	_, err := tx.Exec(`INSERT INTO team_membership_history
		(id, team_id, user_id, role_in_team, started_at, joined_invite_digest)
		VALUES (?, ?, ?, ?, ?, ?)`, uuid.NewString(), teamID, userID, role, now, inviteDigest)
	return err
}

func (r *TeamRepository) GetTeamMembershipHistory(teamID string) ([]models.TeamMemberPeriod, error) {
	rows, err := r.db.Query(`
		SELECT h.id, COALESCE(u.username, ''), COALESCE(NULLIF(u.display_name, ''), u.username, '已删除用户'),
		       h.role_in_team, h.started_at, h.ended_at
		FROM team_membership_history h LEFT JOIN users u ON u.id = h.user_id
		WHERE h.team_id = ?
		ORDER BY h.started_at DESC, h.id
	`, teamID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var history []models.TeamMemberPeriod
	for rows.Next() {
		var period models.TeamMemberPeriod
		if err := rows.Scan(&period.ID, &period.Username, &period.DisplayName, &period.RoleInTeam,
			&period.StartedAt, &period.EndedAt); err != nil {
			return nil, err
		}
		history = append(history, period)
	}
	return history, rows.Err()
}

func (r *TeamRepository) TransferTeamCaptain(teamID, actorID, targetID, ipAddress string, siteAdmin bool) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	previous, err := lockActiveTeamLeader(tx, teamID)
	if err != nil {
		return err
	}
	if previous.String != actorID && !siteAdmin {
		return apperr.New(apperr.ErrForbidden, "只有队长或站点管理员可以更换队长")
	}
	if targetID == previous.String {
		return nil
	}
	if err := ensureTeamRosterCanChange(tx, teamID); err != nil {
		return err
	}
	var active bool
	err = tx.QueryRow(`SELECT u.is_active FROM team_members tm JOIN users u ON u.id = tm.user_id
		WHERE tm.team_id = ? AND tm.user_id = ?`, teamID, targetID).Scan(&active)
	if err == sql.ErrNoRows {
		return apperr.New(apperr.ErrBadRequest, "只能将本队成员设为队长")
	}
	if err != nil {
		return err
	}
	if !active {
		return apperr.New(apperr.ErrBadRequest, "被封禁的成员无法担任队长")
	}

	if err := changeTeamCaptainMemberships(tx, teamID, previous, targetID); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE teams SET leader_id = ? WHERE id = ?", targetID, teamID); err != nil {
		return err
	}
	if err := r.rotateTeamInviteCode(tx, teamID, false); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO user_activity_logs (id, user_id, action_type, target_id, details, ip_address)
		VALUES (?, ?, 'team_leader_change', ?, JSON_OBJECT('previous_leader_id', ?, 'leader_id', ?), ?)`,
		uuid.NewString(), actorID, teamID, previous, targetID, normalizeIPAddress(ipAddress)); err != nil {
		return err
	}
	return tx.Commit()
}

func changeTeamCaptainMemberships(tx *sql.Tx, teamID string, previous sql.NullString, targetID string) error {
	now := time.Now()
	if _, err := tx.Exec(`UPDATE team_members SET role_in_team = IF(user_id = ?, 'leader', 'member')
		WHERE team_id = ? AND user_id IN (?, ?)`, targetID, teamID, previous.String, targetID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE team_membership_history SET ended_at = ?
		WHERE team_id = ? AND user_id IN (?, ?) AND ended_at IS NULL`, now, teamID, previous.String, targetID); err != nil {
		return err
	}
	if previous.Valid {
		if err := startTeamMembershipPeriod(tx, teamID, previous.String, "member", now, nil); err != nil {
			return err
		}
	}
	return startTeamMembershipPeriod(tx, teamID, targetID, "leader", now, nil)
}

func lockActiveTeamLeader(tx *sql.Tx, teamID string) (sql.NullString, error) {
	var leader sql.NullString
	err := tx.QueryRow("SELECT leader_id FROM teams WHERE id = ? AND dissolved_at IS NULL FOR UPDATE", teamID).Scan(&leader)
	if err == sql.ErrNoRows {
		return leader, apperr.New(apperr.ErrNotFound, "队伍不存在")
	}
	return leader, err
}
