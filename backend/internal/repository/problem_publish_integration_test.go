//go:build integration

package repository

import (
	"database/sql"
	"errors"
	"os"
	"testing"

	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/config"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/google/uuid"
)

func TestProblemPublishResultSurvivesDraftRemoval(t *testing.T) {
	dsn := os.Getenv("CTF_TEST_MYSQL")
	if dsn == "" {
		t.Fatal("请为独立测试数据库配置 CTF_TEST_MYSQL")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	source, draft := uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO problems (id, title, category, type, description, platform_score, difficulty, status)
		VALUES (?, '题目', 'misc', 'static', '题面', 100, 'easy', 'draft')`, source)
	exec(`INSERT INTO problems (id, title, category, type, description, platform_score, difficulty, status, source_problem_id)
		VALUES (?, '更新后的题目', 'misc', 'static', '更新后的题面', 100, 'easy', 'draft', ?)`, draft, source)
	addFlag := func(id string) {
		t.Helper()
		exec("INSERT INTO problem_flags (problem_id, flag_type, flag_rule, flag_pattern) VALUES (?, 'static', 'contains', 'answer')", id)
	}
	repo := &ProblemRepository{db: db}
	assertStatus := func(id, wantProblem, wantStatus string) {
		t.Helper()
		result, err := repo.GetProblemPublishStatus(id)
		if err != nil || result.ProblemID != wantProblem || result.Status != wantStatus {
			t.Fatalf("期望发布状态 %s、题目 %s，实际返回 %+v, %v", wantStatus, wantProblem, result, err)
		}
	}
	addFlag(source)
	if err := repo.PublishProblem(source); err != nil {
		t.Fatal(err)
	}
	assertStatus(source, source, "published")
	if err := repo.PublishProblem(draft); !errors.Is(err, apperr.ErrBadRequest) {
		t.Fatalf("缺少 Flag 的草稿应保留，发布返回 %v", err)
	}
	assertStatus(draft, draft, "draft")
	addFlag(draft)
	if err := repo.PublishProblem(draft); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetAdminProblemByID(draft); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("成功发布后应清除编辑草稿: %v", err)
	}
	assertStatus(draft, source, "published")
	if _, err := repo.GetProblemPublishStatus(uuid.NewString()); !errors.Is(err, apperr.ErrNotFound) {
		t.Fatalf("未知题目不应返回成功发布状态: %v", err)
	}
	t.Run("读取保存后的文件注入配置", func(t *testing.T) {
		problems := &ProblemRepository{db: db, cfg: &config.Config{Flag: config.FlagConfig{Template: "flag{%s}"}}}
		path := "/challenge/answer"
		save := models.SaveProblemFlagRequest{FlagType: "static", FlagRule: "exact", FlagValue: "verify-file-value", FlagInject: "sidecar", FlagSidecarPattern: &path}
		if err := problems.UpsertProblemFlag(source, &save); err != nil {
			t.Fatal(err)
		}
		file, err := problems.ResolveChallengeFlag(source)
		if err != nil || file.FilePath != path || file.Value != save.FlagValue || file.EnvKey != "" {
			t.Fatalf("文件注入未按保存的配置生成: %v", err)
		}
		path = "../answer"
		if err := problems.UpsertProblemFlag(source, &save); !errors.Is(err, apperr.ErrBadRequest) {
			t.Fatalf("无效容器路径应在保存时拒绝: %v", err)
		}
		resolved, err := problems.ResolveChallengeFlag(source)
		if err != nil || *resolved != *file {
			t.Fatalf("拒绝修改后应保留原配置: %v", err)
		}
	})

	t.Run("并发领取构建任务", func(t *testing.T) {
		taskID := uuid.NewString()
		exec(`INSERT INTO image_build_tasks (id, problem_id, file_path, file_size, status, current_step)
			VALUES (?, ?, 'catalog.tar', 1, 'pending', 'uploaded')`, taskID, source)
		type outcome struct {
			claimed bool
			err     error
		}
		start := make(chan struct{})
		results := make(chan outcome, 12)
		for range cap(results) {
			go func() {
				<-start
				claimed, err := repo.ClaimImageBuildTask(taskID)
				results <- outcome{claimed, err}
			}()
		}
		close(start)
		var claimed int
		for range cap(results) {
			result := <-results
			if result.err != nil {
				t.Fatal(result.err)
			}
			if result.claimed {
				claimed++
			}
		}
		if claimed != 1 {
			t.Fatalf("同一构建任务应只领取一次，实际 %d 次", claimed)
		}
		var status, step string
		if err := db.QueryRow(`SELECT status, current_step FROM image_build_tasks WHERE id = ?`, taskID).Scan(&status, &step); err != nil {
			t.Fatal(err)
		}
		if status != "running" || step != "queued" {
			t.Fatalf("构建任务的持久状态为 %s/%s，预期 running/queued", status, step)
		}
	})
}
