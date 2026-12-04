package handler

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ctf_exec/backend/internal/apperr"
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
	case "", "upcoming", "running", "ended":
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

func (h *ContestHandler) GetContestDetailGin(c *gin.Context) {
	contest, ok := h.contestView(c)
	if !ok {
		return
	}
	if contest.Visibility == "private" && !contest.CanReadRestricted() {
		writeForbidden(c, "无权访问该私有赛事")
		return
	}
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
	if req.StartTime != nil && req.EndTime != nil && req.EndTime.Before(*req.StartTime) {
		writeBadRequest(c, "结束时间不能早于开始时间")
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
	if req.StartTime != nil && req.EndTime != nil && req.EndTime.Before(*req.StartTime) {
		writeBadRequest(c, "结束时间不能早于开始时间")
		return
	}
	if !isValidContestVisibility(req.Visibility) {
		writeBadRequest(c, "visibility 仅支持 public/invite_only/private")
		return
	}

	contest, err := h.repo.GetContestByID(contestID)
	if err != nil {
		writeError(c, err, http.StatusNotFound)
		return
	}
	if contest.EndTime != nil && time.Now().After(*contest.EndTime) {
		writeForbidden(c, "赛事已结束，无法修改赛事信息")
		return
	}

	if err := h.repo.UpdateContest(contestID, &req); err != nil {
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

	if err := h.repo.DeleteContest(contestID); err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "赛事删除成功"})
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
	if err := validateContestChallengeScoring(&req); err != nil {
		writeBadRequest(c, err.Error())
		return
	}

	if err := h.repo.AddChallengeToContest(contestID, req.ChallengeID, &req); err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "赛事题目编排成功"})
}

// validateContestChallengeScoring 校验 v2.1 双 Scope 计分配置（5 字段动态衰减）。
func validateContestChallengeScoring(req *models.ContestChallengeBindRequest) error {
	if req.IsDynamicScore {
		if req.InitialScore == nil || req.MinScore == nil || req.DecayConstant == nil {
			return errSimple("动态计分需提供 initial_score/min_score/decay_constant")
		}
		if *req.InitialScore <= 0 || *req.MinScore < 0 {
			return errSimple("initial_score 必须 > 0，min_score 必须 ≥ 0")
		}
		if *req.MinScore > *req.InitialScore {
			return errSimple("min_score 不能大于 initial_score")
		}
		if *req.DecayConstant <= 0 {
			return errSimple("decay_constant 必须 > 0")
		}
		return nil
	}
	if req.ContestScore == nil || *req.ContestScore <= 0 {
		return errSimple("非动态计分需提供 contest_score (>0)")
	}
	return nil
}

type simpleHandlerErr string

func (e simpleHandlerErr) Error() string { return string(e) }

func errSimple(msg string) error { return simpleHandlerErr(msg) }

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

	if err := h.repo.RemoveChallengeFromContest(contestID, challengeID); err != nil {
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
	if err := validateContestChallengeScoringUpdate(&req); err != nil {
		writeBadRequest(c, err.Error())
		return
	}

	if err := h.repo.UpdateContestChallenge(contestID, contestChallengeID, &req); err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "赛事题目计分已更新"})
}

// validateContestChallengeScoringUpdate 局部更新校验：仅当切换为动态时强制 5 字段齐备。
func validateContestChallengeScoringUpdate(req *models.UpdateContestChallengeRequest) error {
	if req.IsDynamicScore != nil && *req.IsDynamicScore {
		if req.InitialScore == nil || req.MinScore == nil || req.DecayConstant == nil {
			return errSimple("启用动态计分需同时提供 initial_score/min_score/decay_constant")
		}
		if *req.InitialScore <= 0 || *req.MinScore < 0 {
			return errSimple("initial_score 必须 > 0，min_score 必须 ≥ 0")
		}
		if *req.MinScore > *req.InitialScore {
			return errSimple("min_score 不能大于 initial_score")
		}
		if *req.DecayConstant <= 0 {
			return errSimple("decay_constant 必须 > 0")
		}
	}
	if req.ContestScore != nil && *req.ContestScore < 0 {
		return errSimple("contest_score 不能为负值")
	}
	return nil
}

func (h *ContestHandler) JoinContestGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	contest, ok := h.contestView(c)
	if !ok {
		return
	}
	if contest.IsParticipant {
		writeConflict(c, "已获得该赛事参赛资格")
		return
	}
	if contest.Visibility != "public" {
		writeForbidden(c, "该赛事需获得参赛授权")
		return
	}

	var req models.JoinContestRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		writeBadRequest(c, "请求体格式错误")
		return
	}

	if err := h.svc.JoinContest(contest.ID, claims.UserID, req.TeamID); err != nil {
		writeError(c, err, http.StatusBadRequest)
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "报名成功"})
}

func (h *ContestHandler) LeaveContestGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	contest, ok := h.contestView(c)
	if !ok {
		return
	}
	if !contest.IsParticipant {
		writeForbidden(c, "未获得该赛事参赛资格")
		return
	}

	var req models.LeaveContestRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		writeBadRequest(c, "请求体格式错误")
		return
	}

	if err := h.svc.LeaveContest(contest.ID, claims.UserID, req.TeamID); err != nil {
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
	if !contest.CanReadRestricted() || (contest.AdminRole == "" && h.svc.GetContestStatus(&contest.Contest) != "running") {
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
		writeError(c, err, http.StatusBadRequest)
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
	items, total, err := h.repo.ListContestParticipants(contest.ID, offset, pageSize)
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
	items, total, err := h.repo.ListContestMySubmissions(contest.ID, claims.UserID, offset, pageSize)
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

	problemID := ""
	problemIDRaw := strings.TrimSpace(c.Query("problem_id"))
	if problemIDRaw != "" {
		problemID = problemIDRaw
	}

	result := strings.ToLower(strings.TrimSpace(c.Query("result")))
	if result != "" && result != "correct" && result != "wrong" {
		writeBadRequest(c, "result 仅支持 correct/wrong")
		return
	}

	userID := strings.TrimSpace(c.Query("user_id"))
	offset := (page - 1) * pageSize
	items, total, err := h.repo.ListContestSubmissions(contestID, offset, pageSize, userID, problemID, result)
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

func (h *ContestHandler) canAccessPrivateContest(c *gin.Context, contestID string) bool {
	claims, err := middleware.GetClaims(c)
	if err != nil {
		return false
	}

	user, err := h.userRepo.GetUserByID(claims.UserID)
	if err != nil {
		return false
	}

	ok, err := authz.CanManageContest(user, contestID, h.contestAdminRepo)
	if err != nil {
		return false
	}

	return ok
}

func (h *ContestHandler) canAccessContestMemberData(userID, role, contestID string) (bool, error) {
	if strings.TrimSpace(userID) == "" {
		return false, nil
	}

	participant, err := h.repo.IsUserContestParticipant(contestID, userID)
	if err != nil {
		return false, err
	}
	if participant {
		return true, nil
	}

	allowed, err := authz.CanViewContestAdmin(&models.User{ID: userID, Role: role}, contestID, h.contestAdminRepo)
	if err != nil {
		return false, err
	}

	return allowed, nil
}
