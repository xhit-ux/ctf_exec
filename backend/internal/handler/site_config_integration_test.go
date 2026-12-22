//go:build integration

package handler

import (
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ctf_exec/backend/internal/authsession"
	"github.com/ctf_exec/backend/internal/config"
	migrationdb "github.com/ctf_exec/backend/internal/db"
	"github.com/ctf_exec/backend/internal/middleware"
	"github.com/ctf_exec/backend/internal/models"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/service"
	"github.com/ctf_exec/backend/internal/utils"
	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestSiteConfigControlsRegistration(t *testing.T) {
	dsn, err := mysql.ParseDSN(os.Getenv("CTF_TEST_MYSQL"))
	if err != nil || dsn.Net != "tcp" || dsn.DBName != "ctf_exec" {
		t.Fatal("需要通过 CTF_TEST_MYSQL 配置独立 MySQL")
	}
	redisAddress := os.Getenv("CTF_TEST_REDIS")
	for _, address := range []string{dsn.Addr, redisAddress} {
		host, _, err := net.SplitHostPort(address)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			t.Fatal("测试服务必须监听本机回环地址")
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	shared, err := sql.Open("mysql", dsn.FormatDSN())
	must(err)
	defer shared.Close()
	schema := "site_config_" + uuid.NewString()[:8]
	_, err = shared.ExecContext(t.Context(), "CREATE DATABASE "+schema+" CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci")
	must(err)
	defer func() {
		if _, err := shared.Exec("DROP DATABASE " + schema); err != nil {
			t.Error(err)
		}
	}()
	dsn.DBName = schema
	dsn.MultiStatements = true
	db, err := sql.Open("mysql", dsn.FormatDSN())
	must(err)
	defer db.Close()
	for _, table := range []string{
		"users", "user_activity_logs", "refresh_tokens", "site_settings", "team_creation_eligibility",
		"contests", "contest_admins", "contest_rounds", "contest_events",
	} {
		var name, ddl string
		must(shared.QueryRowContext(t.Context(), "SHOW CREATE TABLE "+table).Scan(&name, &ddl))
		_, err := db.ExecContext(t.Context(), ddl)
		must(err)
	}
	seed, err := os.ReadFile("../../../ci/ops/data/test-seed.sql")
	must(err)
	_, err = db.ExecContext(t.Context(), string(seed))
	must(err)
	migration, err := os.ReadFile("../../../db/migrations/20261211_01_contest_site_rules.sql")
	must(err)
	files := fstest.MapFS{"20261211_01_contest_site_rules.sql": &fstest.MapFile{Data: migration}}
	history, err := os.ReadFile("../../../db/migrations/20261211_06_contest_rule_history.sql")
	must(err)
	files["20261211_06_contest_rule_history.sql"] = &fstest.MapFile{Data: history}
	must(migrationdb.ApplyMigrations(t.Context(), db, files))
	must(migrationdb.ApplyMigrations(t.Context(), db, files))
	var retainedSiteName string
	must(db.QueryRowContext(t.Context(), `SELECT config_value FROM site_settings WHERE config_key='site_name'`).Scan(&retainedSiteName))
	if retainedSiteName != "CTF Exec 内网测试" {
		t.Fatalf("升级修改了已有站点名称 %q", retainedSiteName)
	}
	cache := redis.NewClient(&redis.Options{Addr: redisAddress})
	defer cache.Close()
	users := repository.NewUserRepository(db)
	settings := repository.NewSiteConfigRepository(db)
	sessions := authsession.NewStore(cache, db)
	cfg := config.Config{
		JWT: config.JWTConfig{
			Secret:                      uuid.NewString() + uuid.NewString(),
			AccessExpiration:            time.Minute,
			RefreshExpiration:           time.Hour,
			RememberMeRefreshExpiration: 24 * time.Hour,
		},
		Session:    config.SessionConfig{UserMaxActiveSessions: 4},
		AuthCookie: config.AuthCookieConfig{AccessTokenName: "ctf_access_token", RefreshTokenName: "ctf_refresh_token"},
	}
	utils.InitJWTConfig(cfg.JWT)
	auth := NewAuthHandler(service.NewAuthService(users, settings, cache, sessions, &cfg), service.NewUserService(users), cfg.AuthCookie)
	admin := NewSiteConfigHandler(settings)
	router := gin.New()
	required := middleware.GinAuthMiddlewareWithRepo(users, sessions)
	const path = "/api/admin/site-config"
	router.GET(path, required, middleware.RequireRoot(), admin.GetSiteConfigGin)
	router.PUT(path, required, middleware.RequireRoot(), admin.UpdateSiteConfigGin)
	router.GET("/api/auth/registration-hints", auth.RegistrationHintsGin)
	router.POST("/api/auth/register", auth.RegisterGin)

	passwordHash, err := utils.HashPassword(uuid.NewString())
	must(err)
	account := func(role string) (string, string) {
		t.Helper()
		name := "site_config_" + uuid.NewString()[:8]
		user, err := users.CreateUser(&models.RegisterRequest{Username: name, Email: name + "@example.invalid"}, passwordHash, "127.0.0.1")
		must(err)
		_, err = db.ExecContext(t.Context(), "UPDATE users SET role=? WHERE id=?", role, user.ID)
		must(err)
		token, claims, err := utils.GenerateAccessToken(user.ID, user.Username, role)
		must(err)
		must(sessions.CreateSession(t.Context(), claims))
		return token, user.ID
	}
	root, rootID := account(models.RoleRoot)
	siteAdmin, _ := account(models.RoleSiteAdmin)
	user, _ := account(models.RoleUser)
	contestAdmin, adminID := account(models.RoleUser)
	contestID := uuid.NewString()
	_, err = db.ExecContext(t.Context(), "INSERT INTO contests (id, title) VALUES (?, '站点设置验收')", contestID)
	must(err)
	_, err = db.ExecContext(t.Context(), "INSERT INTO contest_admins (id, contest_id, user_id) VALUES (?, ?, ?)", uuid.NewString(), contestID, adminID)
	must(err)
	request := func(method, path, token, body string, expected int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.AddCookie(&http.Cookie{Name: "ctf_access_token", Value: token})
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != expected {
			t.Fatalf("%s %s 返回 %d，预期 %d，响应 %s", method, path, response.Code, expected, response.Body)
		}
		return response.Body.Bytes()
	}
	get := func() models.SiteConfig {
		t.Helper()
		var result models.SiteConfig
		must(json.Unmarshal(request(http.MethodGet, path, root, "", http.StatusOK), &result))
		return result
	}
	seeded := get()
	if seeded.SiteName != "CTF Exec 内网测试" || !seeded.RegistrationEnabled || seeded.EmailVerificationRequired {
		t.Fatalf("测试环境 seed 生效值有误 %+v", seeded)
	}
	var seededHints models.RegistrationHints
	must(json.Unmarshal(request(http.MethodGet, "/api/auth/registration-hints", "", "", http.StatusOK), &seededHints))
	if !seededHints.RegistrationEnabled || seededHints.EmailVerificationRequired {
		t.Fatalf("公开注册配置与 seed 不一致 %+v", seededHints)
	}
	t.Log("测试环境 seed 已写入独立 MySQL，并由注册提示 API 读取")
	contests := repository.NewContestRepository(db)
	startRound := func(config models.SiteConfig) *repository.ContestRound {
		t.Helper()
		var now time.Time
		must(db.QueryRowContext(t.Context(), "SELECT UTC_TIMESTAMP(6)").Scan(&now))
		// 旧赛程只保存整秒，等待数据库跨过配置生效的那一秒。
		start := now.Truncate(time.Second).Add(time.Second)
		end := start.Add(time.Hour)
		contest, err := contests.CreateContest(&models.CreateContestRequest{
			Title: "站点参数开赛验收", StartTime: &start, EndTime: &end,
		}, rootID)
		must(err)
		time.Sleep(start.Sub(now))
		round, err := contests.EnsureContestRound(t.Context(), contest.ID)
		must(err)
		if round == nil || round.SiteConfigVersion != uint64(config.ConfigVersion) ||
			int(round.SubmissionGraceSeconds) != config.ContestSubmissionGraceSeconds {
			t.Fatalf("开赛轮次 %+v 未使用对应的站点配置 %+v", round, config)
		}
		return round
	}
	initialRound := startRound(seeded)

	const closed = `{"site_name":"独立验收站点","site_notice":"","registration_enabled":false,"email_verification_required":true,"default_contest_visibility":"private"}`
	request(http.MethodGet, path, "", "", http.StatusUnauthorized)
	for _, token := range []string{siteAdmin, contestAdmin, user} {
		request(http.MethodGet, path, token, "", http.StatusForbidden)
		request(http.MethodPut, path, token, closed, http.StatusForbidden)
	}
	request(http.MethodPut, path, root, closed, http.StatusOK)
	baseline := get()
	if baseline.RegistrationEnabled || !baseline.EmailVerificationRequired {
		t.Fatalf("未保存注册设置 %+v", baseline)
	}
	if baseline.ContestSubmissionGraceSeconds != 30 || baseline.TeamCreationMinPlatformScore != 1000 || baseline.ConfigVersion != 2 {
		t.Fatalf("初始业务参数或配置版本错误 %+v", baseline)
	}
	for _, invalid := range []string{
		strings.TrimSuffix(closed, "}") + `,"unexpected":true}`,
		strings.Replace(closed, "private", "unknown", 1),
		strings.Replace(closed, `"registration_enabled":false,`, "", 1),
		strings.Replace(closed, `"email_verification_required":true`, `"email_verification_required":null`, 1),
		closed + "{}",
		strings.TrimSuffix(closed, "}") + `,"contest_submission_grace_seconds":61}`,
		strings.TrimSuffix(closed, "}") + `,"contest_submission_grace_seconds":-1}`,
		strings.TrimSuffix(closed, "}") + `,"contest_submission_grace_seconds":0.5}`,
		strings.TrimSuffix(closed, "}") + `,"contest_submission_grace_seconds":null}`,
		strings.TrimSuffix(closed, "}") + `,"team_creation_min_platform_score":-1}`,
		strings.TrimSuffix(closed, "}") + `,"team_creation_min_platform_score":1199.5}`,
		strings.TrimSuffix(closed, "}") + `,"team_creation_min_platform_score":2147483648}`,
		strings.TrimSuffix(closed, "}") + `,"team_creation_min_platform_score":null}`,
	} {
		request(http.MethodPut, path, root, invalid, http.StatusBadRequest)
		if got := get(); got != baseline {
			t.Fatalf("无效请求修改了站点配置 %+v", got)
		}
	}
	updated := strings.TrimSuffix(closed, "}") + `,"contest_submission_grace_seconds":60,"team_creation_min_platform_score":1200}`
	request(http.MethodPut, path, root, updated, http.StatusOK)
	configured := get()
	if configured.ContestSubmissionGraceSeconds != 60 || configured.TeamCreationMinPlatformScore != 1200 || configured.ConfigVersion != baseline.ConfigVersion+1 {
		t.Fatalf("新业务参数或配置版本未保存 %+v", configured)
	}
	extendedRound := startRound(configured)
	request(http.MethodPut, path, root, closed, http.StatusOK)
	retained := get()
	if retained.ContestSubmissionGraceSeconds != 60 || retained.TeamCreationMinPlatformScore != 1200 {
		t.Fatalf("旧客户端请求覆盖新参数 %+v", retained)
	}
	zeroGrace := strings.TrimSuffix(closed, "}") + `,"contest_submission_grace_seconds":0}`
	request(http.MethodPut, path, root, zeroGrace, http.StatusOK)
	current := get()
	if current.ContestSubmissionGraceSeconds != 0 || current.TeamCreationMinPlatformScore != 1200 {
		t.Fatalf("零秒缓冲或建队门槛未保存 %+v", current)
	}
	noGraceRound := startRound(current)
	request(http.MethodPut, path, root, updated, http.StatusOK)
	retained = get()
	reopened, err := sql.Open("mysql", dsn.FormatDSN())
	must(err)
	defer reopened.Close()
	persisted, err := repository.NewSiteConfigRepository(reopened).GetSiteConfig()
	must(err)
	if *persisted != retained {
		t.Fatalf("重新连接后站点参数不一致，读取 %+v，预期 %+v", *persisted, retained)
	}
	for _, opened := range []*repository.ContestRound{initialRound, extendedRound, noGraceRound} {
		restored, err := repository.NewContestRepository(reopened).EnsureContestRound(t.Context(), opened.ContestID)
		must(err)
		if restored == nil || *restored != *opened {
			t.Fatalf("重连后轮次变为 %+v，原轮次为 %+v", restored, opened)
		}
	}
	tx, err := db.BeginTx(t.Context(), nil)
	must(err)
	rules, err := settings.GetContestRulesForUpdate(tx)
	must(err)
	if rules.SubmissionGraceSeconds != 60 || rules.TeamCreationMinPlatformScore != 1200 || rules.ConfigVersion != retained.ConfigVersion {
		t.Fatalf("事务读取了不完整配置 %+v", rules)
	}
	for _, expected := range []models.ContestRules{
		{ConfigVersion: 1, SubmissionGraceSeconds: 30, TeamCreationMinPlatformScore: 1000},
		{ConfigVersion: 2, SubmissionGraceSeconds: 30, TeamCreationMinPlatformScore: 1000},
		{ConfigVersion: 3, SubmissionGraceSeconds: 60, TeamCreationMinPlatformScore: 1200},
		{ConfigVersion: 5, SubmissionGraceSeconds: 0, TeamCreationMinPlatformScore: 1200},
	} {
		start := time.Unix(0, 0)
		if expected.ConfigVersion > 1 {
			must(tx.QueryRowContext(t.Context(), `SELECT effective_at FROM contest_rule_history WHERE config_version=?`,
				expected.ConfigVersion).Scan(&start))
		}
		got, err := settings.GetContestRulesAtTx(t.Context(), tx, start.In(time.FixedZone("UTC+8", 8*3600)))
		must(err)
		if got != expected {
			t.Fatalf("补建轮次取得的开赛配置为 %+v，预期 %+v", got, expected)
		}
	}
	must(tx.Commit())
	var audits int
	must(db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM user_activity_logs WHERE action_type='site_config_update'
		AND user_id=? AND JSON_EXTRACT(details, '$.config_version')=?
		AND JSON_EXTRACT(details, '$.before.contest_submission_grace_seconds')=30
		AND JSON_EXTRACT(details, '$.before.team_creation_min_platform_score')=1000
		AND JSON_UNQUOTE(JSON_EXTRACT(details, '$.after.contest_submission_grace_seconds'))='60'
		AND JSON_UNQUOTE(JSON_EXTRACT(details, '$.after.team_creation_min_platform_score'))='1200'`,
		rootID, configured.ConfigVersion).Scan(&audits))
	if audits != 1 {
		t.Fatalf("与操作者、版本及变更前后值相符的审计记录有 %d 条，预期 1 条", audits)
	}
	newName := "site_user_" + uuid.NewString()[:8]
	registration, err := json.Marshal(models.RegisterRequest{Username: newName, Email: newName + "@example.invalid", Password: uuid.NewString() + "A9!"})
	must(err)
	request(http.MethodPost, "/api/auth/register", "", string(registration), http.StatusForbidden)
	open := strings.Replace(closed, `"registration_enabled":false`, `"registration_enabled":true`, 1)
	request(http.MethodPut, path, root, open, http.StatusOK)
	request(http.MethodPost, "/api/auth/register", "", string(registration), http.StatusBadRequest)
	withoutEmail := strings.Replace(open, `"email_verification_required":true`, `"email_verification_required":false`, 1)
	request(http.MethodPut, path, root, withoutEmail, http.StatusOK)
	var hints models.RegistrationHints
	must(json.Unmarshal(request(http.MethodGet, "/api/auth/registration-hints", "", "", http.StatusOK), &hints))
	if !hints.RegistrationEnabled || hints.EmailVerificationRequired {
		t.Fatalf("公开的注册开关与管理设置不同 %+v", hints)
	}
	request(http.MethodPost, "/api/auth/register", "", string(registration), http.StatusCreated)
}
