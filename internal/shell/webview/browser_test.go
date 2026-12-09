package webview

// CDP 发现与浏览器操作的测试。

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestActivePortCandidatesPrefersWebView2Layout(t *testing.T) {
	candidates := ActivePortCandidates(`C:\u`)
	if len(candidates) != 2 {
		t.Fatalf("候选数 = %d, want 2", len(candidates))
	}
	if !strings.HasSuffix(candidates[0], `EBWebView\DevToolsActivePort`) {
		t.Fatalf("首选应是 WebView2 布局: %q", candidates[0])
	}
	if len(ActivePortCandidates("   ")) != 0 {
		t.Fatal("空目录不应产生候选")
	}
}

func TestReadCDPEndpointFindsWebView2File(t *testing.T) {
	// 第一次读返回空（模拟文件还没生成），第二次才拿到端口。
	reads := 0
	endpoint := ReadCDPEndpoint(CDPReadOptions{
		UserDataDir: `C:\u`,
		Timeout:     200 * time.Millisecond,
		Interval:    time.Millisecond,
		ReadFile: func(string) ([]byte, error) {
			reads++
			if reads < 2 {
				return nil, errors.New("not yet")
			}
			return []byte("9222\n/devtools/browser/abc\n"), nil
		},
		Sleep: func(time.Duration) {},
	})
	if endpoint != "http://127.0.0.1:9222" {
		t.Fatalf("endpoint = %q", endpoint)
	}
	if reads < 2 {
		t.Fatalf("应至少重试过一次，实际 %d", reads)
	}
}

func TestReadCDPEndpointTimesOut(t *testing.T) {
	now := time.Unix(0, 0)
	endpoint := ReadCDPEndpoint(CDPReadOptions{
		UserDataDir: `C:\u`,
		Timeout:     100 * time.Millisecond,
		Interval:    10 * time.Millisecond,
		ReadFile:    func(string) ([]byte, error) { return nil, errors.New("nope") },
		Sleep:       func(d time.Duration) { now = now.Add(d) },
		Now:         func() time.Time { return now },
	})
	if endpoint != "" {
		t.Fatalf("endpoint = %q, want 空", endpoint)
	}
	if now.Before(time.Unix(0, int64(100*time.Millisecond))) {
		t.Fatalf("没有等到超时时间: %v", now)
	}
}

func TestReadCDPEndpointWithoutDir(t *testing.T) {
	if got := ReadCDPEndpoint(CDPReadOptions{}); got != "" {
		t.Fatalf("没有目录时应返回空, got %q", got)
	}
}

func TestCandidatePathsPrefersWebView2(t *testing.T) {
	paths := CandidatePaths([]string{`C:\a`, `C:\b`})
	if len(paths) != 4 {
		t.Fatalf("候选数 = %d, want 4", len(paths))
	}
	if !strings.Contains(paths[0], "EBWebView") || !strings.Contains(paths[1], "EBWebView") {
		t.Fatalf("前两个应是 WebView2 布局: %v", paths)
	}
	if strings.Contains(paths[2], "EBWebView") {
		t.Fatalf("后两个应是旧布局: %v", paths)
	}
}

func TestDiscoverCDPEndpointSkipsStaleEndpoint(t *testing.T) {
	// 根 1 的 WebView2 布局里放一个死端口（优先命中但验证失败），
	// 根 2 的旧布局里放活端口：必须跳过死的、拿到活的。
	rootStale := t.TempDir()
	rootLive := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootStale, "EBWebView"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootStale, "EBWebView", "DevToolsActivePort"), []byte("44199\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootLive, "DevToolsActivePort"), []byte("9222\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	validated := []string{}
	endpoint := DiscoverCDPEndpoint([]string{rootStale, rootLive}, 500*time.Millisecond, func(endpoint string) bool {
		validated = append(validated, endpoint)
		return strings.HasSuffix(endpoint, ":9222")
	})
	if endpoint != "http://127.0.0.1:9222" {
		t.Fatalf("endpoint = %q, want 活的那个", endpoint)
	}
	if len(validated) < 2 || validated[0] != "http://127.0.0.1:44199" {
		t.Fatalf("应先验证到残留端点再跳过: %v", validated)
	}
}

func TestDiscoverCDPEndpointGivesUpOnAllStale(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "DevToolsActivePort"), []byte("44199\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := DiscoverCDPEndpoint([]string{root}, 150*time.Millisecond, func(string) bool { return false }); got != "" {
		t.Fatalf("端点全死时必须返回空, got %q", got)
	}
}

func TestProbeCDPEndpointRejectsDeadPort(t *testing.T) {
	if ProbeCDPEndpoint("") {
		t.Fatal("空端点不应通过探活")
	}
	if ProbeCDPEndpoint("http://127.0.0.1:1") {
		t.Fatal("没人监听的端口不应通过探活")
	}
}

func TestServiceCDPEndpointUsesValidatorAndCaches(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "DevToolsActivePort"), []byte("9223\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHIRON_DESKTOP_USER_DATA", root)

	service := New()
	service.cdpLookupTimeout = 300 * time.Millisecond
	service.cdpValidate = func(string) bool { return true }
	if got := service.CDPEndpoint(); got != "http://127.0.0.1:9223" {
		t.Fatalf("CDPEndpoint = %q", got)
	}
	// 缓存：第二次即使验证器改口也不该再扫盘。
	service.cdpValidate = func(string) bool { return false }
	if got := service.CDPEndpoint(); got != "http://127.0.0.1:9223" {
		t.Fatalf("第二次 CDPEndpoint = %q（应命中缓存）", got)
	}
}

func TestCDPHandoffMentionsBothArguments(t *testing.T) {
	handoff := CDPHandoff()
	if !strings.Contains(handoff, DevToolsPortArgument) || !strings.Contains(handoff, DevToolsAddressArgument) {
		t.Fatalf("交接说明缺参数: %s", handoff)
	}
}

func TestFetchCDPTargetsAgainstRejectingServer(t *testing.T) {
	if _, err := FetchCDPTargets("", time.Second); err == nil {
		t.Fatal("空端点必须报错")
	}
	if _, err := FetchCDPTargets("http://127.0.0.1:1", 300*time.Millisecond); err == nil {
		t.Fatal("连不上必须报错")
	}
}

// ---- BrowserOps ----

func newOpsWithView(t *testing.T, view Viewport) *BrowserOps {
	t.Helper()
	return &BrowserOps{
		GetView: func() Viewport { return view },
		Policy:  func() string { return defaultNetworkPolicy },
		Now:     func() time.Time { return time.Unix(1700000000, 0) },
	}
}

func TestBrowserOpRequiresOpAndView(t *testing.T) {
	ops := newOpsWithView(t, nil)
	if _, err := ops.Handle(BrowserRequest{}); err == nil || !strings.Contains(err.Error(), "browser op is required") {
		t.Fatalf("err = %v", err)
	}
	// 注意：这里必须传真正的 nil 接口，不能传 (*fakeViewport)(nil)，否则接口非空。
	var missing Viewport
	ops = newOpsWithView(t, missing)
	if _, err := ops.Handle(BrowserRequest{Op: "get_state"}); err == nil ||
		!strings.Contains(err.Error(), "browser view is not available") {
		t.Fatalf("err = %v", err)
	}
}

func TestBrowserOpUnsupportedAndTabs(t *testing.T) {
	view := &fakeViewport{id: 1}
	ops := newOpsWithView(t, view)
	if _, err := ops.Handle(BrowserRequest{Op: "tab_list"}); err == nil ||
		!strings.Contains(err.Error(), "one view per session") {
		t.Fatalf("err = %v", err)
	}
	if _, err := ops.Handle(BrowserRequest{Op: "nope"}); err == nil ||
		!strings.Contains(err.Error(), "unsupported browser op: nope") {
		t.Fatalf("err = %v", err)
	}
	if _, err := ops.Handle(BrowserRequest{Op: "screenshot"}); err == nil ||
		!strings.Contains(err.Error(), "no page-capture API") {
		t.Fatalf("screenshot 应明确报不可用: %v", err)
	}
}

func TestBrowserOpNavigateValidatesAndNavigates(t *testing.T) {
	view := &fakeViewport{id: 1}
	ops := newOpsWithView(t, view)

	if _, err := ops.Handle(BrowserRequest{Op: "navigate"}); err == nil ||
		!strings.Contains(err.Error(), "url is required") {
		t.Fatalf("err = %v", err)
	}
	if _, err := ops.Handle(BrowserRequest{Op: "navigate", Params: map[string]any{"url": "file:///c:/x"}}); err == nil ||
		!strings.Contains(err.Error(), "navigation not allowed") {
		t.Fatalf("err = %v", err)
	}

	view.evalFunc = func(script string) ([]byte, error) {
		if strings.Contains(script, "document.title") {
			return json.Marshal("标题")
		}
		return json.Marshal(map[string]any{})
	}
	result, err := ops.Handle(BrowserRequest{Op: "navigate", Params: map[string]any{"url": "https://example.com"}})
	if err != nil {
		t.Fatalf("navigate 失败: %v", err)
	}
	if result.Result["url"] != "https://example.com" || result.Result["title"] != "标题" {
		t.Fatalf("result = %v", result.Result)
	}
	if len(result.Events) != 2 {
		t.Fatalf("事件数 = %d, want 2（start + done）: %+v", len(result.Events), result.Events)
	}
	if result.Events[0].Phase != "start" || result.Events[1].Phase != "done" {
		t.Fatalf("事件顺序不对: %+v", result.Events)
	}
}

func TestBrowserOpNavigateBlockedByOfflinePolicy(t *testing.T) {
	view := &fakeViewport{id: 1}
	ops := &BrowserOps{
		GetView: func() Viewport { return view },
		Policy:  func() string { return networkPolicyOffline },
	}
	if _, err := ops.Handle(BrowserRequest{Op: "navigate", Params: map[string]any{"url": "https://example.com"}}); err == nil ||
		!strings.Contains(err.Error(), "offline policy blocked") {
		t.Fatalf("err = %v", err)
	}
	// 本地地址在 offline 下仍然放行。
	view.evalFunc = func(string) ([]byte, error) { return json.Marshal("t") }
	if _, err := ops.Handle(BrowserRequest{Op: "navigate", Params: map[string]any{"url": "http://127.0.0.1:3000"}}); err != nil {
		t.Fatalf("本地地址应放行: %v", err)
	}
}

func TestBrowserOpClickLocateAndPaint(t *testing.T) {
	view := &fakeViewport{id: 1}
	ops := newOpsWithView(t, view)

	// 找不到元素：locate 抛错。
	view.evalFunc = func(script string) ([]byte, error) {
		if strings.Contains(script, "resolve(") {
			return json.Marshal(map[string]any{"ok": false})
		}
		return json.Marshal("t")
	}
	_, err := ops.Handle(BrowserRequest{Op: "click", Params: map[string]any{"selector": "#missing"}})
	if err == nil || !strings.Contains(err.Error(), "element not found for selector: #missing") {
		t.Fatalf("err = %v", err)
	}

	// 找到元素：应当注入画框脚本并点一次。
	view.evalFunc = func(script string) ([]byte, error) {
		if strings.Contains(script, "resolve(") {
			return json.Marshal(map[string]any{"ok": true, "tag": "BUTTON"})
		}
		return json.Marshal("t")
	}
	view.scripts = nil
	result, err := ops.Handle(BrowserRequest{Op: "click", Params: map[string]any{"selector": "text=确定"}})
	if err != nil {
		t.Fatalf("click 失败: %v", err)
	}
	if result.Result["ok"] != true {
		t.Fatalf("result = %v", result.Result)
	}
	if len(view.scripts) != 2 {
		t.Fatalf("应注入 2 段脚本（画框 + 点击），实际 %d", len(view.scripts))
	}
	if !strings.Contains(view.scripts[1], "el.click()") {
		t.Fatalf("第二段应是点击脚本: %s", view.scripts[1])
	}
	phases := make([]string, 0, len(result.Events))
	for _, event := range result.Events {
		phases = append(phases, event.Phase)
	}
	if strings.Join(phases, ",") != "start,element,done" {
		t.Fatalf("事件序列 = %v", phases)
	}
}

func TestBrowserOpReadAndGetState(t *testing.T) {
	view := &fakeViewport{id: 1}
	ops := newOpsWithView(t, view)
	view.evalFunc = func(script string) ([]byte, error) {
		switch {
		case strings.Contains(script, "resolve("):
			return json.Marshal(map[string]any{"ok": true, "tag": "DIV"})
		case strings.Contains(script, "__chironTarget"):
			return json.Marshal(map[string]any{"text": "hello", "html": "<b>hello</b>"})
		case strings.Contains(script, "document.title"):
			return json.Marshal("标题")
		case strings.Contains(script, "innerText"):
			return json.Marshal(map[string]any{"text": "whole page", "full": 12000})
		}
		return json.Marshal(nil)
	}

	result, err := ops.Handle(BrowserRequest{Op: "read", Params: map[string]any{"selector": "#x"}})
	if err != nil {
		t.Fatalf("read 失败: %v", err)
	}
	if result.Result["text"] != "hello" || result.Result["truncated"] != false {
		t.Fatalf("result = %v", result.Result)
	}

	result, err = ops.Handle(BrowserRequest{Op: "get_state"})
	if err != nil {
		t.Fatalf("get_state 失败: %v", err)
	}
	if result.Result["text"] != "whole page" || result.Result["truncated"] != true {
		t.Fatalf("result = %v", result.Result)
	}
}

func TestBrowserOpTypeAndScroll(t *testing.T) {
	view := &fakeViewport{id: 1}
	ops := newOpsWithView(t, view)
	view.evalFunc = func(script string) ([]byte, error) {
		if strings.Contains(script, "resolve(") {
			return json.Marshal(map[string]any{"ok": true, "tag": "INPUT"})
		}
		return json.Marshal("t")
	}

	if _, err := ops.Handle(BrowserRequest{Op: "type",
		Params: map[string]any{"selector": "#i", "text": "你好"}}); err != nil {
		t.Fatalf("type 失败: %v", err)
	}
	if !strings.Contains(view.scripts[len(view.scripts)-1], `el.value = "你好"`) {
		t.Fatalf("type 脚本不对: %s", view.scripts[len(view.scripts)-1])
	}

	view.scripts = nil
	if _, err := ops.Handle(BrowserRequest{Op: "scroll",
		Params: map[string]any{"direction": "up", "amount": 120}}); err != nil {
		t.Fatalf("scroll 失败: %v", err)
	}
	if view.scripts[len(view.scripts)-1] != "window.scrollBy(0, -120)" {
		t.Fatalf("scroll 脚本 = %q", view.scripts[len(view.scripts)-1])
	}

	if _, err := ops.Handle(BrowserRequest{Op: "scroll",
		Params: map[string]any{"direction": "diagonal"}}); err == nil ||
		!strings.Contains(err.Error(), "direction must be up/down/left/right") {
		t.Fatalf("err = %v", err)
	}
}

func TestBrowserOpEventsCarryElapsedAndTarget(t *testing.T) {
	view := &fakeViewport{id: 1}
	ops := newOpsWithView(t, view)
	view.evalFunc = func(script string) ([]byte, error) {
		if strings.Contains(script, "innerText") {
			return json.Marshal(map[string]any{"text": "x", "full": 1})
		}
		return json.Marshal("t")
	}
	result, err := ops.Handle(BrowserRequest{Op: "get_state"})
	if err != nil {
		t.Fatalf("get_state 失败: %v", err)
	}
	for _, event := range result.Events {
		if event.At != time.Unix(1700000000, 0).UnixMilli() {
			t.Fatalf("事件时间戳不对: %+v", event)
		}
		if event.Action != "get_state" {
			t.Fatalf("事件 action 不对: %+v", event)
		}
	}
}

func TestHandleBrowserPayload(t *testing.T) {
	view := &fakeViewport{id: 1}
	ops := newOpsWithView(t, view)
	view.evalFunc = func(script string) ([]byte, error) {
		if strings.Contains(script, "innerText") {
			return json.Marshal(map[string]any{"text": "页面文本", "full": 4})
		}
		return json.Marshal("t")
	}
	payload, err := HandleBrowserPayload(ops, []byte(`{"op":"get_state"}`))
	if err != nil {
		t.Fatalf("HandleBrowserPayload 失败: %v", err)
	}
	if payload.Result["text"] != "页面文本" {
		t.Fatalf("result = %v", payload.Result)
	}
	if len(payload.Events) == 0 {
		t.Fatal("应带回事件")
	}
	if _, err := HandleBrowserPayload(ops, []byte(`not json`)); err == nil {
		t.Fatal("坏 payload 必须报错")
	}
}
