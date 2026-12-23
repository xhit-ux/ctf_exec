package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ctf_exec/backend/internal/apierror"
	"github.com/ctf_exec/backend/internal/apperr"
	"github.com/ctf_exec/backend/internal/authsession"
	"github.com/ctf_exec/backend/internal/cache"
	"github.com/ctf_exec/backend/internal/config"
	"github.com/ctf_exec/backend/internal/db"
	"github.com/ctf_exec/backend/internal/handler"
	k8s "github.com/ctf_exec/backend/internal/k8s"
	"github.com/ctf_exec/backend/internal/logger"
	"github.com/ctf_exec/backend/internal/middleware"
	minio "github.com/ctf_exec/backend/internal/minio"
	"github.com/ctf_exec/backend/internal/rabbitmq"
	"github.com/ctf_exec/backend/internal/repository"
	"github.com/ctf_exec/backend/internal/service"
	"github.com/ctf_exec/backend/internal/utils"
	wsmod "github.com/ctf_exec/backend/internal/ws"
	"github.com/gin-gonic/gin"
)

func main() {
	log.SetOutput(os.Stdout)
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	// ============================================================
	// 平台核心服务启动
	// ============================================================

	cfg, err := config.LoadConfig()
	if err != nil {
		utils.LogFatal("加载配置失败: %v", err)
	}
	if config.IsWeakJWTSecret(cfg.JWT.Secret) {
		log.Fatal(utils.Security.Sprintf("SECURITY: JWT_SECRET 为空或仍为默认值，服务拒绝启动"))
	}

	logger.Init(cfg.Log.Enabled, cfg.Log.Level, cfg.Log.Format, cfg.Log.FilePath,
		cfg.Log.MaxSize, cfg.Log.MaxBackups, cfg.Log.MaxAge, cfg.Log.Compress)
	defer logger.Close()
	logger.Info("日志系统已初始化",
		"enabled", cfg.Log.Enabled,
		"level", cfg.Log.Level,
		"file", cfg.Log.FilePath,
		"max_size_mb", cfg.Log.MaxSize,
		"max_backups", cfg.Log.MaxBackups,
		"max_age_days", cfg.Log.MaxAge,
	)

	// -- Infrastructure Bootstrap --
	ctx := context.Background()

	k8sClient, err := k8s.NewClient(cfg.Container.KubeconfigPath)
	if err != nil {
		utils.LogFatal("Kubernetes 客户端初始化失败: %v", err)
	}
	utils.LogSuccess("Kubernetes 客户端已连接")

	if cfg.Registry.External {
		utils.LogInfo("使用外部镜像仓库: %s", cfg.Registry.Host)
	} else {
		regInfo := k8s.NewRegistryConfig()
		if err := k8s.EnsureRegistry(ctx, k8sClient, regInfo, cfg.Container.InfraNodeName, cfg.Registry.StorageSize); err != nil {
			utils.LogFatal("私有镜像仓库部署失败: %v", err)
		}
		cfg.SetRegistryInfo(regInfo.Host, regInfo.Username, regInfo.Password)
		utils.LogSuccess("私有镜像仓库已就绪: %s", regInfo.Host)
		if err := k8s.ConfigureDockerInsecureRegistry(regInfo.NodePort); err != nil {
			utils.LogWarn("Docker insecure registry 配置失败 (非致命): %v", err)
		} else {
			utils.LogSuccess("Docker insecure registry 已配置")
		}
	}

	// 数据库
	if err := db.EnsureDatabaseExists(cfg.Database, "../db/final.sql"); err != nil {
		utils.LogFatal("数据库初始化检查失败: %v", err)
	}
	sqlDB, err := db.InitDB(cfg.Database)
	if err != nil {
		utils.LogFatal("数据库初始化失败: %v", err)
	}
	defer sqlDB.Close()
	utils.LogSuccess("数据库连接成功")

	// JWT
	utils.InitJWTConfig(cfg.JWT)
	utils.InitFlagHashSecret("", cfg.JWT.Secret)

	// Redis
	redisClient, err := cache.InitRedis(cfg.Redis)
	if err != nil {
		utils.LogFatal("Redis 初始化失败: %v", err)
	}
	defer redisClient.Close()
	utils.LogSuccess("Redis 连接成功")

	// MinIO
	var minioClient *minio.Client
	if cfg.MinIO.Enabled {
		var initErr error
		minioClient, initErr = minio.NewClient(cfg.MinIO)
		if initErr != nil {
			utils.LogFatal("MinIO 客户端初始化失败: %v", initErr)
		}
		if initErr := minioClient.EnsureBuckets(context.Background()); initErr != nil {
			utils.LogFatal("MinIO 桶初始化失败: %v", initErr)
		}
		utils.LogSuccess("附件存储使用 MinIO，服务 %s，桶已就绪", cfg.MinIO.Endpoint)
	} else {
		utils.LogInfo("附件存储使用文件目录 %s", cfg.Upload.StaticPath)
	}

	// RabbitMQ 客户端
	mqClient, err := rabbitmq.New(ctx, cfg.RabbitMQ)
	if err != nil {
		utils.LogFatal("RabbitMQ 客户端初始化失败: %v", err)
	}
	defer mqClient.Shutdown()
	utils.LogSuccess("RabbitMQ 客户端已连接")

	// 仓库 & 服务层
	userRepo := repository.NewUserRepository(sqlDB)
	probRepo := repository.NewProblemRepository(sqlDB, k8sClient, cfg, redisClient, minioClient)
	subRepo := repository.NewSubmissionRepository(sqlDB)
	teamRepo := repository.NewTeamRepository(sqlDB)
	contestRepo := repository.NewContestRepository(sqlDB)
	contestAdminRepo := repository.NewContestAdminRepository(sqlDB)
	taskRepo := repository.NewTaskRepository(sqlDB)
	siteConfigRepo := repository.NewSiteConfigRepository(sqlDB)
	probRepo.StartDraftCleanupScheduler(24*time.Hour, 7*24*time.Hour)
	probRepo.StartTTLCleanupScheduler(5 * time.Minute)
	if err := service.EnsureDefaultRootUser(userRepo, cfg.Init.RootDefaultPassword); err != nil {
		utils.LogFatal("初始化 root 用户失败: %v", err)
	}

	sessionStore := authsession.NewStore(redisClient.Client, sqlDB)
	sessionStore.StartRefreshTokenCleanupScheduler(24*time.Hour, 7*24*time.Hour)
	authService := service.NewAuthService(userRepo, siteConfigRepo, redisClient.Client, sessionStore, cfg)
	go authService.DeliverEmailChangeNotices(ctx)
	userService := service.NewUserService(userRepo)
	problemService := service.NewProblemService(probRepo, taskRepo, mqClient, cfg.RabbitMQ.QueueChallenge)

	leaderboardService := service.NewLeaderboardService(redisClient.Client, userRepo, teamRepo, cfg)
	contestService := service.NewContestService(contestRepo, contestAdminRepo)
	submissionService := service.NewSubmissionService(subRepo, probRepo, contestService, redisClient.Client, cfg.RateLimit.SubmissionLimit, cfg.RateLimit.WindowSeconds)
	go submissionService.ProcessPendingContestSubmissions(ctx)
	teamService := service.NewTeamService(teamRepo)

	// Handler
	authHandler := handler.NewAuthHandler(authService, userService, cfg.AuthCookie)
	userHandler := handler.NewUserHandler(userRepo, authService, redisClient.Client, sessionStore)
	probHandler := handler.NewProblemHandler(probRepo, problemService, minioClient, cfg)
	subHandler := handler.NewSubmissionHandler(subRepo, probRepo, submissionService)
	taskHandler := handler.NewTaskHandler(taskRepo)
	uploadHandler := handler.NewUploadHandler(userRepo)
	teamHandler := handler.NewTeamHandler(teamRepo, teamService)
	contestHandler := handler.NewContestHandler(contestRepo, userRepo, contestAdminRepo, contestService)
	siteConfigHandler := handler.NewSiteConfigHandler(siteConfigRepo)
	wsHandler := wsmod.NewHandler(cfg.WS, sessionStore, cfg.Server.AllowedOrigins)

	// Provisioner Worker — 异步创建容器实例
	provisioner := service.NewProvisionerWorker(*cfg, mqClient, k8sClient, taskRepo, probRepo)
	go func() {
		if err := provisioner.Start(ctx); err != nil {
			log.Printf("[Main] Provisioner 异常退出: %v", err)
		}
	}()
	utils.LogSuccess("Provisioner Worker 已启动 (concurrency=%d)", cfg.RabbitMQ.WorkerConcurrency)

	// 超时任务清理（每 30 秒）
	go func() {
		tk := time.NewTicker(30 * time.Second)
		defer tk.Stop()
		for range tk.C {
			taskRepo.MarkStaleTasksTimeout(cfg.RabbitMQ.TaskTimeoutSec)
		}
	}()

	// ============================================================
	// Gin HTTP 框架 & 路由
	// 所有 [GIN-debug] 暂存到 buffer，最后一次性输出
	// ============================================================
	utils.LogInfo("── Gin HTTP 框架初始化 ──")

	var ginBuf bytes.Buffer
	gin.DefaultWriter = io.MultiWriter(&ginBuf, gin.DefaultWriter)

	r := gin.New()
	r.Use(logger.GinMiddleware())
	r.Use(gin.CustomRecovery(func(c *gin.Context, recovered any) {
		log.Println(utils.Error.Sprintf("[panic-recovered] method=%s path=%s ip=%s panic=%v",
			c.Request.Method, c.Request.URL.Path, c.ClientIP(), recovered))
		apierror.Write(c, apperr.New(apperr.ErrInternal, "服务器开小差了，请稍后再试"), http.StatusInternalServerError)
		c.Abort()
	}))
	for _, proxy := range cfg.Server.TrustedProxies {
		normalized := strings.TrimSpace(proxy)
		switch normalized {
		case "0.0.0.0", "0.0.0.0/0", "::", "::/0":
			utils.LogFatal("SERVER_TRUSTED_PROXIES 不应包含 %s", normalized)
		}
	}
	if err := r.SetTrustedProxies(cfg.Server.TrustedProxies); err != nil {
		utils.LogFatal("配置受信任代理失败: %v", err)
	}

	middleware.SetAccessTokenCookieName(cfg.AuthCookie.AccessTokenName)
	r.Use(middleware.GinCORSMiddleware(cfg.Server.AllowedOrigins))
	if len(cfg.Server.AllowedOrigins) > 0 {
		r.Use(middleware.GinCSRFMiddleware(cfg.Server.AllowedOrigins))
	}

	r.GET("/health", func(c *gin.Context) {
		redisHealthy := true
		if err := redisClient.HealthCheck(c.Request.Context()); err != nil {
			redisHealthy = false
		}
		dbHealthy := true
		if err := sqlDB.PingContext(c.Request.Context()); err != nil {
			dbHealthy = false
		}
		httpStatus := http.StatusOK
		overallStatus := "ok"
		if !redisHealthy || !dbHealthy {
			httpStatus = http.StatusServiceUnavailable
			overallStatus = "degraded"
		}
		c.JSON(httpStatus, gin.H{"status": overallStatus, "redis": redisHealthy, "database": dbHealthy})
	})

	api := r.Group("/api")
	{
		auth := api.Group("/auth")
		{
			auth.GET("/registration-hints", authHandler.RegistrationHintsGin)
			auth.POST("/send-register-code", authHandler.SendRegisterCodeGin)
			auth.POST("/send-password-reset-code", authHandler.SendPasswordResetCodeGin)
			auth.POST("/reset-password", authHandler.ResetPasswordGin)
			auth.POST("/register", authHandler.RegisterGin)
			auth.POST("/login", authHandler.LoginGin)
			auth.POST("/refresh", authHandler.RefreshGin)
			auth.POST("/logout", middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore), authHandler.LogoutGin)
			auth.GET("/me", middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore), authHandler.GetCurrentUserGin)
		}
		users := api.Group("/users")
		{
			users.GET("/leaderboard", userHandler.GetLeaderboardGin)
			users.GET("/leaderboard/search", userHandler.GetLeaderboardUserByUsernameGin)
			users.PUT("/profile", middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore), userHandler.UpdateProfileGin)
			users.POST("/email-change/code", middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore), userHandler.SendEmailChangeCodeGin)
			users.POST("/email-change/confirm", middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore), userHandler.ConfirmEmailChangeGin)
			users.GET("/profile/:username", middleware.GinOptionalAuthMiddlewareWithRepo(userRepo, sessionStore), userHandler.GetProfileGin)
			users.GET("/profile/:username/contest-history", middleware.GinOptionalAuthMiddlewareWithRepo(userRepo, sessionStore), contestHandler.GetUserContestHistoryGin)
			users.POST("/:username/follow", middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore), userHandler.FollowUserGin)
			users.DELETE("/:username/follow", middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore), userHandler.UnfollowUserGin)
			users.GET("/:username/followers", middleware.GinOptionalAuthMiddlewareWithRepo(userRepo, sessionStore), userHandler.GetFollowersGin)
			users.GET("/:username/following", middleware.GinOptionalAuthMiddlewareWithRepo(userRepo, sessionStore), userHandler.GetFollowingGin)
			users.GET("/:username/mutual", middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore), userHandler.GetMutualFollowingGin)
			users.GET("/public", middleware.GinOptionalAuthMiddlewareWithRepo(userRepo, sessionStore), userHandler.GetPublicProfileGin)
		}
		problems := api.Group("/problems")
		{
			problems.Use(middleware.GinOptionalAuthMiddlewareWithRepo(userRepo, sessionStore))
			problems.GET("", probHandler.GetProblemsGin)
			problems.GET("/detail", probHandler.GetProblemDetailGin)
			problems.GET(":id", probHandler.GetProblemDetailGin)
			problems.GET(":id/attachment", probHandler.GetProblemAttachmentDownloadGin)
			problems.GET(":id/hints", probHandler.ListProblemHintsGin)
			problems.GET(":id/prerequisites", probHandler.ListProblemPrerequisitesGin)
			problemAuth := problems.Group("")
			problemAuth.Use(middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore))
			problemAuth.GET(":id/instance", probHandler.GetProblemInstanceGin)
			problemAuth.POST(":id/instance/start", probHandler.StartProblemInstanceGin)
			problemAuth.DELETE(":id/instance", probHandler.DestroyProblemInstanceGin)
			problemAuth.POST(":id/instance/extend", probHandler.ExtendProblemInstanceGin)
			problemAuth.POST("/hints/:hintID/unlock", probHandler.UnlockHintGin)
		}

		// 任务状态轮询（需登录）
		tasks := api.Group("/tasks")
		tasks.Use(middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore))
		tasks.GET(":id/status", taskHandler.GetTaskStatusGin)

		contests := api.Group("/contests")
		{
			contests.Use(middleware.GinOptionalAuthMiddlewareWithRepo(userRepo, sessionStore))
			contests.GET("", contestHandler.ListContestsGin)
			contests.GET(":id", contestHandler.GetContestDetailGin)
			contests.GET(":id/scoreboard", contestHandler.GetContestScoreboardGin)
			contestAuth := contests.Group("")
			contestAuth.Use(middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore))
			contestAuth.POST(":id/join", contestHandler.JoinContestGin)
			contestAuth.GET(":id/enrollment", contestHandler.GetContestEnrollmentGin)
			contestAuth.POST(":id/leave", contestHandler.LeaveContestGin)
			contestAuth.GET(":id/challenges", contestHandler.GetContestChallengesGin)
			contestAuth.GET(":id/participants", contestHandler.GetContestParticipantsGin)
			contestAuth.GET(":id/my-submissions", contestHandler.GetContestMySubmissionsGin)
		}
		submissions := api.Group("/submissions")
		{
			submissions.Use(middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore))
			submissions.POST("", subHandler.SubmitFlagGin)
			submissions.GET("/me", subHandler.GetMySubmissionsGin)
			submissions.GET("/requests/:requestID", subHandler.GetContestSubmissionReceiptGin)
		}
		upload := api.Group("/upload")
		{
			upload.Use(middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore))
			upload.POST("/avatar", uploadHandler.UploadAvatarGin)
			upload.POST("/contest-cover", middleware.RequireSiteAdminOrRoot(), uploadHandler.UploadContestCoverGin)
		}
		admin := api.Group("/admin")
		{
			admin.Use(middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore))
			adminUsers := admin.Group("/users")
			{
				adminUsers.GET("", middleware.RequireSiteAdminOrRoot(), userHandler.ListAdminUsersGin)
				adminUsers.GET("/role-change-logs", middleware.RequireRoot(), userHandler.ListRoleChangeLogsGin)
				adminUsers.PATCH(":id/active", middleware.RequireSiteAdminOrRoot(), userHandler.PatchUserActiveGin)
				adminUsers.PATCH(":id/role", middleware.RequireRoot(), userHandler.PatchUserRoleGin)
				adminUsers.GET(":id/team-creation-eligibility", middleware.RequireSiteAdminOrRoot(), teamHandler.GetTeamCreationEligibilityForReviewGin)
				adminUsers.PUT(":id/team-creation-eligibility", middleware.RequireSiteAdminOrRoot(), teamHandler.ReviewTeamCreationEligibilityGin)
			}
			adminSiteConfig := admin.Group("/site-config")
			{
				adminSiteConfig.Use(middleware.RequireRoot())
				adminSiteConfig.GET("", siteConfigHandler.GetSiteConfigGin)
				adminSiteConfig.PUT("", siteConfigHandler.UpdateSiteConfigGin)
			}
			adminProblems := admin.Group("/problems")
			{
				adminProblems.GET("", middleware.RequireRoles("root", "site_admin", "contest_admin"), probHandler.ListAdminProblemsGin)
				adminProblems.GET(":id", middleware.RequireRoles("root", "site_admin", "contest_admin"), probHandler.GetAdminProblemDetailGin)
				adminProblems.POST("", middleware.RequireSiteAdminOrRoot(), probHandler.CreateProblemDraftGin)
				adminProblems.PATCH(":id/basic", middleware.RequireSiteAdminOrRoot(), probHandler.SaveProblemBasicGin)
				adminProblems.POST(":id/flag", middleware.RequireSiteAdminOrRoot(), probHandler.SaveProblemFlagGin)
				adminProblems.PATCH(":id/container", middleware.RequireSiteAdminOrRoot(), probHandler.SaveProblemContainerGin)
				adminProblems.POST(":id/image", middleware.RequireSiteAdminOrRoot(), probHandler.SaveProblemImageGin)
				adminProblems.POST(":id/attachment", middleware.RequireSiteAdminOrRoot(), probHandler.SaveProblemAttachmentGin)
				adminProblems.GET(":id/build-task", middleware.RequireSiteAdminOrRoot(), probHandler.GetProblemBuildTaskGin)
				adminProblems.POST(":id/publish", middleware.RequireSiteAdminOrRoot(), probHandler.PublishProblemGin)
				adminProblems.GET(":id/publish-result", middleware.RequireSiteAdminOrRoot(), probHandler.GetProblemPublishStatusGin)
				adminProblems.PATCH(":id/visibility", middleware.RequireSiteAdminOrRoot(), probHandler.ToggleProblemVisibilityGin)
				adminProblems.DELETE(":id", middleware.RequireSiteAdminOrRoot(), probHandler.DeleteProblemGin)
				adminProblems.POST(":id/hints", middleware.RequireSiteAdminOrRoot(), probHandler.CreateProblemHintGin)
				adminProblems.PUT(":id/hints/:hintID", middleware.RequireSiteAdminOrRoot(), probHandler.UpdateProblemHintGin)
				adminProblems.DELETE(":id/hints/:hintID", middleware.RequireSiteAdminOrRoot(), probHandler.DeleteProblemHintGin)
				adminProblems.PUT(":id/prerequisites", middleware.RequireSiteAdminOrRoot(), probHandler.SetProblemPrerequisitesGin)
			}
			adminContests := admin.Group("/contests")
			{
				adminContests.GET("", middleware.RequireSiteAdminOrRoot(), contestHandler.ListAdminContestsGin)
				adminContests.POST("", middleware.RequireSiteAdminOrRoot(), contestHandler.CreateContestGin)
				adminContests.DELETE(":id", middleware.RequireSiteAdminOrRoot(), contestHandler.DeleteContestGin)
				adminContests.GET(":id/admins", middleware.RequireContestAdminView(userRepo, contestAdminRepo), contestHandler.ListContestAdminsGin)
				adminContests.POST(":id/admins", middleware.RequireSiteAdminOrRoot(), contestHandler.AddContestAdminGin)
				adminContests.DELETE(":id/admins/:username", middleware.RequireSiteAdminOrRoot(), contestHandler.RemoveContestAdminGin)
				adminContests.PUT(":id", middleware.RequireContestAdmin(userRepo, contestAdminRepo), contestHandler.UpdateContestGin)
				adminContests.POST(":id/cancel", middleware.RequireContestAdmin(userRepo, contestAdminRepo), contestHandler.CancelContestGin)
				adminContests.POST(":id/challenges", middleware.RequireContestAdmin(userRepo, contestAdminRepo), contestHandler.AddChallengeToContestGin)
				adminContests.PATCH(":id/challenges/:challengeID", middleware.RequireContestAdmin(userRepo, contestAdminRepo), contestHandler.UpdateContestChallengeGin)
				adminContests.GET(":id/challenges/publication-plans", middleware.RequireContestAdminView(userRepo, contestAdminRepo), contestHandler.ListContestPublicationPlansGin)
				adminContests.PUT(":id/challenges/publication-plans", middleware.RequireContestAdmin(userRepo, contestAdminRepo), contestHandler.SetContestPublicationPlansGin)
				adminContests.DELETE(":id/challenges/:challengeID", middleware.RequireContestAdmin(userRepo, contestAdminRepo), contestHandler.RemoveChallengeFromContestGin)
				adminContests.GET(":id/submissions", middleware.RequireContestAdminView(userRepo, contestAdminRepo), contestHandler.ListContestSubmissionsGin)
				enrollment := adminContests.Group("/:id", middleware.RequireContestAdmin(userRepo, contestAdminRepo))
				enrollment.GET("/enrollment-policy", contestHandler.GetContestReviewPolicyGin)
				enrollment.PUT("/enrollment-policy", contestHandler.SetContestReviewPolicyGin)
				enrollment.PATCH("/enrollments/:participantID", contestHandler.ReviewContestEnrollmentGin)
				enrollment.GET("/invitations", contestHandler.ListContestInvitationsGin)
				enrollment.POST("/invitations", contestHandler.CreateContestInvitationGin)
				enrollment.DELETE("/invitations/:inviteID", contestHandler.RevokeContestInvitationGin)
			}
		}
		teams := api.Group("/teams")
		{
			teams.Use(middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore))
			teams.POST("", teamHandler.CreateTeamGin)
			teams.POST("/join", teamHandler.JoinTeamGin)
			teams.GET("/creation-eligibility", teamHandler.GetTeamCreationEligibilityGin)
			teams.GET("/my", teamHandler.GetMyTeamGin)
			teams.POST("/invite", teamHandler.ResetTeamInviteCodeGin)
			teams.PUT("/:id/leader", teamHandler.TransferTeamCaptainGin)
			teams.POST("/:id/reactivate", teamHandler.ReactivateTeamGin)
			teams.PUT("/:id/introduction", teamHandler.UpdateTeamIntroductionGin)
			teams.DELETE("/leave", teamHandler.LeaveTeamGin)
			teams.DELETE("/dissolve", teamHandler.DissolveTeamGin)
			teams.PUT("/update", teamHandler.UpdateTeamGin)
			teams.POST("/kick", teamHandler.KickMemberGin)
		}
		teamsPublic := api.Group("/teams")
		{
			teamsPublic.GET("/leaderboard", teamHandler.GetTeamLeaderboardGin)
			teamsPublic.GET("/public", middleware.GinOptionalAuthMiddlewareWithRepo(userRepo, sessionStore), teamHandler.GetTeamPublicGin)
			teamsPublic.GET("/:id/contest-history", contestHandler.GetTeamContestHistoryGin)
		}
		if cfg.WS.Enabled {
			ws := api.Group("/ws")
			ws.Use(middleware.GinAuthMiddlewareWithRepo(userRepo, sessionStore))
			ws.GET("/connect", wsHandler.HandleConnect)
		}
	}

	handler.RegisterPublicStaticRoutes(r, cfg.Upload.StaticPath)
	leaderboardService.StartSnapshotScheduler(5 * time.Minute)

	// ============================================================
	// 服务端口监听
	// ============================================================
	// 一次性输出所有暂存的 Gin route 注册信息
	gin.DefaultWriter = os.Stdout
	//logger.Console("%s", strings.TrimSpace(ginBuf.String()))

	utils.LogInfo("── 监听端口 :%s ──", cfg.Server.Port)
	utils.LogSuccess("所有核心服务已就绪，开始接受请求")

	if err := r.Run(net.JoinHostPort(cfg.Server.ListenHost, cfg.Server.Port)); err != nil {
		utils.LogFatal("服务器启动失败: %v", err)
	}
}
