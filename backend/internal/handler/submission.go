package handler

import (
	"io"
	"net/http"
	"time"

	"github.com/ctf_exec/backend/internal/middleware"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/service"
	"github.com/gin-gonic/gin"
)

type SubmissionHandler struct {
	subRepo           *repository.SubmissionRepository
	probRepo          *repository.ProblemRepository
	submissionService service.SubmissionService
}

func NewSubmissionHandler(
	subRepo *repository.SubmissionRepository,
	probRepo *repository.ProblemRepository,
	submissionService service.SubmissionService,
) *SubmissionHandler {
	return &SubmissionHandler{
		subRepo:           subRepo,
		probRepo:          probRepo,
		submissionService: submissionService,
	}
}

// SubmitFlagGin Gin 版本的提交 Flag
func (h *SubmissionHandler) SubmitFlagGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	var req models.CreateSubmissionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBadRequest(c, "请求体格式错误")
		return
	}

	// 使用 Service 层提交（包含限流和排行榜更新）
	clientIP := realClientIP(c)
	if req.ContestID != nil && req.RoundID != "" {
		// JSON 解码返回时请求体可能仍有尾部数据，受理前须收齐正文。
		if _, err := io.Copy(io.Discard, c.Request.Body); err != nil {
			writeBadRequest(c, "请求体读取失败")
			return
		}
		receipt, err := h.submissionService.SubmitContestFlag(c.Request.Context(), claims.UserID, &req, time.Now(), clientIP)
		if err != nil {
			writeError(c, err, http.StatusInternalServerError)
			return
		}
		status := http.StatusOK
		if receipt.Status == "pending" {
			status = http.StatusAccepted
		}
		c.JSON(status, receipt)
		return
	}
	submission, err := h.submissionService.SubmitFlag(claims.UserID, req.ProblemID, req.Flag, req.ContestID, clientIP)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	c.JSON(http.StatusCreated, submission)
}

func (h *SubmissionHandler) GetContestSubmissionReceiptGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}
	receipt, err := h.submissionService.GetContestSubmissionReceipt(c.Request.Context(), c.Query("contest_id"), claims.UserID, c.Param("requestID"))
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, receipt)
}

// GetMySubmissionsGin Gin 版本的获取当前用户的提交记录
func (h *SubmissionHandler) GetMySubmissionsGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	submissions, err := h.subRepo.GetSubmissionsByUserID(claims.UserID)
	if err != nil {
		writeInternal(c, "获取提交记录失败")
		return
	}

	maskCorrectFlags(submissions, claims.Role)

	c.JSON(http.StatusOK, submissions)
}

// maskCorrectFlags 对正确提交的 flag 做脱敏。admin(root/site_admin)保留原文。
func maskCorrectFlags(submissions []*models.Submission, role string) {
	normalized := models.NormalizeRole(role)
	if normalized == models.RoleRoot || normalized == models.RoleSiteAdmin {
		return
	}
	for _, s := range submissions {
		if s.IsCorrect {
			s.Flag = "flag{***}"
		}
	}
}
