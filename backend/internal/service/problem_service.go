package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/rabbitmq"
	"github.com/ctf_exec/backend/internal/repository"
)

var ErrProblemQueueUnavailable = errors.New("任务队列繁忙，请稍后重试")

type ProblemService struct {
	problemRepo *repository.ProblemRepository
	taskRepo    *repository.TaskRepository
	mq          *rabbitmq.Client
	queue       string
}

func NewProblemService(problemRepo *repository.ProblemRepository, taskRepo *repository.TaskRepository, mq *rabbitmq.Client, queue string) *ProblemService {
	return &ProblemService{problemRepo: problemRepo, taskRepo: taskRepo, mq: mq, queue: queue}
}

func (s *ProblemService) GetProblems(ctx context.Context, query models.ProblemListQuery) (models.ProblemListPage, error) {
	return s.problemRepo.ListPublicProblems(ctx, query)
}

func (s *ProblemService) GetProblemDetail(problemID, userID, role, contestID string) (*models.Problem, error) {
	if contestID != "" {
		return s.problemRepo.GetContestProblemByIDForUser(problemID, contestID, userID, role)
	}
	return s.problemRepo.GetProblemByIDForUser(problemID, userID)
}

func (s *ProblemService) CreateDraft(userID, role string, req models.CreateProblemDraftRequest) (string, error) {
	role = models.NormalizeRole(role)
	if role != models.RoleRoot && role != models.RoleSiteAdmin {
		return "", apperr.New(apperr.ErrForbidden, "仅 site_admin/root 可创建草稿")
	}
	req.Category = NormalizeProblemCategory(req.Category)
	if req.Category == "" {
		return "", apperr.New(apperr.ErrBadRequest, "category 不能为空")
	}
	req.Type = NormalizeProblemType(req.Type)
	if req.Type == "" {
		return "", apperr.New(apperr.ErrBadRequest, "type 仅支持 static/container_web/container_tcp")
	}
	return s.problemRepo.CreateProblemDraft(&req, userID)
}

func (s *ProblemService) GetPublishStatus(problemID string) (*models.ProblemPublishStatus, error) {
	return s.problemRepo.GetProblemPublishStatus(problemID)
}

func (s *ProblemService) PublishProblem(problemID string) (bool, error) {
	if err := s.problemRepo.RequireEditableProblemContent(problemID); err != nil {
		return false, err
	}
	detail, err := s.problemRepo.GetAdminProblemByID(problemID)
	if err != nil {
		return false, err
	}
	building, err := s.queueImageBuild(detail)
	if err != nil || building {
		return building, err
	}
	return false, s.problemRepo.PublishProblem(problemID)
}

func (s *ProblemService) queueImageBuild(detail *models.Problem) (bool, error) {
	if (detail.Type != "container_web" && detail.Type != "container_tcp") || detail.Container == nil {
		return false, nil
	}
	task, err := s.problemRepo.GetLatestImageBuildTask(detail.ID)
	if err != nil {
		return false, err
	}
	if task == nil {
		return false, apperr.New(apperr.ErrBadRequest, "请先上传镜像包")
	}
	if task.Status == "success" {
		return false, nil
	}
	claimed, err := s.problemRepo.ClaimImageBuildTask(task.ID)
	if err != nil {
		return false, err
	}
	if !claimed {
		return false, apperr.New(apperr.ErrBadRequest, "镜像构建状态已变更，请稍后重试发布")
	}
	go s.problemRepo.RunImageBuildPipeline(task, "auto")
	return true, nil
}

type ProblemInstanceStatus struct {
	Status   string                    `json:"status"`
	Instance *models.ChallengeInstance `json:"instance"`
	TaskID   string                    `json:"task_id,omitempty"`
}

func (s *ProblemService) GetInstanceStatus(problemID, userID string) (ProblemInstanceStatus, error) {
	if err := s.problemRepo.RequirePracticeProblemAccess(problemID, userID, true); err != nil {
		return ProblemInstanceStatus{}, err
	}
	task, err := s.taskRepo.GetTaskByUserAndProblem(userID, problemID)
	if err != nil {
		return ProblemInstanceStatus{}, err
	}
	instance, err := s.problemRepo.GetChallengeInstanceForUser(problemID, userID)
	if err != nil {
		return ProblemInstanceStatus{}, err
	}
	result := ProblemInstanceStatus{Status: "idle", Instance: instance}
	if instance != nil {
		result.Status = instance.Status
	}
	if result.Status == "running" || result.Status == "stopping" {
		return result, nil
	}
	if task != nil && task.Status != models.TaskStatusReady &&
		(result.Status != "destroyed" || !models.IsTaskTerminal(task.Status)) {
		result.TaskID = task.ID
	}
	return result, nil
}

func (s *ProblemService) StartInstance(ctx context.Context, problemID, userID string) (models.TaskAcceptedResponse, bool, error) {
	var result models.TaskAcceptedResponse
	if err := s.problemRepo.RequirePracticeProblemAccess(problemID, userID, true); err != nil {
		return result, false, err
	}
	task, created, err := s.taskRepo.GetOrCreateTask(ctx, userID, problemID)
	if err != nil {
		return result, false, err
	}
	if !created {
		return models.TaskAcceptedResponse{TaskID: task.ID, Status: task.Status, Message: "已有进行中的创建任务"}, false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.mq.PublishTask(ctx, s.queue, map[string]string{
		"task_id": task.ID, "user_id": userID, "problem_id": problemID,
	}); err != nil {
		stateErr := s.taskRepo.TransitionTask(task.ID, models.TaskStatusFailed,
			"FAILED", "error", "MQ 发布失败: "+err.Error(),
			map[string]any{"error_message": "消息队列不可用，请稍后重试"})
		return result, false, errors.Join(ErrProblemQueueUnavailable, err, stateErr)
	}
	return models.TaskAcceptedResponse{TaskID: task.ID, Status: models.TaskStatusPending, Message: "任务已提交，正在等待调度"}, true, nil
}

func (s *ProblemService) ExtendInstance(ctx context.Context, problemID, userID string) (*models.ChallengeInstance, error) {
	if err := s.problemRepo.RequirePracticeProblemAccess(problemID, userID, true); err != nil {
		return nil, err
	}
	return s.problemRepo.ExtendChallengeInstance(ctx, problemID, userID)
}

func (s *ProblemService) DestroyInstance(problemID, userID string) error {
	return s.problemRepo.DestroyChallengeInstance(problemID, userID)
}

func NormalizeProblemType(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "static", "container_web", "container_tcp":
		return value
	default:
		return ""
	}
}

func NormalizeProblemCategory(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "web", "pwn", "crypto", "reverse", "misc":
		return value
	case "rev":
		return "reverse"
	default:
		return ""
	}
}
