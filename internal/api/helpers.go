package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// 创建智能体时的默认配置。
//
// **与 `agent` 包的同名常量值不同，且这是对的**：
//
//	api:DefaultMaxOutputTokens   = 8192  ← 创建时写入的默认值
//	agent:DefaultMaxOutputTokens = 0     ← 窗口元数据查不到时的哨兵
//
// 8192 是一个**实际可用的输出上限**，会被写进 agent 的配置。
// 而 agent 包那个 0 表示「不限制，让 provider 自己决定」——那是一个
// 哨兵值，不是配置。
//
// 两个值在数据流上是有序的：api 先用 8192 建配置，agent 层只有在
// 配置缺失时才用 0。把任一处改成另一处的值都会破坏这个语义。
const (
	DefaultAgentTimeout    = 300 * time.Second
	DefaultMaxTurns        = 40
	DefaultMaxOutputTokens = 8192
)

func nullableStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func intVal(m map[string]interface{}, key string, fallback int) int {
	if v, ok := m[key]; ok {
		if f, ok := v.(float64); ok {
			return int(f)
		}
	}
	return fallback
}

func newUUID() string {
	return uuid.New().String()
}

func signHMACSHA256(body []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func bytesReader(b []byte) io.Reader {
	return bytes.NewReader(b)
}

var httpClient = &http.Client{
	Timeout: 10 * time.Second,
	Transport: &http.Transport{
		MaxIdleConns:       100,
		IdleConnTimeout:    90 * time.Second,
		DisableCompression: false,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func contextWithTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}
