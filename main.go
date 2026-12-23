package main

import (
	"context"
	"embed"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/logger"
	"github.com/songquanpeng/one-api/common/outbound"
	"github.com/songquanpeng/one-api/controller"
	"github.com/songquanpeng/one-api/middleware"
	"github.com/songquanpeng/one-api/model"
	"github.com/songquanpeng/one-api/monitor"
	"github.com/songquanpeng/one-api/relay/channel/openai"
	"github.com/songquanpeng/one-api/router"
)

//go:embed web/build/*
var buildFS embed.FS

// monitorGoroutines 定期监控 goroutine 数量
func monitorGoroutines() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		count := runtime.NumGoroutine()

		// 记录当前goroutine数量
		if count > 5000 {
			logger.SysError(fmt.Sprintf("⚠️ High goroutine count detected: %d", count))
		} else if count > 2000 {
			logger.SysLog(fmt.Sprintf("⚠️ Goroutine count elevated: %d", count))
		} else {
			// 只在调试模式下记录正常数量
			if config.DebugEnabled {
				logger.SysLog(fmt.Sprintf("Goroutine count: %d", count))
			}
		}

		// 记录内存统计
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		if config.DebugEnabled {
			logger.SysLog(fmt.Sprintf("Memory: Alloc=%dMB, TotalAlloc=%dMB, Sys=%dMB, NumGC=%d",
				m.Alloc/1024/1024, m.TotalAlloc/1024/1024, m.Sys/1024/1024, m.NumGC))
		}
	}
}

// setupMonitoringEndpoints 设置监控端点
func setupMonitoringEndpoints(server *gin.Engine) {
	// 添加健康检查端点
	server.GET("/api/monitor/health", func(c *gin.Context) {
		count := runtime.NumGoroutine()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)

		c.JSON(200, gin.H{
			"status":     "ok",
			"goroutines": count,
			"memory": gin.H{
				"alloc_mb":       m.Alloc / 1024 / 1024,
				"total_alloc_mb": m.TotalAlloc / 1024 / 1024,
				"sys_mb":         m.Sys / 1024 / 1024,
				"num_gc":         m.NumGC,
			},
		})
	})

	logger.SysLog("monitoring endpoints enabled at /api/monitor/health")
}

func main() {
	http.DefaultTransport = outbound.Default
	logger.SetupLogger()
	if !*common.PreviewLevels {
		if err := config.ValidateSecurity(); err != nil {
			logger.FatalLog(err)
		}
	}
	logger.SysLog(fmt.Sprintf("One API %s started", common.Version))
	if os.Getenv("GIN_MODE") != "debug" {
		gin.SetMode(gin.ReleaseMode)
	}
	if config.DebugEnabled {
		logger.SysLog("running in debug mode")
	}
	var err error
	// Initialize SQL Database
	model.DB, err = model.InitDB("SQL_DSN")
	if err != nil {
		logger.FatalLog("failed to initialize database: " + err.Error())
	}
	if os.Getenv("LOG_SQL_DSN") != "" {
		logger.SysLog("using secondary database for table logs")
		model.LOG_DB, err = model.InitDB("LOG_SQL_DSN")
		if err != nil {
			logger.FatalLog("failed to initialize secondary database: " + err.Error())
		}
	} else {
		model.LOG_DB = model.DB
	}
	if !*common.PreviewLevels {
		if err := model.InitializeMFA(".linkinfra"); err != nil {
			logger.FatalLog("MFA initialization failed: " + err.Error())
		}
	}
	err = model.CreateRootAccountIfNeed()
	if err != nil {
		logger.FatalLog("database init error: " + err.Error())
	}

	// --preview-levels：只读打印等级重算的影响面后退出，不启动服务。
	// 放在 DB 初始化之后（需要读 users 与 group_configs），但在其余一切
	// 副作用之前 —— Redis、缓存预热、定时任务、HTTP 服务都不会启动。
	if *common.PreviewLevels {
		preview, previewErr := model.PreviewLevelRecalc()
		if previewErr != nil {
			logger.FatalLog("failed to preview level recalculation: " + previewErr.Error())
		}
		fmt.Print(model.FormatLevelRecalcPreview(preview))
		if closeErr := model.CloseDB(); closeErr != nil {
			logger.SysError("failed to close database: " + closeErr.Error())
		}
		return
	}

	defer func() {
		err := model.CloseDB()
		if err != nil {
			logger.FatalLog("failed to close database: " + err.Error())
		}
	}()

	// Initialize Redis
	err = common.InitRedisClient()
	if err != nil {
		logger.FatalLog("failed to initialize Redis: " + err.Error())
	}

	// Initialize options
	model.InitOptionMap()
	newsletterCtx, stopNewsletter := context.WithCancel(context.Background())
	defer stopNewsletter()
	go controller.StartNewsletterSync(newsletterCtx)
	logger.SysLog(fmt.Sprintf("using theme %s", config.Theme))
	warnOAuthLoginConfig()
	if common.RedisEnabled {
		// for compatibility with old versions
		config.MemoryCacheEnabled = true
	}
	if config.MemoryCacheEnabled {
		logger.SysLog("memory cache enabled")
		logger.SysError(fmt.Sprintf("sync frequency: %d seconds", config.SyncFrequency))
		model.InitChannelCache()
	}

	// 系统启动时检查数据一致性
	logger.SysLog("checking data consistency between channels and abilities...")
	err = model.CheckDataConsistency()
	if err != nil {
		logger.SysError("data consistency check failed: " + err.Error())
		// 数据一致性检查失败不应该阻止系统启动，但需要记录
	} else {
		logger.SysLog("data consistency check completed successfully")
	}
	if config.MemoryCacheEnabled {
		go model.SyncOptions(config.SyncFrequency)
		go model.SyncChannelCache(config.SyncFrequency)
	}

	go controller.AutomaticallyTestChannels()
	controller.StartChannelUpstreamModelUpdateTask()
	if os.Getenv("BATCH_UPDATE_ENABLED") == "true" {
		config.BatchUpdateEnabled = true
		logger.SysLog("batch update enabled with interval " + strconv.Itoa(config.BatchUpdateInterval) + "s")
		model.InitBatchUpdater()
	}
	if config.EnableMetric {
		logger.SysLog("metric enabled, will disable channel if too much request failed")
	}
	openai.InitTokenEncoders()

	// 启动Key禁用通知监听器
	monitor.StartKeyNotificationListener()
	logger.SysLog("key disable notification listener started")

	// 启动阿里云万相视频任务轮询器
	common.SafeGoroutine(func() {
		controller.StartAliWanTaskPoller(context.Background())
	})

	// 启动豆包视频任务轮询器
	common.SafeGoroutine(func() {
		controller.StartDoubaoVideoTaskPoller(context.Background())
	})

	// 启动 Flux/Replicate 任务对账 reconciler
	common.SafeGoroutine(func() {
		controller.StartFluxReconciler(context.Background())
	})

	// 启动 xAI 视频任务轮询器（带 Redis 分布式锁）
	common.SafeGoroutine(func() {
		controller.StartXaiVideoTaskPoller(context.Background())
	})

	// 启动 Goroutine 监控
	go monitorGoroutines()

	// 启动模型指标聚合 Worker
	if config.ModelMetricsV2Enabled {
		common.SafeGoroutine(model.StartMetricsV2Worker)
	} else if config.ModelMetricsEnabled {
		common.SafeGoroutine(func() {
			model.StartModelMetricsAggregator()
		})
		logger.SysLog("model metrics aggregator started")
	}

	common.SafeGoroutine(model.StartRankingWorker)

	// 定时清算子用户的余额（欠款记到主用户头上）。只在主节点上跑：多个实例同时清算没有意义。
	if config.IsMasterNode {
		common.SafeGoroutine(func() {
			model.RunSubUserSettlement(context.Background())
		})
	}

	// Initialize HTTP server
	server := gin.New()
	if err := middleware.ConfigureClientIP(server); err != nil {
		logger.FatalLog(err)
	}
	server.Use(gin.CustomRecoveryWithWriter(nil, func(ctx *gin.Context, _ any) {
		logger.SysError("request failed unexpectedly on " + ctx.Request.Method + " " + ctx.FullPath())
		ctx.AbortWithStatus(http.StatusInternalServerError)
	}))
	// This will cause SSE not to work!!!
	//server.Use(gzip.Gzip(gzip.DefaultCompression))
	server.Use(middleware.RequestId())
	server.Use(middleware.SecurityHeaders())
	middleware.SetUpLogger(server)
	// Initialize session store
	store := cookie.NewStore([]byte(config.SessionSecret))
	store.Options(sessions.Options{Path: "/", MaxAge: 12 * 60 * 60, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	server.Use(sessions.Sessions("session", store))

	router.SetRouter(server, buildFS)

	// 添加监控端点
	setupMonitoringEndpoints(server)
	var port = os.Getenv("PORT")
	if port == "" {
		port = strconv.Itoa(*common.Port)
	}
	err = server.Run(":" + port)
	if err != nil {
		logger.FatalLog("failed to start HTTP server: " + err.Error())
	}
}

// warnOAuthLoginConfig 在启动时把 OAuth 登录的配置缺口喊出来。
//
// 两个缺口都会让 GitHub / Google 登录静默不可用，而且都不是代码能自己
// 兜住的：
//
//   - OAUTH_LOGIN_SECRET 未配置：/api/{github,google}/login 会一律拒绝
//     （fail closed）。这道密钥是后端唯一能判断「登录断言是否来自我们自己
//     的前端」的手段，没有它任何人拿着公开可查的 github_id 就能接管账号。
//   - {GitHub,Google}OAuthEnabled 关闭：对应的登录入口直接返回失败。
//     GitHubOAuthEnabled 默认是 false，而设置页没有这个开关的输入框，
//     所以新部署必须显式 PUT /api/option/ 打开，否则 GitHub 登录一上线就全挂。
func warnOAuthLoginConfig() {
	oauthInUse := config.GitHubOAuthEnabled || config.GoogleOAuthEnabled
	if oauthInUse && config.OAuthLoginSecret == "" {
		logger.SysError("OAUTH_LOGIN_SECRET is not set: GitHub / Google login will be rejected. " +
			"Set the same secret on this service and on the frontend (env OAUTH_LOGIN_SECRET).")
	}
	if !config.GitHubOAuthEnabled {
		logger.SysLog("GitHub login is disabled (GitHubOAuthEnabled=false); " +
			"enable it via PUT /api/option/ if you intend to offer it")
	}
	if !config.GoogleOAuthEnabled {
		logger.SysLog("Google login is disabled (GoogleOAuthEnabled=false); " +
			"enable it via PUT /api/option/ if you intend to offer it")
	}
}
