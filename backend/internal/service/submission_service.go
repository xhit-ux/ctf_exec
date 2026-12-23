package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/utils"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// SubmissionService 提交服务接口
type SubmissionService interface {
	SubmitFlag(userID string, problemID string, flag string, contestID *string, clientIP string) (*models.Submission, error)
	SubmitContestFlag(ctx context.Context, userID string, req *models.CreateSubmissionRequest, receivedAt time.Time, clientIP string) (*models.ContestSubmissionReceipt, error)
	GetContestSubmissionReceipt(ctx context.Context, contestID, userID, requestID string) (*models.ContestSubmissionReceipt, error)
	GetMySubmissions(userID string) ([]*models.Submission, error)
}

// SubmissionServiceImpl 提交服务实现
type SubmissionServiceImpl struct {
	submissionRepo *repository.SubmissionRepository
	problemRepo    *repository.ProblemRepository
	contestSvc     ContestService
	redisClient    *redis.Client
	rateLimit      int
	windowSeconds  int
}

// NewSubmissionService 创建提交服务实例
func NewSubmissionService(
	submissionRepo *repository.SubmissionRepository,
	problemRepo *repository.ProblemRepository,
	contestSvc ContestService,
	redisClient *redis.Client,
	rateLimit int,
	windowSeconds int,
) *SubmissionServiceImpl {
	return &SubmissionServiceImpl{
		submissionRepo: submissionRepo,
		problemRepo:    problemRepo,
		contestSvc:     contestSvc,
		redisClient:    redisClient,
		rateLimit:      rateLimit,
		windowSeconds:  windowSeconds,
	}
}

// SubmitFlag 提交 flag
func (s *SubmissionServiceImpl) SubmitFlag(userID string, problemID string, flag string, contestID *string, clientIP string) (*models.Submission, error) {
	receivedAt := time.Now()
	if err := validateSubmissionInput(problemID, flag); err != nil {
		return nil, err
	}
	if contestID != nil {
		scopeID := strings.TrimSpace(*contestID)
		if scopeID == "" {
			contestID = nil
		} else {
			contestID = &scopeID
		}
	}

	// 获取题目元数据并校验提交可见性策略。
	problemMeta, err := s.problemRepo.GetProblemSubmissionMeta(problemID)
	if err != nil {
		if errors.Is(err, apperr.ErrNotFound) {
			return nil, apperr.New(apperr.ErrBadRequest, "题目不存在")
		}
		return nil, apperr.Wrap(apperr.ErrInternal, "查询题目失败", err)
	}

	if err := validateProblemSubmissionPolicy(problemMeta, contestID); err != nil {
		return nil, err
	}
	if contestID == nil || strings.TrimSpace(*contestID) == "" {
		if err := s.problemRepo.RequirePracticeProblemAccess(problemID, userID, true); err != nil {
			return nil, err
		}
	}

	var contestScope *models.ContestParticipantScope
	rateKey := "submission:rate_limit:" + userID
	if contestID != nil {
		if s.contestSvc == nil {
			return nil, apperr.New(apperr.ErrBadRequest, "赛事服务不可用")
		}
		scope, err := s.contestSvc.ValidateContestSubmission(*contestID, userID, problemID, receivedAt)
		if err != nil {
			return nil, err
		}
		contestScope = scope
		rateKey = contestSubmissionRateKey(*contestID, userID, scope.TeamID)
	}

	if err := s.reserveSubmission(rateKey); err != nil {
		return nil, err
	}
	isCorrect, evalErr := s.evaluateFlagForSubmission(userID, problemMeta, flag)
	if evalErr != nil {
		return nil, evalErr
	}

	// 创建提交请求
	req := &models.CreateSubmissionRequest{
		ProblemID: problemID,
		Flag:      flag,
		TeamID:    nil,
		ContestID: contestID,
		IsCorrect: isCorrect,
		IPAddress: clientIP,
	}
	if contestScope != nil {
		req.TeamID = contestScope.TeamID
	}

	// 保存提交记录
	submission, err := s.submissionRepo.CreateSubmission(userID, req, problemMeta.PlatformScore)
	if err != nil {
		if errors.Is(err, apperr.ErrConflict) || errors.Is(err, apperr.ErrForbidden) || errors.Is(err, apperr.ErrNotFound) {
			return nil, err
		}
		return nil, apperr.Wrap(apperr.ErrInternal, "保存提交记录失败", err)
	}

	// 设置提交标题
	submission.ProblemTitle = problemMeta.Title

	return submission, nil
}

// evaluateFlagForSubmission 是 SubmitFlag 的判题入口。
// 路由 4 条评估链路（flag_mode_explain.md Part 4）：
//
//  1. static  + exact|case_insensitive  → utils.EvaluateFlag(rule, hash, "", submitted)
//  2. static  + regex|contains          → utils.EvaluateFlag(rule, "", pattern, submitted)
//  3. dynamic + exact|case_insensitive  → 取 challenge_instances.flag_value 即席比对
//  4. dynamic + regex|contains          → 不允许（DB CHECK + handler/repo 已拦截）
func (s *SubmissionServiceImpl) evaluateFlagForSubmission(userID string, meta *models.ProblemSubmissionMeta, submitted string) (bool, error) {
	flagType := strings.ToLower(strings.TrimSpace(meta.FlagType))
	rule := utils.NormalizeFlagRule(meta.FlagRule)
	if rule == "" {
		return false, apperr.New(apperr.ErrInternal, "题目 flag_rule 不合法")
	}

	if flagType == "dynamic" {
		if rule == utils.FlagRuleRegex || rule == utils.FlagRuleContains {
			return false, apperr.New(apperr.ErrInternal, "dynamic flag 不支持 regex/contains 规则")
		}
		flagValue, err := s.problemRepo.GetActiveInstanceFlagValue(userID, meta.ID)
		if err != nil {
			return false, apperr.Wrap(apperr.ErrInternal, "查询实例 flag 失败", err)
		}
		if flagValue == "" {
			return false, apperr.New(apperr.ErrBadRequest, "请先启动题目实例后再提交 flag")
		}
		// 即席 hash 比对（保持与 static 相同的判题路径）。
		dynamicHash, hashErr := utils.PrepareStaticFlagHash(rule, flagValue)
		if hashErr != nil {
			return false, apperr.Wrap(apperr.ErrInternal, "动态 flag 哈希失败", hashErr)
		}
		matched, evalErr := utils.EvaluateFlag(rule, dynamicHash, "", submitted)
		if evalErr != nil {
			return false, apperr.Wrap(apperr.ErrInternal, "动态 flag 评估失败", evalErr)
		}
		return matched, nil
	}

	// static 路径：根据 rule 决定走 hash 还是 pattern。
	switch rule {
	case utils.FlagRuleExact, utils.FlagRuleCaseInsensitive:
		matched, evalErr := utils.EvaluateFlag(rule, meta.FlagHash, "", submitted)
		if evalErr != nil {
			return false, apperr.Wrap(apperr.ErrInternal, "flag 评估失败", evalErr)
		}
		return matched, nil
	case utils.FlagRuleRegex, utils.FlagRuleContains:
		matched, evalErr := utils.EvaluateFlag(rule, "", meta.FlagPattern, submitted)
		if evalErr != nil {
			return false, apperr.Wrap(apperr.ErrInternal, "flag 评估失败", evalErr)
		}
		return matched, nil
	default:
		return false, apperr.New(apperr.ErrInternal, "不支持的 flag_rule")
	}
}

func validateSubmissionInput(problemID string, flag string) error {
	if strings.TrimSpace(problemID) == "" {
		return apperr.New(apperr.ErrBadRequest, "无效的题目 ID")
	}
	if strings.TrimSpace(flag) == "" {
		return apperr.New(apperr.ErrBadRequest, "Flag 不能为空")
	}
	if utf8.RuneCountInString(flag) > 1024 {
		return apperr.New(apperr.ErrBadRequest, "Flag 最多为 1024 个字符")
	}
	return nil
}

func validateProblemSubmissionPolicy(problem *models.ProblemSubmissionMeta, contestID *string) error {
	if problem == nil {
		return apperr.New(apperr.ErrBadRequest, "题目元数据为空")
	}

	if problem.Status != "ready" {
		return apperr.New(apperr.ErrForbidden, "题目当前不可提交")
	}

	return nil
}

// GetMySubmissions 获取用户的提交记录
func (s *SubmissionServiceImpl) GetMySubmissions(userID string) ([]*models.Submission, error) {
	submissions, err := s.submissionRepo.GetSubmissionsByUserID(userID)
	if err != nil {
		return nil, apperr.Wrap(apperr.ErrInternal, "获取提交记录失败", err)
	}

	return submissions, nil
}

func contestSubmissionRateKey(contestID, userID string, teamID *string) string {
	prefix := "submission:rate_limit:contest:" + contestID
	if teamID != nil {
		return prefix + ":team:" + *teamID
	}
	return prefix + ":user:" + userID
}

var reserveSubmissionScript = redis.NewScript(`
	local clock = redis.call('TIME')
	local now = tonumber(clock[1]) + tonumber(clock[2]) / 1000000
	local window = tonumber(ARGV[1])
	local limit = tonumber(ARGV[2])
	redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now - window)
	if redis.call('ZCARD', KEYS[1]) >= limit then
		local oldest = redis.call('ZRANGE', KEYS[1], 0, 0, 'WITHSCORES')
		return math.max(1, math.ceil(tonumber(oldest[2]) + window - now))
	end
	redis.call('ZADD', KEYS[1], now, ARGV[3])
	redis.call('EXPIRE', KEYS[1], window)
	return 0
`)

func (s *SubmissionServiceImpl) reserveSubmission(key string) error {
	remaining, err := reserveSubmissionScript.Run(context.Background(), s.redisClient, []string{key},
		s.windowSeconds, s.rateLimit, uuid.NewString()).Int()
	if err != nil {
		return apperr.Wrap(apperr.ErrInternal, "记录提交频率失败", err)
	}
	if remaining > 0 {
		return apperr.NewWithRetryAfter(apperr.ErrTooManyRequests,
			fmt.Sprintf("提交过于频繁，请在 %d 秒后重试", remaining), remaining)
	}
	return nil
}
