package models

import (
	"math/big"
	"time"
)

// Contest 赛事模型。
type Contest struct {
	ID                 string     `json:"id"`
	Title              string     `json:"title"`
	Description        string     `json:"description"`
	CoverImage         string     `json:"cover_image"`
	Visibility         string     `json:"visibility"`
	CreatedBy          *string    `json:"created_by,omitempty"`
	StartTime          *time.Time `json:"start_time,omitempty"`
	EndTime            *time.Time `json:"end_time,omitempty"`
	ScoringType        string     `json:"scoring_type"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	CancelledAt        *time.Time `json:"cancelled_at,omitempty"`
	CancellationReason string     `json:"cancellation_reason,omitempty"`
}

// ContestView 表示赛事和当前用户有效的赛事身份。
type ContestView struct {
	Contest
	IsParticipant   bool   `json:"is_participant"`
	AdminRole       string `json:"admin_role,omitempty"`
	SummaryOnly     bool   `json:"summary_only,omitempty"`
	ServerTime      string `json:"server_time,omitempty"`
	RoundID         string `json:"round_id,omitempty"`
	ScheduleVersion uint64 `json:"schedule_version,omitempty"`
}

func (c *ContestView) CanReadRestricted() bool {
	return c.IsParticipant || c.AdminRole == ContestAdminRoleAdmin || c.AdminRole == ContestAdminRoleObserver
}

func (c *Contest) IsRunningAt(at time.Time) bool {
	return c.CancelledAt == nil && (c.StartTime == nil || !at.Before(*c.StartTime)) && (c.EndTime == nil || at.Before(*c.EndTime))
}

func (c *ContestView) CanReadChallengesAt(at time.Time) bool {
	return c.AdminRole == ContestAdminRoleAdmin || c.AdminRole == ContestAdminRoleObserver || (c.IsParticipant && c.IsRunningAt(at))
}

// PublicView 隐去邀请制赛事未向当前用户公开的内容。
func (c *ContestView) PublicView() *ContestView {
	if c.Visibility != "invite_only" || c.CanReadRestricted() {
		return c
	}
	summary := *c
	summary.Description = ""
	summary.CoverImage = ""
	summary.ScoringType = ""
	summary.CreatedBy = nil
	summary.CancellationReason = ""
	summary.SummaryOnly = true
	return &summary
}

// CreateContestRequest 创建赛事请求。
type CreateContestRequest struct {
	Title       string     `json:"title"`
	Description string     `json:"description"`
	CoverImage  string     `json:"cover_image"`
	Visibility  string     `json:"visibility"`
	StartTime   *time.Time `json:"start_time"`
	EndTime     *time.Time `json:"end_time"`
	ScoringType string     `json:"scoring_type"`
}

// UpdateContestRequest 更新赛事请求。
type UpdateContestRequest struct {
	Title       string     `json:"title"`
	Description string     `json:"description"`
	CoverImage  string     `json:"cover_image"`
	Visibility  string     `json:"visibility"`
	StartTime   *time.Time `json:"start_time"`
	EndTime     *time.Time `json:"end_time"`
	ScoringType string     `json:"scoring_type"`
}

// ContestChallenge 赛事题目实例（contest_challenges 表行）。
// v2.1 模板-实例分离的关键模型：每场赛事可独立定义计分参数。
type ContestChallenge struct {
	ID             string    `json:"id"`
	ContestID      string    `json:"contest_id"`
	ProblemID      string    `json:"problem_id"`
	ContestScore   int       `json:"contest_score"`
	IsDynamicScore bool      `json:"is_dynamic_score"`
	InitialScore   *int      `json:"initial_score,omitempty"`
	MinScore       *int      `json:"min_score,omitempty"`
	DecayConstant  *int      `json:"decay_constant,omitempty"`
	SortOrder      int       `json:"sort_order"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ScoreForSolveCount 返回当前解题主体总数对应的题分。
func (c *ContestChallenge) ScoreForSolveCount(solveCount int) int {
	if c == nil {
		return 0
	}
	if !c.IsDynamicScore || c.InitialScore == nil || c.MinScore == nil || c.DecayConstant == nil {
		return c.ContestScore
	}

	initial, minimum, decay := *c.InitialScore, *c.MinScore, *c.DecayConstant
	if solveCount <= 0 || decay <= 0 {
		return initial
	}
	if solveCount >= decay {
		return minimum
	}
	// 对分值向上取整等价于对扣减分向下取整。整数运算可保留恰好整除的结果。
	count := big.NewInt(int64(solveCount))
	denominator := big.NewInt(int64(decay))
	count.Mul(count, count)
	denominator.Mul(denominator, denominator)
	discount := big.NewInt(int64(initial - minimum))
	discount.Mul(discount, count).Quo(discount, denominator)
	return initial - int(discount.Int64())
}

// ContestChallengeBindRequest 赛事题目编排（绑定）请求。
// v2.1：用 5 个独立字段替代旧 score_override 单一字段。
type ContestChallengeBindRequest struct {
	ChallengeID    string `json:"challenge_id"`
	ContestScore   *int   `json:"contest_score"`
	IsDynamicScore bool   `json:"is_dynamic_score"`
	InitialScore   *int   `json:"initial_score"`
	MinScore       *int   `json:"min_score"`
	DecayConstant  *int   `json:"decay_constant"`
	SortOrder      *int   `json:"sort_order"`
}

// UpdateContestChallengeRequest 更新已绑定的赛事题目计分配置。
type UpdateContestChallengeRequest struct {
	ContestScore   *int  `json:"contest_score"`
	IsDynamicScore *bool `json:"is_dynamic_score"`
	InitialScore   *int  `json:"initial_score"`
	MinScore       *int  `json:"min_score"`
	DecayConstant  *int  `json:"decay_constant"`
	SortOrder      *int  `json:"sort_order"`
}

// JoinContestRequest 报名赛事请求。
type JoinContestRequest struct {
	TeamID     *string `json:"team_id"`
	InviteCode string  `json:"invite_code"`
}

type ContestInvitation struct {
	ID            string     `json:"id"`
	ExpiresAt     time.Time  `json:"expires_at"`
	UsesRemaining int        `json:"uses_remaining"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
}

type ContestEnrollment struct {
	Status string  `json:"status"`
	TeamID *string `json:"team_id,omitempty"`
}

type ContestEnrollmentPolicy struct {
	ReviewRequired bool   `json:"review_required"`
	MaxEntries     uint32 `json:"max_entries"`
}

// LeaveContestRequest 退赛请求。
type LeaveContestRequest struct {
	TeamID *string `json:"team_id"`
}

// ContestChallengeView 赛事题目展示结构（user 视角）。
type ContestChallengeView struct {
	ID             string `json:"id"`
	ProblemID      string `json:"problem_id"`
	Title          string `json:"title"`
	Category       string `json:"category"`
	Difficulty     string `json:"difficulty"`
	ContestScore   int    `json:"contest_score"`
	CurrentScore   int    `json:"current_score"`
	IsDynamicScore bool   `json:"is_dynamic_score"`
	InitialScore   *int   `json:"initial_score,omitempty"`
	MinScore       *int   `json:"min_score,omitempty"`
	DecayConstant  *int   `json:"decay_constant,omitempty"`
	SolveCount     int    `json:"solve_count"`
	IsSolved       bool   `json:"is_solved"`
	IsLocked       bool   `json:"is_locked,omitempty"`
	SortOrder      int    `json:"sort_order"`
}

// ContestScoreboardEntry 赛事榜条目，兼容个人/团队榜。
type ContestScoreboardEntry struct {
	Rank          int        `json:"rank"`
	UserID        *string    `json:"user_id,omitempty"`
	TeamID        *string    `json:"team_id,omitempty"`
	Username      *string    `json:"username,omitempty"`
	DisplayName   *string    `json:"display_name,omitempty"`
	Name          *string    `json:"name,omitempty"`
	Score         int        `json:"score"`
	SolvedCount   int        `json:"solved_count"`
	LastSolveTime *time.Time `json:"last_solve_time,omitempty"`
}

// ContestParticipantScope 赛事提交计分主体（个人或团队）。
type ContestParticipantScope struct {
	UserID *string
	TeamID *string
}

type ContestHistoryEntry struct {
	ContestID        string    `json:"contest_id"`
	Title            string    `json:"title"`
	EndTime          time.Time `json:"end_time"`
	Rank             int       `json:"rank"`
	Score            int       `json:"score"`
	ParticipantCount int       `json:"participant_count"`
	Team             bool      `json:"team"`
}

// ContestParticipantItem 赛事参赛者条目。
type ContestParticipantItem struct {
	ID           string    `json:"id"`
	ContestID    string    `json:"contest_id"`
	UserID       *string   `json:"user_id,omitempty"`
	TeamID       *string   `json:"team_id,omitempty"`
	Username     *string   `json:"username,omitempty"`
	DisplayName  *string   `json:"display_name,omitempty"`
	TeamName     *string   `json:"team_name,omitempty"`
	Status       string    `json:"status"`
	RegisteredAt time.Time `json:"registered_at"`
}

// ContestSubmissionItem 赛事提交记录条目。
type ContestSubmissionItem struct {
	ID           string    `json:"id"`
	UserID       *string   `json:"user_id,omitempty"`
	TeamID       *string   `json:"team_id,omitempty"`
	ProblemID    string    `json:"problem_id"`
	ContestID    *string   `json:"contest_id,omitempty"`
	IsCorrect    bool      `json:"is_correct"`
	ScoreAwarded int       `json:"score_awarded"`
	IPAddress    *string   `json:"ip_address,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	Username     *string   `json:"username,omitempty"`
	DisplayName  *string   `json:"display_name,omitempty"`
	TeamName     *string   `json:"team_name,omitempty"`
	ProblemTitle *string   `json:"problem_title,omitempty"`
}
