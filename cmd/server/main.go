package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"

	"noder"
	"noder/internal/config"
	"noder/internal/db"
	"noder/internal/handler"
	"noder/internal/logger"
	"noder/internal/model"

	qenv "github.com/qualvey/pkg/env"
)

var Version = "dev"

func main() {
	// 配置先行：env.Load 自动读 ./.env + .env.local + 系统环境变量，
	// 生产必填缺失/类型错误在此以 ValidationErrors 返回，启动期直接 fail-fast。
	if err := config.Load(""); err != nil {
		if _, ok := err.(qenv.ValidationErrors); ok {
			panic(err)
		}
		panic(err)
	}
	logger.Init(config.Cfg.AppEnv, config.Cfg.LogLevel, config.Cfg.LogFormat)

	// 初始化数据库及迁移
	_, err := db.InitDB()
	if err != nil {
		logger.Error("Failed to initialize database", "err", err)
		os.Exit(1)
	}

	// 瘦包上线：清理全部存量 zip 分发包（记录 + 磁盘文件），幂等。
	// 用户 ZIP 唯一出口是 /dl/sing-pack；远程拉取的新 zip 仅作普通文件代理。
	if purged, freed, perr := handler.PurgeDeprecatedZips(context.Background()); perr != nil {
		logger.Warn("Failed to purge deprecated zip packs", "err", perr)
	} else if purged > 0 {
		logger.Info("Purged deprecated zip packs", "count", purged, "freed_bytes", freed)
	}

	r := chi.NewRouter()

	// 基础中间件
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(logger.HTTPMiddleware)
	r.Use(middleware.Recoverer)

	// CORS 跨域配置
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   []string{"*"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token", "X-Admin-Token", "X-Service-Token"},
		ExposedHeaders:   []string{"Link", "Content-Disposition"},
		AllowCredentials: true,
		MaxAge:           300,
	}))

	// 注册业务 API 路由
	handler.RegisterAuthRoutes(r)
	handler.RegisterNodeRoutes(r)
	handler.RegisterUserRoutes(r)
	handler.RegisterDomainRoutes(r)
	handler.RegisterTemplateRoutes(r)
	handler.RegisterSettingsRoutes(r)
	handler.RegisterFileRoutes(r)
	handler.RegisterDownloadRoutes(r)
	handler.RegisterSingboxReleaseRoutes(r)
	handler.RegisterXrayReleaseRoutes(r)
	handler.RegisterSubscriptionRoutes(r)
	handler.RegisterServiceRoutes(r)
	handler.RegisterServiceAdminRoutes(r)
	handler.RegisterAgentRoutes(r)
	handler.RegisterAgentAdminRoutes(r)
	handler.RegisterServiceReleaseLogRoutes(r)
	handler.RegisterServiceRequestLogRoutes(r)
	handler.RegisterRequestLogRoutes(r)
	handler.RegisterWebhookEventRoutes(r)
	handler.RegisterClientRoutes(r)

	// 挂载 SPA 前端静态资源
	mountSPA(r)

	port := fmt.Sprintf("%d", config.Cfg.Port)

	driver := "SQLite (modernc)"
	dsn := config.DBPath
	if config.DatabaseURL != "" {
		driver = "PostgreSQL"
		dsn = "postgresql://***"
	}

	envName := config.Cfg.AppEnv
	if envName == "" {
		envName = "development"
	}

	// P0: 启动期积压盘点（失败不阻断启动，查不到= -1/空，看板自动隐藏）。
	bootPending, bootOldestAge, bootWHPending, bootWHRetry, bootWHFailed,
		bootWHURLSet, bootWHSecretSet, bootStaleAgents := collectBootBacklog()

	logger.PrintBootSummary(logger.BootInfo{
		Version:     Version,
		Environment: envName,
		GoVersion:   runtime.Version(),
		PID:         os.Getpid(),
		Port:        port,
		DataDir:     config.BaseDir,
		DBDriver:    driver,
		DBDSN:       dsn,
		MallSecret:  config.MallServiceSecret,
		JWTSecret:   config.AdminSecretToken,
		Routers: []string{
			"Auth", "Node", "User", "Domain", "Template", "Settings",
			"File", "Download", "Subscription", "Service", "AgentV1", "AgentAdmin", "ClientV1", "SPA",
		},
		PendingActivations: bootPending,
		OldestPendingAge:   bootOldestAge,
		WebhookPending:     bootWHPending,
		WebhookRetry:       bootWHRetry,
		WebhookFailed:      bootWHFailed,
		MallWebhookSet:     bootWHURLSet,
		WebhookSecretSet:   bootWHSecretSet,
		StaleAgents:        bootStaleAgents,
	})
	// P0 落盘一条结构化日志，JSON 模式下也能被采集到（看板只打终端）。
	logger.Info("boot backlog",
		"pending_activations", bootPending, "oldest_pending_age", bootOldestAge,
		"webhook_pending", bootWHPending, "webhook_retry", bootWHRetry, "webhook_failed", bootWHFailed,
		"mall_webhook_set", bootWHURLSet, "webhook_secret_set", bootWHSecretSet,
		"stale_agents", bootStaleAgents)

	server := &http.Server{
		Addr:    ":" + port,
		Handler: r,
	}

	// 优雅停机监听
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	go handler.StartTrafficCycleWorker(context.Background())

	go handler.StartWebhookWorker(context.Background())

	go handler.StartServiceRequestLogJanitor(context.Background())

	go handler.StartDispatchWatchdog(context.Background())

	go func() {
		logger.Info("HTTP server started listening", "addr", "http://0.0.0.0:"+port, "version", Version)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("Server listen error", "err", err)
			os.Exit(1)
		}
	}()

	<-stop
	logger.Info("Shutting down server gracefully...")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := server.Shutdown(ctx); err != nil {
		logger.Error("Server forced to shutdown", "err", err)
	}

	logger.Info("Server exited successfully")
}

// collectBootBacklog 启动期积压盘点：pending 订阅、外发箱各状态计数、webhook 配置、stale agent。
// 任何一步失败返回 -1/零值且不阻断启动。
func collectBootBacklog() (pending int, oldestAge string, whPending, whRetry, whFailed int, urlSet, secretSet bool, staleAgents int) {
	pending, whPending, whRetry, whFailed, staleAgents = -1, -1, -1, -1, -1
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if db.DB == nil {
		return pending, oldestAge, whPending, whRetry, whFailed, urlSet, secretSet, staleAgents
	}
	if n, err := db.DB.NewSelect().Model((*model.AccessGrant)(nil)).
		Where("status = ?", model.AccessGrantStatusPendingActivation).Count(ctx); err == nil {
		pending = n
		var oldest model.AccessGrant
		if err := db.DB.NewSelect().Model(&oldest).
			Where("status = ?", model.AccessGrantStatusPendingActivation).
			Order("created_at ASC").Limit(1).Scan(ctx); err == nil {
			oldestAge = time.Since(oldest.CreatedAt.UTC()).Round(time.Minute).String()
		}
	}
	if n, err := db.DB.NewSelect().Model((*model.WebhookEvent)(nil)).
		Where("status = ?", "pending").Count(ctx); err == nil {
		whPending = n
	}
	if n, err := db.DB.NewSelect().Model((*model.WebhookEvent)(nil)).
		Where("status = ?", "retry").Count(ctx); err == nil {
		whRetry = n
	}
	if n, err := db.DB.NewSelect().Model((*model.WebhookEvent)(nil)).
		Where("status = ?", "failed").Count(ctx); err == nil {
		whFailed = n
	}
	var s model.AppSetting
	if err := db.DB.NewSelect().Model(&s).Where("key = ?", "mall_webhook_url").Scan(ctx); err == nil && strings.TrimSpace(s.Value) != "" {
		urlSet = true
	} else if strings.TrimSpace(config.Cfg.MallWebhookURL) != "" {
		urlSet = true
	}
	if err := db.DB.NewSelect().Model(&s).Where("key = ?", "noder_webhook_secret").Scan(ctx); err == nil && strings.TrimSpace(s.Value) != "" {
		secretSet = true
	} else if strings.TrimSpace(config.Cfg.NoderWebhookSecret) != "" {
		secretSet = true
	}
	cutoff := time.Now().UTC().Add(-90 * time.Second)
	if n, err := db.DB.NewSelect().TableExpr("endpoint_agent_bindings AS b").
		Join("JOIN agent_nodes AS a ON a.id = b.agent_node_id").
		Where("b.status = ?", "active").
		Where("a.last_heartbeat_at IS NULL OR a.last_heartbeat_at < ?", cutoff).
		Count(ctx); err == nil {
		staleAgents = n
	}
	return pending, oldestAge, whPending, whRetry, whFailed, urlSet, secretSet, staleAgents
}

func mountSPA(r *chi.Mux) {
	subFS, err := fs.Sub(noder.StaticFS, "static")
	if err != nil {
		logger.Warn("Failed to load embedded static fs", "err", err)
		return
	}

	fileServer := http.FileServer(http.FS(subFS))

	// 处理所有其它路由回退到 SPA index.html
	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		path := req.URL.Path

		// 如果是 API 或下载/订阅前缀且 404，返回标准 JSON 404
		if strings.HasPrefix(path, "/api") || strings.HasPrefix(path, "/dl") ||
			path == "/sub" || strings.HasPrefix(path, "/sub/") || path == "/node" || path == "/mihomo" || path == "/xray" {
			handler.RespondError(w, http.StatusNotFound, fmt.Sprintf("Path '%s' not found", path))
			return
		}

		cleanPath := strings.TrimPrefix(path, "/")
		if cleanPath != "" {
			if f, err := subFS.Open(cleanPath); err == nil {
				_ = f.Close()
				fileServer.ServeHTTP(w, req)
				return
			}
		}

		// 资产/文件类请求未命中真实文件时返回 404，绝不回 index.html：
		// 否则错误路径下的 .js/.css 会拿到 200 text/html，浏览器报 MIME
		// 错误白屏且错误被掩盖（二级路由相对路径事故的放大器）。
		if strings.HasPrefix(path, "/assets/") || strings.HasPrefix(path, "/static/") || hasFileExtension(cleanPath) {
			handler.RespondError(w, http.StatusNotFound, fmt.Sprintf("Path '%s' not found", path))
			return
		}

		// Fallback index.html
		req.URL.Path = "/"
		fileServer.ServeHTTP(w, req)
	})
}

// hasFileExtension 判断路径末段是否带文件扩展名（.js/.css/.png 等）。
func hasFileExtension(p string) bool {
	base := p[strings.LastIndex(p, "/")+1:]
	return strings.Contains(base, ".")
}
