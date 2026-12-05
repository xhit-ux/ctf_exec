//go:build integration

package handler

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func TestPublicProblemCatalog(t *testing.T) {
	dsn, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || dsn.Net != "tcp" || dsn.DBName != "ctf_exec" {
		t.Fatal("请配置独立的 MySQL 测试数据库 CTF_TEST_MYSQL")
	}
	host, _, err := net.SplitHostPort(dsn.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("测试数据库必须绑定本机回环地址")
	}
	db, err := sql.Open("mysql", dsn.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	cleanup := func(query string, args ...any) {
		t.Cleanup(func() {
			if _, err := db.Exec(query, args...); err != nil {
				t.Error(err)
			}
		})
	}
	prefix := "catalog_" + uuid.NewString()[:8]
	ids := make([]string, 24)
	for i := range ids {
		id := fmt.Sprintf("%s_%02d", prefix, i)
		ids[i] = id
		kind, category, difficulty := "static", "web", "easy"
		if i == 0 {
			kind, category, difficulty = "container_tcp", "pwn", "hard"
		}
		if i == 1 {
			category = "reverse"
		}
		exec(`INSERT INTO problems
			(id, title, description, type, category, difficulty, platform_score, status, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'ready', '2026-01-02 10:00:00')`,
			id, prefix, fmt.Sprintf("题目 %d 的搜索特征", i), kind, category, difficulty, 5+i)
		cleanup("DELETE FROM problems WHERE id = ?", id)
	}
	for _, status := range []string{"draft", "hidden", "ready"} {
		id := prefix + "_" + status
		var source *string
		if status == "ready" {
			source = &ids[1]
		}
		exec(`INSERT INTO problems (id, title, category, difficulty, status, source_problem_id)
			VALUES (?, ?, 'web', 'easy', ?, ?)`, id, prefix, status, source)
		cleanup("DELETE FROM problems WHERE id = ?", id)
	}
	exec("INSERT INTO problem_tags (problem_id, tag) VALUES (?, 'catalog%tag'), (?, 'catalog%tag')", ids[0], ids[1])
	exec("INSERT INTO problem_prerequisites (problem_id, prerequisite_id) VALUES (?, ?)", ids[0], ids[1])

	user := uuid.NewString()
	exec("INSERT INTO users (id, username, password_hash) VALUES (?, ?, 'test')", user, prefix)
	cleanup("DELETE FROM users WHERE id = ?", user)
	contest := uuid.NewString()
	exec("INSERT INTO contests (id, title) VALUES (?, ?)", contest, prefix)
	cleanup("DELETE FROM contests WHERE id = ?", contest)
	for _, fixture := range []struct {
		problem string
		contest *string
	}{{ids[0], nil}, {ids[0], nil}, {ids[1], &contest}} {
		id := uuid.NewString()
		exec("INSERT INTO submissions (id, user_id, problem_id, contest_id, is_correct) VALUES (?, ?, ?, ?, true)",
			id, user, fixture.problem, fixture.contest)
		cleanup("DELETE FROM submissions WHERE id = ?", id)
	}

	repo := repository.NewProblemRepository(db, nil, nil, nil, nil)
	handler := NewProblemHandler(repo, service.NewProblemService(repo, nil, nil, ""), nil, nil)
	router := gin.New()
	router.GET("/api/problems", handler.GetProblemsGin)
	router.GET("/api/problems/:id", handler.GetProblemDetailGin)
	request := func(query string, want int) *httptest.ResponseRecorder {
		t.Helper()
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/problems?"+query, nil))
		if response.Code != want {
			t.Fatalf("查询 %q 返回 %d，预期 %d，响应 %s", query, response.Code, want, response.Body)
		}
		return response
	}
	decode := func(response *httptest.ResponseRecorder, result any) {
		t.Helper()
		if err := json.Unmarshal(response.Body.Bytes(), result); err != nil {
			t.Fatal(err)
		}
	}
	detailResponse := httptest.NewRecorder()
	router.ServeHTTP(detailResponse, httptest.NewRequest(http.MethodGet, "/api/problems/"+ids[1], nil))
	var detail models.Problem
	if detailResponse.Code != http.StatusOK {
		t.Fatalf("已发布题目详情返回 %d: %s", detailResponse.Code, detailResponse.Body)
	}
	decode(detailResponse, &detail)
	if detail.ID != ids[1] || detail.Description == nil || *detail.Description != "题目 1 的搜索特征" {
		t.Fatalf("题目详情数据错误: %+v", detail)
	}
	base := "q=" + url.QueryEscape(prefix)
	legacy := request(base, http.StatusOK)
	var summaries []models.ProblemSummary
	decode(legacy, &summaries)
	if len(summaries) != 20 || legacy.Header().Get("X-Total-Count") != "24" ||
		strings.Contains(legacy.Body.String(), `"description"`) {
		t.Fatalf("默认页的摘要或总数不正确，返回 %d 条", len(summaries))
	}
	var page models.ProblemListPage
	decode(request(base+"&page=2", http.StatusOK), &page)
	if page.PageSize != 20 || page.Page != 2 || page.TotalPages != 2 || len(page.Items) != 4 || page.Items[0].ID != ids[20] {
		t.Fatalf("指定页码后的默认分页不正确 %+v", page)
	}
	decode(request(base+"&page_size=7&sort=score", http.StatusOK), &page)
	if page.PageSize != 7 || page.Page != 1 || page.TotalPages != 4 || len(page.Items) != 7 || page.Items[0].ID != ids[23] {
		t.Fatalf("分值排序或指定分页大小不正确 %+v", page)
	}
	decode(request(base+"&page=99&page_size=7", http.StatusOK), &page)
	if page.Page != 4 || len(page.Items) != 3 || page.Items[0].ID != ids[21] {
		t.Fatalf("末页边界不正确 %+v", page)
	}
	decode(request(base+"&page=1&sort=solves&type=container_tcp&category=pwn&difficulty=hard&tag=catalog%25tag", http.StatusOK), &page)
	if page.Total != 1 || page.Items[0].ID != ids[0] || page.Items[0].SolvesCount != 1 || page.Items[0].IsSolved {
		t.Fatalf("组合筛选、去重或匿名进度不正确 %+v", page)
	}
	decode(request("q="+url.QueryEscape("题目 3 的搜索特征")+"&page=1", http.StatusOK), &page)
	if page.Total != 1 || page.Items[0].ID != ids[3] {
		t.Fatalf("描述关键字筛选不正确 %+v", page)
	}
	decode(request(base+"&page=1&category=rev", http.StatusOK), &page)
	if page.Total != 1 || page.Items[0].ID != ids[1] {
		t.Fatalf("分类别名筛选不正确 %+v", page)
	}
	request("page_size=101", http.StatusBadRequest)
	request("page=0", http.StatusBadRequest)
	request("sort=invalid", http.StatusBadRequest)
	request("solved=true", http.StatusUnauthorized)

	solved, locked := true, true
	progress, err := repo.ListPublicProblems(t.Context(), models.ProblemListQuery{
		UserID: user, Keyword: prefix, Solved: &solved, Locked: &locked, Page: 1, PageSize: 20,
	})
	if err != nil || progress.Total != 1 || !progress.Items[0].IsSolved || !progress.Items[0].IsLocked ||
		progress.Items[0].ID != ids[0] {
		t.Fatalf("个人练习进度筛选不正确 %+v，错误 %v", progress, err)
	}
}
