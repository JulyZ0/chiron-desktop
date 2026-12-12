package webview

// CDP 端点：frontend-vue/electron/browser-cdp.cjs 的 Go 对等实现 + 实测订正。
//
// 原实现的思路：给 Electron 加 --remote-debugging-address=127.0.0.1 / --remote-debugging-port=0，
// 然后轮询 userData 目录下的 DevToolsActivePort 文件取出真实端口，把它作为
// CHIRON_BROWSER_CDP_URL 交给 python 引擎（python-engine/app/tools/browser.py:163 起
// 用 playwright connect_over_cdp 连上来）。
//
// Wails/WebView2 侧的实测结论（_probe PROBE_CDP=1）：
//   - --remote-debugging-port 只能通过 application.Options.Windows.AdditionalBrowserArgs 传，
//     因为 wails 的 preventEnvAndRegistryOverrides（internal/webview2/webviewloader/env_create.go:169）
//     把 WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS 显式清空；
//   - DevToolsActivePort 落在 WebView2 的 user data folder 下的 EBWebView 子目录里，
//     不是 Electron 的 userData 根目录（实测路径 <UDF>/EBWebView/DevToolsActivePort）；
//   - /json/list 真的能列出窗口页面（实测两个 page target），因此「认领既有页面」可行。
//
// 也就是说 cdp.go 的大部分逻辑可移植，但**启用开关在 main.go**，本组无法自行打开。

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// ActivePortFile 抄自 browser-cdp.cjs:6。
	ActivePortFile = "DevToolsActivePort"

	// webView2Subdir 是 WebView2 在 user data folder 下自建的子目录（实测）。
	webView2Subdir = "EBWebView"

	// DevToolsPortArgument 是启用 CDP 的浏览器参数。必须由 main.go 写进
	// application.Options.Windows.AdditionalBrowserArgs，本包无法自行设置。
	DevToolsPortArgument = "--remote-debugging-port=0"

	// DevToolsAddressArgument 对应 browser-cdp.cjs:12 的 remote-debugging-address。
	DevToolsAddressArgument = "--remote-debugging-address=127.0.0.1"

	// cdpDefaultTimeout / cdpDefaultInterval 抄自 browser-cdp.cjs:30-31。
	cdpDefaultTimeout  = 5000 * time.Millisecond
	cdpDefaultInterval = 100 * time.Millisecond
)

// ParseActivePort 逐行移植 browser-cdp.cjs:17-24：取首行整数端口，范围校验后拼出端点。
func ParseActivePort(content string) (string, bool) {
	firstLine := content
	if idx := strings.IndexAny(firstLine, "\r\n"); idx >= 0 {
		firstLine = firstLine[:idx]
	}
	firstLine = strings.TrimSpace(firstLine)
	if firstLine == "" {
		return "", false
	}
	port, err := strconv.Atoi(firstLine)
	if err != nil {
		return "", false
	}
	return CDPEndpoint(port)
}

// ActivePortCandidates 返回 DevToolsActivePort 的候选路径。
//
// 顺序：WebView2 的真实布局优先，然后才是 Electron 的旧布局。原实现只认
// <userDataDir>/DevToolsActivePort，迁移后必须补上 EBWebView 这一层（实测订正）。
func ActivePortCandidates(userDataDir string) []string {
	dir := strings.TrimSpace(userDataDir)
	if dir == "" {
		return nil
	}
	return []string{
		filepath.Join(dir, webView2Subdir, ActivePortFile),
		filepath.Join(dir, ActivePortFile),
	}
}

// CDPSearchRoots 返回启用 CDP 后可能产生 DevToolsActivePort 的目录根。
//
// 两个世界不同：
//   - Wails 默认的 WebviewUserDataPath 是 %APPDATA%\<exe 名>（application_options.go:294 注释）；
//   - Electron 的 userData 是 shared.cjs 决定的名字（2a 的 userDataDir 同源）。
//
// 刻意**不**把 %APPDATA% 本身放进候选：那是所有应用的公共目录，会扫到别家的
// DevToolsActivePort（实测本机就有 @byted/vela、QoderCN、Electron 等多个残留）。
func CDPSearchRoots() []string {
	var roots []string
	if override := strings.TrimSpace(os.Getenv("CHIRON_DESKTOP_USER_DATA")); override != "" {
		roots = append(roots, override)
	}
	if base, err := os.UserConfigDir(); err == nil {
		if name := strings.TrimSpace(os.Getenv("CHIRON_DESKTOP_USER_DATA_DIR_NAME")); name != "" {
			roots = append(roots, filepath.Join(base, name))
		} else {
			roots = append(roots, filepath.Join(base, "gh_JulyZ0_chiron"))
		}
	}
	if exe, err := os.Executable(); err == nil {
		name := strings.TrimSuffix(filepath.Base(exe), filepath.Ext(exe))
		if name != "" {
			roots = append(roots, filepath.Join(filepath.Dir(exe), name))
			if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
				roots = append(roots, filepath.Join(appData, name))
			}
		}
	}
	// 去重
	seen := map[string]struct{}{}
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		if root == "" {
			continue
		}
		if _, ok := seen[root]; ok {
			continue
		}
		seen[root] = struct{}{}
		out = append(out, root)
	}
	return out
}

// CDPReadOptions 是 ReadCDPEndpoint 的入参（可注入时钟与读文件，便于单测）。
type CDPReadOptions struct {
	UserDataDir string
	Timeout     time.Duration
	Interval    time.Duration
	ReadFile    func(string) ([]byte, error)
	Sleep       func(time.Duration)
	Now         func() time.Time
}

// ReadCDPEndpoint 移植 browser-cdp.cjs:26-46：轮询到端点或超时。
func ReadCDPEndpoint(options CDPReadOptions) string {
	candidates := ActivePortCandidates(options.UserDataDir)
	if len(candidates) == 0 {
		return ""
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = cdpDefaultTimeout
	}
	interval := options.Interval
	if interval <= 0 {
		interval = cdpDefaultInterval
	}
	readFile := options.ReadFile
	if readFile == nil {
		readFile = func(path string) ([]byte, error) { return os.ReadFile(path) }
	}
	sleep := options.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}

	deadline := now().Add(timeout)
	for {
		for _, candidate := range candidates {
			if raw, err := readFile(candidate); err == nil {
				if endpoint, ok := ParseActivePort(string(raw)); ok {
					return endpoint
				}
			}
		}
		if !now().Before(deadline) {
			return ""
		}
		sleep(interval)
	}
}

// CDPValidateFunc 用来确认「这个端点真的是活着的 WebView2」。
type CDPValidateFunc func(endpoint string) bool

// ProbeCDPEndpoint 用 HTTP /json/version 探活：只有真在监听的端点才算数。
//
// 为什么必须探活：DevToolsActivePort 是**落盘文件**，进程退出后残留。
// 实测本机 %APPDATA%\gh_JulyZ0_chiron\DevToolsActivePort 里还留着 Electron 时代的 44199，
// 不探活就会把这个死端口当成自己的端点交给引擎。
func ProbeCDPEndpoint(endpoint string) bool {
	if endpoint == "" {
		return false
	}
	client := &http.Client{Timeout: 700 * time.Millisecond}
	resp, err := client.Get(strings.TrimRight(endpoint, "/") + "/json/version")
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	return resp.StatusCode == http.StatusOK
}

// CandidatePaths 返回全部候选路径：优先 WebView2 的 EBWebView 布局，其次 Electron 的旧布局。
func CandidatePaths(roots []string) []string {
	out := make([]string, 0, len(roots)*2)
	for _, root := range roots {
		out = append(out, filepath.Join(root, webView2Subdir, ActivePortFile))
	}
	for _, root := range roots {
		out = append(out, filepath.Join(root, ActivePortFile))
	}
	return out
}

// DiscoverCDPEndpoint 在多个根目录里找到并验证一个可用端点。
//
// 只有 validate 为 nil 时才接受未验证的端点；默认调用方应传 ProbeCDPEndpoint。
func DiscoverCDPEndpoint(roots []string, timeout time.Duration, validate CDPValidateFunc) string {
	candidates := CandidatePaths(roots)
	if len(candidates) == 0 {
		return ""
	}
	if timeout <= 0 {
		timeout = cdpDefaultTimeout
	}
	interval := cdpDefaultInterval
	deadline := time.Now().Add(timeout)
	for {
		for _, candidate := range candidates {
			raw, err := os.ReadFile(candidate)
			if err != nil {
				continue
			}
			endpoint, ok := ParseActivePort(string(raw))
			if !ok {
				continue
			}
			if validate == nil || validate(endpoint) {
				return endpoint
			}
		}
		if !time.Now().Before(deadline) {
			return ""
		}
		time.Sleep(interval)
	}
}

// ReadFirstCDPEndpoint 是 DiscoverCDPEndpoint 的兼容入口（不探活）。
func ReadFirstCDPEndpoint(roots []string, timeout time.Duration) string {
	return DiscoverCDPEndpoint(roots, timeout, nil)
}

type cdpTarget struct {
	Type  string `json:"type"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// FetchCDPTargets 拉 /json/list 并转成 ViewPage 列表，供 PickViewPage 认领页面。
//
// 这一步是原实现里 pickViewPage/cdpEndpoint 真正的调用方（.cjs 里这两个函数没有调用点，
// 认领逻辑在 python 侧；这里把它做成可用能力，语义与 browser-view.cjs:54-72 一致）。
func FetchCDPTargets(endpoint string, timeout time.Duration) ([]*ViewPage, error) {
	if endpoint == "" {
		return nil, fmt.Errorf("empty cdp endpoint")
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Get(strings.TrimRight(endpoint, "/") + "/json/list")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var targets []cdpTarget
	if err := json.Unmarshal(body, &targets); err != nil {
		return nil, err
	}
	pages := make([]*ViewPage, 0, len(targets))
	for _, target := range targets {
		if target.Type != "page" {
			continue
		}
		pages = append(pages, &ViewPage{URL: target.URL})
	}
	return pages, nil
}

// CDPHandoff 返回「启用 CDP 需要的那一行」，供 2a/main.go 的所有者接线。
func CDPHandoff() string {
	return "application.Options.Windows.AdditionalBrowserArgs = []string{" +
		strconv.Quote(DevToolsAddressArgument) + ", " + strconv.Quote(DevToolsPortArgument) + "}"
}
