package repository

import (
	"database/sql"
	"time"
	_ "time/tzdata"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/google/uuid"
)

var shanghaiLocation = func() *time.Location {
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		panic(err)
	}
	return location
}()

func teamIntroductionEditDate(now time.Time) string {
	return now.In(shanghaiLocation).Format(time.DateOnly)
}

func (r *TeamRepository) CanEditTeamIntroduction(teamID, userID string, siteAdmin bool) (bool, error) {
	if siteAdmin {
		return true, nil
	}
	var allowed bool
	err := r.db.QueryRow(`SELECT EXISTS (
		SELECT 1 FROM teams WHERE id = ? AND leader_id = ? AND dissolved_at IS NULL
		AND (leader_introduction_edit_date IS NULL OR leader_introduction_edit_date <> ?)
	)`, teamID, userID, teamIntroductionEditDate(time.Now())).Scan(&allowed)
	return allowed, err
}

func (r *TeamRepository) UpdateTeamIntroduction(teamID, userID, ipAddress, introduction string, revision int, siteAdmin bool) error {
	tx, err := beginProfileUpdate(r.db, teamProfileContests, teamID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	siteAdmin, err = lockTeamIntroductionEditor(tx, userID, siteAdmin)
	if err != nil {
		return err
	}

	var leader sql.NullString
	var dissolved bool
	var current, lastEditDate string
	var currentRevision int
	err = tx.QueryRow(`SELECT leader_id, dissolved_at IS NOT NULL, introduction, introduction_revision,
		COALESCE(DATE_FORMAT(leader_introduction_edit_date, '%Y-%m-%d'), '')
		FROM teams WHERE id = ? FOR UPDATE`, teamID).Scan(&leader, &dissolved, &current, &currentRevision, &lastEditDate)
	if err == sql.ErrNoRows {
		return apperr.New(apperr.ErrNotFound, "队伍不存在")
	}
	if err != nil {
		return err
	}
	if !siteAdmin && (dissolved || leader.String != userID) {
		return apperr.New(apperr.ErrForbidden, "只有有效队伍的队长或站点管理员可以编辑介绍")
	}
	if err := checkProfileUpdate(tx, teamProfileContests, teamID); err != nil {
		return err
	}
	if revision != currentRevision {
		return apperr.New(apperr.ErrConflict, "介绍已更新，请刷新页面后重试")
	}
	if introduction == current {
		return nil
	}
	now := time.Now()
	editDate := teamIntroductionEditDate(now)
	if !siteAdmin && lastEditDate == editDate {
		return apperr.New(apperr.ErrConflict, "队长每天可保存一次队伍介绍")
	}
	if _, err := tx.Exec(`UPDATE teams SET introduction = ?, introduction_revision = introduction_revision + 1,
		leader_introduction_edit_date = IF(?, leader_introduction_edit_date, ?) WHERE id = ?`,
		introduction, siteAdmin, editDate, teamID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO user_activity_logs (id, user_id, action_type, target_id, ip_address, created_at)
		VALUES (?, ?, 'team_introduction_update', ?, ?, ?)`, uuid.NewString(), userID, teamID, normalizeIPAddress(ipAddress), now); err != nil {
		return err
	}
	return tx.Commit()
}

func lockTeamIntroductionEditor(tx *sql.Tx, userID string, siteAdmin bool) (bool, error) {
	var active bool
	var role string
	err := tx.QueryRow("SELECT is_active, role FROM users WHERE id = ? FOR UPDATE", userID).Scan(&active, &role)
	if err == sql.ErrNoRows || err == nil && !active {
		return false, apperr.New(apperr.ErrForbidden, "账号无法编辑队伍介绍")
	}
	return siteAdmin && (role == models.RoleRoot || role == models.RoleSiteAdmin), err
}
