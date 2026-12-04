package handler

import (
	"net/http"
	"strings"

	"github.com/ctf_exec/backend/internal/middleware"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/gin-gonic/gin"
)

// TaskHandler 任务状态查询 handler。
type TaskHandler struct {
	taskRepo *repository.TaskRepository
}

// NewTaskHandler 构造函数。
func NewTaskHandler(taskRepo *repository.TaskRepository) *TaskHandler {
	return &TaskHandler{taskRepo: taskRepo}
}

// GetTaskStatusGin 获取任务状态（前端轮询）。
// GET /api/tasks/:id/status
func (h *TaskHandler) GetTaskStatusGin(c *gin.Context) {
	claims, ok := middleware.MustGetClaims(c)
	if !ok {
		return
	}
	taskID := strings.TrimSpace(c.Param("id"))
	if taskID == "" {
		writeBadRequest(c, "无效的任务 ID")
		return
	}

	task, err := h.taskRepo.GetTaskByID(taskID)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	if task == nil || task.UserID != claims.UserID {
		writeNotFound(c, "任务不存在")
		return
	}

	events, err := h.taskRepo.GetTaskEvents(taskID)
	if err != nil {
		writeError(c, err, http.StatusInternalServerError)
		return
	}
	eventEntries := make([]models.TaskEventLogEntry, 0, len(events))
	for _, e := range events {
		eventEntries = append(eventEntries, models.TaskEventLogEntry{
			Stage:     e.Stage,
			Level:     e.Level,
			Message:   e.Message,
			CreatedAt: e.CreatedAt,
		})
	}

	c.JSON(http.StatusOK, models.TaskStatusResponse{
		TaskID:     task.ID,
		Status:     task.Status,
		AccessURL:  task.AccessURL,
		ErrorMsg:   task.ErrorMessage,
		K8sReason:  task.K8sReason,
		StartedAt:  task.StartedAt,
		FinishedAt: task.FinishedAt,
		Events:     eventEntries,
	})
}
