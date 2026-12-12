package engine

// 本包只保留两类东西：
//
//   - 运行归属（affinity）：跨实例的 run / subagent 归属查询，仍然有用；
//   - UpstreamClient：历史上指向 Python 引擎的 HTTP 客户端占位。
//
// Python 引擎已经从仓库与安装包中彻底移除，UpstreamClient **不会被实例化**。
// 保留它只是为了让 api 层已有的 nil 分支编译通过——所有依赖上游能力的路由
// 在请求期判空，返回 503 engine_not_configured。任何调用到这些方法的代码
// 都会立刻拿到 ErrEngineRemoved，不存在网络请求，也不存在 Python 进程。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// ErrEngineRemoved 表示该能力此前的上游实现（Python 引擎）已被移除。
var ErrEngineRemoved = errors.New("python engine removed: capability must run in Go")

// RequestOption 保留原有调用形态；占位客户端不会使用它。
type RequestOption func(*requestOptions)

type requestOptions struct {
	timeout  time.Duration
	retry    bool
	cooldown bool
}

// WithRequestTimeout 设置单次请求超时。
func WithRequestTimeout(d time.Duration) RequestOption {
	return func(o *requestOptions) { o.timeout = d }
}

// WithoutRetry 关闭重试。
func WithoutRetry() RequestOption {
	return func(o *requestOptions) { o.retry = false }
}

// WithoutCooldown 关闭冷却标记。
func WithoutCooldown() RequestOption {
	return func(o *requestOptions) { o.cooldown = false }
}

// UpstreamClient 是已移除引擎的兼容占位。**不要构造它的实例**：
// 依赖上游能力的路由应当在 nil 分支返回 503。
type UpstreamClient struct{}

// HealthCheck 永远报告上游不可用。
func (c *UpstreamClient) HealthCheck(context.Context) map[string]interface{} {
	return map[string]interface{}{"ok": false, "error": ErrEngineRemoved.Error()}
}

// SetInternalToken 是空实现。
func (c *UpstreamClient) SetInternalToken(string) {}

// SyncTimeout 返回历史上的默认同步超时。
func (c *UpstreamClient) SyncTimeout() time.Duration { return 60 * time.Second }

// IsConnected 永远为 false。
func (c *UpstreamClient) IsConnected() bool { return false }

// StaticAddresses 永远为空。
func (c *UpstreamClient) StaticAddresses() []string { return nil }

// GetJSON 无法工作。
func (c *UpstreamClient) GetJSON(context.Context, string, any, ...RequestOption) error {
	return ErrEngineRemoved
}

// GetText 无法工作。
func (c *UpstreamClient) GetText(context.Context, string, ...RequestOption) (string, error) {
	return "", ErrEngineRemoved
}

// PostJSON 无法工作。
func (c *UpstreamClient) PostJSON(context.Context, string, any, any, ...RequestOption) error {
	return ErrEngineRemoved
}

// PatchJSON 无法工作。
func (c *UpstreamClient) PatchJSON(context.Context, string, any, any, ...RequestOption) error {
	return ErrEngineRemoved
}

// PutJSON 无法工作。
func (c *UpstreamClient) PutJSON(context.Context, string, any, any, ...RequestOption) error {
	return ErrEngineRemoved
}

// DeleteJSON 无法工作。
func (c *UpstreamClient) DeleteJSON(context.Context, string, any, ...RequestOption) error {
	return ErrEngineRemoved
}

// ForwardRequest 直接返回 503，不发出任何网络请求。
func (c *UpstreamClient) ForwardRequest(w http.ResponseWriter, _ *http.Request, _ string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(`{"code":"engine_removed","message":"python engine removed: capability must run in Go"}`))
}

// PostResponse 无法工作。
func (c *UpstreamClient) PostResponse(context.Context, string, []byte) (*http.Response, error) {
	return nil, ErrEngineRemoved
}

// PostResponseTo 无法工作。
func (c *UpstreamClient) PostResponseTo(context.Context, string, string, []byte) (*http.Response, error) {
	return nil, ErrEngineRemoved
}

// PostStreamResponse 无法工作。
func (c *UpstreamClient) PostStreamResponse(context.Context, string, []byte) (*http.Response, error) {
	return nil, ErrEngineRemoved
}

// RunSSE 无法工作。
func (c *UpstreamClient) RunSSE(context.Context, string, any, ...map[string]string) (<-chan Event, error) {
	return nil, ErrEngineRemoved
}

// WithSession 把会话 ID 放进上下文。
//
// 保留是因为本地事件落库仍按会话归属；它不是引擎调用的一部分。
type ctxSessionKey struct{}

// WithSession 返回携带会话 ID 的上下文。
func WithSession(ctx context.Context, sessionID string) context.Context {
	if sessionID == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxSessionKey{}, sessionID)
}

// Event 是流式事件的通用形状（原 Event）。
//
// 本地代理循环也用它组装 SSE 事件；名称中的 Python 已去掉。
type Event struct {
	Type         string `json:"type"`
	Content      string `json:"content,omitempty"`
	ID           string `json:"id,omitempty"`
	Name         string `json:"name,omitempty"`
	Arguments    string `json:"arguments,omitempty"`
	InputTokens  int    `json:"input_tokens,omitempty"`
	OutputTokens int    `json:"output_tokens,omitempty"`
	CachedTokens int    `json:"cached_tokens,omitempty"`
	Model        string `json:"model,omitempty"`
	Message      string `json:"message,omitempty"`

	Options []string `json:"options,omitempty"`

	Budget  map[string]any `json:"budget,omitempty"`
	Context map[string]any `json:"context,omitempty"`
	Cache   map[string]any `json:"cache,omitempty"`

	Verification map[string]any `json:"verification,omitempty"`

	DurationMS int `json:"duration_ms,omitempty"`

	Revision int `json:"revision,omitempty"`

	RunID       string         `json:"run_id,omitempty"`
	ParentRunID string         `json:"parent_run_id,omitempty"`
	Depth       int            `json:"depth,omitempty"`
	Profile     string         `json:"profile,omitempty"`
	Status      string         `json:"status,omitempty"`
	Truncated   bool           `json:"truncated,omitempty"`
	Usage       map[string]any `json:"usage,omitempty"`

	PromptTokens     int `json:"prompt_tokens,omitempty"`
	CompletionTokens int `json:"completion_tokens,omitempty"`
}

// NormalizeUsage 把不同来源的 token 字段归一到 Input/Output/Cached。
func (e *Event) NormalizeUsage() {
	if e == nil {
		return
	}
	if e.InputTokens == 0 {
		if e.PromptTokens > 0 {
			e.InputTokens = e.PromptTokens
		} else if v := intFromAny(e.Usage["prompt_tokens"]); v > 0 {
			e.InputTokens = v
		} else if v := intFromAny(e.Usage["input_tokens"]); v > 0 {
			e.InputTokens = v
		}
	}
	if e.OutputTokens == 0 {
		if e.CompletionTokens > 0 {
			e.OutputTokens = e.CompletionTokens
		} else if v := intFromAny(e.Usage["completion_tokens"]); v > 0 {
			e.OutputTokens = v
		} else if v := intFromAny(e.Usage["output_tokens"]); v > 0 {
			e.OutputTokens = v
		}
	}
	if e.CachedTokens == 0 {
		if v := intFromAny(e.Usage["cached_tokens"]); v > 0 {
			e.CachedTokens = v
		} else if details, ok := e.Usage["prompt_tokens_details"].(map[string]any); ok {
			if v := intFromAny(details["cached_tokens"]); v > 0 {
				e.CachedTokens = v
			}
		}
	}
	if e.Model == "" {
		if m := stringFromAny(e.Usage["model"]); m != "" {
			e.Model = m
		}
	}
}

func intFromAny(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case float32:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case int32:
		return int(n)
	case json.Number:
		if parsed, err := n.Int64(); err == nil {
			return int(parsed)
		}
	case string:
		var parsed int
		if _, err := fmt.Sscanf(n, "%d", &parsed); err == nil {
			return parsed
		}
	}
	return 0
}

func stringFromAny(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
