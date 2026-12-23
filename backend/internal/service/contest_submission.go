package service

import (
	"context"
	"crypto/sha256"
	"strings"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/google/uuid"
)

func (s *SubmissionServiceImpl) SubmitContestFlag(ctx context.Context, userID string, req *models.CreateSubmissionRequest, receivedAt time.Time, clientIP string) (*models.ContestSubmissionReceipt, error) {
	if strings.TrimSpace(req.ProblemID) == "" {
		return nil, apperr.New(apperr.ErrBadRequest, "无效的题目 ID")
	}
	if req.ContestID == nil || strings.TrimSpace(*req.ContestID) == "" {
		return nil, apperr.New(apperr.ErrBadRequest, "缺少赛事编号")
	}
	requestID, err := uuid.Parse(req.RequestID)
	if err != nil {
		return nil, apperr.New(apperr.ErrBadRequest, "请求编号无效")
	}
	roundID, err := uuid.Parse(req.RoundID)
	if err != nil {
		return nil, apperr.New(apperr.ErrBadRequest, "赛事轮次编号无效")
	}
	input := repository.ContestAdmissionInput{
		ContestID: strings.TrimSpace(*req.ContestID), UserID: userID,
		RoundID: roundID.String(), RequestID: requestID.String(), ProblemID: req.ProblemID,
		ContentDigest: sha256.Sum256([]byte(req.Flag)), ReceivedAt: receivedAt, IPAddress: clientIP,
	}
	receipt, err := s.submissionRepo.AdmitContestSubmission(ctx, input, func(meta *models.ProblemSubmissionMeta, scope *models.ContestParticipantScope) (bool, error) {
		if err := validateSubmissionInput(req.ProblemID, req.Flag); err != nil {
			return false, err
		}
		if err := s.reserveSubmission(contestSubmissionRateKey(input.ContestID, userID, scope.TeamID)); err != nil {
			return false, err
		}
		return s.evaluateFlagForSubmission(userID, meta, req.Flag)
	})
	if err != nil {
		return nil, err
	}
	if receipt.Decision == "rejected" {
		return nil, apperr.New(apperr.ErrForbidden, *receipt.Reason)
	}
	return receipt, nil
}

func (s *SubmissionServiceImpl) GetContestSubmissionReceipt(ctx context.Context, contestID, userID, requestID string) (*models.ContestSubmissionReceipt, error) {
	id, err := uuid.Parse(requestID)
	if err != nil {
		return nil, apperr.New(apperr.ErrBadRequest, "请求编号无效")
	}
	return s.submissionRepo.GetContestSubmissionReceipt(ctx, strings.TrimSpace(contestID), userID, id.String())
}
