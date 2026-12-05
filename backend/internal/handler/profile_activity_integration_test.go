//go:build integration

package handler

import (
	"bytes"
	"database/sql"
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
	"github.com/ctf_exec/backend/internal/utils"
	"github.com/gin-gonic/gin"
	_ "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestProfileSubmissionActivityPrivacy(t *testing.T) {
	dsn, redisAddress := os.Getenv("CTF_TEST_MYSQL"), os.Getenv("CTF_TEST_REDIS")
	if dsn == "" || redisAddress == "" {
		t.Fatal("请配置独立 MySQL 和 Redis")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cache := redis.NewClient(&redis.Options{Addr: redisAddress})
	defer cache.Close()
	sessions := authsession.NewStore(cache, db)
	users := repository.NewUserRepository(db)
	username := "activity_" + uuid.NewString()[:8]
	password, err := utils.HashPassword(uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	user, err := users.CreateUser(&models.RegisterRequest{Username: username, Email: username + "@example.invalid"}, password, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	utils.InitJWTConfig(config.JWTConfig{Secret: uuid.NewString(), AccessExpiration: time.Minute})
	token, claims, err := utils.GenerateAccessToken(user.ID, user.Username, user.Role)
	if err != nil {
		t.Fatal(err)
	}
	if err := sessions.CreateSession(t.Context(), claims); err != nil {
		t.Fatal(err)
	}

	execute := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	problem, publicContest, privateContest := uuid.NewString(), uuid.NewString(), uuid.NewString()
	execute("INSERT INTO problems (id, title, category, difficulty, status) VALUES (?, '测试题目', 'misc', 'easy', 'ready')", problem)
	execute("INSERT INTO contests (id, title, visibility) VALUES (?, '公开赛事', 'public'), (?, '私有赛事', 'private')", publicContest, privateContest)
	execute("UPDATE users SET last_login_at = NOW() WHERE id = ?", user.ID)
	execute("INSERT INTO user_activity_logs (id, user_id, action_type) VALUES (?, ?, 'login')", uuid.NewString(), user.ID)

	router := gin.New()
	handler := NewUserHandler(users, nil, cache, sessions)
	router.GET("/api/users/profile/:username", middleware.GinOptionalAuthMiddlewareWithRepo(users, sessions), handler.GetProfileGin)
	router.PUT("/api/users/profile", middleware.GinAuthMiddlewareWithRepo(users, sessions), handler.UpdateProfileGin)
	router.POST("/api/users/:username/follow", middleware.GinAuthMiddlewareWithRepo(users, sessions), handler.FollowUserGin)
	router.DELETE("/api/users/:username/follow", middleware.GinAuthMiddlewareWithRepo(users, sessions), handler.UnfollowUserGin)
	router.GET("/api/users/:username/mutual", middleware.GinAuthMiddlewareWithRepo(users, sessions), handler.GetMutualFollowingGin)
	request := func(method, path, credential, body string, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		if credential != "" {
			req.AddCookie(&http.Cookie{Name: "ctf_access_token", Value: credential})
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != wantStatus {
			t.Fatalf("HTTP %d: %s", response.Code, response.Body)
		}
		return response
	}
	profile := func(credential string) models.UserProfileResponse {
		t.Helper()
		var result models.UserProfileResponse
		response := request(http.MethodGet, "/api/users/profile/"+username, credential, "", http.StatusOK)
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	count := func(result models.UserProfileResponse, want int) {
		t.Helper()
		activity := result.SubmissionActivity
		if activity == nil || activity.Days == nil || activity.Days[activity.EndDate] != want || len(activity.Days) > 1 {
			t.Fatalf("提交统计不符: %+v", activity)
		}
	}

	count(profile(token), 0)
	execute("INSERT INTO submissions (id, user_id, problem_id, contest_id, is_correct) VALUES (?, ?, ?, NULL, FALSE), (?, ?, ?, ?, TRUE), (?, ?, ?, ?, TRUE)",
		uuid.NewString(), user.ID, problem, uuid.NewString(), user.ID, problem, publicContest, uuid.NewString(), user.ID, problem, privateContest)
	execute("INSERT INTO submissions (id, user_id, problem_id, created_at) VALUES (?, ?, ?, NOW() - INTERVAL 2 YEAR)", uuid.NewString(), user.ID, problem)
	count(profile(token), 3)
	if result := profile(""); result.SubmissionActivity != nil {
		t.Fatal("用户尚未公开提交活动")
	}

	request(http.MethodPut, "/api/users/profile", token, `{"display_name":"本人的资料","activity_public":true,"hide_online_status":true}`, http.StatusOK)
	request(http.MethodPut, "/api/users/profile", token, `{"display_name":"只修改昵称"}`, http.StatusOK)
	request(http.MethodPut, "/api/users/profile", token, `{"display_name":"无效链接","website_url":"ftp://example.invalid/profile"}`, http.StatusBadRequest)
	if result := profile(token); result.DisplayName != "只修改昵称" {
		t.Fatal("无效链接请求修改了已保存的资料")
	}
	public := profile("")
	count(public, 2)
	if !public.OnlineStatusHidden || public.LastActiveAt != nil || public.LastLoginAt != nil || public.IsOnline {
		t.Fatal("匿名资料包含用户已隐藏的在线信息")
	}
	owner := profile(token)
	count(owner, 3)
	if owner.OnlineStatusHidden || owner.LastActiveAt == nil || owner.LastLoginAt == nil {
		t.Fatal("用户无法读取自己的活动记录")
	}

	request(http.MethodPut, "/api/users/profile", token, `{"display_name":"本人的资料","activity_public":false}`, http.StatusOK)
	if result := profile(""); result.SubmissionActivity != nil {
		t.Fatal("关闭公开开关后仍返回提交活动")
	}

	targetName := "follow_" + uuid.NewString()[:8]
	target, err := users.CreateUser(&models.RegisterRequest{Username: targetName, Email: targetName + "@example.invalid"}, password, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if err := users.FollowUser(target.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	follow := func(method string, following bool, count int) {
		t.Helper()
		resp := request(method, "/api/users/"+targetName+"/follow", token, "", http.StatusOK)
		var state struct {
			Following bool `json:"is_following"`
			Followers int  `json:"followers_count"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &state); err != nil {
			t.Fatal(err)
		}
		if state.Following != following || state.Followers != count {
			t.Fatalf("关注状态与计数错误 %+v", state)
		}
	}
	follow(http.MethodPost, true, 1)
	follow(http.MethodPost, true, 1)
	thirdName := "follow_" + uuid.NewString()[:8]
	third, err := users.CreateUser(&models.RegisterRequest{Username: thirdName, Email: thirdName + "@example.invalid"}, password, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	for _, follower := range []string{user.ID, target.ID} {
		if err := users.FollowUser(follower, third.ID); err != nil {
			t.Fatal(err)
		}
	}
	mutual := func(subject, expected string) {
		t.Helper()
		resp := request(http.MethodGet, "/api/users/"+subject+"/mutual", token, "", http.StatusOK)
		var result struct {
			Items []models.FollowUser `json:"items"`
			Total int                 `json:"total"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Total != 1 || len(result.Items) != 1 || result.Items[0].Username != expected {
			t.Fatalf("关注关系查询结果错误 %+v", result)
		}
	}
	mutual(username, targetName)
	mutual(targetName, thirdName)
	follow(http.MethodDelete, false, 0)
	follow(http.MethodDelete, false, 0)
	if following, err := users.IsFollowing(target.ID, user.ID); err != nil || !following {
		t.Fatalf("取消关注影响了反向关注关系 %v", err)
	}
}
