//go:build integration

package handler

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/ctf_exec/backend/internal/authsession"
	"github.com/ctf_exec/backend/internal/config"
	"github.com/ctf_exec/backend/internal/middleware"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/service"
	"github.com/ctf_exec/backend/internal/utils"
	"github.com/gin-gonic/gin"
	_ "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestTaskStatusRequiresActiveOwner(t *testing.T) {
	dsn := os.Getenv("CTF_TEST_MYSQL")
	redisAddr := os.Getenv("CTF_TEST_REDIS")
	if dsn == "" || redisAddr == "" {
		t.Fatal("请为独立测试环境配置 CTF_TEST_MYSQL 和 CTF_TEST_REDIS")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	taskDB, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer taskDB.Close()
	redisClient := redis.NewClient(&redis.Options{Addr: redisAddr})
	defer redisClient.Close()
	store := authsession.NewStore(redisClient, db)
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		t.Fatal(err)
	}
	utils.InitJWTConfig(config.JWTConfig{Secret: hex.EncodeToString(secret), AccessExpiration: time.Minute})

	users := repository.NewUserRepository(db)
	tasks := repository.NewTaskRepository(taskDB)
	newAccount := func() (string, *utils.Claims) {
		t.Helper()
		username := "task_" + uuid.NewString()[:8]
		passwordHash, err := utils.HashPassword(uuid.NewString())
		if err != nil {
			t.Fatal(err)
		}
		user, err := users.CreateUser(&models.RegisterRequest{Username: username, Email: username + "@example.invalid"}, passwordHash, "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		token, claims, err := utils.GenerateAccessToken(user.ID, user.Username, user.Role)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.CreateSession(t.Context(), claims); err != nil {
			t.Fatal(err)
		}
		return token, claims
	}
	ownerToken, owner := newAccount()
	otherToken, _ := newAccount()
	problem := uuid.NewString()
	if _, err := db.ExecContext(t.Context(), "INSERT INTO problems (id, title, category, difficulty, type, status) VALUES (?, ?, ?, ?, 'container_web', 'ready')",
		problem, "Task status integration", "misc", "easy"); err != nil {
		t.Fatal(err)
	}
	task, _, err := tasks.GetOrCreateTask(t.Context(), owner.UserID, problem)
	if err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	auth := middleware.GinAuthMiddlewareWithRepo(users, store)
	router.GET("/api/tasks/:id/status", auth, NewTaskHandler(tasks).GetTaskStatusGin)
	cfg := &config.Config{}
	problems := repository.NewProblemRepository(db, nil, cfg, nil, nil)
	problemService := service.NewProblemService(problems, tasks, nil, "")
	problemHandler := NewProblemHandler(problems, problemService, nil, cfg)
	router.GET("/api/problems/:id/instance", auth, problemHandler.GetProblemInstanceGin)
	router.POST("/api/problems/:id/instance/extend", auth, problemHandler.ExtendProblemInstanceGin)
	call := func(method, token, path string, want int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, nil)
		if token != "" {
			request.AddCookie(&http.Cookie{Name: "ctf_access_token", Value: token})
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("任务状态返回 HTTP %d，预期 %d，响应 %s", response.Code, want, response.Body)
		}
		return response
	}
	query := func(token, taskID string, want int) *httptest.ResponseRecorder {
		t.Helper()
		return call(http.MethodGet, token, "/api/tasks/"+taskID+"/status", want)
	}
	instancePath := "/api/problems/" + problem + "/instance"
	checkInstanceTask := func(token, want string) {
		t.Helper()
		response := call(http.MethodGet, token, instancePath, http.StatusOK)
		var status service.ProblemInstanceStatus
		if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		if status.TaskID != want || status.Status != "idle" || status.Instance != nil {
			t.Fatalf("实例状态或待恢复任务不正确: %+v", status)
		}
	}
	extract := func(response *httptest.ResponseRecorder) models.TaskStatusResponse {
		t.Helper()
		var status models.TaskStatusResponse
		if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		return status
	}
	if got := extract(query(ownerToken, task.ID, http.StatusOK)); got.TaskID != task.ID || got.Status != models.TaskStatusPending {
		t.Fatalf("待处理任务状态不正确 %+v", got)
	}
	checkInstanceTask(ownerToken, task.ID)
	checkInstanceTask(otherToken, "")
	for _, next := range []string{models.TaskStatusQueued, models.TaskStatusProvisioning, models.TaskStatusReady} {
		if err := tasks.TransitionTask(task.ID, next, "STATUS", "info", "任务状态检查", nil); err != nil {
			t.Fatal(err)
		}
		if got := extract(query(ownerToken, task.ID, http.StatusOK)); got.Status != next || len(got.Events) == 0 {
			t.Fatalf("任务状态或事件不正确 %+v", got)
		}
	}
	final := extract(query(ownerToken, task.ID, http.StatusOK))
	checkInstanceTask(ownerToken, "")
	if err := tasks.TransitionTask(task.ID, models.TaskStatusStarting, "STATUS", "info", "延迟到达的事件", nil); err == nil {
		t.Fatal("终态任务不能被延迟事件改回启动状态")
	}
	if got := extract(query(ownerToken, task.ID, http.StatusOK)); got.Status != final.Status || len(got.Events) != len(final.Events) {
		t.Fatalf("终态或事件记录被延迟更新改写 %+v", got)
	}
	query("", task.ID, http.StatusUnauthorized)
	missing := query(ownerToken, uuid.NewString(), http.StatusNotFound)
	unowned := query(otherToken, task.ID, http.StatusNotFound)
	if missing.Body.String() != unowned.Body.String() {
		t.Fatal("无权读取和不存在的任务应返回相同响应")
	}
	if err := store.RevokeSession(t.Context(), owner.UserID, owner.ID); err != nil {
		t.Fatal(err)
	}
	query(ownerToken, task.ID, http.StatusUnauthorized)
	newToken, claims := newAccount()
	newTask, _, err := tasks.GetOrCreateTask(t.Context(), claims.UserID, problem)
	if err != nil {
		t.Fatal(err)
	}
	if err := tasks.TransitionTask(newTask.ID, models.TaskStatusFailed, "FAILED", "error", "任务启动失败", nil); err != nil {
		t.Fatal(err)
	}
	if got := extract(query(newToken, newTask.ID, http.StatusOK)); got.Status != models.TaskStatusFailed || len(got.Events) != 1 {
		t.Fatalf("失败任务状态不正确 %+v", got)
	}
	checkInstanceTask(newToken, newTask.ID)
	prerequisite := uuid.NewString()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO problems (id, title, category, difficulty, status)
		VALUES (?, '实例前置题', 'misc', 'easy', 'ready')`, prerequisite); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "INSERT INTO problem_prerequisites (problem_id, prerequisite_id) VALUES (?, ?)", problem, prerequisite); err != nil {
		t.Fatal(err)
	}
	call(http.MethodGet, newToken, instancePath, http.StatusForbidden)
	call(http.MethodPost, newToken, instancePath+"/extend", http.StatusForbidden)
	if _, err := db.ExecContext(t.Context(), "UPDATE problems SET status = 'hidden' WHERE id = ?", problem); err != nil {
		t.Fatal(err)
	}
	call(http.MethodGet, newToken, instancePath, http.StatusNotFound)
	call(http.MethodPost, newToken, instancePath+"/extend", http.StatusNotFound)
	if err := taskDB.Close(); err != nil {
		t.Fatal(err)
	}
	query(newToken, newTask.ID, http.StatusInternalServerError)
}
