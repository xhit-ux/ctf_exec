package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

type TeamRepository struct {
	db *sql.DB
}

type teamQueryer interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}

const maxTeamMembers = 5

func NewTeamRepository(db *sql.DB) *TeamRepository {
	return &TeamRepository{db: db}
}

// GenerateInviteCode 生成随机邀请码
func (r *TeamRepository) GenerateInviteCode() string {
	return strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", ""))
}

// lockTeamUser 串行化同一用户的创建和加入操作。
func lockTeamUser(tx *sql.Tx, userID string) error {
	var id string
	err := tx.QueryRow("SELECT id FROM users WHERE id = ? FOR UPDATE", userID).Scan(&id)
	if err == sql.ErrNoRows {
		return apperr.New(apperr.ErrNotFound, "用户不存在")
	}
	return err
}

// CreateTeam 创建队伍
func (r *TeamRepository) CreateTeam(userID string, name string) (*models.Team, error) {
	tx, err := r.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rules, err := NewSiteConfigRepository(r.db).GetContestRulesForUpdate(tx)
	if err != nil {
		return nil, err
	}
	if err = lockTeamUser(tx, userID); err != nil {
		return nil, err
	}

	var memberCount int
	if err := tx.QueryRow("SELECT COUNT(*) FROM team_members WHERE user_id = ?", userID).Scan(&memberCount); err != nil {
		return nil, err
	}
	if memberCount > 0 {
		return nil, apperr.New(apperr.ErrConflict, "你已经在队伍中了")
	}

	var score, createdCount int
	var countVerified bool
	var firstStatus string
	if err := tx.QueryRow(`SELECT score FROM users WHERE id = ? FOR UPDATE`, userID).Scan(&score); err != nil {
		return nil, fmt.Errorf("读取平台积分失败: %w", err)
	}
	if err := tx.QueryRow(`SELECT first_membership_status, created_count, created_count_verified FROM team_creation_eligibility
		WHERE user_id = ? FOR UPDATE`, userID).Scan(&firstStatus, &createdCount, &countVerified); err != nil {
		return nil, fmt.Errorf("读取建队资格失败: %w", err)
	}
	if !countVerified {
		return nil, apperr.New(apperr.ErrConflict, "历史建队次数待核对")
	}
	if firstStatus == "review_required" {
		return nil, apperr.New(apperr.ErrConflict, "历史建队资格待核对")
	}
	if createdCount >= 3 {
		return nil, apperr.New(apperr.ErrConflict, "已用完三次累计建队额度")
	}
	if int64(score) < rules.TeamCreationMinPlatformScore && firstStatus != "available" {
		return nil, apperr.New(apperr.ErrForbidden, "平台积分未达到普通建队门槛")
	}

	// 创建队伍
	teamID := uuid.New().String()
	inviteCode := r.GenerateInviteCode()
	now := time.Now()

	_, err = tx.Exec(`
		INSERT INTO teams (id, name, invite_code, leader_id, creator_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, teamID, name, inviteCode, userID, userID, now, now)
	if err != nil {
		var mysqlErr *mysql.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
			return nil, apperr.New(apperr.ErrConflict, "队伍名称已存在")
		}
		return nil, fmt.Errorf("创建队伍失败: %w", err)
	}

	if err := addTeamMember(tx, teamID, userID, "leader", now, nil); err != nil {
		return nil, fmt.Errorf("添加成员失败: %w", err)
	}
	if _, err := tx.Exec(`UPDATE team_creation_eligibility
		SET created_count = created_count + 1,
		    first_membership_status = 'used',
		    first_membership_kind = IF(first_membership_kind IS NULL, 'create', first_membership_kind),
		    first_membership_at = IF(first_membership_at IS NULL, ?, first_membership_at)
		WHERE user_id = ?`, now, userID); err != nil {
		return nil, fmt.Errorf("保存建队额度失败: %w", err)
	}

	if err = tx.Commit(); err != nil {
		return nil, err
	}

	return &models.Team{
		ID:                   teamID,
		Name:                 name,
		InviteCode:           inviteCode,
		LeaderID:             userID,
		CreatedAt:            now,
		UpdatedAt:            now,
		Introduction:         models.DefaultTeamIntroduction,
		IntroductionRevision: 1,
	}, nil
}

// GetTeamByID 获取公开队伍详情，解散后继续使用原队伍 ID。
func (r *TeamRepository) GetTeamByID(teamID string) (*models.Team, error) {
	return getTeamByID(r.db, teamID, "")
}

func getTeamByID(db teamQueryer, teamID string, viewerID string) (*models.Team, error) {
	team := &models.Team{}
	err := db.QueryRow(`
		SELECT t.id, t.name, IF(t.leader_id = ? AND t.dissolved_at IS NULL, COALESCE(t.invite_code, ''), ''),
		       IF(t.leader_id = ? AND t.dissolved_at IS NULL, t.invite_member_joined, FALSE), COALESCE(t.leader_id, ''),
		       COALESCE(SUM(u.score), 0) as total_score, 
		       COALESCE(SUM(u.solved_count), 0) as total_solved, 
		       t.created_at, t.updated_at, t.dissolved_at, t.introduction, t.introduction_revision
		FROM teams t
		LEFT JOIN team_members tm ON t.id = tm.team_id
		LEFT JOIN users u ON tm.user_id = u.id
		WHERE t.id = ?
		GROUP BY t.id
	`, viewerID, viewerID, teamID).Scan(
		&team.ID, &team.Name, &team.InviteCode, &team.InviteMemberJoined, &team.LeaderID,
		&team.Score, &team.SolvedCount, &team.CreatedAt, &team.UpdatedAt, &team.DissolvedAt,
		&team.Introduction, &team.IntroductionRevision,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, apperr.New(apperr.ErrNotFound, "队伍不存在")
		}
		return nil, err
	}
	return team, nil
}

// GetTeamMembers 获取队伍成员
func (r *TeamRepository) GetTeamMembers(teamID string) ([]*models.TeamMemberUser, error) {
	return getTeamMembers(r.db, teamID)
}

func getTeamMembers(db teamQueryer, teamID string) ([]*models.TeamMemberUser, error) {
	rows, err := db.Query(`
		SELECT u.id, u.username, COALESCE(u.display_name, ''), COALESCE(u.avatar_url, ''),
		       u.score, u.solved_count, tm.role_in_team
		FROM users u
		JOIN team_members tm ON u.id = tm.user_id
		WHERE tm.team_id = ?
		ORDER BY tm.joined_at ASC
	`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	members := make([]*models.TeamMemberUser, 0)
	for rows.Next() {
		member := &models.TeamMemberUser{}
		err := rows.Scan(
			&member.ID, &member.Username, &member.DisplayName, &member.AvatarURL,
			&member.Score, &member.SolvedCount, &member.RoleInTeam,
		)
		if err != nil {
			return nil, err
		}
		members = append(members, member)
	}
	return members, rows.Err()
}

// JoinTeam 加入队伍 (通过邀请码)
func (r *TeamRepository) JoinTeam(userID string, inviteCode string) (string, error) {
	inviteCode = strings.ToUpper(strings.TrimSpace(inviteCode))
	digest := sha256.Sum256([]byte(inviteCode))
	tx, err := r.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := lockTeamUser(tx, userID); err != nil {
		return "", err
	}
	var firstStatus string
	if err := tx.QueryRow(`SELECT first_membership_status FROM team_creation_eligibility
		WHERE user_id = ? FOR UPDATE`, userID).Scan(&firstStatus); err != nil {
		return "", fmt.Errorf("读取组队资格失败: %w", err)
	}

	// 1. 锁定队伍直到成员写入完成，避免并发请求同时使用最后一个名额。
	var teamID string
	err = tx.QueryRow("SELECT id FROM teams WHERE invite_code = ? AND dissolved_at IS NULL FOR UPDATE", inviteCode).Scan(&teamID)
	if err != nil {
		if err == sql.ErrNoRows {
			err = tx.QueryRow(`SELECT team_id FROM team_membership_history
				WHERE user_id = ? AND joined_invite_digest = ?`, userID, digest[:]).Scan(&teamID)
			if err == sql.ErrNoRows {
				return "", apperr.New(apperr.ErrBadRequest, "邀请已失效，请联系队长获取新邀请")
			}
			return teamID, err
		}
		return "", err
	}
	if err := ensureTeamCanAcceptMember(tx, teamID, userID); err != nil {
		return "", err
	}
	now := time.Now()
	if err := addTeamMember(tx, teamID, userID, "member", now, digest[:]); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`
		INSERT INTO contest_roster_members (contest_id, user_id, participant_id)
		SELECT cp.contest_id, ?, cp.id FROM contest_participants cp
		JOIN contests c ON c.id = cp.contest_id
		WHERE cp.team_id = ? AND cp.status IN ('pending', 'approved')
		  AND (c.start_time IS NULL OR c.start_time > CURRENT_TIMESTAMP)
		  AND (c.end_time IS NULL OR c.end_time > CURRENT_TIMESTAMP)
	`, userID, teamID); err != nil {
		return "", contestRegistrationError(err)
	}
	if err := recordTeamJoinEligibility(tx, userID, firstStatus, now); err != nil {
		return "", err
	}
	if err := r.rotateTeamInviteCode(tx, teamID, true); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return teamID, nil
}

func ensureTeamCanAcceptMember(tx *sql.Tx, teamID, userID string) error {
	if err := ensureTeamRosterCanChange(tx, teamID); err != nil {
		return err
	}
	var memberCount int
	if err := tx.QueryRow("SELECT COUNT(*) FROM team_members WHERE team_id = ?", teamID).Scan(&memberCount); err != nil {
		return err
	}
	if memberCount >= maxTeamMembers {
		return apperr.New(apperr.ErrConflict, "队伍已满 (上限 5 人)")
	}
	var userInTeamCount int
	if err := tx.QueryRow("SELECT COUNT(*) FROM team_members WHERE user_id = ?", userID).Scan(&userInTeamCount); err != nil {
		return err
	}
	if userInTeamCount > 0 {
		return apperr.New(apperr.ErrConflict, "你已经在队伍中了，请先退出当前队伍")
	}
	return nil
}

func recordTeamJoinEligibility(tx *sql.Tx, userID, firstStatus string, now time.Time) error {
	switch firstStatus {
	case "available":
		if _, err := tx.Exec(`UPDATE team_creation_eligibility
			SET first_membership_status = 'used', first_membership_kind = 'join', first_membership_at = ?
			WHERE user_id = ?`, now, userID); err != nil {
			return fmt.Errorf("保存首次组队结果失败: %w", err)
		}
	case "review_required":
		if _, err := tx.Exec(`UPDATE team_creation_eligibility SET first_membership_status = 'used'
			WHERE user_id = ?`, userID); err != nil {
			return fmt.Errorf("保存组队状态失败: %w", err)
		}
	}
	return nil
}

func (r *TeamRepository) GetTeamCreationEligibility(userID string) (*models.TeamCreationEligibility, error) {
	cfg, err := NewSiteConfigRepository(r.db).GetSiteConfig()
	if err != nil {
		return nil, err
	}
	eligibility := &models.TeamCreationEligibility{MinimumPlatformScore: cfg.TeamCreationMinPlatformScore}
	var createdCount, currentMembership int
	err = r.db.QueryRow(`SELECT u.score, e.first_membership_status, e.created_count, e.created_count_verified,
		EXISTS(SELECT 1 FROM team_members WHERE user_id = u.id)
		FROM users u JOIN team_creation_eligibility e ON e.user_id = u.id WHERE u.id = ?`, userID).Scan(
		&eligibility.PlatformScore, &eligibility.FirstMembership, &createdCount,
		&eligibility.CreationHistoryVerified, &currentMembership)
	if err != nil {
		return nil, fmt.Errorf("读取建队资格失败: %w", err)
	}
	eligibility.CreatedCount = createdCount
	if eligibility.CreationHistoryVerified {
		remaining := 3 - createdCount
		eligibility.RemainingCreations = &remaining
	}
	eligibility.CanCreate = currentMembership == 0 && eligibility.CreationHistoryVerified && createdCount < 3 &&
		(eligibility.FirstMembership == "available" || eligibility.FirstMembership == "used" &&
			int64(eligibility.PlatformScore) >= eligibility.MinimumPlatformScore)
	return eligibility, nil
}

func (r *TeamRepository) ReviewTeamCreationEligibility(operatorID, userID, ipAddress string, req models.ReviewTeamCreationEligibilityRequest) error {
	if req.CreatedCount == nil || *req.CreatedCount < 0 || *req.CreatedCount > 3 ||
		(req.FirstMembershipStatus != "available" && req.FirstMembershipStatus != "used") ||
		strings.TrimSpace(req.Reason) == "" {
		return apperr.New(apperr.ErrBadRequest, "建队资格核对结果或证据说明无效")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockTeamUser(tx, userID); err != nil {
		return err
	}
	previous, err := checkTeamCreationReviewEvidence(tx, userID, req)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE team_creation_eligibility SET first_membership_status = ?,
		created_count = ?, created_count_verified = 1 WHERE user_id = ?`,
		req.FirstMembershipStatus, req.CreatedCount, userID); err != nil {
		return err
	}
	details, err := json.Marshal(map[string]any{
		"before": previous,
		"after":  map[string]any{"first_membership_status": req.FirstMembershipStatus, "created_count": *req.CreatedCount},
		"reason": strings.TrimSpace(req.Reason),
	})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO user_activity_logs
		(id, user_id, action_type, target_id, details, ip_address)
		VALUES (?, ?, 'team_creation_eligibility_review', ?, ?, ?)`,
		uuid.NewString(), operatorID, userID, details, normalizeIPAddress(ipAddress)); err != nil {
		return fmt.Errorf("保存建队资格核对记录失败: %w", err)
	}
	return tx.Commit()
}

type teamCreationReviewState struct {
	FirstMembershipStatus string `json:"first_membership_status"`
	CreatedCount          int    `json:"created_count"`
	CreatedCountVerified  bool   `json:"created_count_verified"`
}

func checkTeamCreationReviewEvidence(tx *sql.Tx, userID string, req models.ReviewTeamCreationEligibilityRequest) (teamCreationReviewState, error) {
	var previous teamCreationReviewState
	var firstKind sql.NullString
	if err := tx.QueryRow(`SELECT first_membership_status, created_count, created_count_verified,
		first_membership_kind FROM team_creation_eligibility WHERE user_id = ? FOR UPDATE`, userID).Scan(
		&previous.FirstMembershipStatus, &previous.CreatedCount, &previous.CreatedCountVerified, &firstKind); err != nil {
		return previous, fmt.Errorf("读取待核对建队记录失败: %w", err)
	}
	if previous.CreatedCountVerified && previous.FirstMembershipStatus != "review_required" {
		return previous, apperr.New(apperr.ErrConflict, "此账号的建队资格已明确")
	}
	var knownCreated, knownMembership int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM teams WHERE creator_id = ?`, userID).Scan(&knownCreated); err != nil {
		return previous, err
	}
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM team_members WHERE user_id = ?)
		OR EXISTS(SELECT 1 FROM team_membership_history WHERE user_id = ?)
		OR EXISTS(SELECT 1 FROM contest_roster_members roster
			JOIN contest_participants cp ON cp.id = roster.participant_id
			WHERE roster.user_id = ? AND cp.team_id IS NOT NULL)`, userID, userID, userID).Scan(&knownMembership); err != nil {
		return previous, err
	}
	if *req.CreatedCount < knownCreated ||
		(req.FirstMembershipStatus == "available" && (knownMembership != 0 || firstKind.Valid || *req.CreatedCount != 0)) ||
		(previous.CreatedCountVerified && *req.CreatedCount < previous.CreatedCount) ||
		(previous.FirstMembershipStatus == "used" && req.FirstMembershipStatus == "available") {
		return previous, apperr.New(apperr.ErrConflict, "核对结果与已保存的组队证据冲突")
	}
	return previous, nil
}

// GetTeamRanking 获取团队排行榜 (按人均积分)
func (r *TeamRepository) GetTeamRanking(limit int) ([]*models.TeamLeaderboardEntry, error) {
	ranking, _, err := r.GetTeamRankingPage(0, limit)
	if err != nil {
		return nil, err
	}

	return ranking, nil
}

// GetTeamRankingPage 分页获取团队排行榜（按人均积分）
func (r *TeamRepository) GetTeamRankingPage(offset int, limit int) ([]*models.TeamLeaderboardEntry, int, error) {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = 10
	}

	var total int
	if err := r.db.QueryRow(`SELECT COUNT(*) FROM leaderboard_global WHERE board_type = 'team'`).Scan(&total); err != nil {
		return nil, 0, err
	}

	query := `
		SELECT 
			COALESCE(ref_id, ''),
			COALESCE(team_name, ''),
			total_score,
			avg_score,
			member_count,
			rank_num
		FROM leaderboard_global
		WHERE board_type = 'team'
		ORDER BY rank_num ASC
		LIMIT ? OFFSET ?
	`
	rows, err := r.db.Query(query, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	ranking := make([]*models.TeamLeaderboardEntry, 0)
	for rows.Next() {
		entry := &models.TeamLeaderboardEntry{}
		err := rows.Scan(&entry.ID, &entry.Name, &entry.TotalScore, &entry.AvgScore, &entry.MemberCount, &entry.Rank)
		if err != nil {
			return nil, 0, err
		}
		ranking = append(ranking, entry)
	}
	return ranking, total, nil
}

// RefreshGlobalTeamLeaderboardSnapshot 刷新团队全站排行榜快照
func (r *TeamRepository) RefreshGlobalTeamLeaderboardSnapshot(snapshotAt time.Time) error {
	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("开启刷新团队榜单事务失败: %w", err)
	}

	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if _, err = tx.Exec(`DELETE FROM leaderboard_global WHERE board_type = 'team'`); err != nil {
		return fmt.Errorf("清理团队榜单快照失败: %w", err)
	}

	insertSQL := `
		INSERT INTO leaderboard_global (
			board_type, rank_num, ref_id, team_name, username, display_name, avatar_url,
			score, solved_count, total_score, avg_score, member_count, snapshot_at
		)
		SELECT
			'team' AS board_type,
			ROW_NUMBER() OVER (ORDER BY ranked.avg_score DESC, ranked.total_score DESC, ranked.id ASC),
			ranked.id,
			ranked.name,
			NULL,
			NULL,
			NULL,
			0,
			0,
			ranked.total_score,
			ranked.avg_score,
			ranked.member_count,
			?
		FROM (
			SELECT
				t.id,
				t.name,
				IFNULL(SUM(u.score), 0) AS total_score,
				IFNULL(AVG(u.score), 0) AS avg_score,
				COUNT(u.id) AS member_count
			FROM teams t
			JOIN team_members tm ON t.id = tm.team_id
			JOIN users u ON tm.user_id = u.id AND u.is_active = 1
			WHERE t.dissolved_at IS NULL
			GROUP BY t.id, t.name
		) ranked
	`

	if _, err = tx.Exec(insertSQL, snapshotAt); err != nil {
		return fmt.Errorf("写入团队榜单快照失败: %w", err)
	}

	if err = tx.Commit(); err != nil {
		return fmt.Errorf("提交团队榜单快照事务失败: %w", err)
	}

	return nil
}

// UpdateTeam 更新队伍信息
func (r *TeamRepository) UpdateTeam(teamID, actorID, name string) error {
	tx, err := beginProfileUpdate(r.db, teamProfileContests, teamID)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	leader, err := lockActiveTeamLeader(tx, teamID)
	if err != nil {
		return err
	}
	if leader.String != actorID {
		return apperr.New(apperr.ErrForbidden, "只有队长可以修改队伍信息")
	}
	if err := changeTeamName(tx, teamID, name); err != nil {
		return err
	}
	return tx.Commit()
}

func changeTeamName(tx *sql.Tx, teamID, name string) error {
	if err := checkProfileUpdate(tx, teamProfileContests, teamID); err != nil {
		return err
	}
	_, err := tx.Exec("UPDATE teams SET name = ?, updated_at = ? WHERE id = ?", name, time.Now(), teamID)
	return teamNameWriteError(err)
}

func teamNameWriteError(err error) error {
	var duplicate *mysql.MySQLError
	if errors.As(err, &duplicate) && duplicate.Number == 1062 {
		return apperr.New(apperr.ErrConflict, "队伍名称已存在")
	}
	return err
}

func (r *TeamRepository) ResetTeamInviteCode(userID string) (string, error) {
	code := r.GenerateInviteCode()
	result, err := r.db.Exec(`UPDATE teams SET invite_code = ?, invite_member_joined = FALSE
		WHERE leader_id = ? AND dissolved_at IS NULL`, code, userID)
	if err != nil {
		return "", teamInviteWriteError(err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if count == 0 {
		return "", apperr.New(apperr.ErrForbidden, "只有队长可以生成一次性邀请")
	}
	return code, nil
}

func (r *TeamRepository) rotateTeamInviteCode(tx *sql.Tx, teamID string, memberJoined bool) error {
	_, err := tx.Exec(`UPDATE teams SET invite_code = ?, invite_member_joined = ? WHERE id = ?`,
		r.GenerateInviteCode(), memberJoined, teamID)
	return teamInviteWriteError(err)
}

func teamInviteWriteError(err error) error {
	var duplicate *mysql.MySQLError
	if errors.As(err, &duplicate) && duplicate.Number == 1062 {
		return apperr.New(apperr.ErrConflict, "邀请码生成冲突，请重试")
	}
	return err
}

// KickMember 踢出成员
func (r *TeamRepository) KickMember(teamID, actorID, userID string) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	leader, err := lockActiveTeamLeader(tx, teamID)
	if err != nil {
		return err
	}
	if leader.String != actorID {
		return apperr.New(apperr.ErrForbidden, "只有队长可以踢出成员")
	}
	if err := ensureTeamRosterCanChange(tx, teamID); err != nil {
		return err
	}

	// 1. 检查被踢用户是否在队伍中
	var memberTeamID string
	var role string
	err = tx.QueryRow("SELECT team_id, role_in_team FROM team_members WHERE user_id = ?", userID).Scan(&memberTeamID, &role)
	if err == sql.ErrNoRows {
		return apperr.New(apperr.ErrNotFound, "成员不存在或不在队伍中")
	}
	if err != nil {
		return err
	}
	if memberTeamID != teamID {
		return apperr.New(apperr.ErrForbidden, "该成员不属于你的队伍")
	}
	if role == "leader" {
		return apperr.New(apperr.ErrBadRequest, "不能踢出队长")
	}

	if err := removeTeamMember(tx, teamID, userID); err != nil {
		return err
	}
	if err := r.rotateTeamInviteCode(tx, teamID, false); err != nil {
		return err
	}

	return tx.Commit()
}

// LeaveTeam 退出队伍
func (r *TeamRepository) LeaveTeam(userID string) error {
	var teamID string
	err := r.db.QueryRow("SELECT team_id FROM team_members WHERE user_id = ?", userID).Scan(&teamID)
	if err == sql.ErrNoRows {
		return apperr.New(apperr.ErrNotFound, "你不在任何队伍中")
	}
	if err != nil {
		return err
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockMutableTeamRoster(tx, teamID); err != nil {
		return err
	}

	var role string
	err = tx.QueryRow("SELECT role_in_team FROM team_members WHERE team_id = ? AND user_id = ?", teamID, userID).Scan(&role)
	if err == sql.ErrNoRows {
		return apperr.New(apperr.ErrNotFound, "你不在任何队伍中")
	}
	if err != nil {
		return err
	}

	if role == "leader" {
		return apperr.New(apperr.ErrBadRequest, "队长不能直接退出，请先解散队伍或转让队长")
	}

	if err := removeTeamMember(tx, teamID, userID); err != nil {
		return err
	}
	if err := r.rotateTeamInviteCode(tx, teamID, false); err != nil {
		return err
	}

	return tx.Commit()
}

// DissolveTeam 解散队伍
func (r *TeamRepository) DissolveTeam(userID string) error {
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var teamID string
	err = tx.QueryRow("SELECT id FROM teams WHERE leader_id = ? AND dissolved_at IS NULL FOR UPDATE", userID).Scan(&teamID)
	if err == sql.ErrNoRows {
		return apperr.New(apperr.ErrForbidden, "仅队长可以解散队伍")
	}
	if err != nil {
		return err
	}
	if err := ensureTeamRosterCanChange(tx, teamID); err != nil {
		return err
	}
	// 撤销未开始赛事的报名，保留已经结束的赛事名单和成绩。
	if _, err := tx.Exec(`
		DELETE cs FROM contest_scores cs
		JOIN contests c ON c.id = cs.contest_id
		WHERE cs.team_id = ? AND cs.score = 0 AND cs.solved_count = 0
		  AND (c.start_time IS NULL OR c.start_time > CURRENT_TIMESTAMP)
		  AND (c.end_time IS NULL OR c.end_time > CURRENT_TIMESTAMP)
	`, teamID); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		DELETE cp FROM contest_participants cp
		JOIN contests c ON c.id = cp.contest_id
		WHERE cp.team_id = ?
		  AND (c.start_time IS NULL OR c.start_time > CURRENT_TIMESTAMP)
		  AND (c.end_time IS NULL OR c.end_time > CURRENT_TIMESTAMP)
	`, teamID); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM team_members WHERE team_id = ?", teamID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE team_membership_history SET ended_at = CURRENT_TIMESTAMP(6)
		WHERE team_id = ? AND ended_at IS NULL`, teamID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE teams SET dissolved_at = CURRENT_TIMESTAMP, last_dissolved_leader_id = leader_id,
		invite_code = NULL, invite_member_joined = FALSE WHERE id = ?`, teamID); err != nil {
		return err
	}

	return tx.Commit()
}

func lockMutableTeamRoster(tx *sql.Tx, teamID string) error {
	if _, err := lockActiveTeamLeader(tx, teamID); err != nil {
		return err
	}
	return ensureTeamRosterCanChange(tx, teamID)
}

func ensureTeamRosterCanChange(tx *sql.Tx, teamID string) error {
	var frozen bool
	if err := tx.QueryRow(`
		SELECT EXISTS(SELECT 1 FROM contest_participants cp
			JOIN contests c ON c.id = cp.contest_id
			WHERE cp.team_id = ? AND cp.status = 'approved'
			  AND c.start_time <= CURRENT_TIMESTAMP
			  AND (c.end_time IS NULL OR c.end_time > CURRENT_TIMESTAMP))
	`, teamID).Scan(&frozen); err != nil {
		return err
	}
	if frozen {
		return apperr.New(apperr.ErrConflict, "队伍正在参加赛事，成员名单已冻结")
	}
	return nil
}

func removeTeamMember(tx *sql.Tx, teamID, userID string) error {
	var mustKeepMember bool
	if err := tx.QueryRow(`
		SELECT COUNT(*) <= 2 AND EXISTS (
			SELECT 1 FROM contest_participants cp JOIN contests c ON c.id = cp.contest_id
			WHERE cp.team_id = ? AND cp.status IN ('pending', 'approved')
			  AND (c.start_time IS NULL OR c.start_time > CURRENT_TIMESTAMP)
			  AND (c.end_time IS NULL OR c.end_time > CURRENT_TIMESTAMP)
		)
		FROM team_members WHERE team_id = ?
	`, teamID, teamID).Scan(&mustKeepMember); err != nil {
		return err
	}
	if mustKeepMember {
		return apperr.New(apperr.ErrConflict, "参赛队伍至少需要 2 人，请先取消赛事报名")
	}
	if _, err := tx.Exec("DELETE FROM team_members WHERE team_id = ? AND user_id = ?", teamID, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE team_membership_history SET ended_at = CURRENT_TIMESTAMP(6)
		WHERE team_id = ? AND user_id = ? AND ended_at IS NULL`, teamID, userID); err != nil {
		return err
	}
	_, err := tx.Exec(`
		DELETE roster FROM contest_roster_members roster
		JOIN contest_participants cp ON cp.id = roster.participant_id
		JOIN contests c ON c.id = cp.contest_id
		WHERE cp.team_id = ? AND roster.user_id = ?
		  AND (c.start_time IS NULL OR c.start_time > CURRENT_TIMESTAMP)
		  AND (c.end_time IS NULL OR c.end_time > CURRENT_TIMESTAMP)
	`, teamID, userID)
	return err
}

// GetTeamByUserID 获取用户所属的队伍
func (r *TeamRepository) GetTeamByUserID(userID string) (*models.Team, error) {
	tx, err := r.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var teamID sql.NullString
	err = tx.QueryRow("SELECT team_id FROM team_members WHERE user_id = ?", userID).Scan(&teamID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, apperr.New(apperr.ErrNotFound, "不在队伍中")
		}
		return nil, err
	}
	if !teamID.Valid {
		return nil, apperr.New(apperr.ErrNotFound, "不在队伍中")
	}

	team, err := getTeamByID(tx, teamID.String, userID)
	if err != nil {
		return nil, err
	}

	team.Members, err = getTeamMembers(tx, team.ID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return team, nil
}

// GetAllTeams 获取所有团队（用于排行榜同步）
func (r *TeamRepository) GetAllTeams() ([]*models.Team, error) {
	var teams []*models.Team
	query := `
		SELECT t.id, t.name, t.leader_id,
		       COALESCE(SUM(u.score), 0) as total_score, 
		       COALESCE(SUM(u.solved_count), 0) as total_solved, 
		       t.created_at, t.updated_at
		FROM teams t
		LEFT JOIN team_members tm ON t.id = tm.team_id
		LEFT JOIN users u ON tm.user_id = u.id
		WHERE t.dissolved_at IS NULL
		GROUP BY t.id
		ORDER BY total_score DESC, total_solved DESC
	`

	rows, err := r.db.Query(query)
	if err != nil {
		return nil, fmt.Errorf("查询所有团队失败: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		team := &models.Team{}
		err := rows.Scan(
			&team.ID, &team.Name, &team.LeaderID,
			&team.Score, &team.SolvedCount, &team.CreatedAt, &team.UpdatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("扫描团队行失败: %w", err)
		}
		teams = append(teams, team)
	}

	return teams, nil
}
