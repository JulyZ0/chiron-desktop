package bridge

// inject_test.go：注入脚本的形状（Go 侧断言）与真实执行（node 侧跑生成的脚本）。
//
// node 那一段是本阶段唯一「脚本真的能跑」的证据：它把生成的脚本文本原样喂给 node，
// 用一个 window.wails 桩把 Call.ByName / Events.On 换成记录器，然后按 preload.cjs
// 的调用面逐条打一遍。没有 node 的环境跳过，不阻塞其余验收。

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const testConfig = "win32"

func testSnippet(t *testing.T) string {
	t.Helper()
	snippet, err := mustRegistry(t).Snippet(Config{Platform: testConfig, TitleBar: "custom", DeviceToken: "tok"})
	if err != nil {
		t.Fatalf("生成脚本失败：%v", err)
	}
	return snippet
}

func TestSnippetCoversEveryBinding(t *testing.T) {
	registry := mustRegistry(t)
	snippet := testSnippet(t)
	for _, entry := range registry.Entries() {
		if !strings.Contains(snippet, "d."+entry.Path+" = function") {
			t.Errorf("%s 的方法 %s 没进脚本", entry.Channel, entry.Path)
		}
		if entry.Dir == Event {
			if !strings.Contains(snippet, `subscribe("`+entry.Channel+`"`) {
				t.Errorf("事件 %s 没订阅在通道同名的事件上", entry.Channel)
			}
			continue
		}
		if !strings.Contains(snippet, `"`+registry.FQN(entry.Channel)+`"`) {
			t.Errorf("%s 的 FQN %s 没进脚本", entry.Channel, registry.FQN(entry.Channel))
		}
	}
}

func TestSnippetCarriesStartupConstants(t *testing.T) {
	snippet := testSnippet(t)
	for _, want := range []string{
		`d.platform = "win32";`,
		`d.titleBar.mode = "custom";`,
		`d.isDesktop = true;`,
		`d.deviceToken`,
		`window.chironDesktop = window.chironDesktop || {}`,
		`window.quickAsk = window.quickAsk || d.quickAsk`,
		`if (d.__bridge) { return; }`, // 幂等：重复注入不会重定义方法
	} {
		if !strings.Contains(snippet, want) {
			t.Errorf("脚本缺 %q", want)
		}
	}
}

func TestSnippetDoesNotBreakTheScriptTag(t *testing.T) {
	snippet, err := mustRegistry(t).Snippet(Config{DeviceToken: `</script><script>alert(1)</script>`})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(snippet, "</script>"); got != 1 {
		t.Fatalf("脚本里出现 %d 个 </script>，应只有收尾那一个", got)
	}
}

func TestSnippetArityFollowsGoSignature(t *testing.T) {
	registry := mustRegistry(t)
	snippet := testSnippet(t)
	cases := map[string]string{
		"copyText":   "function (a0)",
		"setMode":    "function (a0, a1)",
		"getAppInfo": "function ()",
	}
	for path, want := range cases {
		if !strings.Contains(snippet, "d."+path+" = "+want) {
			t.Errorf("%s 的形参个数与 Go 方法不符，期望 %s", path, want)
		}
	}
	// 参数个数必须等于 Wails 绑定表的形参个数，否则 BoundMethod.Call 直接 TypeError。
	if got := strings.Count(snippet, "function (a1)") + strings.Count(snippet, "function (a0, a1)"); got != 2 {
		t.Errorf("只有 setMode / setApiUrl 是双参方法，实际双参方法 %d 个", got)
	}
	for _, entry := range registry.Entries() {
		if entry.Dir != Invoke {
			continue
		}
		want := registry.targets[entry.Channel].Arity
		line := lineOf(t, snippet, "d."+entry.Path+" = function")
		params := strings.TrimPrefix(strings.SplitN(line, "function (", 2)[1], "")
		if idx := strings.IndexByte(params, ')'); idx >= 0 {
			params = params[:idx]
		}
		got := 0
		if strings.TrimSpace(params) != "" {
			got = len(strings.Split(params, ","))
		}
		if entry.Args == ArgsForward && got != want {
			t.Errorf("%s 的形参 %d 个，Go 方法要 %d 个", entry.Path, got, want)
		}
	}
}

// lineOf 返回脚本里第一条包含 needle 的行。
func lineOf(t *testing.T, text, needle string) string {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, needle) {
			return line
		}
	}
	t.Fatalf("脚本里没有包含 %q 的行", needle)
	return ""
}

// TestScriptRunsInNode 把生成的脚本真的执行一遍。
func TestScriptRunsInNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("没有 node，跳过 JS 侧执行验证（Go 侧断言仍在 TestSnippet* 里）")
	}
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "bridge.mjs")
	if err := os.WriteFile(scriptPath, []byte(mustRegistryScript(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	harnessPath := filepath.Join(dir, "harness.mjs")
	if err := os.WriteFile(harnessPath, []byte(nodeHarness), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := exec.Command(node, harnessPath, scriptPath).CombinedOutput()
	if err != nil {
		t.Fatalf("node 执行失败：%v\n%s", err, out)
	}
	if !strings.Contains(string(out), "BRIDGE-OK") {
		t.Fatalf("node 没有报告成功：\n%s", out)
	}
	t.Logf("node 侧通过：%s", strings.TrimSpace(string(out)))
}

func mustRegistryScript(t *testing.T) string {
	t.Helper()
	script, err := mustRegistry(t).Script(Config{Platform: testConfig, TitleBar: "custom", DeviceToken: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	return script
}
