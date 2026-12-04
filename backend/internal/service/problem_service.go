package service

import (
	"context"

	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
)

// ProblemService 题目服务接口
type ProblemService interface {
	GetProblems(userID string) ([]models.ProblemSummary, error)
	GetProblemDetail(problemID string, userID string) (*models.Problem, error)
}

// ProblemServiceImpl 题目服务实现
type ProblemServiceImpl struct {
	problemRepo *repository.ProblemRepository
}

// NewProblemService 创建题目服务实例
func NewProblemService(problemRepo *repository.ProblemRepository) *ProblemServiceImpl {
	return &ProblemServiceImpl{problemRepo: problemRepo}
}

// GetProblems 获取题目列表
func (s *ProblemServiceImpl) GetProblems(userID string) ([]models.ProblemSummary, error) {
	page, err := s.problemRepo.ListPublicProblems(context.Background(), models.ProblemListQuery{UserID: userID, Page: 1, PageSize: 20})
	if err != nil {
		return nil, wrapServiceError("获取题目列表失败", err)
	}
	return page.Items, nil
}

// GetProblemDetail 获取题目详情
func (s *ProblemServiceImpl) GetProblemDetail(problemID string, userID string) (*models.Problem, error) {
	problem, err := s.problemRepo.GetProblemByIDForUser(problemID, userID)
	if err != nil {
		return nil, wrapServiceError("获取题目详情失败", err)
	}

	return problem, nil
}
