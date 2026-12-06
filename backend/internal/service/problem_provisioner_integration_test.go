//go:build integration

package service

import (
	"context"
	"database/sql"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ctf_exec/backend/internal/config"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/rabbitmq"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/utils"
	_ "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func TestProvisionerRejectsStaticProblem(t *testing.T) {
	dsn := os.Getenv("CTF_TEST_MYSQL")
	host, rawPort, err := net.SplitHostPort(os.Getenv("CTF_TEST_RABBITMQ"))
	if err != nil || dsn == "" {
		t.Fatal("请配置独立 MySQL 和 RabbitMQ")
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := config.Config{RabbitMQ: config.RabbitMQConfig{
		Host: host, Port: port, User: "ctf_test", Password: os.Getenv("CTF_TEST_MQ_PASSWORD"),
		VHost: "/", QueueChallenge: "regression." + uuid.NewString(),
		WorkerConcurrency: 1, TaskTimeoutSec: 5, ReconnectDelay: 1,
	}}
	mq, err := rabbitmq.New(ctx, cfg.RabbitMQ)
	if err != nil {
		t.Fatal(err)
	}
	defer mq.Shutdown()
	users := repository.NewUserRepository(db)
	tasks := repository.NewTaskRepository(db)
	problems := repository.NewProblemRepository(db, nil, &cfg, nil, nil)

	username := "provision_" + uuid.NewString()[:8]
	hash, err := utils.HashPassword(uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	user, err := users.CreateUser(&models.RegisterRequest{Username: username, Email: username + "@example.invalid"}, hash, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	problemID := uuid.NewString()
	if _, err := db.ExecContext(ctx, "INSERT INTO problems (id, title, category, difficulty, type, status) VALUES (?, ?, 'misc', 'easy', 'static', 'ready')", problemID, "静态题"); err != nil {
		t.Fatal(err)
	}
	app := NewProblemService(problems, tasks, mq, cfg.RabbitMQ.QueueChallenge)
	type startResult struct {
		accepted models.TaskAcceptedResponse
		created  bool
		err      error
	}
	const requests = 12
	start := make(chan struct{})
	results := make(chan startResult, requests)
	for range requests {
		go func() {
			<-start
			accepted, created, err := app.StartInstance(ctx, problemID, user.ID)
			results <- startResult{accepted, created, err}
		}()
	}
	close(start)
	var taskID string
	var createdCount int
	for range requests {
		result := <-results
		if result.err != nil || result.accepted.TaskID == "" || result.accepted.Status != models.TaskStatusPending {
			t.Errorf("提交任务失败: %+v", result)
		}
		if taskID == "" {
			taskID = result.accepted.TaskID
		}
		if result.accepted.TaskID != taskID {
			t.Errorf("并发请求返回多个任务编号: %s, %s", taskID, result.accepted.TaskID)
		}
		if result.created {
			createdCount++
		}
	}
	if t.Failed() || createdCount != 1 {
		t.Fatalf("并发请求应创建一个待调度任务，实际创建 %d 个", createdCount)
	}
	var taskCount int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM task_instances WHERE user_id = ? AND problem_id = ?", user.ID, problemID).Scan(&taskCount); err != nil {
		t.Fatal(err)
	}
	if taskCount != 1 {
		t.Fatalf("任务记录数量应为 1，实际为 %d", taskCount)
	}

	worker := NewProvisionerWorker(cfg, mq, nil, tasks, problems)
	stopped := make(chan error, 1)
	go func() { stopped <- worker.Start(ctx) }()
	defer func() {
		cancel()
		if err := <-stopped; err != nil {
			t.Error(err)
		}
	}()

	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		task, err := tasks.GetTaskByID(taskID)
		if err != nil {
			t.Fatal(err)
		}
		if models.IsTaskTerminal(task.Status) {
			if task.Status != models.TaskStatusFailed || task.ErrorMessage == nil || !strings.Contains(*task.ErrorMessage, "该题目不是容器题") {
				t.Fatalf("任务结果不符: %+v", task)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("等待 RabbitMQ 消费及保存终态超时")
		case <-ticker.C:
		}
	}
	var instances int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM challenge_instances WHERE user_id = ? AND problem_id = ?", user.ID, problemID).Scan(&instances); err != nil {
		t.Fatal(err)
	}
	if instances != 0 {
		t.Fatalf("静态题产生了 %d 条实例记录", instances)
	}
}
