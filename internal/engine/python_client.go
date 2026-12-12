package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/monitor"
	"go.opentelemetry.io/otel/propagation"
)

type ctxSessionKey struct{}

func WithSession(ctx context.Context, sessionID string) context.Context {
	if sessionID == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxSessionKey{}, sessionID)
}

func sessionFromCtx(ctx context.Context) string {
	if v, ok := ctx.Value(ctxSessionKey{}).(string); ok {
		return v
	}
	return ""
}

type ctxRunAffinityKey struct{}

func WithRunAffinity(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(WithSession(ctx, sessionID), ctxRunAffinityKey{}, true)
}

func runAffinityFromCtx(ctx context.Context) bool {
	v, ok := ctx.Value(ctxRunAffinityKey{}).(bool)
	return ok && v
}

// ErrEngineRemoved 表示 Python 引擎已从产品中移除。
//
// 所有转发方法都经 `do` / `doStream`，这两个入口直接返回该错误，
// 不再建立任何到引擎的网络连接。能力缺口由 Go 侧逐个补齐。
var ErrEngineRemoved = errors.New("python engine removed: capability must run in Go")

type PythonClient struct {
	mu          sync.RWMutex
	addrs       []pyAddrEntry
	staticAddrs []string
	counter     uint64

	client        *http.Client
	streamClient  *http.Client
	internalToken string
}

type RetryConfig struct {
	MaxRetries     int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	Multiplier     float64
}

var defaultRetryConfig = RetryConfig{
	MaxRetries:     3,
	InitialBackoff: 100 * time.Millisecond,
	MaxBackoff:     2 * time.Second,
	Multiplier:     2.0,
}

func NewPythonClient(addresses ...string) *PythonClient {
	return NewPythonClientWithTimeout(defaultSyncTimeout, addresses...)
}

const defaultSyncTimeout = 60 * time.Second

func NewPythonClientWithTimeout(timeout time.Duration, addresses ...string) *PythonClient {
	addrs := normalizeURLs(addresses)
	if len(addrs) == 0 {
		addrs = []string{"http://localhost:8000"}
	}
	if timeout <= 0 {
		timeout = defaultSyncTimeout
	}

	dialer := &net.Dialer{Timeout: pythonDialTimeout}
	newTransport := func(withStreamHeaderTimeout bool) *http.Transport {
		tr := &http.Transport{
			DialContext:         dialer.DialContext,
			MaxIdleConns:        100,
			MaxIdleConnsPerHost: 10,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 10 * time.Second,
		}
		if withStreamHeaderTimeout {
			tr.ResponseHeaderTimeout = pythonResponseHeaderTimeout
		}
		return tr
	}
	syncClient := &http.Client{
		Timeout:   timeout,
		Transport: newTransport(false),
	}
	streamClient := &http.Client{
		Transport: newTransport(true),
	}

	c := &PythonClient{
		client:       syncClient,
		streamClient: streamClient,
		staticAddrs:  append([]string(nil), addrs...),
		addrs:        make([]pyAddrEntry, len(addrs)),
	}
	for i, a := range addrs {
		c.addrs[i] = pyAddrEntry{url: a}
	}
	return c
}

func (c *PythonClient) HealthCheck(ctx context.Context) map[string]interface{} {
	// 不探测引擎：直接报告“已移除”，避免任何 net/http 请求。
	if c != nil {
		return map[string]interface{}{"ok": false, "error": ErrEngineRemoved.Error()}
	}
	result := make(map[string]interface{})
	allUp := true
	type addrStatus struct {
		Status    string `json:"status"`
		LatencyMs int64  `json:"latency_ms,omitempty"`
		Error     string `json:"error,omitempty"`
	}
	entries := c.snapshot()
	addrs := make(map[string]addrStatus, len(entries))

	for _, e := range entries {
		addr := e.url
		status := addrStatus{Status: "down"}
		start := time.Now()
		req, err := http.NewRequestWithContext(ctx, "GET", addr+"/healthz", nil)
		if err != nil {
			status.Error = err.Error()
			allUp = false
			addrs[addr] = status
			continue
		}
		c.injectInternalToken(req)
		resp, err := c.client.Do(req)
		latency := time.Since(start).Milliseconds()
		status.LatencyMs = latency
		if err != nil {
			status.Error = err.Error()
			allUp = false
			c.markFailure(addr)
		} else {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				status.Status = "up"
				c.markSuccess(addr)
			} else {
				status.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
				allUp = false
				c.markFailure(addr)
			}
		}
		addrs[addr] = status
	}

	result["addresses"] = addrs
	result["healthy"] = allUp
	result["total_addresses"] = len(entries)
	if len(entries) == 0 {
		result["healthy"] = false
		result["error"] = "no addresses configured"
	}
	return result
}

func (c *PythonClient) SetInternalToken(token string) {
	c.internalToken = token
}

func (c *PythonClient) injectInternalToken(req *http.Request) {
	if c.internalToken != "" {
		req.Header.Set("X-Internal-Token", c.internalToken)
	}
	if traceID := monitor.TraceIDFromContext(req.Context()); traceID != "" {
		req.Header.Set("X-Chiron-Trace-Id", traceID)
	}
}

const pythonCooldown = 5 * time.Second

const pythonDialTimeout = 3 * time.Second

const pythonResponseHeaderTimeout = 10 * time.Second

type requestOptions struct {
	timeout  time.Duration
	retry    bool
	cooldown bool
}

type RequestOption func(*requestOptions)

func WithRequestTimeout(d time.Duration) RequestOption {
	return func(o *requestOptions) {
		if d > 0 {
			o.timeout = d
		}
	}
}

func WithoutRetry() RequestOption {
	return func(o *requestOptions) { o.retry = false }
}

func WithoutCooldown() RequestOption {
	return func(o *requestOptions) { o.cooldown = false }
}

func newRequestOptions(opts ...RequestOption) requestOptions {
	o := requestOptions{retry: true, cooldown: true}
	for _, f := range opts {
		if f != nil {
			f(&o)
		}
	}
	return o
}

func (c *PythonClient) SyncTimeout() time.Duration {
	if c == nil || c.client == nil {
		return defaultSyncTimeout
	}
	return c.client.Timeout
}

const maxUpstreamErrBody = 4 << 10

func (c *PythonClient) do(req *http.Request, opts ...RequestOption) (*http.Response, error) {
	// Python 引擎已移除：不建立连接，直接把缺口交回调用方。
	return nil, ErrEngineRemoved
}

func (c *PythonClient) doStream(req *http.Request, opts ...RequestOption) (*http.Response, error) {
	return nil, ErrEngineRemoved
}

func (c *PythonClient) doWith(httpClient *http.Client, req *http.Request, opts ...RequestOption) (*http.Response, error) {
	if c != nil {
		return nil, ErrEngineRemoved
	}
	propagator := propagation.TraceContext{}
	propagator.Inject(req.Context(), propagation.HeaderCarrier(req.Header))

	o := newRequestOptions(opts...)
	if o.timeout > 0 {
		httpClient = &http.Client{Timeout: o.timeout, Transport: httpClient.Transport}
	}

	addr := req.URL.Scheme + "://" + req.URL.Host
	method, path := req.Method, req.URL.Path
	var lastErr error

	var bodyBuf []byte
	if req.Body != nil {
		var err error
		bodyBuf, err = io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read request body: %w", err)
		}
	}

	attempts := defaultRetryConfig.MaxRetries + 1
	if !o.retry {
		attempts = 1
	}

	var lastStatus int
	var lastBody string

	for attempt := 0; attempt < attempts; attempt++ {
		if err := req.Context().Err(); err != nil {
			return nil, &TransportError{
				Method: method, Path: path,
				Err: fmt.Errorf("request cancelled before attempt %d: %w", attempt+1, err),
			}
		}

		if attempt > 0 {
			backoff := time.Duration(
				float64(defaultRetryConfig.InitialBackoff) *
					math.Pow(defaultRetryConfig.Multiplier, float64(attempt-1)),
			)
			if backoff > defaultRetryConfig.MaxBackoff {
				backoff = defaultRetryConfig.MaxBackoff
			}

			slog.Info("retrying request",
				"addr", addr,
				"attempt", attempt+1,
				"backoff", backoff,
				"last_error", lastErr)

			select {
			case <-req.Context().Done():
				return nil, &TransportError{Method: method, Path: path, Err: req.Context().Err()}
			case <-time.After(backoff):
			}
		}

		if bodyBuf != nil {
			req.Body = io.NopCloser(bytes.NewReader(bodyBuf))
		}

		resp, err := httpClient.Do(req)
		if err == nil {
			if resp.StatusCode >= 500 || resp.StatusCode == 429 {
				b, _ := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamErrBody))
				resp.Body.Close()
				lastStatus = resp.StatusCode
				lastBody = string(b)
				lastErr = fmt.Errorf("server error %d", resp.StatusCode)
				if o.cooldown {
					c.markFailure(addr)
				}
				continue
			}
			if o.cooldown {
				c.markSuccess(addr)
			}
			return resp, nil
		}

		if o.cooldown {
			c.markFailure(addr)
		}
		return nil, &TransportError{Method: method, Path: path, Err: err}
	}

	if lastStatus != 0 {
		return nil, &UpstreamError{Method: method, Path: path, Status: lastStatus, Body: lastBody}
	}
	return nil, fmt.Errorf("request failed after %d retries: %w", attempts, lastErr)
}

type PythonEvent struct {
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

func (e *PythonEvent) NormalizeUsage() {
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

func (c *PythonClient) IsConnected() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.pickAddress()+"/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := c.do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (c *PythonClient) GetJSON(ctx context.Context, path string, out any, opts ...RequestOption) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.pickAddress()+path, nil)
	if err != nil {
		return err
	}
	c.injectInternalToken(req)
	resp, err := c.do(req, opts...)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return &UpstreamError{Method: http.MethodGet, Path: path, Status: resp.StatusCode, Body: string(b)}
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *PythonClient) GetText(ctx context.Context, path string, opts ...RequestOption) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.pickAddress()+path, nil)
	if err != nil {
		return "", err
	}
	c.injectInternalToken(req)
	resp, err := c.do(req, opts...)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return "", &UpstreamError{Method: http.MethodGet, Path: path, Status: resp.StatusCode, Body: string(b)}
	}
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

func (c *PythonClient) PostJSON(ctx context.Context, path string, in any, out any, opts ...RequestOption) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.addressFor(ctx)+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	c.injectInternalToken(req)
	resp, err := c.do(req, opts...)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return &UpstreamError{Method: http.MethodPost, Path: path, Status: resp.StatusCode, Body: string(b)}
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *PythonClient) PatchJSON(ctx context.Context, path string, in any, out any, opts ...RequestOption) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, c.addressFor(ctx)+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	c.injectInternalToken(req)
	resp, err := c.do(req, opts...)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return &UpstreamError{Method: http.MethodPatch, Path: path, Status: resp.StatusCode, Body: string(b)}
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (c *PythonClient) PutJSON(ctx context.Context, path string, in any, out any, opts ...RequestOption) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.pickAddress()+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	c.injectInternalToken(req)
	resp, err := c.do(req, opts...)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return &UpstreamError{Method: http.MethodPut, Path: path, Status: resp.StatusCode, Body: string(b)}
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (c *PythonClient) ForwardRequest(w http.ResponseWriter, r *http.Request, path string) {
	req, err := http.NewRequestWithContext(r.Context(), r.Method, c.pickAddress()+path, r.Body)
	if err != nil {
		slog.Error("create forward request", "path", path, "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	skipHeaders := map[string]bool{
		"Authorization":       true,
		"Proxy-Authorization": true,
		"Cookie":              true,
		"Set-Cookie":          true,
		"X-Api-Key":           true,
		"X-Auth-Token":        true,
		"X-User-Id":           true,
		"X-User-Role":         true,
		"X-Tenant-Id":         true,
		"X-Internal-Token":    true,
	}
	for k, vv := range r.Header {
		if skipHeaders[k] {
			continue
		}
		for _, v := range vv {
			req.Header.Add(k, v)
		}
	}
	c.injectInternalToken(req)
	if claims := auth.GetClaims(r.Context()); claims != nil {
		if claims.UserID != "" {
			req.Header.Set("X-User-Id", claims.UserID)
		}
		if claims.TenantID != 0 {
			req.Header.Set("X-Tenant-Id", fmt.Sprintf("%d", claims.TenantID))
		}
	}
	resp, err := c.do(req)
	if err != nil {
		slog.Error("forward to python engine", "path", path, "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	defer resp.Body.Close()
	resp.Header.Del("Set-Cookie")
	for k, vv := range resp.Header {
		for _, v := range vv {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

func (c *PythonClient) DeleteJSON(ctx context.Context, path string, out any, opts ...RequestOption) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.pickAddress()+path, nil)
	if err != nil {
		return err
	}
	c.injectInternalToken(req)
	resp, err := c.do(req, opts...)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return &UpstreamError{Method: http.MethodDelete, Path: path, Status: resp.StatusCode, Body: string(b)}
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (c *PythonClient) PostResponse(ctx context.Context, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.addressFor(ctx)+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	c.injectInternalToken(req)
	return c.do(req)
}

func (c *PythonClient) PostResponseTo(
	ctx context.Context, baseURL, path string, body []byte,
) (*http.Response, error) {
	base := strings.TrimRight(baseURL, "/")
	if base == "" {
		return nil, errors.New("engine: empty target address")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	c.injectInternalToken(req)
	return c.do(req)
}

func (c *PythonClient) PostStreamResponse(ctx context.Context, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.addressFor(ctx)+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	c.injectInternalToken(req)
	return c.doStream(req)
}

func (c *PythonClient) RunSSE(ctx context.Context, path string, body any, extraHeaders ...map[string]string) (<-chan PythonEvent, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", c.addressFor(ctx)+path, bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	c.injectInternalToken(httpReq)
	for _, h := range extraHeaders {
		for k, v := range h {
			httpReq.Header.Set(k, v)
		}
	}

	resp, err := c.doStream(httpReq)
	if err != nil {
		return nil, fmt.Errorf("call python engine: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("python engine returned status %d", resp.StatusCode)
	}

	events := make(chan PythonEvent, 64)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("python sse read panic", "panic", r)
			}
		}()
		defer close(events)
		defer resp.Body.Close()

		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 1024*1024), 16*1024*1024)

		lineCh := make(chan string, 1)

		go func() {
			defer close(lineCh)
			for scanner.Scan() {
				select {
				case lineCh <- scanner.Text():
				case <-ctx.Done():
					return
				}
			}
		}()

		for {
			select {
			case <-ctx.Done():
				return
			case line, ok := <-lineCh:
				if !ok {
					if err := scanner.Err(); err != nil && err != io.EOF {
						slog.Warn("python engine: read stream", "error", err)
					}
					return
				}
				if !strings.HasPrefix(line, "data: ") {
					continue
				}
				raw := strings.TrimPrefix(line, "data: ")
				var event PythonEvent
				if err := json.Unmarshal([]byte(raw), &event); err != nil {
					slog.Warn("python engine: unmarshal event", "error", err, "data", raw)
					continue
				}
				event.NormalizeUsage()
				select {
				case events <- event:
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	return events, nil
}
