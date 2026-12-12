package webview

// jsBridge 的协议测试：哨兵打点、结果回送、超时、RawMessageHandler 通道。
// 用一个「假页面」把回送打回本地回环服务，等于在没有浏览器的环境里跑通整条链路。

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

var evalIDPattern = regexp.MustCompile(`const id = "([0-9a-f]+)";`)

// fakeJSTarget 模拟一个 Wails 窗口：ExecJS 时把自己当成页面，按 id 打回结果。
type fakeJSTarget struct {
	name   string
	bridge *jsBridge
	value  any
	err    string
	// silent 为真时收到脚本也不回送（覆盖超时分支）。
	silent bool
	seen   []string
}

func (f *fakeJSTarget) Name() string { return f.name }

func (f *fakeJSTarget) ExecJS(script string) {
	f.seen = append(f.seen, script)
	if f.silent {
		return
	}
	match := evalIDPattern.FindStringSubmatch(script)
	if match == nil {
		return
	}
	payload := map[string]any{"id": match[1], "ok": f.err == ""}
	if f.err != "" {
		payload["error"] = f.err
	} else {
		payload["value"] = f.value
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	go func() {
		resp, err := http.Post(f.bridge.Base()+bridgePathResult, "text/plain", strings.NewReader(string(body)))
		if err == nil {
			_ = resp.Body.Close()
		}
	}()
}

func TestJSBridgeSentinelHandshakeViaPing(t *testing.T) {
	bridge, err := newJSBridge()
	if err != nil {
		t.Fatalf("newJSBridge 失败: %v", err)
	}
	defer bridge.Close()

	if bridge.IsReady("view") {
		t.Fatal("新桥不应认为任何窗口已就绪")
	}
	resp, err := http.Get(bridge.Base() + bridgePathReady + "?w=view")
	if err != nil {
		t.Fatalf("打点请求失败: %v", err)
	}
	_ = resp.Body.Close()
	if !bridge.IsReady("view") {
		t.Fatal("打点之后应标记为已就绪")
	}
	if err := bridge.AwaitReady("view", time.Second); err != nil {
		t.Fatalf("AwaitReady 失败: %v", err)
	}
	if err := bridge.AwaitReady("other", 200*time.Millisecond); err == nil {
		t.Fatal("未打点的窗口应超时")
	}
}

func TestJSBridgeEvalRoundTrip(t *testing.T) {
	bridge, err := newJSBridge()
	if err != nil {
		t.Fatalf("newJSBridge 失败: %v", err)
	}
	defer bridge.Close()
	bridge.MarkReady("view")

	target := &fakeJSTarget{name: "view", bridge: bridge, value: map[string]any{"title": "x"}}
	raw, err := bridge.Eval(target, "document.title", 3*time.Second)
	if err != nil {
		t.Fatalf("Eval 失败: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("结果不是 JSON: %v", err)
	}
	if got["title"] != "x" {
		t.Fatalf("结果 = %v", got)
	}
	if len(target.seen) != 1 {
		t.Fatalf("ExecJS 被调用 %d 次, want 1", len(target.seen))
	}
	// 脚本必须同时带两条回送通道（postMessage + fetch）。
	script := target.seen[0]
	if !strings.Contains(script, rawResultPrefix) {
		t.Error("回送脚本缺少 postMessage 通道")
	}
	if !strings.Contains(script, bridgePathResult) {
		t.Error("回送脚本缺少 HTTP 通道")
	}
}

func TestJSBridgeEvalPropagatesPageError(t *testing.T) {
	bridge, _ := newJSBridge()
	defer bridge.Close()
	bridge.MarkReady("view")
	target := &fakeJSTarget{name: "view", bridge: bridge, err: "boom"}
	if _, err := bridge.Eval(target, "1", time.Second); err == nil {
		t.Fatal("页面报错时 Eval 必须返回错误")
	} else if !strings.Contains(err.Error(), "boom") {
		t.Fatalf("错误信息丢了: %v", err)
	}
}

func TestJSBridgeEvalTimesOut(t *testing.T) {
	bridge, _ := newJSBridge()
	defer bridge.Close()
	bridge.MarkReady("view")
	target := &fakeJSTarget{name: "view", bridge: bridge, silent: true}
	if _, err := bridge.Eval(target, "1", 80*time.Millisecond); err == nil {
		t.Fatal("页面不应答时必须超时")
	}
}

func TestJSBridgeNilTargetAndClosedBridge(t *testing.T) {
	bridge, _ := newJSBridge()
	bridge.MarkReady("view")
	if _, err := bridge.Eval(nil, "1", time.Second); err == nil {
		t.Fatal("target 为 nil 必须报错")
	}
	bridge.Close()
	bridge.Close() // 幂等
	if _, err := bridge.Eval(&fakeJSTarget{name: "view", bridge: bridge}, "1", time.Second); err == nil {
		t.Fatal("桥已关闭必须报错")
	}
}

func TestJSBridgeRawMessageChannel(t *testing.T) {
	bridge, _ := newJSBridge()
	defer bridge.Close()

	payload, err := json.Marshal(map[string]any{"id": "abc", "ok": true, "value": 1})
	if err != nil {
		t.Fatal(err)
	}
	// 直接投递（等价 RawMessageHandler 收到的消息）。
	bridge.AcceptRawMessage("unrelated:1")
	bridge.AcceptRawMessage(rawResultPrefix + `{"id":"nobody","ok":true}`)
	bridge.AcceptRawMessage(rawResultPrefix + string(payload))
}

func TestJSBridgeResetReady(t *testing.T) {
	bridge, _ := newJSBridge()
	defer bridge.Close()
	bridge.MarkReady("view")
	bridge.ResetReady("view")
	if bridge.IsReady("view") {
		t.Fatal("ResetReady 之后不应再认为就绪")
	}
	if err := bridge.AwaitReady("view", 80*time.Millisecond); err == nil {
		t.Fatal("ResetReady 之后等待应超时")
	}
}

func TestSentinelHTMLHasBothSignals(t *testing.T) {
	bridge, _ := newJSBridge()
	defer bridge.Close()
	html := bridge.SentinelHTML("chiron-browser-main")
	if !strings.Contains(html, "wails:runtime:ready") {
		t.Error("哨兵页必须回发 wails:runtime:ready，否则 ExecJS 永远排队")
	}
	if !strings.Contains(html, bridgePathReady+"?w=chiron-browser-main") {
		t.Error("哨兵页必须打点回环服务")
	}
	if !strings.Contains(html, "chiron:ready") {
		t.Error("哨兵页应同时发一条非保留消息，便于 RawMessageHandler 路径识别")
	}
}

func TestBuildEvalScriptEscapesScript(t *testing.T) {
	script := buildEvalScript("deadbeef", "http://127.0.0.1:1", `"quote" + 'single'`)
	if !strings.Contains(script, `const id = "deadbeef";`) {
		t.Fatalf("id 必须是 JSON 字符串字面量: %s", script)
	}
	if !strings.Contains(script, `"quote" + 'single'`) {
		t.Fatal("用户脚本必须原样嵌入")
	}
	if !strings.Contains(script, `"http://127.0.0.1:1/re"`) {
		t.Fatal("回送地址必须被转义进脚本")
	}
}

func TestURLQueryEscape(t *testing.T) {
	if got := urlQueryEscape("chiron-browser-main"); got != "chiron-browser-main" {
		t.Fatalf("got %q", got)
	}
	if got := urlQueryEscape("a b&c"); got != "a%20b%26c" {
		t.Fatalf("got %q", got)
	}
}
