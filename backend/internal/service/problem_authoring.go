package service

import (
	"fmt"
	"strings"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/utils"
)

func (s *ProblemService) SaveBasic(problemID string, req models.UpdateProblemBasicRequest) error {
	req.Type = NormalizeProblemType(req.Type)
	req.DeployMode = strings.ToLower(strings.TrimSpace(req.DeployMode))
	req.Category = NormalizeProblemCategory(req.Category)
	if req.Type == "" || req.Category == "" || (req.DeployMode != "shared" && req.DeployMode != "per_user") {
		return apperr.New(apperr.ErrBadRequest, "type/deploy_mode 不合法")
	}
	if strings.TrimSpace(req.Title) == "" || strings.TrimSpace(req.Difficulty) == "" {
		return apperr.New(apperr.ErrBadRequest, "title/category/difficulty 不能为空")
	}
	req.Difficulty = strings.ToLower(strings.TrimSpace(req.Difficulty))
	rng, ok := models.GetDifficultyRange(req.Difficulty)
	if !ok {
		return apperr.New(apperr.ErrBadRequest, "difficulty 仅支持 easy/medium/hard/expert")
	}
	if req.PlatformScore < rng.Min || req.PlatformScore > rng.Max {
		return apperr.New(apperr.ErrBadRequest, fmt.Sprintf("platform_score 必须在 [%d,%d] 区间内（难度=%s）", rng.Min, rng.Max, req.Difficulty))
	}
	if len(req.Tags) == 0 {
		req.Tags = []string{req.Category}
	}
	return s.problemRepo.UpdateProblemBasic(problemID, &req)
}

func (s *ProblemService) SaveFlag(problemID string, req models.SaveProblemFlagRequest) error {
	req.FlagRule = utils.NormalizeFlagRule(req.FlagRule)
	req.FlagType = strings.ToLower(strings.TrimSpace(req.FlagType))
	if req.FlagType == "" {
		req.FlagType = "static"
	}
	req.FlagInject = strings.ToLower(strings.TrimSpace(req.FlagInject))
	if req.FlagInject == "" {
		req.FlagInject = "env"
	}
	if req.FlagRule == "" || (req.FlagType != "static" && req.FlagType != "dynamic") || (req.FlagInject != "env" && req.FlagInject != "sidecar") {
		return apperr.New(apperr.ErrBadRequest, "flag_rule/flag_type/flag_inject 不合法")
	}
	pattern := req.FlagRule == utils.FlagRuleRegex || req.FlagRule == utils.FlagRuleContains
	if req.FlagType == "dynamic" {
		if pattern {
			return apperr.New(apperr.ErrBadRequest, "dynamic flag 不支持 regex/contains 规则")
		}
		req.FlagValue = ""
	} else {
		req.FlagValue = strings.TrimSpace(req.FlagValue)
		if req.FlagValue == "" {
			return apperr.New(apperr.ErrBadRequest, "static flag 必须提供 flag_value")
		}
		if pattern {
			if err := utils.ValidateFlagPattern(req.FlagRule, req.FlagValue); err != nil {
				return apperr.Wrap(apperr.ErrBadRequest, err.Error(), err)
			}
		}
	}
	return s.problemRepo.UpsertProblemFlag(problemID, &req)
}

func (s *ProblemService) SaveContainer(problemID string, req models.SaveProblemContainerRequest) error {
	if strings.TrimSpace(req.ImageName) == "" {
		return apperr.New(apperr.ErrBadRequest, "image_name 不能为空")
	}
	if req.ChallengePort <= 0 {
		return apperr.New(apperr.ErrBadRequest, "challenge_port 必须大于 0")
	}
	hasSidecarImage := req.SidecarImage != nil && strings.TrimSpace(*req.SidecarImage) != ""
	hasSidecarPort := req.SidecarPort != nil && *req.SidecarPort > 0
	if hasSidecarImage != hasSidecarPort {
		return apperr.New(apperr.ErrBadRequest, "sidecar 已默认注入 nginx:alpine，不再接受自定义配置")
	}
	return s.problemRepo.UpsertProblemContainer(problemID, &req)
}
