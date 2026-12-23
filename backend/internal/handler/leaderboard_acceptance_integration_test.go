//go:build integration

package handler

import (
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/service"
	"github.com/ctf_exec/backend/internal/utils"
	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func TestGlobalLeaderboardSnapshotThroughHTTP(t *testing.T) {
	dsn, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || dsn.Net != "tcp" || dsn.DBName != "ctf_exec" {
		t.Fatal("请配置独立的 MySQL 测试数据库")
	}
	host, _, err := net.SplitHostPort(dsn.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("测试数据库必须绑定本机回环地址")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("mysql", dsn.FormatDSN())
	must(err)
	defer db.Close()
	users := repository.NewUserRepository(db)
	teams := repository.NewTeamRepository(db)
	submissions := repository.NewSubmissionRepository(db)
	leaderboard := service.NewLeaderboardService(nil, users, teams, nil)
	handler := NewUserHandler(users, nil, nil, nil)
	router := gin.New()
	const endpoint = "/api/users/leaderboard"
	router.GET(endpoint, handler.GetLeaderboardGin)
	router.GET(endpoint+"/search", handler.GetLeaderboardUserByUsernameGin)
	const teamEndpoint = "/api/teams/leaderboard"
	router.GET(teamEndpoint, NewTeamHandler(teams, service.NewTeamService(teams)).GetTeamLeaderboardGin)
	call := func(url string, out any) {
		t.Helper()
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, url, nil))
		if resp.Code != http.StatusOK {
			t.Fatalf("榜单请求失败 %d %s", resp.Code, resp.Body)
		}
		must(json.Unmarshal(resp.Body.Bytes(), out))
	}
	type standing struct {
		Username string `json:"username"`
		Rank     int    `json:"rank"`
		Score    int    `json:"score"`
	}
	page := func(number int) []standing {
		t.Helper()
		var result struct {
			Items []standing `json:"items"`
		}
		call(endpoint+"?page_size=1&page="+strconv.Itoa(number), &result)
		return result.Items
	}
	search := func(name string) standing {
		t.Helper()
		var result standing
		call(endpoint+"/search?username="+strings.ToUpper(name), &result)
		return result
	}
	if rows := page(1_000_000); rows == nil || len(rows) != 0 {
		t.Fatalf("空榜单页应返回空数组，读取到 %+v", rows)
	}
	password, err := utils.HashPassword(uuid.NewString())
	must(err)
	addUser := func() *models.User {
		t.Helper()
		name := "ranking_" + uuid.NewString()[:8]
		user, err := users.CreateUser(&models.RegisterRequest{Username: name, Email: name + "@example.invalid"}, password, "127.0.0.1")
		must(err)
		return user
	}
	first, second, zero := addUser(), addUser(), addUser()
	_, err = db.Exec("UPDATE users SET created_at='2026-01-01 00:00:00' WHERE id=?", first.ID)
	must(err)
	must(leaderboard.RefreshGlobalLeaderboardSnapshot())
	if got := search(zero.Username); got.Score != 0 {
		t.Fatalf("新用户初始积分错误 %+v", got)
	}
	problemID := uuid.NewString()
	_, err = db.Exec("INSERT INTO problems (id, title, category, difficulty, platform_score, status) VALUES (?, '榜单验收', 'misc', 'easy', 100, 'ready')", problemID)
	must(err)
	for _, user := range []*models.User{first, second} {
		_, err := submissions.CreateSubmission(user.ID, &models.CreateSubmissionRequest{ProblemID: problemID, IsCorrect: true}, 100)
		must(err)
	}
	if got := search(first.Username); got.Score != 0 {
		t.Fatalf("定时刷新前读到了新分数 %+v", got)
	}
	for range 2 {
		must(leaderboard.RefreshGlobalLeaderboardSnapshot())
		a, b, c := search(first.Username), search(second.Username), search(zero.Username)
		if a.Score != 100 || b.Score != 100 || c.Score != 0 || a.Rank >= b.Rank || b.Rank >= c.Rank {
			t.Fatalf("刷新后的积分或同分顺序错误 %+v %+v %+v", a, b, c)
		}
		for _, want := range []standing{a, b, c} {
			rows := page(want.Rank)
			if len(rows) != 1 || rows[0] != want {
				t.Fatalf("榜单分页与用户名查询结果不同 %+v 和 %+v", rows, want)
			}
		}
	}

	third := addUser()
	_, err = submissions.CreateSubmission(third.ID, &models.CreateSubmissionRequest{ProblemID: problemID, IsCorrect: true}, 100)
	must(err)
	teamA, err := teams.CreateTeam(first.ID, uuid.NewString()[:16])
	must(err)
	teamB, err := teams.CreateTeam(second.ID, uuid.NewString()[:16])
	must(err)
	teamC, err := teams.CreateTeam(third.ID, uuid.NewString()[:16])
	must(err)
	_, err = teams.JoinTeam(zero.ID, teamA.InviteCode)
	must(err)
	teamPage := func(query string) []models.TeamLeaderboardEntry {
		t.Helper()
		var data struct {
			Items []models.TeamLeaderboardEntry `json:"items"`
		}
		call(teamEndpoint+query, &data)
		return data.Items
	}
	readRanks := func() map[string]models.TeamLeaderboardEntry {
		t.Helper()
		ranks := map[string]models.TeamLeaderboardEntry{}
		for _, entry := range teamPage("?page_size=100") {
			ranks[entry.ID] = entry
		}
		for _, id := range []string{teamA.ID, teamB.ID, teamC.ID} {
			want, found := ranks[id]
			if !found {
				t.Fatalf("榜单缺少队伍 %s", id)
			}
			paged := teamPage("?page_size=1&page=" + strconv.Itoa(want.Rank))
			if len(paged) != 1 || paged[0] != want {
				t.Fatalf("第 %d 名的分页结果不一致: %+v", want.Rank, paged)
			}
		}
		return ranks
	}
	for range 2 {
		must(leaderboard.RefreshGlobalLeaderboardSnapshot())
		ranks := readRanks()
		a, b, c := ranks[teamA.ID], ranks[teamB.ID], ranks[teamC.ID]
		if a.TotalScore != 100 || a.AvgScore != 50 || a.MemberCount != 2 || a.Rank <= b.Rank || a.Rank <= c.Rank {
			t.Fatalf("队伍人均积分排序错误: %+v %+v %+v", a, b, c)
		}
		if b.AvgScore != 100 || c.AvgScore != 100 || (b.Rank < c.Rank) != (b.ID < c.ID) {
			t.Fatalf("同分队伍排序错误: %+v %+v", b, c)
		}
	}
	must(teams.LeaveTeam(zero.ID))
	must(leaderboard.RefreshGlobalLeaderboardSnapshot())
	if updated := readRanks()[teamA.ID]; updated.AvgScore != 100 || updated.MemberCount != 1 {
		t.Fatalf("队员退出后快照结果错误: %+v", updated)
	}
}
