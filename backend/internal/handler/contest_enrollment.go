package handler

import (
	"net/http"
	"strings"
	"time"

	"github.com/ctf_exec/backend/internal/middleware"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/gin-gonic/gin"
)

func (h *ContestHandler) GetContestEnrollmentGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}
	status, err := h.repo.GetContestEnrollment(c.Param("id"), claims.UserID)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, status)
}

func (h *ContestHandler) GetContestReviewPolicyGin(c *gin.Context) {
	policy, err := h.repo.GetContestReviewPolicy(c.Param("id"))
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, policy)
}

func (h *ContestHandler) SetContestReviewPolicyGin(c *gin.Context) {
	var req struct {
		ReviewRequired *bool  `json:"review_required"`
		MaxEntries     uint32 `json:"max_entries"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.ReviewRequired == nil {
		writeBadRequest(c, "请指定是否需要审核")
		return
	}
	policy := models.ContestEnrollmentPolicy{ReviewRequired: *req.ReviewRequired, MaxEntries: req.MaxEntries}
	if err := h.repo.SetContestReviewPolicy(c.Param("id"), policy); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, policy)
}

func (h *ContestHandler) ReviewContestEnrollmentGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}
	var req struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || (req.Status != "approved" && req.Status != "rejected") {
		writeBadRequest(c, "请指定批准或拒绝")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		writeBadRequest(c, "请填写审核原因")
		return
	}
	if err := h.repo.ReviewContestEnrollment(c.Param("id"), c.Param("participantID"), claims.UserID, req.Status, reason, realClientIP(c)); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": req.Status})
}

func (h *ContestHandler) CreateContestInvitationGin(c *gin.Context) {
	var req struct {
		Uses      uint32    `json:"uses"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBadRequest(c, "邀请次数或截止时间格式错误")
		return
	}
	invite, code, err := h.svc.IssueContestInvitation(c.Param("id"), req.Uses, req.ExpiresAt)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, gin.H{"invitation": invite, "code": code})
}

func (h *ContestHandler) ListContestInvitationsGin(c *gin.Context) {
	page, pageSize, parseErr := parsePageParams(c, 20, 100)
	if parseErr != nil {
		writeError(c, parseErr, http.StatusBadRequest)
		return
	}
	items, total, err := h.repo.ListContestInvitations(c.Param("id"), (page-1)*pageSize, pageSize)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "total": total, "page": page, "page_size": pageSize})
}

func (h *ContestHandler) RevokeContestInvitationGin(c *gin.Context) {
	if err := h.repo.RevokeContestInvitation(c.Param("id"), c.Param("inviteID")); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.Status(http.StatusNoContent)
}
