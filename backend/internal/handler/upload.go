package handler

import (
	"errors"
	"mime/multipart"
	"net/http"
	"path/filepath"

	"github.com/ctf_exec/backend/internal/config"
	"github.com/ctf_exec/backend/internal/middleware"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/utils"
	"github.com/gin-gonic/gin"
)

// UploadHandler 文件上传处理器
type UploadHandler struct {
	userRepo *repository.UserRepository
}

// RegisterPublicStaticRoutes 注册公开头像和赛事封面目录。
func RegisterPublicStaticRoutes(router *gin.Engine, staticPath string) {
	for _, name := range []string{"avatars", "contests", "covers"} {
		router.Static("/static/"+name, filepath.Join(staticPath, name))
	}
}

// NewUploadHandler 创建上传处理器实例
func NewUploadHandler(userRepo *repository.UserRepository) *UploadHandler {
	return &UploadHandler{userRepo: userRepo}
}

func parseUploadForm(c *gin.Context, maxFileBytes int64) bool {
	const formOverhead = 1 << 20
	limit := maxFileBytes + formOverhead
	if maxFileBytes <= 0 || limit < maxFileBytes {
		writeInternal(c, "上传限制配置无效")
		return false
	}
	if c.Request.ContentLength > limit {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "上传请求超过大小限制"})
		return false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
	if err := c.Request.ParseMultipartForm(min(maxFileBytes, 32<<20)); err != nil {
		var exceeded *http.MaxBytesError
		if errors.As(err, &exceeded) || errors.Is(err, multipart.ErrMessageTooLarge) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "上传请求超过大小限制"})
			return false
		}
		writeBadRequest(c, "解析表单失败")
		return false
	}
	return true
}

// UploadAvatarGin Gin 版本的上传用户头像
func (h *UploadHandler) UploadAvatarGin(c *gin.Context) {
	// 从 Gin 上下文中获取 claims
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	cfg, cfgErr := config.LoadConfig()
	if cfgErr != nil {
		writeError(c, cfgErr, 500)
		return
	}

	// 解析 multipart form
	if !parseUploadForm(c, cfg.Upload.MaxImageSize) {
		return
	}

	// 获取上传的文件
	file, header, err := c.Request.FormFile("avatar")
	if err != nil {
		writeBadRequest(c, "获取文件失败")
		return
	}
	defer file.Close()

	// 验证图片文件
	if err := utils.ValidateImageFile(file, header, cfg.Upload.MaxImageSize); err != nil {
		writeError(c, err, 400)
		return
	}

	// 确定保存目录：static/avatars/{user_id}/
	destDir := filepath.Join(cfg.Upload.StaticPath, "avatars", claims.UserID)

	// 保存文件
	filePath, err := utils.SaveUploadedFile(file, header, destDir)
	if err != nil {
		writeError(c, err, 500)
		return
	}

	// 修正存储路径：移除 ../ 前缀点（如果有）
	if len(filePath) >= 3 && filePath[:3] == "../" {
		filePath = filePath[3:]
	}

	// 更新数据库中的头像 URL
	if err := h.userRepo.UpdateAvatarURL(claims.UserID, filePath); err != nil {
		// 如果数据库更新失败，尝试删除已上传的文件
		utils.DeleteFile(filePath)
		writeError(c, err, 500)
		return
	}

	// 返回成功响应
	c.JSON(200, gin.H{
		"message":    "头像上传成功",
		"avatar_url": filePath,
	})
}

// UploadContestCoverGin Gin 版本的上传比赛封面
func (h *UploadHandler) UploadContestCoverGin(c *gin.Context) {
	// 从 Gin 上下文中获取 claims
	_, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}

	cfg, cfgErr := config.LoadConfig()
	if cfgErr != nil {
		writeError(c, cfgErr, 500)
		return
	}

	// 解析 multipart form
	if !parseUploadForm(c, cfg.Upload.MaxImageSize) {
		return
	}

	file, header, err := c.Request.FormFile("cover")
	if err != nil {
		writeBadRequest(c, "获取文件失败")
		return
	}
	defer file.Close()

	if err := utils.ValidateImageFile(file, header, cfg.Upload.MaxImageSize); err != nil {
		writeError(c, err, 400)
		return
	}

	destDir := filepath.Join(cfg.Upload.StaticPath, "contests")
	filePath, err := utils.SaveUploadedFile(file, header, destDir)
	if err != nil {
		writeError(c, err, 500)
		return
	}

	// 修正存储路径
	if len(filePath) >= 3 && filePath[:3] == "../" {
		filePath = filePath[3:]
	}

	// 返回成功响应
	c.JSON(200, gin.H{
		"message":   "封面上传成功",
		"cover_url": filePath,
	})
}
