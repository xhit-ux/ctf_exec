package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/authz"
	"github.com/ctf_exec/backend/internal/middleware"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/service"
	"github.com/gin-gonic/gin"
)

type TeamHandler struct {
	teamRepo    *repository.TeamRepository
	teamService service.TeamService
}

func NewTeamHandler(teamRepo *repository.TeamRepository, teamService service.TeamService) *TeamHandler {
	return &TeamHandler{
		teamRepo:    teamRepo,
		teamService: teamService,
	}
}

// CreateTeamGin Gin 版本的创建队伍
func (h *TeamHandler) CreateTeamGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	var req models.CreateTeamRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBadRequest(c, "请求格式错误")
		return
	}

	team, err := h.teamService.CreateTeam(claims.UserID, req.Name)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	// 加载团队成员列表
	members, err := h.teamRepo.GetTeamMembers(team.ID)
	if err != nil {
		writeInternal(c, "加载成员列表失败")
		return
	}
	team.Members = members

	c.JSON(http.StatusOK, team)
}

// JoinTeamGin Gin 版本的加入队伍
func (h *TeamHandler) JoinTeamGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	var req models.JoinTeamRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBadRequest(c, "请求格式错误")
		return
	}

	teamID, err := h.teamService.JoinTeam(claims.UserID, req.InviteCode)
	if err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}

	// 加入成功后，获取并返回更新后的团队信息
	team, err := h.teamService.GetTeamPublic(teamID)
	if errors.Is(err, apperr.ErrNotFound) {
		c.JSON(http.StatusOK, models.Team{ID: teamID})
		return
	}
	if err != nil {
		writeInternal(c, "获取团队信息失败")
		return
	}

	c.JSON(http.StatusOK, team)
}

func (h *TeamHandler) GetTeamCreationEligibilityGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}
	eligibility, err := h.teamRepo.GetTeamCreationEligibility(claims.UserID)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, eligibility)
}

func (h *TeamHandler) ReviewTeamCreationEligibilityGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}
	var request models.ReviewTeamCreationEligibilityRequest
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || decoder.Decode(new(any)) != io.EOF {
		writeBadRequest(c, "请求体格式错误")
		return
	}
	if err := h.teamRepo.ReviewTeamCreationEligibility(claims.UserID, c.Param("id"), realClientIP(c), request); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "建队资格核对结果已保存"})
}

func (h *TeamHandler) GetTeamCreationEligibilityForReviewGin(c *gin.Context) {
	eligibility, err := h.teamRepo.GetTeamCreationEligibility(c.Param("id"))
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, eligibility)
}

// GetMyTeamGin Gin 版本的获取我的队伍信息
func (h *TeamHandler) GetMyTeamGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	team, err := h.teamService.GetMyTeam(claims.UserID)
	if err != nil {
		if errors.Is(err, apperr.ErrNotFound) {
			writeNotFound(c, "未加入任何队伍")
			return
		}
		writeError(c, err, http.StatusNotFound)
		return
	}

	team.ProfileLockedUntil, err = h.teamRepo.ProfileLockedUntil(team.ID)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, team)
}

func (h *TeamHandler) ResetTeamInviteCodeGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}
	code, err := h.teamRepo.ResetTeamInviteCode(claims.UserID)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"invite_code": code})
}

// LeaveTeamGin Gin 版本的退出队伍
func (h *TeamHandler) LeaveTeamGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	err := h.teamService.LeaveTeam(claims.UserID)
	if err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "已成功退出队伍"})
}

// DissolveTeamGin Gin 版本的解散队伍
func (h *TeamHandler) DissolveTeamGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	err := h.teamService.DissolveTeam(claims.UserID)
	if err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "队伍已解散"})
}

// GetTeamLeaderboardGin Gin 版本的获取团队排行榜
func (h *TeamHandler) GetTeamLeaderboardGin(c *gin.Context) {
	page, pageSize, parseErr := parsePageParams(c, 5, 100)
	if parseErr != nil {
		writeError(c, parseErr, http.StatusBadRequest)
		return
	}

	offset := (page - 1) * pageSize

	ranking, total, err := h.teamRepo.GetTeamRankingPage(offset, pageSize)
	if err != nil {
		writeInternal(c, "获取排行榜失败")
		return
	}

	totalPages := 0
	if total > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}

	c.JSON(http.StatusOK, gin.H{
		"items":       ranking,
		"page":        page,
		"page_size":   pageSize,
		"total":       total,
		"total_pages": totalPages,
	})
}

// GetTeamPublicGin Gin 版本的获取公共团队信息
func (h *TeamHandler) GetTeamPublicGin(c *gin.Context) {
	teamID := c.Query("id")
	if teamID == "" {
		writeBadRequest(c, "缺少队伍 ID")
		return
	}

	team, err := h.teamService.GetTeamPublic(teamID)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	if claims, authErr := middleware.GetClaims(c); authErr == nil {
		if team.DissolvedAt != nil {
			team.CanReactivate, err = h.teamRepo.CanReactivateTeam(teamID, claims.UserID)
			if err != nil {
				writeError(c, err, http.StatusInternalServerError)
				return
			}
		}
		siteAdmin := authz.CanAccessRole(claims.Role, models.RoleSiteAdmin, models.RoleRoot)
		if siteAdmin || team.DissolvedAt == nil && claims.UserID == team.LeaderID {
			team.ProfileLockedUntil, err = h.teamRepo.ProfileLockedUntil(teamID)
			if err == nil && team.ProfileLockedUntil == nil {
				team.CanEditIntroduction, err = h.teamRepo.CanEditTeamIntroduction(teamID, claims.UserID, siteAdmin)
			}
		}
		if err != nil {
			writeError(c, err, http.StatusInternalServerError)
			return
		}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, team)
}

func (h *TeamHandler) UpdateTeamIntroductionGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}
	var req models.UpdateTeamIntroductionRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(*req.Introduction) > 65535 {
		writeBadRequest(c, "请提交有效的队伍介绍和修订号")
		return
	}
	siteAdmin := authz.CanAccessRole(claims.Role, models.RoleSiteAdmin, models.RoleRoot)
	if err := h.teamRepo.UpdateTeamIntroduction(c.Param("id"), claims.UserID, realClientIP(c), *req.Introduction, req.Revision, siteAdmin); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *TeamHandler) ReactivateTeamGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}
	var req models.ReactivateTeamRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBadRequest(c, "请求格式错误")
		return
	}
	teamID := c.Param("id")
	if err := h.teamService.ReactivateTeam(teamID, claims.UserID, req.Name); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": teamID})
}

func (h *TeamHandler) TransferTeamCaptainGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}
	var req models.TransferTeamCaptainRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBadRequest(c, "请选择新的队长")
		return
	}
	siteAdmin := authz.CanAccessRole(claims.Role, models.RoleSiteAdmin, models.RoleRoot)
	if err := h.teamRepo.TransferTeamCaptain(c.Param("id"), claims.UserID, req.UserID, realClientIP(c), siteAdmin); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "队长已更换"})
}

// UpdateTeamGin Gin 版本的更新团队信息 (仅队长)
func (h *TeamHandler) UpdateTeamGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	var req models.UpdateTeamRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBadRequest(c, "请求格式错误")
		return
	}

	err := h.teamService.UpdateTeam(claims.UserID, req.Name)
	if err != nil {
		writeError(c, err, http.StatusForbidden)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "更新成功"})
}

// KickMemberGin Gin 版本的踢出成员 (仅队长)
func (h *TeamHandler) KickMemberGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	var req models.KickMemberRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBadRequest(c, "请求格式错误")
		return
	}

	err := h.teamService.KickMember(claims.UserID, req.UserID)
	if err != nil {
		writeError(c, err, http.StatusForbidden)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "成员已移除"})
}
