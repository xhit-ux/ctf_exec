package service

import (
	"context"
	"crypto/rand"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
)

type ContestService interface {
	GetContestStatus(contest *models.Contest) string
	JoinContest(contestID, userID string, req models.JoinContestRequest) (string, error)
	IssueContestInvitation(contestID string, uses uint32, expires time.Time) (models.ContestInvitation, string, error)
	LeaveContest(contestID, userID string, teamID *string) error
	GetContestChallengesForUser(contestID, userID, userRole string) ([]*models.ContestChallengeView, error)
	GetContestScoreboard(contestID, boardType string, limit int) ([]*models.ContestScoreboardEntry, error)
	ValidateContestSubmission(contestID, userID, problemID string, receivedAt time.Time) (*models.ContestParticipantScope, error)
}

type ContestServiceImpl struct {
	contestRepo      *repository.ContestRepository
	contestAdminRepo repository.ContestAdminRepository
}

func NewContestService(contestRepo *repository.ContestRepository, contestAdminRepo repository.ContestAdminRepository) *ContestServiceImpl {
	return &ContestServiceImpl{
		contestRepo:      contestRepo,
		contestAdminRepo: contestAdminRepo,
	}
}

func (s *ContestServiceImpl) GetContestStatus(contest *models.Contest) string {
	return contestStatusAt(contest, time.Now())
}

func contestStatusAt(contest *models.Contest, at time.Time) string {
	if contest.CancelledAt != nil {
		return "cancelled"
	}
	if contest.StartTime != nil && at.Before(*contest.StartTime) {
		return "upcoming"
	}
	if contest.EndTime != nil && !at.Before(*contest.EndTime) {
		return "ended"
	}
	return "running"
}

func (s *ContestServiceImpl) JoinContest(contestID, userID string, req models.JoinContestRequest) (string, error) {
	req.InviteCode = strings.TrimSpace(req.InviteCode)
	return s.contestRepo.ApplyContestEnrollment(contestID, userID, req)
}

func (s *ContestServiceImpl) IssueContestInvitation(contestID string, uses uint32, expires time.Time) (models.ContestInvitation, string, error) {
	if uses == 0 || !expires.After(time.Now()) {
		return models.ContestInvitation{}, "", apperr.New(apperr.ErrBadRequest, "请填写有效的邀请次数和截止时间")
	}
	code := rand.Text()
	invite, err := s.contestRepo.CreateContestInvitation(contestID, code, int(uses), expires)
	return invite, code, err
}

func (s *ContestServiceImpl) LeaveContest(contestID, userID string, teamID *string) error {
	return s.contestRepo.LeaveContest(contestID, userID, teamID)
}

func (s *ContestServiceImpl) GetContestChallengesForUser(contestID, userID, userRole string) ([]*models.ContestChallengeView, error) {
	if _, err := s.contestRepo.EnsureContestRound(context.Background(), contestID); err != nil {
		return nil, err
	}
	contest, err := s.contestRepo.GetContestByID(contestID)
	if err != nil {
		return nil, err
	}

	if s.GetContestStatus(contest) == "upcoming" {
		role := models.NormalizeRole(userRole)
		if role != models.RoleRoot && role != models.RoleSiteAdmin {
			adminRole, err := s.contestAdminRepo.GetContestAdminRole(userID, contestID)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(adminRole) == "" {
				return nil, apperr.New(apperr.ErrForbidden, "赛事未开始，仅赛事管理员可查看题目")
			}
		}
	}

	items, err := s.contestRepo.ListContestChallengesForUser(contestID, userID)
	if err != nil {
		return nil, err
	}
	// 对动态计分题目：用 CTFd 公式覆盖 current_score。
	for _, it := range items {
		if it == nil {
			continue
		}
		cfg := &models.ContestChallenge{
			IsDynamicScore: it.IsDynamicScore,
			ContestScore:   it.ContestScore,
			InitialScore:   it.InitialScore,
			MinScore:       it.MinScore,
			DecayConstant:  it.DecayConstant,
		}
		it.CurrentScore = ComputeContestCurrentScore(cfg, it.SolveCount)
	}
	return items, nil
}

func (s *ContestServiceImpl) GetContestScoreboard(contestID, boardType string, limit int) ([]*models.ContestScoreboardEntry, error) {
	if _, err := s.contestRepo.GetContestByID(contestID); err != nil {
		return nil, err
	}

	if limit <= 0 || limit > 200 {
		limit = 50
	}

	return s.contestRepo.GetContestScoreboardFromDB(contestID, boardType == "team", limit)
}

func (s *ContestServiceImpl) ValidateContestSubmission(contestID, userID, problemID string, receivedAt time.Time) (*models.ContestParticipantScope, error) {
	if _, err := s.contestRepo.EnsureContestRound(context.Background(), contestID); err != nil {
		return nil, err
	}
	contest, err := s.contestRepo.GetContestByID(contestID)
	if err != nil {
		return nil, err
	}
	if contest.StartTime != nil && contest.EndTime != nil {
		return nil, apperr.New(apperr.ErrBadRequest, "正式赛事提交需要请求编号与轮次编号")
	}

	if contestStatusAt(contest, receivedAt) != "running" {
		return nil, apperr.New(apperr.ErrBadRequest, "赛事未处于进行中")
	}

	allowed, err := s.contestRepo.IsProblemInContest(contestID, problemID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, apperr.New(apperr.ErrBadRequest, "题目不在该赛事中")
	}

	scope, err := s.contestRepo.GetApprovedContestScope(contestID, userID)
	if err != nil {
		return nil, err
	}
	if scope == nil {
		return nil, apperr.New(apperr.ErrForbidden, "未报名该赛事")
	}

	return scope, nil
}

// ComputeContestCurrentScore 计算赛事题目的当前分值。
//
// CTFd 多项式衰减公式（v2.1 Part 3.2）：
//
//	current = max(min, ⌈ (min - initial) / decay² · N² + initial ⌉)
//
// 其中 N 为该题已解题主体数（含本次提交）。
// 当 is_dynamic_score = false 时，固定返回 contest_score。
func ComputeContestCurrentScore(cfg *models.ContestChallenge, solveCount int) int {
	return cfg.ScoreForSolveCount(solveCount)
}

func normalizeScoreMemberID(value interface{}) string {
	switch v := value.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	default:
		return fmt.Sprintf("%v", v)
	}
}
