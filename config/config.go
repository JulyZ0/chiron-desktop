package config

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	AppSecret string

	Port         string
	BindHost     string
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration

	PostgresDSN      string
	PostgresMaxConn  int
	PostgresMinConn  int
	PostgresReadDSNs []string

	RedisMode          string
	RedisAddr          string
	RedisPassword      string
	RedisDB            int
	RedisAddrs         []string
	RedisMasterName    string
	RedisSentinelAddrs []string
	RedisPoolSize      int

	DegradedMode bool

	AllowSchemaDrift bool

	LocalBootstrap bool

	JWTSecret     string
	JWTExpiration time.Duration
	InternalToken string

	DisableRegistration    bool
	DisableRegistrationEnv bool

	DeployMode string

	ServiceMode bool

	EmailBloomEnabled  bool
	EmailBloomCapacity uint64
	EmailBloomFPRate   float64

	NotificationRetentionDays int

	CookieSecure bool

	CORSOrigins string

	ProjectsRoot string

	StorageBackend string
	StorageRoot    string
	S3Endpoint     string
	S3Bucket       string
	S3AccessKey    string
	S3SecretKey    string
	S3UseSSL       bool

	RateLimitRPM       int
	RateLimitFailClose bool
	RateLimitGlobal    int

	TrustedProxyCIDRs []string

	MetricsToken string

	LogLevel string

	PublicBaseURL         string
	FrontendURL           string
	WebRoot               string
	AlipayAppID           string
	AlipayPrivateKey      string
	AlipayPublicKey       string
	AlipayGateway         string
	WechatMchID           string
	WechatAppID           string
	WechatAPIv3Key        string
	WechatMchCertSerialNo string
	WechatMchPrivateKey   string

	AgentDefaultMaxTurns       int
	AgentMaxOutputTokens       int
	AgentMaxConcurrency        int
	AgentMaxConcurrencyPerUser int
	AgentSubmitTimeout         time.Duration
	AgentGoalTimeout           time.Duration

	PythonEngineAddress string
	PythonEngineTimeout time.Duration

	PayPalClientID string
	PayPalSecret   string
	PayPalSandbox  bool

	PluginsConfigPath string
	PluginDataDir     string

	MarketRemoteEnabled    bool
	MarketCatalogSources   []string
	MarketAllowUserSources bool
	MarketAllowRemoteMCP   bool
	MarketMaxSources       int
	MarketCatalogTTL       time.Duration
	MarketFetchTimeout     time.Duration
	MarketTrustedKeys      map[string]string

	DataDir string
}

func Load() (*Config, error) {
	cfg := loadConfig()

	if cfg.DeployMode != DeployModeDesktop && cfg.DeployMode != DeployModeTeam {
		return nil, fmt.Errorf("CHIRON_DEPLOY_MODE must be %q or %q, got %q",
			DeployModeDesktop, DeployModeTeam, cfg.DeployMode)
	}

	if !cfg.ValidateAppSecret() {
		return nil, errors.New("APP_SECRET environment variable must be set to a strong, unique value (32+ chars)")
	}

	if cfg.JWTSecret == "" {
		cfg.JWTSecret = deriveSubsecret(cfg.AppSecret, "chiron-jwt")
	}
	if cfg.InternalToken == "" {
		cfg.InternalToken = deriveSubsecret(cfg.AppSecret, "chiron-internal")
	}

	if !ValidateJWTSecret(cfg.JWTSecret) {
		return nil, errors.New("JWT_SECRET (or its source APP_SECRET) must be set to a strong, unique value")
	}

	return cfg, nil
}

func LoadAllowUnconfigured() *Config {
	cfg := loadConfig()

	if cfg.JWTSecret == "" {
		cfg.JWTSecret = deriveSubsecret(cfg.AppSecret, "chiron-jwt")
	}
	if cfg.InternalToken == "" {
		cfg.InternalToken = deriveSubsecret(cfg.AppSecret, "chiron-internal")
	}
	return cfg
}

func loadConfig() *Config {
	loadDotEnv()
	loadConfigFile()
	cfg := &Config{
		AppSecret:                 getSecret("APP_SECRET", ""),
		Port:                      getEnv("PORT", "8080"),
		BindHost:                  getEnv("BIND_HOST", ""),
		ReadTimeout:               getDuration("READ_TIMEOUT", 10*time.Second),
		WriteTimeout:              getDuration("WRITE_TIMEOUT", 60*time.Second),
		IdleTimeout:               getDuration("IDLE_TIMEOUT", 120*time.Second),
		PostgresDSN:               getEnv("POSTGRES_DSN", ""),
		PostgresMaxConn:           getIntAliases(20, "POSTGRES_MAX_CONN", "POSTGRES_MAX_CONNS"),
		PostgresMinConn:           getInt("POSTGRES_MIN_CONN", 2),
		PostgresReadDSNs:          getStringSlice("POSTGRES_READ_DSNS", []string{}),
		RedisMode:                 getEnv("REDIS_MODE", "single"),
		RedisAddr:                 getEnv("REDIS_ADDR", "localhost:6379"),
		RedisPassword:             getEnv("REDIS_PASSWORD", ""),
		RedisDB:                   getInt("REDIS_DB", 0),
		RedisAddrs:                getStringSlice("REDIS_ADDRS", []string{}),
		RedisMasterName:           getEnv("REDIS_MASTER_NAME", ""),
		RedisSentinelAddrs:        getStringSlice("REDIS_SENTINEL_ADDRS", []string{}),
		RedisPoolSize:             getInt("REDIS_POOL_SIZE", 100),
		JWTSecret:                 getSecret("JWT_SECRET", ""),
		JWTExpiration:             getDuration("JWT_EXPIRATION", 24*time.Hour),
		InternalToken:             getSecret("INTERNAL_TOKEN", ""),
		DisableRegistration:       isTruthy(getEnv("DISABLE_REGISTRATION", "")),
		DisableRegistrationEnv:    isTruthy(getEnv("DISABLE_REGISTRATION", "")),
		DeployMode:                normalizeDeployMode(getEnv("CHIRON_DEPLOY_MODE", "")),
		ServiceMode:               isTruthy(getEnv("CHIRON_SERVICE_MODE", "")),
		EmailBloomEnabled:         isTruthy(getEnv("EMAIL_BLOOM_FILTER_ENABLED", "true")),
		EmailBloomCapacity:        uint64(getInt("EMAIL_BLOOM_CAPACITY", 100000)),
		NotificationRetentionDays: getInt("NOTIFICATION_RETENTION_DAYS", 90),
		EmailBloomFPRate:          getFloat("EMAIL_BLOOM_FP_RATE", 0.001),
		CookieSecure:              cookieSecure(),
		CORSOrigins:               getEnv("CORS_ORIGINS", ""),
		ProjectsRoot:              getEnv("PROJECTS_ROOT", ""),
		StorageBackend:            getEnv("STORAGE_BACKEND", "local"),
		StorageRoot:               getEnv("STORAGE_ROOT", filepath.Join(GetDefaultDataDir(), "workspace")),
		S3Endpoint:                getEnv("S3_ENDPOINT", ""),
		S3Bucket:                  getEnv("S3_BUCKET", "chiron"),
		S3AccessKey:               getSecret("S3_ACCESS_KEY", ""),
		S3SecretKey:               getSecret("S3_SECRET_KEY", ""),
		S3UseSSL:                  isTruthy(getEnv("S3_USE_SSL", "")),
		RateLimitRPM:              getInt("RATE_LIMIT_RPM", 100),
		RateLimitFailClose:        isTruthy(getEnv("RATE_LIMIT_FAIL_CLOSE", "")),
		RateLimitGlobal:           getInt("RATE_LIMIT_GLOBAL", 10000),
		TrustedProxyCIDRs:         getStringSlice("TRUSTED_PROXY_CIDRS", []string{}),
		MetricsToken:              getSecret("METRICS_TOKEN", ""),
		DegradedMode:              isTruthy(getEnv("DEGRADED_MODE", "")),
		AllowSchemaDrift:          isTruthy(getEnv("ALLOW_SCHEMA_DRIFT", "")),
		LocalBootstrap:            isTruthy(getEnv("LOCAL_BOOTSTRAP", "")),
		LogLevel:                  getEnv("LOG_LEVEL", "info"),

		PublicBaseURL:              getEnv("PUBLIC_BASE_URL", ""),
		FrontendURL:                getEnv("FRONTEND_URL", ""),
		WebRoot:                    getEnv("CHIRON_WEB_ROOT", ""),
		AlipayAppID:                getEnv("ALIPAY_APP_ID", ""),
		AlipayPrivateKey:           getEnv("ALIPAY_PRIVATE_KEY", ""),
		AlipayPublicKey:            getEnv("ALIPAY_PUBLIC_KEY", ""),
		AlipayGateway:              getEnv("ALIPAY_GATEWAY", ""),
		WechatMchID:                getEnv("WXPAY_MCH_ID", ""),
		WechatAppID:                getEnv("WXPAY_APP_ID", ""),
		WechatAPIv3Key:             getEnv("WXPAY_API_V3_KEY", ""),
		WechatMchCertSerialNo:      getEnv("WXPAY_MCH_CERT_SERIAL_NO", ""),
		WechatMchPrivateKey:        getEnv("WXPAY_MCH_PRIVATE_KEY", ""),
		AgentDefaultMaxTurns:       getInt("AGENT_DEFAULT_MAX_TURNS", 40),
		AgentMaxOutputTokens:       getInt("AGENT_MAX_OUTPUT_TOKENS", 8192),
		AgentMaxConcurrency:        getInt("AGENT_MAX_CONCURRENCY", 20),
		AgentMaxConcurrencyPerUser: getInt("AGENT_MAX_CONCURRENCY_PER_USER", 2),
		AgentSubmitTimeout:         getDuration("AGENT_SUBMIT_TIMEOUT", 5*time.Minute),
		AgentGoalTimeout:           getDuration("AGENT_GOAL_TIMEOUT", 24*time.Hour),

		PythonEngineAddress: getEnv("PYTHON_ENGINE_ADDRESS", "localhost:8000"),
		PythonEngineTimeout: getDuration("PYTHON_ENGINE_TIMEOUT", 5*time.Minute),

		PayPalClientID: getEnv("PAYPAL_CLIENT_ID", ""),
		PayPalSecret:   getEnv("PAYPAL_SECRET", ""),
		PayPalSandbox:  isTruthy(getEnv("PAYPAL_SANDBOX", "")),

		PluginsConfigPath:      getEnv("PLUGINS_CONFIG_PATH", filepath.Join(GetDefaultDataDir(), "config", "plugins.json")),
		PluginDataDir:          getEnv("PLUGIN_DATA_DIR", filepath.Join(GetDefaultDataDir(), "plugins")),
		MarketRemoteEnabled:    isTruthy(getEnv("MARKET_REMOTE_ENABLED", "")),
		MarketCatalogSources:   getStringSlice("MARKET_CATALOG_SOURCES", []string{}),
		MarketAllowUserSources: isTruthy(getEnv("MARKET_ALLOW_USER_SOURCES", "")),
		MarketAllowRemoteMCP:   isTruthy(getEnv("MARKET_ALLOW_REMOTE_MCP", "")),
		MarketMaxSources:       getInt("MARKET_MAX_SOURCES", 20),
		MarketCatalogTTL:       getDuration("MARKET_CATALOG_TTL", 5*time.Minute),
		MarketFetchTimeout:     getDuration("MARKET_FETCH_TIMEOUT", 8*time.Second),
		MarketTrustedKeys:      getStringMap("MARKET_TRUSTED_KEYS"),
		DataDir:                getEnv("CHIRON_DATA_DIR", GetDefaultDataDir()),
	}

	if cfg.DeployMode == DeployModeTeam {
		cfg.DisableRegistration = true
	}

	return cfg
}

const (
	DeployModeDesktop = "desktop"
	DeployModeTeam    = "team"
)

func normalizeDeployMode(raw string) string {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		return DeployModeDesktop
	}
	return mode
}

func (c *Config) IsTeamMode() bool {
	return c != nil && (c.DeployMode == DeployModeTeam || c.ServiceMode)
}

func GetDefaultDataDir() string {
	if v := os.Getenv("CHIRON_DATA_DIR"); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err == nil {
		return filepath.Join(home, ".chiron")
	}
	return "data"
}

func (c *Config) ValidateAppSecret() bool {
	return ValidateJWTSecret(c.AppSecret)
}

func deriveSubsecret(secret, domain string) string {
	if secret == "" {
		return ""
	}
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(domain))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func ValidateJWTSecret(secret string) bool {
	if secret == "" {
		return false
	}
	weakSecrets := []string{
		"dev-secret-change-in-production",
		"dev-secret-change-in-production-12345678",
		"secret",
		"test-secret",
		"change-me",
		"changeme",
		"change-me-to-32-plus-random-chars",
	}
	for _, ws := range weakSecrets {
		if secret == ws {
			return false
		}
	}
	if len(secret) < 32 {
		return false
	}
	return true
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getSecret(key, fallback string) string {
	if p := os.Getenv(key + "_FILE"); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			if v := strings.TrimSpace(string(b)); v != "" {
				return v
			}
		}
	}
	return getEnv(key, fallback)
}

func getInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if i, err := strconv.Atoi(v); err == nil {
			return i
		}
	}
	return fallback
}

func getFloat(key string, fallback float64) float64 {
	if v := os.Getenv(key); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return fallback
}

func getDuration(key string, fallback time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return fallback
}

func getStringSlice(key string, fallback []string) []string {
	if v := os.Getenv(key); v != "" {
		parts := strings.Split(v, ",")
		result := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p != "" {
				result = append(result, p)
			}
		}
		if len(result) > 0 {
			return result
		}
	}
	return fallback
}

func getStringMap(key string) map[string]string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	out := make(map[string]string, 4)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k == "" || v == "" {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isTruthy(s string) bool {
	switch s {
	case "true", "1", "yes", "on", "TRUE", "YES", "ON":
		return true
	}
	return false
}

func (c *Config) ListenAddr() string {
	host := strings.TrimSpace(c.BindHost)
	if host == "" {
		return ":" + c.Port
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return host + ":" + c.Port
}

func cookieSecure() bool {
	if v := strings.TrimSpace(getEnv("COOKIE_SECURE", "")); v != "" {
		return isTruthy(v)
	}
	return strings.HasPrefix(
		strings.ToLower(strings.TrimSpace(getEnv("PUBLIC_BASE_URL", ""))), "https://")
}

func findFileUpward(name string) string {
	dir, _ := os.Getwd()
	for {
		candidate := filepath.Join(dir, name)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return name
}

func loadDotEnv() {
	path := findFileUpward(".env")
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if os.Getenv(key) == "" {
			os.Setenv(key, val)
		}
	}
}
