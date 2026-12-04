package repository

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func lockOpenContestRegistration(tx *sql.Tx, contestID string, joining bool) error {
	var closed bool
	var visibility string
	err := tx.QueryRow(`
		SELECT (start_time IS NOT NULL AND start_time <= CURRENT_TIMESTAMP)
		    OR (end_time IS NOT NULL AND end_time <= CURRENT_TIMESTAMP),
		    visibility
		FROM contests WHERE id = ? FOR UPDATE
	`, contestID).Scan(&closed, &visibility)
	if err == sql.ErrNoRows {
		return apperr.New(apperr.ErrNotFound, "赛事不存在")
	}
	if err != nil {
		return fmt.Errorf("查询报名时间失败: %w", err)
	}
	if joining && visibility != "public" {
		return apperr.New(apperr.ErrForbidden, "该赛事需获得参赛授权")
	}
	if closed {
		return apperr.New(apperr.ErrConflict, "赛事报名已截止")
	}
	return nil
}

func lockContestRegistrationSubject(tx *sql.Tx, userID string, teamID *string) (sql.NullString, sql.NullString, error) {
	if teamID == nil || strings.TrimSpace(*teamID) == "" {
		return sql.NullString{String: userID, Valid: true}, sql.NullString{}, lockTeamUser(tx, userID)
	}
	team := strings.TrimSpace(*teamID)
	var leader sql.NullString
	err := tx.QueryRow("SELECT leader_id FROM teams WHERE id = ? AND dissolved_at IS NULL FOR UPDATE", team).Scan(&leader)
	if err == sql.ErrNoRows {
		return sql.NullString{}, sql.NullString{}, apperr.New(apperr.ErrNotFound, "队伍不存在")
	}
	if err != nil {
		return sql.NullString{}, sql.NullString{}, fmt.Errorf("读取队伍负责人失败: %w", err)
	}
	if !leader.Valid || leader.String != userID {
		return sql.NullString{}, sql.NullString{}, apperr.New(apperr.ErrForbidden, "仅队长可以报名或退赛")
	}
	return sql.NullString{}, sql.NullString{String: team, Valid: true}, nil
}

// JoinContest 在同一事务中写入报名、参赛名单和初始成绩。
func (r *ContestRepository) JoinContest(contestID, userID string, teamID *string) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	user, team, err := lockContestRegistrationSubject(tx, userID, teamID)
	if err != nil {
		return err
	}
	if err = lockOpenContestRegistration(tx, contestID, true); err != nil {
		return err
	}

	id := uuid.NewString()
	if _, err := tx.Exec(`
		INSERT INTO contest_participants (id, contest_id, user_id, team_id) VALUES (?, ?, ?, ?)
	`, id, contestID, user, team); err != nil {
		return contestRegistrationError(err)
	}

	var affected sql.Result
	if team.Valid {
		affected, err = tx.Exec(`
			INSERT INTO contest_roster_members (contest_id, user_id, participant_id)
			SELECT ?, user_id, ? FROM team_members WHERE team_id = ?
		`, contestID, id, team)
	} else {
		affected, err = tx.Exec(`
			INSERT INTO contest_roster_members (contest_id, user_id, participant_id) VALUES (?, ?, ?)
		`, contestID, userID, id)
	}
	if err != nil {
		return contestRegistrationError(err)
	}
	count, err := affected.RowsAffected()
	if err != nil {
		return err
	}
	if team.Valid && (count < 2 || count > maxTeamMembers) {
		return apperr.New(apperr.ErrBadRequest, "参赛队伍必须包含 2 至 5 名成员")
	}

	if _, err := tx.Exec(`
		INSERT INTO contest_scores (id, contest_id, user_id, team_id) VALUES (?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE id = id
	`, uuid.NewString(), contestID, user, team); err != nil {
		return fmt.Errorf("初始化赛事成绩失败: %w", err)
	}
	return tx.Commit()
}

func contestRegistrationError(err error) error {
	var duplicate *mysql.MySQLError
	if errors.As(err, &duplicate) && duplicate.Number == 1062 {
		return apperr.New(apperr.ErrConflict, "该赛事已有报名记录，或队伍成员已参加该赛事")
	}
	return fmt.Errorf("写入赛事报名失败: %w", err)
}

// LeaveContest 在报名截止前取消报名，清除未计分的占位记录。
func (r *ContestRepository) LeaveContest(contestID, userID string, teamID *string) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	user, team, err := lockContestRegistrationSubject(tx, userID, teamID)
	if err != nil {
		return err
	}
	if err = lockOpenContestRegistration(tx, contestID, false); err != nil {
		return err
	}

	result, err := tx.Exec(`
		DELETE FROM contest_participants WHERE contest_id = ? AND user_id <=> ? AND team_id <=> ?
	`, contestID, user, team)
	if err != nil {
		return fmt.Errorf("退赛失败: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return apperr.New(apperr.ErrNotFound, "未找到报名记录")
	}
	if _, err := tx.Exec(`
		DELETE FROM contest_scores
		WHERE contest_id = ? AND user_id <=> ? AND team_id <=> ? AND score = 0 AND solved_count = 0
	`, contestID, user, team); err != nil {
		return fmt.Errorf("清除参赛占位成绩失败: %w", err)
	}
	return tx.Commit()
}

const approvedContestRosterQuery = `
	FROM contest_roster_members roster
	JOIN contest_participants cp ON cp.id = roster.participant_id
	WHERE roster.user_id = ? AND cp.status = 'approved'
`

// GetApprovedContestScope 从正式名单读取用户的个人或团队参赛身份。
func (r *ContestRepository) GetApprovedContestScope(contestID, userID string) (*models.ContestParticipantScope, error) {
	var team sql.NullString
	err := r.db.QueryRow("SELECT cp.team_id "+approvedContestRosterQuery+" AND roster.contest_id = ?", userID, contestID).Scan(&team)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取参赛身份失败: %w", err)
	}
	if team.Valid {
		return &models.ContestParticipantScope{TeamID: &team.String}, nil
	}
	return &models.ContestParticipantScope{UserID: &userID}, nil
}
