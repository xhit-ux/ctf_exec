package handler

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ctf_exec/backend/internal/middleware"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *ProblemHandler) GetProblemsGin(c *gin.Context) {
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 {
		writeBadRequest(c, "page 必须是正整数")
		return
	}
	size, err := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	if err != nil || size < 1 || size > 100 {
		writeBadRequest(c, "page_size 必须在 1 至 100 之间")
		return
	}
	query := models.ProblemListQuery{
		Keyword:    strings.TrimSpace(c.Query("q")),
		Category:   strings.ToLower(strings.TrimSpace(c.Query("category"))),
		Difficulty: strings.ToLower(strings.TrimSpace(c.Query("difficulty"))),
		Type:       strings.ToLower(strings.TrimSpace(c.Query("type"))),
		Tag:        strings.TrimSpace(c.Query("tag")),
		Sort:       strings.ToLower(strings.TrimSpace(c.DefaultQuery("sort", "newest"))),
		Page:       page,
		PageSize:   size,
	}
	if claims, err := middleware.GetClaims(c); err == nil {
		query.UserID = claims.UserID
	}
	if query.Category != "" {
		query.Category = service.NormalizeProblemCategory(query.Category)
		if query.Category == "" {
			writeBadRequest(c, "分类参数无效")
			return
		}
	}
	if _, valid := models.GetDifficultyRange(query.Difficulty); query.Difficulty != "" && !valid {
		writeBadRequest(c, "难度参数无效")
		return
	}
	if query.Type != "" && service.NormalizeProblemType(query.Type) == "" {
		writeBadRequest(c, "题目类型参数无效")
		return
	}
	if query.Sort != "newest" && query.Sort != "score" && query.Sort != "solves" {
		writeBadRequest(c, "排序参数无效")
		return
	}
	if utf8.RuneCountInString(query.Keyword) > 128 || utf8.RuneCountInString(query.Tag) > 64 {
		writeBadRequest(c, "关键词或标签过长")
		return
	}
	for _, filter := range []struct {
		key    string
		target **bool
	}{{"solved", &query.Solved}, {"locked", &query.Locked}} {
		if raw, present := c.GetQuery(filter.key); present {
			value, err := strconv.ParseBool(raw)
			if err != nil {
				writeBadRequest(c, "解题和锁定筛选须为布尔值")
				return
			}
			if query.UserID == "" {
				writeUnauthorized(c, "登录后可按个人进度筛选")
				return
			}
			*filter.target = &value
		}
	}

	result, err := h.problems.GetProblems(c.Request.Context(), query)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	c.Header("X-Total-Count", strconv.Itoa(result.Total))
	if c.Query("page") == "" && c.Query("page_size") == "" {
		c.JSON(http.StatusOK, result.Items)
		return
	}
	c.JSON(http.StatusOK, result)
}
