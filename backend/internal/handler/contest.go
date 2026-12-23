package handler

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ctf_exec/backend/internal/authz"
	"github.com/ctf_exec/backend/internal/middleware"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/service"
	"github.com/gin-gonic/gin"
)

type ContestHandler struct {
	repo             *repository.ContestRepository
	userRepo         *repository.UserRepository
	contestAdminRepo repository.ContestAdminRepository
	svc              service.ContestService
}

func NewContestHandler(repo *repository.ContestRepository, userRepo *repository.UserRepository, contestAdminRepo repository.ContestAdminRepository, svc service.ContestService) *ContestHandler {
	return &ContestHandler{repo: repo, userRepo: userRepo, contestAdminRepo: contestAdminRepo, svc: svc}
}

func (h *ContestHandler) ListContestsGin(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	limit, err := parseLimitParam(c, "limit", 20, 200)
	if err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}

	page, err := parseLimitParam(c, "page", 1, 100000)
	if err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}
	status := strings.TrimSpace(c.Query("status"))
	switch status {
	case "", "upcoming", "running", "ended", "cancelled":
	default:
		writeBadRequest(c, "赛事状态无效")
		return
	}
	userID, role := contestViewer(c)
	contests, err := h.repo.ListContestViews(userID, role, strings.TrimSpace(c.Query("keyword")), status, (page-1)*limit, limit+1)
	if err != nil {
		writeInternal(c, "获取赛事列表失败")
		return
	}

	c.Header("X-Has-More", "false")
	if len(contests) > limit {
		contests = contests[:limit]
		c.Header("X-Has-More", "true")
	}
	c.JSON(http.StatusOK, contests)
}

func (h *ContestHandler) GetUserContestHistoryGin(c *gin.Context) {
	user, err := h.userRepo.GetUserByUsername(strings.TrimSpace(c.Param("username")))
	if err != nil {
		writeError(c, err, http.StatusNotFound)
		return
	}
	h.writeContestHistory(c, user.ID, false, viewerUserID(c) == user.ID)
}

func (h *ContestHandler) GetTeamContestHistoryGin(c *gin.Context) {
	h.writeContestHistory(c, strings.TrimSpace(c.Param("id")), true, false)
}

func (h *ContestHandler) writeContestHistory(c *gin.Context, subjectID string, team, includePrivate bool) {
	const pageSize = 6
	page, err := parseLimitParam(c, "page", 1, 100000)
	if err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}
	items, hasMore, err := h.repo.ListContestHistory(c.Request.Context(), subjectID, team, includePrivate, (page-1)*pageSize, pageSize)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": items, "has_more": hasMore})
}

func (h *ContestHandler) GetContestDetailGin(c *gin.Context) {
	contest, ok := h.contestView(c)
	if !ok {
		return
	}
	if contest.Visibility == "private" && !contest.CanReadRestricted() {
		writeForbidden(c, "无权访问该私有赛事")
		return
	}
	round, err := h.repo.EnsureContestRound(c.Request.Context(), contest.ID)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	if round != nil {
		contest.RoundID, contest.ScheduleVersion = round.ID, round.ScheduleVersion
	}
	serverTime, err := h.repo.GetServerTime()
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	contest.ServerTime = serverTime
	c.JSON(http.StatusOK, contest.PublicView())
}

func (h *ContestHandler) CreateContestGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	var req models.CreateContestRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBadRequest(c, "请求体格式错误")
		return
	}

	if strings.TrimSpace(req.Title) == "" {
		writeBadRequest(c, "title 不能为空")
		return
	}
	if req.StartTime != nil && req.EndTime != nil && !req.EndTime.Truncate(time.Second).After(req.StartTime.Truncate(time.Second)) {
		writeBadRequest(c, "结束时间必须晚于开始时间")
		return
	}
	if !isValidContestVisibility(req.Visibility) {
		writeBadRequest(c, "visibility 仅支持 public/invite_only/private")
		return
	}

	contest, err := h.repo.CreateContest(&req, claims.UserID)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	c.JSON(http.StatusCreated, contest)
}

func (h *ContestHandler) UpdateContestGin(c *gin.Context) {
	contestID := c.Param("id")
	if contestID == "" {
		writeBadRequest(c, "缺少赛事ID")
		return
	}

	var req models.UpdateContestRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBadRequest(c, "请求体格式错误")
		return
	}

	if strings.TrimSpace(req.Title) == "" {
		writeBadRequest(c, "title 不能为空")
		return
	}
	if req.StartTime != nil && req.EndTime != nil && !req.EndTime.Truncate(time.Second).After(req.StartTime.Truncate(time.Second)) {
		writeBadRequest(c, "结束时间必须晚于开始时间")
		return
	}
	if !isValidContestVisibility(req.Visibility) {
		writeBadRequest(c, "visibility 仅支持 public/invite_only/private")
		return
	}

	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}
	if err := h.repo.UpdateContest(c.Request.Context(), contestID, &req, claims.UserID, realClientIP(c)); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "赛事更新成功"})
}

func (h *ContestHandler) DeleteContestGin(c *gin.Context) {
	contestID := c.Param("id")
	if contestID == "" {
		writeBadRequest(c, "缺少赛事ID")
		return
	}

	if err := h.repo.DeleteContest(c.Request.Context(), contestID); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "赛事删除成功"})
}

func (h *ContestHandler) CancelContestGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}
	var req struct {
		Reason string `json:"reason" binding:"required,max=500"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Reason) == "" {
		writeBadRequest(c, "请填写 1 至 500 字的取消原因")
		return
	}
	if err := h.repo.CancelContest(c.Request.Context(), c.Param("id"), claims.UserID, realClientIP(c), strings.TrimSpace(req.Reason)); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "赛事已取消"})
}

func (h *ContestHandler) AddChallengeToContestGin(c *gin.Context) {
	if ok := h.ensureCanEditContestProblems(c); !ok {
		return
	}

	contestID := c.Param("id")
	if contestID == "" {
		writeBadRequest(c, "缺少赛事ID")
		return
	}

	var req models.ContestChallengeBindRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBadRequest(c, "请求体格式错误")
		return
	}
	if strings.TrimSpace(req.ChallengeID) == "" {
		writeBadRequest(c, "无效的 challenge_id")
		return
	}
	if err := h.repo.BindPlatformProblem(c.Request.Context(), contestID, strings.TrimSpace(req.ChallengeID), &req); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "赛事题目编排成功"})
}

func (h *ContestHandler) RemoveChallengeFromContestGin(c *gin.Context) {
	if ok := h.ensureCanEditContestProblems(c); !ok {
		return
	}

	contestID := c.Param("id")
	challengeID := strings.TrimSpace(c.Param("challengeID"))
	if contestID == "" || challengeID == "" {
		writeBadRequest(c, "无效的参数")
		return
	}

	if err := h.repo.RemoveChallengeFromContest(c.Request.Context(), contestID, challengeID); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "赛事题目移除成功"})
}

// UpdateContestChallengeGin 更新已绑定的赛事题目计分配置（v3.0：5 字段动态衰减）。
func (h *ContestHandler) UpdateContestChallengeGin(c *gin.Context) {
	if ok := h.ensureCanEditContestProblems(c); !ok {
		return
	}

	contestID := strings.TrimSpace(c.Param("id"))
	contestChallengeID := strings.TrimSpace(c.Param("challengeID"))
	if contestID == "" || contestChallengeID == "" {
		writeBadRequest(c, "无效的参数")
		return
	}

	var req models.UpdateContestChallengeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBadRequest(c, "请求体格式错误")
		return
	}
	if err := h.repo.UpdateContestChallenge(contestID, contestChallengeID, &req); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "赛事题目计分已更新"})
}

func (h *ContestHandler) ListContestPublicationPlansGin(c *gin.Context) {
	view, ok := h.contestView(c)
	if !ok {
		return
	}
	if view.AdminRole != models.ContestAdminRoleAdmin && view.AdminRole != models.ContestAdminRoleObserver {
		writeForbidden(c, "无权查看赛事题目公开时间")
		return
	}
	plans, err := h.repo.ListContestPublicationPlans(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, plans)
}

func (h *ContestHandler) SetContestPublicationPlansGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}
	var req struct {
		Items []struct {
			ProblemID string `json:"problem_id"`
			PublicAt  string `json:"public_at"`
		} `json:"items" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBadRequest(c, "公开时间请求格式错误")
		return
	}
	plans := make([]repository.ContestPublicationPlan, 0, len(req.Items))
	for _, item := range req.Items {
		publicAt, err := time.Parse(time.RFC3339Nano, item.PublicAt)
		if err != nil {
			writeBadRequest(c, "题目 "+item.ProblemID+" 的公开时间无效")
			return
		}
		plans = append(plans, repository.ContestPublicationPlan{ProblemID: item.ProblemID, PublicAt: &publicAt})
	}
	if err := h.repo.SetContestPublicationPlans(c.Request.Context(), c.Param("id"), claims.UserID, realClientIP(c), plans); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "题目公开时间已保存"})
}

func (h *ContestHandler) JoinContestGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	var req models.JoinContestRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		writeBadRequest(c, "请求体格式错误")
		return
	}

	status, err := h.svc.JoinContest(c.Param("id"), claims.UserID, req)
	if err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}

	message := "报名成功"
	if status == "pending" {
		message = "报名已提交，等待审核"
	}
	c.JSON(http.StatusOK, gin.H{"message": message, "status": status})
}

func (h *ContestHandler) LeaveContestGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	var req models.LeaveContestRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		writeBadRequest(c, "请求体格式错误")
		return
	}

	if err := h.svc.LeaveContest(c.Param("id"), claims.UserID, req.TeamID); err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "退赛成功"})
}

func (h *ContestHandler) GetContestChallengesGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	contest, ok := h.contestView(c)
	if !ok {
		return
	}
	if !contest.CanReadChallengesAt(time.Now()) {
		writeForbidden(c, "当前无权查看赛事题目")
		return
	}

	items, err := h.svc.GetContestChallengesForUser(contest.ID, claims.UserID, claims.Role)
	if err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}

	c.JSON(http.StatusOK, items)
}

func (h *ContestHandler) GetContestScoreboardGin(c *gin.Context) {
	contest, ok := h.contestView(c)
	if !ok {
		return
	}
	if contest.Visibility != "public" && !contest.CanReadRestricted() {
		writeForbidden(c, "当前无权查看赛事榜单")
		return
	}

	boardType := strings.ToLower(strings.TrimSpace(c.DefaultQuery("type", "user")))
	if boardType != "user" && boardType != "team" {
		writeBadRequest(c, "type 仅支持 user 或 team")
		return
	}

	limit := 50
	if strings.TrimSpace(c.Query("limit")) != "" {
		parsed, parseErr := parseLimitParam(c, "limit", 50, 200)
		if parseErr != nil {
			writeError(c, parseErr, http.StatusBadRequest)
			return
		}
		limit = parsed
	}

	items, err := h.svc.GetContestScoreboard(contest.ID, boardType, limit)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	c.JSON(http.StatusOK, items)
}

// GetContestParticipantsGin 查询赛事参赛者列表（已报名用户或赛事管理员可查看）。
func (h *ContestHandler) GetContestParticipantsGin(c *gin.Context) {
	contest, ok := h.contestView(c)
	if !ok {
		return
	}
	if !contest.CanReadRestricted() {
		writeForbidden(c, "未报名该赛事或无管理权限")
		return
	}

	page, pageSize, parseErr := parsePageParams(c, 20, 100)
	if parseErr != nil {
		writeError(c, parseErr, http.StatusBadRequest)
		return
	}

	offset := (page - 1) * pageSize
	items, total, err := h.repo.ListContestParticipants(contest.ID, contest.AdminRole != "", offset, pageSize)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	totalPages := 0
	if total > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}

	c.JSON(http.StatusOK, gin.H{
		"items":       items,
		"page":        page,
		"page_size":   pageSize,
		"total":       total,
		"total_pages": totalPages,
	})
}

// GetContestMySubmissionsGin 查询当前用户在赛事中的提交记录。
func (h *ContestHandler) GetContestMySubmissionsGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	contest, ok := h.contestView(c)
	if !ok {
		return
	}
	if !contest.CanReadRestricted() {
		writeForbidden(c, "未报名该赛事或无管理权限")
		return
	}

	page, pageSize, parseErr := parsePageParams(c, 20, 100)
	if parseErr != nil {
		writeError(c, parseErr, http.StatusBadRequest)
		return
	}

	offset := (page - 1) * pageSize
	result := strings.TrimSpace(c.Query("result"))
	switch result {
	case "", "correct", "wrong":
	default:
		writeBadRequest(c, "判题结果筛选无效")
		return
	}
	items, total, err := h.repo.ListContestMySubmissions(contest.ID, claims.UserID, result, offset, pageSize)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	totalPages := 0
	if total > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}

	c.JSON(http.StatusOK, gin.H{
		"items":       items,
		"page":        page,
		"page_size":   pageSize,
		"total":       total,
		"total_pages": totalPages,
	})
}

// ListAdminContestsGin 管理端分页查询赛事。
func (h *ContestHandler) ListAdminContestsGin(c *gin.Context) {
	page, pageSize, parseErr := parsePageParams(c, 20, 100)
	if parseErr != nil {
		writeError(c, parseErr, http.StatusBadRequest)
		return
	}

	keyword := strings.TrimSpace(c.Query("keyword"))
	visibility := strings.ToLower(strings.TrimSpace(c.Query("visibility")))
	if visibility != "" && visibility != "public" && visibility != "invite_only" && visibility != "private" {
		writeBadRequest(c, "visibility 仅支持 public/invite_only/private")
		return
	}

	offset := (page - 1) * pageSize
	items, total, err := h.repo.ListAdminContests(offset, pageSize, keyword, visibility)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	totalPages := 0
	if total > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}

	c.JSON(http.StatusOK, gin.H{
		"items":       items,
		"page":        page,
		"page_size":   pageSize,
		"total":       total,
		"total_pages": totalPages,
	})
}

// ListContestSubmissionsGin 查询赛事提交审计记录（contest_admin+）。
func (h *ContestHandler) ListContestSubmissionsGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}
	contestID := strings.TrimSpace(c.Param("id"))
	if contestID == "" {
		writeBadRequest(c, "缺少赛事ID")
		return
	}

	page, pageSize, parseErr := parsePageParams(c, 20, 100)
	if parseErr != nil {
		writeError(c, parseErr, http.StatusBadRequest)
		return
	}

	result := strings.ToLower(strings.TrimSpace(c.Query("result")))
	if result != "" && result != "correct" && result != "wrong" {
		writeBadRequest(c, "result 仅支持 correct/wrong")
		return
	}

	canReadIP, err := authz.CanManageContest(&models.User{ID: claims.UserID, Role: claims.Role}, contestID, h.contestAdminRepo)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	filter := repository.ContestSubmissionFilter{
		UserID:    strings.TrimSpace(c.Query("user_id")),
		TeamID:    strings.TrimSpace(c.Query("team_id")),
		ProblemID: strings.TrimSpace(c.Query("problem_id")),
		Result:    result,
		IncludeIP: canReadIP,
	}
	offset := (page - 1) * pageSize
	items, total, err := h.repo.ListContestSubmissions(contestID, offset, pageSize, filter)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	totalPages := 0
	if total > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}

	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{
		"items":       items,
		"page":        page,
		"page_size":   pageSize,
		"total":       total,
		"total_pages": totalPages,
	})
}

// ListContestAdminsGin 查询赛事管理员列表。
func (h *ContestHandler) ListContestAdminsGin(c *gin.Context) {
	contestID := strings.TrimSpace(c.Param("id"))
	if contestID == "" {
		writeBadRequest(c, "缺少赛事ID")
		return
	}

	items, err := h.contestAdminRepo.ListContestAdmins(contestID)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	c.JSON(http.StatusOK, items)
}

// AddContestAdminGin 为赛事添加管理员。
func (h *ContestHandler) AddContestAdminGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	contestID := strings.TrimSpace(c.Param("id"))
	if contestID == "" {
		writeBadRequest(c, "缺少赛事ID")
		return
	}

	var req models.AddContestAdminRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeBadRequest(c, "请求体格式错误")
		return
	}
	if strings.TrimSpace(req.Username) == "" {
		writeBadRequest(c, "username 不能为空")
		return
	}

	targetUser, err := h.userRepo.GetUserByUsername(strings.TrimSpace(req.Username))
	if err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}
	if models.NormalizeRole(targetUser.Role) == models.RoleRoot {
		writeBadRequest(c, "不能将 root 加入 contest_admin")
		return
	}

	count, err := h.contestAdminRepo.CountContestAdmins(contestID)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	if count >= 10 {
		writeBadRequest(c, "赛事管理员人数已达上限(10)")
		return
	}

	if err := h.contestAdminRepo.AddContestAdmin(targetUser.ID, contestID, req.Role, claims.UserID); err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "赛事管理员添加成功"})
}

// RemoveContestAdminGin 移除赛事管理员。
func (h *ContestHandler) RemoveContestAdminGin(c *gin.Context) {
	contestID := strings.TrimSpace(c.Param("id"))
	username := strings.TrimSpace(c.Param("username"))
	if contestID == "" || username == "" {
		writeBadRequest(c, "参数不完整")
		return
	}

	if err := h.contestAdminRepo.RemoveContestAdminByUsername(username, contestID); err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "赛事管理员移除成功"})
}

func isValidContestVisibility(visibility string) bool {
	normalized := strings.ToLower(strings.TrimSpace(visibility))
	if normalized == "" {
		return true
	}

	return normalized == "public" || normalized == "invite_only" || normalized == "private"
}

func (h *ContestHandler) ensureCanEditContestProblems(c *gin.Context) bool {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return false
	}

	contestID := strings.TrimSpace(c.Param("id"))
	if contestID == "" {
		writeBadRequest(c, "缺少赛事ID")
		return false
	}

	contest, err := h.repo.GetContestByID(contestID)
	if err != nil {
		writeError(c, err, http.StatusBadRequest)
		return false
	}

	user, err := h.userRepo.GetUserByID(claims.UserID)
	if err != nil {
		writeUnauthorized(c, "用户状态异常，请重新登录")
		return false
	}

	allowed, err := authz.CanEditProblemInContest(user, contest, contestID, h.contestAdminRepo)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return false
	}
	if !allowed {
		writeForbidden(c, "赛事已结束或无权编辑赛事题目")
		return false
	}

	return true
}

func contestViewer(c *gin.Context) (string, string) {
	claims, err := middleware.GetClaims(c)
	if err != nil {
		return "", ""
	}
	return claims.UserID, claims.Role
}

func (h *ContestHandler) contestView(c *gin.Context) (*models.ContestView, bool) {
	c.Header("Cache-Control", "no-store")
	contestID := strings.TrimSpace(c.Param("id"))
	if contestID == "" {
		writeBadRequest(c, "缺少赛事ID")
		return nil, false
	}
	userID, role := contestViewer(c)
	view, err := h.repo.GetContestView(contestID, userID, role)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return nil, false
	}
	return view, true
}
