package models

import "time"

const DefaultTeamIntroduction = "oh!flag!!"

type Team struct {
	ID                   string             `json:"id"`
	Name                 string             `json:"name"`
	InviteCode           string             `json:"invite_code,omitempty"`
	InviteMemberJoined   bool               `json:"invite_member_joined,omitempty"`
	LeaderID             string             `json:"leader_id"`
	Score                int                `json:"score"`
	SolvedCount          int                `json:"solved_count"`
	CreatedAt            time.Time          `json:"created_at"`
	UpdatedAt            time.Time          `json:"updated_at"`
	DissolvedAt          *time.Time         `json:"dissolved_at,omitempty"`
	CanReactivate        bool               `json:"can_reactivate,omitempty"`
	Introduction         string             `json:"introduction"`
	IntroductionRevision int                `json:"introduction_revision"`
	CanEditIntroduction  bool               `json:"can_edit_introduction,omitempty"`
	Members              []*TeamMemberUser  `json:"members,omitempty"`
	MembershipHistory    []TeamMemberPeriod `json:"membership_history,omitempty"`
	ProfileLockedUntil   *time.Time         `json:"profile_locked_until,omitempty"`
}

type TeamMemberPeriod struct {
	ID          string     `json:"id"`
	Username    string     `json:"username,omitempty"`
	DisplayName string     `json:"display_name"`
	RoleInTeam  string     `json:"role_in_team"`
	StartedAt   time.Time  `json:"started_at"`
	EndedAt     *time.Time `json:"ended_at"`
}

type TeamMemberUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	AvatarURL   string `json:"avatar_url"`
	Score       int    `json:"score"`
	SolvedCount int    `json:"solved_count"`
	RoleInTeam  string `json:"role_in_team"`
}

type TeamMember struct {
	TeamID     string    `json:"team_id"`
	UserID     string    `json:"user_id"`
	RoleInTeam string    `json:"role_in_team"` // leader, member
	JoinedAt   time.Time `json:"joined_at"`
}

type CreateTeamRequest struct {
	Name string `json:"name"`
}

type JoinTeamRequest struct {
	InviteCode string `json:"invite_code"`
}

type TransferTeamCaptainRequest struct {
	UserID string `json:"user_id" binding:"required,uuid"`
}

type ReactivateTeamRequest struct {
	Name string `json:"name"`
}

type UpdateTeamIntroductionRequest struct {
	Introduction *string `json:"introduction" binding:"required"`
	Revision     int     `json:"revision" binding:"required,min=1"`
}

type TeamCreationEligibility struct {
	PlatformScore           int    `json:"platform_score"`
	MinimumPlatformScore    int64  `json:"minimum_platform_score"`
	RemainingCreations      *int   `json:"remaining_creations"`
	CreatedCount            int    `json:"created_count"`
	FirstMembership         string `json:"first_membership_status"`
	CreationHistoryVerified bool   `json:"creation_history_verified"`
	CanCreate               bool   `json:"can_create"`
}

type ReviewTeamCreationEligibilityRequest struct {
	CreatedCount          *int   `json:"created_count"`
	FirstMembershipStatus string `json:"first_membership_status"`
	Reason                string `json:"reason"`
}

type TeamLeaderboardEntry struct {
	Rank        int     `json:"rank"`
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	TotalScore  int     `json:"total_score"`
	AvgScore    float64 `json:"avg_score"`
	MemberCount int     `json:"member_count"`
}

type UpdateTeamRequest struct {
	Name string `json:"name"`
}

type KickMemberRequest struct {
	UserID string `json:"user_id"`
}
