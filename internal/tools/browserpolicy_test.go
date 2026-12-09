package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBrowserPolicyConstants(t *testing.T) {
	if BrowserMaxText != 8000 {
		t.Fatalf("文本上限不对：%d", BrowserMaxText)
	}
	if BrowserMaxHTML != 20000 {
		t.Fatalf("HTML 上限不对：%d", BrowserMaxHTML)
	}
	if BrowserHighlightTimeoutSeconds != 0.2 {
		t.Fatalf("高亮超时不对：%v", BrowserHighlightTimeoutSeconds)
	}
	if BrowserURLDeniedCode != "isolation_network_denied" {
		t.Fatalf("错误码不对：%q", BrowserURLDeniedCode)
	}
}

// ---------- 拒绝消息 ----------

// **理由是「进程外」而不是「不安全」**。
func TestRefuseExternalBrowser(t *testing.T) {
	msg := RefuseExternalBrowser("/usr/bin/google-chrome")

	// 含请求的可执行文件
	if !strings.Contains(msg, "/usr/bin/google-chrome") {
		t.Fatalf("应含可执行文件：%q", msg)
	}
	// **三条失效的能力都要点名**
	for _, capability := range []string{
		"partition isolation", "offline webRequest gate", "action highlighting",
	} {
		if !strings.Contains(msg, capability) {
			t.Errorf("应含 %q：%q", capability, msg)
		}
	}
	// **指路两条**
	if !strings.Contains(msg, "playwright install chromium") {
		t.Fatalf("应给出安装命令：%q", msg)
	}
	if !strings.Contains(msg, BrowserCDPURLEnv) {
		t.Fatalf("应给出 CDP 环境变量：%q", msg)
	}
}

func TestBrowserFixedMessages(t *testing.T) {
	// 无视图页
	noView := BrowserNoViewPageMessage()
	if !strings.Contains(noView, "open the browser panel") {
		t.Fatalf("应指路：%q", noView)
	}

	// 单视图
	single := BrowserSingleViewMessage()
	if !strings.Contains(single, "single browser view") {
		t.Fatalf("应说明原因：%q", single)
	}
	if !strings.Contains(single, "browser_navigate") {
		t.Fatalf("应给替代方案：%q", single)
	}
}

// ---------- 运行时状态 ----------

// **source 优先级 cdp > bundled > unavailable**。
func TestResolveBrowserRuntimeSource(t *testing.T) {
	// cdp 优先（即使 bundled 也可用）
	status := ResolveBrowserRuntime(BrowserRuntimeInput{
		PlaywrightInstalled: true,
		CDPURL:              "http://127.0.0.1:9222",
		BrowsersPath:        "/opt/browsers",
		BundledHasChromium:  true,
	})
	if status.Source != BrowserSourceCDP {
		t.Fatalf("应优先 cdp：%q", status.Source)
	}

	// 无 cdp，有 bundled
	status = ResolveBrowserRuntime(BrowserRuntimeInput{
		PlaywrightInstalled: true,
		BrowsersPath:        "/opt/browsers",
		BundledHasChromium:  true,
	})
	if status.Source != BrowserSourceBundled {
		t.Fatalf("应用 bundled：%q", status.Source)
	}

	// **路径有但没 chromium**
	status = ResolveBrowserRuntime(BrowserRuntimeInput{
		PlaywrightInstalled: true,
		BrowsersPath:        "/opt/browsers",
		BundledHasChromium:  false,
	})
	if status.Source != BrowserSourceUnavailable {
		t.Fatalf("无 chromium 应不可用：%q", status.Source)
	}

	// **有 chromium 但路径空**
	status = ResolveBrowserRuntime(BrowserRuntimeInput{
		PlaywrightInstalled: true,
		BundledHasChromium:  true,
	})
	if status.Source != BrowserSourceUnavailable {
		t.Fatalf("路径空应不可用：%q", status.Source)
	}
}

// **available 要求 playwright 也装**。
func TestResolveBrowserRuntimeAvailable(t *testing.T) {
	// 有 source 但没 playwright
	status := ResolveBrowserRuntime(BrowserRuntimeInput{
		PlaywrightInstalled: false,
		CDPURL:              "http://x",
	})
	if status.Available {
		t.Fatal("没 playwright 不该可用")
	}
	if status.Source != BrowserSourceCDP {
		t.Fatalf("source 仍应是 cdp：%q", status.Source)
	}

	// 两者都有
	status = ResolveBrowserRuntime(BrowserRuntimeInput{
		PlaywrightInstalled: true,
		CDPURL:              "http://x",
	})
	if !status.Available {
		t.Fatal("应可用")
	}
}

// **hint 的三种情况**。
func TestResolveBrowserRuntimeHint(t *testing.T) {
	// 可用 → 空提示
	status := ResolveBrowserRuntime(BrowserRuntimeInput{
		PlaywrightInstalled: true,
		CDPURL:              "http://x",
	})
	if status.Hint != "" {
		t.Fatalf("可用时不该有提示：%q", status.Hint)
	}

	// **不可用 + 设过外部浏览器 → 外部浏览器提示**
	status = ResolveBrowserRuntime(BrowserRuntimeInput{
		PlaywrightInstalled: false,
		RejectedExecutable:  "/usr/bin/chrome",
	})
	if !strings.Contains(status.Hint, "不支持外部浏览器") {
		t.Fatalf("应提示外部浏览器：%q", status.Hint)
	}
	if !strings.Contains(status.Hint, BrowserExecutableEnv) {
		t.Fatalf("应点名环境变量：%q", status.Hint)
	}

	// 不可用 + 没设外部浏览器 → 安装提示
	status = ResolveBrowserRuntime(BrowserRuntimeInput{
		PlaywrightInstalled: false,
	})
	if !strings.Contains(status.Hint, "playwright install chromium") {
		t.Fatalf("应给安装命令：%q", status.Hint)
	}
}

// **RejectedExecutable 不参与 available 判定**。
func TestResolveBrowserRuntimeRejectedNotGating(t *testing.T) {
	// 设了外部浏览器，但内置可用 → 仍应可用
	status := ResolveBrowserRuntime(BrowserRuntimeInput{
		PlaywrightInstalled: true,
		BundledHasChromium:  true,
		BrowsersPath:        "/opt",
		RejectedExecutable:  "/usr/bin/chrome",
	})

	if !status.Available {
		t.Fatal("内置可用时应可用（外部浏览器只是提示）")
	}
	if status.ExplicitExecutable != "/usr/bin/chrome" {
		t.Fatalf("应记录被拒路径：%q", status.ExplicitExecutable)
	}
}

// **十个键**。
func TestBrowserRuntimeStatusAsDict(t *testing.T) {
	status := ResolveBrowserRuntime(BrowserRuntimeInput{
		PlaywrightInstalled: true,
		CDPURL:              "http://x",
		BrowsersPath:        "  /opt  ",
		BundledHasChromium:  true,
		RejectedExecutable:  "  /bin/chrome  ",
	})

	dict := status.AsDict()

	if len(dict) != 9 {
		t.Fatalf("应有 9 个键：%d", len(dict))
	}
	// **system_browser 恒为空串**
	if dict["system_browser"] != "" {
		t.Fatalf("应恒为空：%v", dict["system_browser"])
	}
	// **空白被去掉**
	if status.BundledPath != "/opt" {
		t.Fatalf("应去空白：%q", status.BundledPath)
	}
	if status.ExplicitExecutable != "/bin/chrome" {
		t.Fatalf("应去空白：%q", status.ExplicitExecutable)
	}
}

// ---------- 归属 ----------

// **空归 `local`**。
func TestBrowserOwner(t *testing.T) {
	// 都空
	if got := BrowserOwner(0, ""); got != "local" {
		t.Fatalf("应是 local：%q", got)
	}
	if got := BrowserOwner(0, "  "); got != "local" {
		t.Fatalf("空白也是 local：%q", got)
	}

	// 有租户
	if got := BrowserOwner(7, "alice"); got != "7:alice" {
		t.Fatalf("格式不对：%q", got)
	}

	// **只有用户**
	if got := BrowserOwner(0, "alice"); got != "0:alice" {
		t.Fatalf("格式不对：%q", got)
	}

	// **只有租户**
	if got := BrowserOwner(7, ""); got != "7:" {
		t.Fatalf("格式不对：%q", got)
	}
}

// ---------- URL 校验 ----------

// **只允许 http/https**。
func TestValidateBrowserURL(t *testing.T) {
	// 通过
	for _, url := range []string{
		"http://example.com",
		"https://example.com/path",
		"HTTP://EXAMPLE.COM",
		"HTTPS://x",
	} {
		if got := ValidateBrowserURL(url); got != "" {
			t.Errorf("%q 应通过：%q", url, got)
		}
	}

	// **拒绝**
	for _, url := range []string{
		"file:///etc/passwd",
		"data:text/html,x",
		"javascript:alert(1)",
		"ftp://x",
		"about:blank",
		"",
		"example.com", // 无 scheme
	} {
		if got := ValidateBrowserURL(url); got == "" {
			t.Errorf("%q 应被拒", url)
		}
	}
}

// **无冒号时 scheme 是空串**。
func TestBrowserURLScheme(t *testing.T) {
	cases := map[string]string{
		"http://x":      "http",
		"HTTPS://x":     "https",
		"file:///a":     "file",
		"about:blank":   "about",
		"noscheme":      "",
		"":              "",
		"  http ://x  ": "http",
	}
	for url, want := range cases {
		if got := browserURLScheme(url); got != want {
			t.Errorf("%q 应得 %q：%q", url, want, got)
		}
	}
}

// ---------- 重定向拒绝 ----------

// **四道前置**。
func TestBuildBrowserRedirectDenial(t *testing.T) {
	alwaysDeny := func(url, tool string) string { return "denied" }

	// 1. 空 url
	if got := BuildBrowserRedirectDenial("", "browser_click", alwaysDeny); got != nil {
		t.Fatalf("空 url 应无拒绝：%v", got)
	}

	// 2. **非 http/https**
	for _, url := range []string{"about:blank", "chrome-error://x", "noscheme"} {
		if got := BuildBrowserRedirectDenial(url, "browser_click", alwaysDeny); got != nil {
			t.Errorf("%q 不该报拒绝：%v", url, got)
		}
	}

	// 3. 策略放行
	allow := func(url, tool string) string { return "" }
	if got := BuildBrowserRedirectDenial("http://x", "browser_click", allow); got != nil {
		t.Fatalf("放行应无拒绝：%v", got)
	}

	// 4. **构造拒绝**
	denial := BuildBrowserRedirectDenial("http://restricted/x", "browser_click", alwaysDeny)
	if denial == nil {
		t.Fatal("应报拒绝")
	}
	if denial.ErrorCode != BrowserURLDeniedCode {
		t.Fatalf("错误码不对：%q", denial.ErrorCode)
	}
	if denial.Tool != "browser_click" {
		t.Fatalf("工具名不对：%q", denial.Tool)
	}
	if denial.URL != "http://restricted/x" {
		t.Fatalf("url 不对：%q", denial.URL)
	}
	// **navigated 是关键信息**
	if !denial.Navigated {
		t.Fatal("应标记已导航")
	}
	if !strings.Contains(denial.Hint, "navigated to a restricted address") {
		t.Fatalf("应说明跳到受限地址：%q", denial.Hint)
	}
	if !strings.Contains(denial.Hint, "content was not returned") {
		t.Fatalf("应说明内容未返回：%q", denial.Hint)
	}
}

// nil 检查函数安全。
func TestBuildBrowserRedirectDenialNilCheck(t *testing.T) {
	if got := BuildBrowserRedirectDenial("http://x", "t", nil); got != nil {
		t.Fatalf("应是 nil：%v", got)
	}
}

func TestBrowserRedirectDenialAsDict(t *testing.T) {
	denial := BuildBrowserRedirectDenial("http://x", "browser_click",
		func(url, tool string) string { return "denied" })

	dict := denial.AsDict()

	// **六个键**
	if len(dict) != 6 {
		t.Fatalf("应有 6 个键：%d", len(dict))
	}
	if dict["navigated"] != true {
		t.Fatalf("应标记已导航：%v", dict["navigated"])
	}
}

// ---------- fail-closed ----------

// **判定期崩溃时按最严口径**。
func TestSafeBrowserURLDenial(t *testing.T) {
	deny := func(url, tool string) string { return "denied" }
	failClosed := func(url, tool string) string { return "fail-closed denial" }

	// 正常拒绝
	if got := SafeBrowserURLDenial("http://x", "t", deny, failClosed); got != "denied" {
		t.Fatalf("应是策略结果：%q", got)
	}

	// 正常放行
	allow := func(url, tool string) string { return "" }
	if got := SafeBrowserURLDenial("http://x", "t", allow, failClosed); got != "" {
		t.Fatalf("应放行：%q", got)
	}

	// **判定函数 panic → fail-closed**
	panicking := func(url, tool string) string { panic("boom") }
	if got := SafeBrowserURLDenial("http://x", "t", panicking, failClosed); got !=
		"fail-closed denial" {
		t.Fatalf("应 fail-closed：%q", got)
	}

	// nil check → fail-closed
	if got := SafeBrowserURLDenial("http://x", "t", nil, failClosed); got !=
		"fail-closed denial" {
		t.Fatalf("nil 应 fail-closed：%q", got)
	}

	// 两者都 nil → 有兜底消息（不是空串）
	if got := SafeBrowserURLDenial("http://x", "t", nil, nil); got == "" {
		t.Fatal("应有兜底消息")
	}
	// panic 且无 failClosed
	if got := SafeBrowserURLDenial("http://x", "t", panicking, nil); got == "" {
		t.Fatal("应有兜底消息")
	}
}

// ---------- 应用外壳 ----------

// **file: 开头 → true**。
func TestIsBrowserAppShellFile(t *testing.T) {
	for _, url := range []string{
		"file:///app/index.html",
		"FILE:///app/index.html",
		"file://C:/app/index.html",
	} {
		if !IsBrowserAppShell(url, "") {
			t.Errorf("%q 应判为外壳", url)
		}
	}
}

// **scheme 与 netloc 都要匹配**。
func TestIsBrowserAppShellDevURL(t *testing.T) {
	dev := "http://127.0.0.1:5173"

	// 同 origin → true
	if !IsBrowserAppShell("http://127.0.0.1:5173/some/page", dev) {
		t.Fatal("同 origin 应判外壳")
	}
	// 同 origin，不同路径
	if !IsBrowserAppShell("http://127.0.0.1:5173/another", dev) {
		t.Fatal("不同路径仍是同 origin")
	}

	// **不同端口 → false**
	if IsBrowserAppShell("http://127.0.0.1:8080/x", dev) {
		t.Fatal("不同端口不该判外壳")
	}
	// **不同 scheme → false**
	if IsBrowserAppShell("https://127.0.0.1:5173/x", dev) {
		t.Fatal("不同 scheme 不该判外壳")
	}
	// **不同主机 → false**
	if IsBrowserAppShell("http://example.com/x", dev) {
		t.Fatal("不同主机不该判外壳")
	}
}

// **无 dev_url → false**（除非是 file:）。
func TestIsBrowserAppShellNoDevURL(t *testing.T) {
	if IsBrowserAppShell("http://x/y", "") {
		t.Fatal("无 dev_url 不该判外壳")
	}
	if IsBrowserAppShell("http://x/y", "   ") {
		t.Fatal("空白 dev_url 不该判外壳")
	}
}

// **scheme 或 netloc 为空 → false**。
func TestIsBrowserAppShellEmptyParts(t *testing.T) {
	// `about:blank` 没有 `://`
	if IsBrowserAppShell("about:blank", "http://x") {
		t.Fatal("about:blank 不该判外壳")
	}
	// **netloc 空**：`http:///path`
	if IsBrowserAppShell("http:///path", "http:///path") {
		t.Fatal("netloc 空不该判外壳")
	}
	// 畸形 URL
	if IsBrowserAppShell("not a url", "http://x") {
		t.Fatal("畸形不该判外壳")
	}
}

func TestSplitBrowserURL(t *testing.T) {
	// 正常
	scheme, netloc, ok := splitBrowserURL("http://host:8080/path?q=1")
	if !ok || scheme != "http" || netloc != "host:8080" {
		t.Fatalf("解析不对：%q %q %v", scheme, netloc, ok)
	}

	// **无路径**
	_, netloc, _ = splitBrowserURL("http://host")
	if netloc != "host" {
		t.Fatalf("netloc 不对：%q", netloc)
	}

	// **query 截断**
	_, netloc, _ = splitBrowserURL("http://host?a=1")
	if netloc != "host" {
		t.Fatalf("应在 ? 前截断：%q", netloc)
	}

	// **fragment 截断**
	_, netloc, _ = splitBrowserURL("http://host#frag")
	if netloc != "host" {
		t.Fatalf("应在 # 前截断：%q", netloc)
	}

	// **没有 ://**
	if _, _, ok := splitBrowserURL("http:host"); ok {
		t.Fatal("没有 :// 应失败")
	}
	// **空 scheme**
	if _, _, ok := splitBrowserURL("://host"); ok {
		t.Fatal("空 scheme 应失败")
	}
}

// ---------- 高亮通知 ----------

// **url 与 token 都要有**。
func TestShouldNotifyHighlight(t *testing.T) {
	if !ShouldNotifyHighlight("http://h", "tok") {
		t.Fatal("应通知")
	}

	for _, pair := range [][2]string{
		{"", "tok"},
		{"http://h", ""},
		{"", ""},
		{"  ", "tok"},
		{"http://h", "  "},
	} {
		if ShouldNotifyHighlight(pair[0], pair[1]) {
			t.Errorf("%v 不该通知", pair)
		}
	}
}

// **四个字段**。
func TestBuildBrowserHighlightRequest(t *testing.T) {
	body := BuildBrowserHighlightRequest(BrowserHighlightPayload{
		Token:    "tok",
		Action:   "click",
		Selector: "#btn",
		Label:    "点击",
	})

	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("应是合法 JSON：%v", err)
	}

	// **四个键**
	if len(parsed) != 4 {
		t.Fatalf("应有 4 个键：%d", len(parsed))
	}
	if parsed["token"] != "tok" {
		t.Fatalf("token 不对：%v", parsed["token"])
	}
	if parsed["selector"] != "#btn" {
		t.Fatalf("selector 不对：%v", parsed["selector"])
	}
	// **中文不转义**
	if !strings.Contains(string(body), "点击") {
		t.Fatalf("不该转义中文：%s", body)
	}

	// 空载荷也能序列化
	if body := BuildBrowserHighlightRequest(BrowserHighlightPayload{}); len(body) == 0 {
		t.Fatal("空载荷也该有输出")
	}
}

// **去掉尾部斜杠**。
func TestBrowserHighlightEndpoint(t *testing.T) {
	cases := map[string]string{
		"http://h":      "http://h/highlight",
		"http://h/":     "http://h/highlight",
		"http://h///":   "http://h/highlight",
		"  http://h/  ": "http://h/highlight",
	}
	for base, want := range cases {
		if got := BrowserHighlightEndpoint(base); got != want {
			t.Errorf("%q 应得 %q：%q", base, want, got)
		}
	}
}

// ---------- 参数校验 ----------

// **每个工具要求的字段不同**。
func TestValidateBrowserArgs(t *testing.T) {
	// navigate
	if err := ValidateBrowserArgs("browser_navigate", map[string]string{}); err == nil {
		t.Fatal("navigate 应要求 url")
	} else if !strings.Contains(err.Error(), "url is required") {
		t.Fatalf("消息不对：%v", err)
	}
	if err := ValidateBrowserArgs("browser_navigate",
		map[string]string{"url": "http://x"}); err != nil {
		t.Fatalf("应通过：%v", err)
	}

	// click
	if err := ValidateBrowserArgs("browser_click", map[string]string{}); err == nil {
		t.Fatal("click 应要求 selector")
	} else if !strings.Contains(err.Error(), "selector is required") {
		t.Fatalf("消息不对：%v", err)
	}

	// read
	if err := ValidateBrowserArgs("browser_read", map[string]string{}); err == nil {
		t.Fatal("read 应要求 selector")
	}

	// **type 要求两个**
	if err := ValidateBrowserArgs("browser_type",
		map[string]string{"selector": "#x"}); err == nil {
		t.Fatal("type 应要求 text")
	} else if !strings.Contains(err.Error(), "selector and text are required") {
		t.Fatalf("消息不对：%v", err)
	}
	if err := ValidateBrowserArgs("browser_type",
		map[string]string{"selector": "#x", "text": "hi"}); err != nil {
		t.Fatalf("应通过：%v", err)
	}

	// tab 操作
	for _, tool := range []string{"browser_tab_switch", "browser_tab_close"} {
		if err := ValidateBrowserArgs(tool, map[string]string{}); err == nil {
			t.Errorf("%s 应要求 tab_id", tool)
		}
	}

	// **无必填参数的工具**
	for _, tool := range []string{
		"browser_screenshot", "browser_scroll", "browser_get_state",
		"browser_tab_list", "browser_tab_create",
	} {
		if err := ValidateBrowserArgs(tool, map[string]string{}); err != nil {
			t.Errorf("%s 不该要求参数：%v", tool, err)
		}
	}

	// **空白视为空**
	if err := ValidateBrowserArgs("browser_navigate",
		map[string]string{"url": "   "}); err == nil {
		t.Fatal("空白应视为缺失")
	}
}

// ---------- 描述 ----------

func TestDescribeBrowserRuntime(t *testing.T) {
	desc := DescribeBrowserRuntime(BrowserRuntimeStatus{
		Source:              BrowserSourceCDP,
		PlaywrightInstalled: true,
		Available:           true,
	})

	for _, expected := range []string{
		"source=cdp", "available=yes", "playwright=true", "bundled=false",
	} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}

	// 不可用
	desc = DescribeBrowserRuntime(BrowserRuntimeStatus{Source: BrowserSourceUnavailable})
	if !strings.Contains(desc, "available=no") {
		t.Fatalf("应说不可用：%q", desc)
	}
}

func TestDescribeBrowserRedirectDenial(t *testing.T) {
	if got := DescribeBrowserRedirectDenial(nil); !strings.Contains(got, "allowed") {
		t.Fatalf("应说放行：%q", got)
	}

	denial := &BrowserRedirectDenial{Tool: "browser_click", URL: "http://x", Navigated: true}
	desc := DescribeBrowserRedirectDenial(denial)
	for _, expected := range []string{"denied", "browser_click", "http://x", "navigated=true"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

// ---------- 端到端 ----------

// 一次导航的完整判定链路。
func TestBrowserNavigateEndToEnd(t *testing.T) {
	// 1. 参数校验
	if err := ValidateBrowserArgs("browser_navigate",
		map[string]string{"url": "file:///etc/passwd"}); err != nil {
		t.Fatalf("参数层应通过（URL 交给下一层）：%v", err)
	}

	// 2. **URL 校验拦下 file:**
	if msg := ValidateBrowserURL("file:///etc/passwd"); msg == "" {
		t.Fatal("应拦下 file:")
	}

	// 3. 合法 URL 通过策略
	if msg := ValidateBrowserURL("https://example.com"); msg != "" {
		t.Fatalf("应通过：%q", msg)
	}

	// 4. 策略判定（放行）
	denial := SafeBrowserURLDenial("https://example.com", "browser_navigate",
		func(url, tool string) string { return "" },
		func(url, tool string) string { return "fail-closed" })
	if denial != "" {
		t.Fatalf("应放行：%q", denial)
	}

	// 5. 操作后重定向到受限地址
	redirectDenial := BuildBrowserRedirectDenial("http://169.254.169.254/latest/meta-data/",
		"browser_navigate",
		func(url, tool string) string { return "metadata endpoint denied" })
	if redirectDenial == nil {
		t.Fatal("应报重定向拒绝")
	}
	// **动作已生效但内容不返回**
	if !redirectDenial.Navigated {
		t.Fatal("应标记已导航")
	}
}

// 运行时探测的完整链路。
func TestBrowserRuntimeEndToEnd(t *testing.T) {
	// 1. 全新机器：什么都没有
	status := ResolveBrowserRuntime(BrowserRuntimeInput{PlaywrightInstalled: false})
	if status.Available {
		t.Fatal("不该可用")
	}
	if !strings.Contains(status.Hint, "playwright install chromium") {
		t.Fatalf("应给安装提示：%q", status.Hint)
	}

	// 2. 用户设了外部浏览器（被拒）
	status = ResolveBrowserRuntime(BrowserRuntimeInput{
		PlaywrightInstalled: true,
		RejectedExecutable:  "/usr/bin/google-chrome",
	})
	if status.Available {
		t.Fatal("仍不该可用")
	}
	// **提示应针对外部浏览器**
	if !strings.Contains(status.Hint, "不支持外部浏览器") {
		t.Fatalf("应提示外部浏览器：%q", status.Hint)
	}

	// 3. 装了内置 Chromium
	status = ResolveBrowserRuntime(BrowserRuntimeInput{
		PlaywrightInstalled: true,
		BrowsersPath:        "/app/ms-playwright",
		BundledHasChromium:  true,
		RejectedExecutable:  "/usr/bin/google-chrome",
	})
	if !status.Available {
		t.Fatal("应可用")
	}
	if status.Source != BrowserSourceBundled {
		t.Fatalf("来源不对：%q", status.Source)
	}
	if status.Hint != "" {
		t.Fatalf("可用时不该有提示：%q", status.Hint)
	}

	// 4. 桌面端提供了 CDP
	status = ResolveBrowserRuntime(BrowserRuntimeInput{
		PlaywrightInstalled: true,
		CDPURL:              "http://127.0.0.1:9222",
		BrowsersPath:        "/app/ms-playwright",
		BundledHasChromium:  true,
	})
	if status.Source != BrowserSourceCDP {
		t.Fatalf("CDP 应优先：%q", status.Source)
	}

	// 5. 归属
	if owner := BrowserOwner(0, ""); owner != "local" {
		t.Fatalf("本地应是 local：%q", owner)
	}
}
