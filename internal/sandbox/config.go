package sandbox

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// Config 是从环境变量读出的服务配置。
//
// 变量名与 `sandbox-service/service.py` 一致（INTERNAL_TOKEN /
// SANDBOX_MAX_INFLIGHT / SANDBOX_QUEUE_TIMEOUT_SECONDS），
// 这样从 Python 版切到 Go 版时部署脚本不用改。
type Config struct {
	Addr         string
	Token        string
	MaxInflight  int
	QueueTimeout time.Duration
}

// ConfigFromEnv 读环境变量并落默认值。
func ConfigFromEnv() Config {
	return Config{
		Addr:         envOr("SANDBOX_LISTEN", "127.0.0.1:8765"),
		Token:        strings.TrimSpace(os.Getenv("INTERNAL_TOKEN")),
		MaxInflight:  envInt("SANDBOX_MAX_INFLIGHT", 8),
		QueueTimeout: time.Duration(envFloat("SANDBOX_QUEUE_TIMEOUT_SECONDS", 30)) * time.Second,
	}
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func envInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func envFloat(key string, fallback float64) float64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}
