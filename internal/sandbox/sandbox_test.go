package sandbox

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRunner 是可控执行器。
type fakeRunner struct {
	mu      sync.Mutex
	calls   int
	delay   time.Duration
	result  ExecResult
	onStart func()
}

func (f *fakeRunner) Run(ctx context.Context, req ExecRequest) ExecResult {
	f.mu.Lock()
	f.calls++
	delay := f.delay
	result := f.result
	onStart := f.onStart
	f.mu.Unlock()
	if onStart != nil {
		onStart()
	}
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
		}
	}
	return result
}

func newTestService(t *testing.T, runner Runner, token string, limit int, queue time.Duration) *Service {
	t.Helper()
	return New(Options{Runner: runner, Token: token, MaxInflight: limit, QueueTimeout: queue})
}

func call(t *testing.T, svc *Service, method, path, token, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	} else {
		reader = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, reader)
	if token != "" {
		req.Header.Set("X-Internal-Token", token)
	}
	recorder := httptest.NewRecorder()
	svc.Handler().ServeHTTP(recorder, req)
	payload := map[string]any{}
	if recorder.Body.Len() > 0 {
		_ = json.Unmarshal(recorder.Body.Bytes(), &payload)
	}
	return recorder, payload
}

func TestTokenRequired(t *testing.T) {
	svc := newTestService(t, &fakeRunner{}, "", 1, time.Second)
	recorder, body := call(t, svc, http.MethodGet, "/v1/internal/exec/health", "", "")
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("未配置令牌应当 503：%d", recorder.Code)
	}
	if !strings.Contains(body["detail"].(string), "INTERNAL_TOKEN") {
		t.Fatalf("提示不对：%v", body)
	}

	svc = newTestService(t, &fakeRunner{}, "secret", 1, time.Second)
	if recorder, _ := call(t, svc, http.MethodGet, "/v1/internal/exec/health", "wrong", ""); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("错误令牌应当 401：%d", recorder.Code)
	}
	if recorder, _ := call(t, svc, http.MethodGet, "/v1/internal/exec/health", "secret", ""); recorder.Code != http.StatusOK {
		t.Fatalf("正确令牌应当 200：%d", recorder.Code)
	}
}

func TestHealthAndStatsShape(t *testing.T) {
	svc := newTestService(t, &fakeRunner{}, "secret", 3, 5*time.Second)
	_, health := call(t, svc, http.MethodGet, "/v1/internal/exec/health", "secret", "")
	if health["status"] != "ok" || health["service"] != "chiron-sandbox" {
		t.Fatalf("health 响应不对：%v", health)
	}
	_, stats := call(t, svc, http.MethodGet, "/v1/internal/exec/stats", "secret", "")
	if stats["max_inflight"] != float64(3) || stats["queue_timeout_seconds"] != float64(5) {
		t.Fatalf("stats 响应不对：%v", stats)
	}
	for _, key := range []string{"inflight", "queued", "executed_total", "rejected_total"} {
		if _, ok := stats[key]; !ok {
			t.Fatalf("stats 缺少字段 %s：%v", key, stats)
		}
	}
}

func TestRunReturnsClientShape(t *testing.T) {
	runner := &fakeRunner{result: ExecResult{Stdout: "hello\n", Stderr: "", ExitCode: 0}}
	svc := newTestService(t, runner, "secret", 1, time.Second)
	recorder, body := call(t, svc, http.MethodPost, "/v1/internal/exec/run", "secret",
		`{"command":"echo hello","timeout_seconds":5}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("应当 200：%d %v", recorder.Code, body)
	}
	if body["stdout"] != "hello\n" || body["exit_code"] != float64(0) || body["truncated"] != false {
		t.Fatalf("响应形状不对：%v", body)
	}
}

func TestRunRejectsEmptyCommand(t *testing.T) {
	svc := newTestService(t, &fakeRunner{}, "secret", 1, time.Second)
	recorder, _ := call(t, svc, http.MethodPost, "/v1/internal/exec/run", "secret", `{"command":""}`)
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("空命令应当 422：%d", recorder.Code)
	}
}

func TestQueueTimeoutRejects(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	runner := &fakeRunner{onStart: func() {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
	}}
	svc := newTestService(t, runner, "secret", 1, 150*time.Millisecond)

	// 第一个占住名额。
	go func() {
		_ = svc.Execute(context.Background(), ExecRequest{Command: "sleep"})
	}()
	<-started

	start := time.Now()
	result := svc.Execute(context.Background(), ExecRequest{Command: "sleep"})
	elapsed := time.Since(start)
	close(release)

	if result.ExitCode != -1 {
		t.Fatalf("排队超时应当 exit_code=-1：%+v", result)
	}
	if !strings.Contains(result.Stderr, "queue timeout") || !strings.Contains(result.Stderr, "容量已满") {
		t.Fatalf("提示文案不对：%q", result.Stderr)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("排队超时判定太慢：%v", elapsed)
	}
	if svc.Stats().RejectedTotal != 1 {
		t.Fatalf("rejected_total 应当为 1：%+v", svc.Stats())
	}
}

func TestTruncateOutput(t *testing.T) {
	small := strings.Repeat("a", 1024)
	if out, truncated := TruncateOutput(small); truncated || out != small {
		t.Fatal("未超限不该截断")
	}
	big := strings.Repeat("b", MaxOutputBytes+2048)
	out, truncated := TruncateOutput(big)
	if !truncated {
		t.Fatal("超限应当截断")
	}
	if !strings.Contains(out, "bytes truncated") {
		t.Fatalf("缺少截断标记：%s", out[len(out)/2-40:len(out)/2+40])
	}
	if len(out) >= len(big) {
		t.Fatalf("截断后不该更长：%d vs %d", len(out), len(big))
	}
}

// TestLocalRunnerExecutes 真跑一条命令（跨平台）。
func TestLocalRunnerExecutes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 下 cmd /c 的 echo 行为不同，交给集成测试覆盖")
	}
	result := (LocalRunner{}).Run(context.Background(), ExecRequest{Command: "echo hi", TimeoutSeconds: 5})
	if result.ExitCode != 0 || strings.TrimSpace(result.Stdout) != "hi" {
		t.Fatalf("执行结果不对：%+v", result)
	}
}

func TestConfigFromEnvDefaults(t *testing.T) {
	t.Setenv("SANDBOX_MAX_INFLIGHT", "")
	t.Setenv("SANDBOX_QUEUE_TIMEOUT_SECONDS", "")
	t.Setenv("SANDBOX_LISTEN", "")
	cfg := ConfigFromEnv()
	if cfg.MaxInflight != 8 || cfg.QueueTimeout != 30*time.Second || cfg.Addr != "127.0.0.1:8765" {
		t.Fatalf("默认值不对：%+v", cfg)
	}
}
