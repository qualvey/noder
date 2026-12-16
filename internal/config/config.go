package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	qenv "github.com/qualvey/pkg/env"
)

// Base 通用运行环境配置，可被其他服务复用（匿名嵌套演示 env 递归解析）。
type Base struct {
	AppEnv    string `env:"APP_ENV,ENV" default:"development"`
	LogLevel  string `env:"LOG_LEVEL" default:"INFO"`
	LogFormat string `env:"LOG_FORMAT" default:""`
	LogSource bool   `env:"LOG_SOURCE" default:"false"`
}

// Config 声明式服务配置：struct + Tag 自动完成 .env/系统环境变量/类型转换/生产校验。
// 优先级：系统环境变量 > .env > default > 零值（WithOverrideSystem(true) 可反转前两项）。
type Config struct {
	Base

	Port int    `env:"PORT,NODER_PORT" default:"8000"`
	Host string `env:"HOST" default:"0.0.0.0"`

	DataDir string `env:"DATA_DIR,BASE_DIR" default:""`
	DBPath  string `env:"DB_PATH" default:""`
	// 兼容历史 POSTGRES_* 命名：DATABASE_URL 为主，POSTGRES_URL 兜底。
	DatabaseURL string `env:"DATABASE_URL,POSTGRES_URL" default:""`
	FilesDir    string `env:"FILES_DIR" default:""`

	// 生产必填：开发环境缺失时回落到历史硬编码默认值，生产环境直接返回 ValidationErrors。
	AdminSecretToken string `env:"ADMIN_SECRET_TOKEN" required:"prod"`
	// 兼容历史 SERVICE_SECRET_TOKEN 命名。
	MallServiceSecret string `env:"MALL_SERVICE_SECRET,SERVICE_SECRET_TOKEN" required:"prod"`
	// 为空时回落到 AdminSecretToken（单二进制部署免配置）。
	ClientJWTSecret string `env:"CLIENT_JWT_SECRET" default:""`
	// Mall 回调投递：环境变量做默认值，DB app_settings 同名 key 可覆盖。
	MallWebhookURL       string `env:"MALL_WEBHOOK_URL" default:""`
	NoderWebhookSecret   string `env:"NODER_WEBHOOK_SECRET" default:""`
	AdminAlertWebhookURL string `env:"ADMIN_ALERT_WEBHOOK_URL" default:""`
	// 单 endpoint 是否允许多 agent 绑定（共享入口 HA）。默认 false：一机一入口。
	EndpointAllowMultiAgent bool `env:"ENDPOINT_ALLOW_MULTI_AGENT" default:"false"`
	// xray-agent 安装包发布信息。URL 与 SHA256 按架构分别配置，避免脚本
	// 在没有完整制品校验信息时静默安装未知二进制。
	AgentPublicBaseURL      string `env:"NODER_PUBLIC_BASE_URL" default:""`
	AgentReleaseBaseURL     string `env:"AGENT_RELEASE_BASE_URL" default:""`
	AgentReleaseVersion     string `env:"AGENT_RELEASE_VERSION" default:""`
	AgentReleaseURLAMD64    string `env:"AGENT_RELEASE_URL_AMD64" default:""`
	AgentReleaseURLARM64    string `env:"AGENT_RELEASE_URL_ARM64" default:""`
	AgentReleaseSHA256AMD64 string `env:"AGENT_RELEASE_SHA256_AMD64" default:""`
	AgentReleaseSHA256ARM64 string `env:"AGENT_RELEASE_SHA256_ARM64" default:""`
	AgentSyncIntervalSec    int    `env:"AGENT_SYNC_INTERVAL_SEC" default:"15"`
}

var (
	// Cfg 本次启动经 env.Load 解析后的完整配置。
	Cfg Config

	BaseDir                 string
	DBPath                  string
	DatabaseURL             string
	SingBoxTemplatePath     string
	XrayTemplatePath        string
	MihomoTemplatePath      string
	StaticDir               string
	FilesDir                string
	AdminSecretToken        string
	MallServiceSecret       string
	MallWebhookURL          string
	NoderWebhookSecret      string
	AdminAlertWebhookURL    string
	EndpointAllowMultiAgent bool
	AgentPublicBaseURL      string
	AgentReleaseBaseURL     string
	AgentReleaseVersion     string
	AgentReleaseURLAMD64    string
	AgentReleaseURLARM64    string
	AgentReleaseSHA256AMD64 string
	AgentReleaseSHA256ARM64 string
	AgentSyncIntervalSec    int
	// ClientAPI* are build-time overridable (ldflags) for the private
	// Windows GUI (docs/client-api-v1.md §8). The server itself only needs
	// ClientJWTSecret to sign access tokens.
	ClientAPIBaseURL    string = "https://api.example.com"
	ClientVersion       string = "dev"
	ClientJWTSecret     string
	AllowedProtocols          = map[string]bool{"tuic": true, "vless": true, "anytls": true, "socks5": true}
	AllowedOverrideKeys       = map[string]bool{"route": true, "dns": true}
	AllowedFileTypes          = map[string]bool{"apk": true, "zip": true, "text": true}
	MaxFileSize         int64 = 100 * 1024 * 1024 // 100MB
	RemoteCacheTTL      int64 = 86400             // 1 天 (秒)
)

// IsProd 是否生产环境（判据与 env 包一致：APP_ENV/ENV/PRODUCTION/MALL_PRODUCTION/MALL_PROD）。
func IsProd() bool { return qenv.IsProd() }

// Load 读取 .env + 系统环境变量并同步全部包级变量，返回 ValidationErrors 供启动期 fail-fast。
// baseDir 显式传入时优先级最高（测试常用 t.TempDir())，为空时按 DATA_DIR/BASE_DIR/cwd 推导。
func Load(baseDir string, opts ...qenv.Option) error {
	if len(opts) == 0 {
		opts = []qenv.Option{qenv.WithEnvFiles(".env", ".env.local")}
	}
	var cfg Config
	if err := qenv.Load(&cfg, opts...); err != nil {
		return err
	}
	Cfg = cfg
	syncGlobals(baseDir)
	return nil
}

// Init 历史兼容入口：保持无返回值签名（大量测试直接调用），加载失败时仅回落默认值。
// 服务启动 main 路径请改用 Load 并对返回的 ValidationErrors 做 panic fail-fast。
func Init(baseDir string) {
	if err := Load(baseDir); err != nil {
		// 开发/测试环境仅提示；生产环境 main.go 会走 Load 分支直接 panic，
		// 走到这里说明是测试或非 main 调用，保持历史行为不中断进程。
		fmt.Fprintln(os.Stderr, "config: "+err.Error())
		syncDevFallbacks()
	}
}

func syncGlobals(baseDir string) {
	if baseDir == "" {
		baseDir = Cfg.DataDir
	}
	if baseDir == "" {
		if cwd, err := os.Getwd(); err == nil {
			baseDir = cwd
		} else {
			baseDir = "."
		}
	}
	BaseDir = baseDir

	DBPath = Cfg.DBPath
	if DBPath == "" {
		DBPath = filepath.Join(BaseDir, "data.db")
	}
	DatabaseURL = Cfg.DatabaseURL

	SingBoxTemplatePath = filepath.Join(BaseDir, "templates", "sing-box.json")
	XrayTemplatePath = filepath.Join(BaseDir, "templates", "xray.json")
	MihomoTemplatePath = filepath.Join(BaseDir, "templates", "mihomo.yml")
	StaticDir = filepath.Join(BaseDir, "static")
	FilesDir = Cfg.FilesDir
	if FilesDir == "" {
		FilesDir = filepath.Join(BaseDir, "data", "files")
	}

	AdminSecretToken = Cfg.AdminSecretToken
	MallServiceSecret = Cfg.MallServiceSecret
	ClientJWTSecret = Cfg.ClientJWTSecret
	MallWebhookURL = Cfg.MallWebhookURL
	NoderWebhookSecret = Cfg.NoderWebhookSecret
	AdminAlertWebhookURL = Cfg.AdminAlertWebhookURL
	EndpointAllowMultiAgent = Cfg.EndpointAllowMultiAgent
	AgentPublicBaseURL = Cfg.AgentPublicBaseURL
	AgentReleaseBaseURL = Cfg.AgentReleaseBaseURL
	AgentReleaseVersion = Cfg.AgentReleaseVersion
	AgentReleaseURLAMD64 = Cfg.AgentReleaseURLAMD64
	AgentReleaseURLARM64 = Cfg.AgentReleaseURLARM64
	AgentReleaseSHA256AMD64 = Cfg.AgentReleaseSHA256AMD64
	AgentReleaseSHA256ARM64 = Cfg.AgentReleaseSHA256ARM64
	AgentSyncIntervalSec = Cfg.AgentSyncIntervalSec
	if AgentSyncIntervalSec <= 0 {
		AgentSyncIntervalSec = 15
	}

	syncDevFallbacks()

	// ClientJWTSecret 为空时回落到 AdminToken，保证单二进制部署可用。
	if ClientJWTSecret == "" {
		ClientJWTSecret = AdminSecretToken
	}
}

// HasExplicitAdminToken 返回是否通过环境变量或 .env 显式配置了 ADMIN_SECRET_TOKEN。
func HasExplicitAdminToken() bool {
	return strings.TrimSpace(Cfg.AdminSecretToken) != ""
}

// syncDevFallbacks 非生产环境保持历史硬编码默认值，避免老部署/单测因缺变量启动失败。
func syncDevFallbacks() {
	if IsProd() {
		return
	}
	if AdminSecretToken == "" {
		AdminSecretToken = "admin-secret"
	}
	if MallServiceSecret == "" {
		MallServiceSecret = "service-secret"
	}
}

func init() {
	Init("")
}
