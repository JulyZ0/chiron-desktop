package tools

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 浏览器工具的常量。对应 tools/browser.py:24-25 / 614。
const (
	// BrowserMaxText 是读取页面文本的字符上限。
	BrowserMaxText = 8000
	// BrowserMaxHTML 是读取页面 HTML 的字符上限。
	BrowserMaxHTML = 20000
	// BrowserHighlightTimeoutSeconds 是高亮通知的超时。
	//
	// **0.2 秒**：高亮是旁路效果，用户看得见就够了。
	// 等它成功会拖慢每一次点击。
	BrowserHighlightTimeoutSeconds = 0.2
	// BrowserHighlightPath 是高亮通知的路径。
	BrowserHighlightPath = "/highlight"
)

// 浏览器后端来源。对应 runtime status 的 source 取值。
const (
	// BrowserSourceCDP 表示连到嵌入视图的 CDP。
	BrowserSourceCDP = "cdp"
	// BrowserSourceBundled 表示用内置 Chromium。
	BrowserSourceBundled = "bundled"
	// BrowserSourceUnavailable 表示没有可用后端。
	BrowserSourceUnavailable = "unavailable"
)

// 浏览器相关的环境变量。
const (
	// BrowserBrowsersPathEnv 是内置浏览器目录。
	BrowserBrowsersPathEnv = "PLAYWRIGHT_BROWSERS_PATH"
	// BrowserCDPURLEnv 是嵌入视图的 CDP 端点。
	BrowserCDPURLEnv = "CHIRON_BROWSER_CDP_URL"
	// BrowserExecutableEnv 是被拒绝的外部浏览器路径。
	BrowserExecutableEnv = "CHIRON_BROWSER_EXECUTABLE"
	// BrowserHighlightURLEnv 是高亮通知的端点。
	BrowserHighlightURLEnv = "CHIRON_BROWSER_HIGHLIGHT_URL"
	// BrowserHighlightTokenEnv 是高亮通知的令牌。
	BrowserHighlightTokenEnv = "CHIRON_BROWSER_HIGHLIGHT_TOKEN"
	// BrowserDevURLEnv 是开发服务器的地址。
	BrowserDevURLEnv = "CHIRON_DEV_URL"
)

// BrowserURLDeniedCode 是网络策略拒绝的错误码。
const BrowserURLDeniedCode = "isolation_network_denied"

// ---------- 拒绝消息 ----------

// RefuseExternalBrowser 构造「不支持外部浏览器」的错误消息。
//
// 对应 `_refuse_external_executable`。**理由是「进程外」而不是
// 「不安全」**：
//
//	外部 Chrome/Edge 跑在本进程之外，于是分区隔离、离线
//	webRequest 门禁、动作高亮**三条都无法对它生效**。说清是
//	哪三条，用户才知道为什么不能用他习惯的浏览器。
//
// 指路两条：装内置 Chromium，或把 CDP 指向本应用的嵌入视图。
func RefuseExternalBrowser(requested string) string {
	return "browser backend rejected: external browsers are not supported " +
		"(requested executable: " + requested + "). External Chrome/Edge runs outside this " +
		"process, so partition isolation, the offline webRequest gate and action " +
		"highlighting cannot be enforced on it. Use the bundled Playwright Chromium " +
		"(`python -m playwright install chromium`), or set " + BrowserCDPURLEnv + " to " +
		"this app's embedded view endpoint."
}

// BrowserNoViewPageMessage 返回「没有可附加的视图页」的提示。
func BrowserNoViewPageMessage() string {
	return "no browser view page to attach to: open the browser panel in the desktop app " +
		"first, then retry."
}

// BrowserSingleViewMessage 返回「单视图不支持新建标签」的提示。
func BrowserSingleViewMessage() string {
	return "the desktop client exposes a single browser view per session, so " +
		"browser_tab_create is not supported there; use browser_navigate to open " +
		"another page in the same view."
}

// ---------- 运行时状态 ----------

// BrowserRuntimeInput 是运行时状态判定的输入。
type BrowserRuntimeInput struct {
	// PlaywrightInstalled 表示 playwright 包可用。
	PlaywrightInstalled bool
	// BrowsersPath 是 PLAYWRIGHT_BROWSERS_PATH 的值。
	BrowsersPath string
	// BundledHasChromium 表示该目录下有 chromium-* 子目录。
	BundledHasChromium bool
	// CDPURL 是 CHIRON_BROWSER_CDP_URL 的值。
	CDPURL string
	// RejectedExecutable 是 CHIRON_BROWSER_EXECUTABLE 的值。
	RejectedExecutable string
}

// BrowserRuntimeStatus 是运行时状态。
type BrowserRuntimeStatus struct {
	PlaywrightInstalled bool
	Source              string
	BundledPath         string
	BundledAvailable    bool
	CDPURL              string
	ExplicitExecutable  string
	Available           bool
	Hint                string
}

// AsDict 把状态转成映射。
//
// 对应 `browser_runtime_status` 的返回。**十个键**，其中
// `system_browser` 恒为空串——它是给前端消费的固定形状，
// 现在不用但它存在过，去掉会让前端取值失败。
func (s BrowserRuntimeStatus) AsDict() map[string]any {
	return map[string]any{
		"playwright_installed": s.PlaywrightInstalled,
		"source":               s.Source,
		"bundled_path":         s.BundledPath,
		"bundled_available":    s.BundledAvailable,
		"system_browser":       "",
		"explicit_executable":  s.ExplicitExecutable,
		"cdp_url":              s.CDPURL,
		"available":            s.Available,
		"hint":                 s.Hint,
	}
}

// ResolveBrowserRuntime 判定浏览器后端的可用状态。
//
// 对应 `browser_runtime_status`。**source 的优先级**：
//
//	cdp > bundled > unavailable
//
// CDP 优先：它连的是嵌入视图，比另起一个 Chromium 省资源，
// 而且天然在应用的隔离边界内。
//
// **`available` 要求两个条件**：光有 source 不够，
// `playwright` 本身也得装——没装的话连 CDP 都连不上。
//
// **`RejectedExecutable` 只影响 hint，不参与 available 判定**：
// 它是个提示信号（用户设过外部浏览器 → 告诉他为什么不行），
// 不是门禁。把它当门禁会让「设了但实际用内置」的部署被误判
// 为不可用。
func ResolveBrowserRuntime(input BrowserRuntimeInput) BrowserRuntimeStatus {
	browsersPath := strings.TrimSpace(input.BrowsersPath)
	bundledAvailable := browsersPath != "" && input.BundledHasChromium
	cdpURL := strings.TrimSpace(input.CDPURL)
	rejected := strings.TrimSpace(input.RejectedExecutable)

	source := BrowserSourceUnavailable
	if cdpURL != "" {
		source = BrowserSourceCDP
	} else if bundledAvailable {
		source = BrowserSourceBundled
	}

	available := input.PlaywrightInstalled && source != BrowserSourceUnavailable

	hint := ""
	if available {
		hint = ""
	} else if rejected != "" {
		hint = "不支持外部浏览器（不受本进程控制，隔离与禁网都无法生效）：" +
			"请清除 " + BrowserExecutableEnv + "，并重装安装包（内置 Chromium）"
	} else {
		hint = "Playwright 未安装或内置 Chromium 缺失：请重装安装包，" +
			"或执行 `python -m playwright install chromium`"
	}

	return BrowserRuntimeStatus{
		PlaywrightInstalled: input.PlaywrightInstalled,
		Source:              source,
		BundledPath:         browsersPath,
		BundledAvailable:    bundledAvailable,
		CDPURL:              cdpURL,
		ExplicitExecutable:  rejected,
		Available:           available,
		Hint:                hint,
	}
}

// ---------- 归属 ----------

// BrowserOwner 返回浏览器操作的归属标识。
//
// 对应 `_owner`。**`tenant:user` 或 `local`**：
//
//	租户与用户都为空时用 `local` —— 本地单用户模式没有
//	租户概念，用一个明确的字面量比空串更好：空串在日志里
//	看起来像「归属丢了」。
//
// 只要有一个非空就用 `tenant:user` 形式（另一个可能是空）。
func BrowserOwner(tenantID int64, userID string) string {
	user := strings.TrimSpace(userID)
	if tenantID == 0 && user == "" {
		return "local"
	}
	return fmt.Sprintf("%d:%s", tenantID, user)
}

// ---------- URL 校验 ----------

// ValidateBrowserURL 校验一个 URL 是否可导航。
//
// 对应 `_validate_url`。**只允许 http/https**：
// `file:` / `data:` / `javascript:` 都能绕过网络策略门禁，
// 而那个门禁是隔离的一部分。
//
// 返回空串表示通过。
func ValidateBrowserURL(url string) string {
	scheme := browserURLScheme(url)
	if scheme != "http" && scheme != "https" {
		return "only http/https URLs are allowed"
	}
	return ""
}

// browserURLScheme 提取 URL 的 scheme（小写）。
//
// **用 `split(":", 1)` 而不是标准解析**：这里处理的可能是
// 畸形 URL（页面重定向后的结果），标准解析器对畸形输入会抛。
// 没有冒号时返回空串——「没有 scheme」不是「scheme 为空」。
func browserURLScheme(url string) string {
	index := strings.Index(url, ":")
	if index < 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(url[:index]))
}

// ---------- 重定向拒绝 ----------

// BrowserRedirectDenial 是重定向后的拒绝结果。
type BrowserRedirectDenial struct {
	Error     string
	ErrorCode string
	Tool      string
	URL       string
	Navigated bool
	Hint      string
}

// AsDict 把拒绝结果转成映射。
func (d BrowserRedirectDenial) AsDict() map[string]any {
	return map[string]any{
		"error":      d.Error,
		"error_code": d.ErrorCode,
		"tool":       d.Tool,
		"url":        d.URL,
		"navigated":  d.Navigated,
		"hint":       d.Hint,
	}
}

// BuildBrowserRedirectDenial 检查一次操作后的重定向是否被策略拒绝。
//
// 对应 `_redirect_denial`。**四道前置**：
//
//  1. `url` 非字符串或空 → 无拒绝
//  2. scheme 不是 http/https → 无拒绝
//     （`about:blank`、`chrome-error:` 这类内部页不该报策略错）
//  3. 策略判定不拒绝 → 无拒绝
//  4. 否则构造拒绝
//
// **`navigated: true` 是核心信息**：页面确实跳过去了
// （动作已经发生），但内容不返回。用户需要知道「这个动作
// 生效了但你看不到结果」，否则会以为点击失败而重试。
func BuildBrowserRedirectDenial(url string, toolName string,
	denialCheck func(url, toolName string) string) *BrowserRedirectDenial {

	if url == "" {
		return nil
	}
	scheme := browserURLScheme(url)
	if scheme != "http" && scheme != "https" {
		return nil
	}
	if denialCheck == nil {
		return nil
	}
	denial := denialCheck(url, toolName)
	if denial == "" {
		return nil
	}

	return &BrowserRedirectDenial{
		Error:     denial,
		ErrorCode: BrowserURLDeniedCode,
		Tool:      toolName,
		URL:       url,
		Navigated: true,
		Hint: "the page navigated to a restricted address after this action; " +
			"its content was not returned",
	}
}

// SafeBrowserURLDenial 调用策略判定，崩溃时按最严口径兜底。
//
// 对应 `_url_denial` 的 `try/except`。**失败即关闭**：
//
//	判定期崩溃时**假设最坏情况**（拒绝），而不是放行。
//	放行的话一个 bug 就变成了「隔离失效」，而拒绝只是
//	「这一页打不开」——后者可恢复。
func SafeBrowserURLDenial(url, toolName string,
	check func(url, toolName string) string,
	failClosed func(url, toolName string) string) string {

	if check == nil {
		if failClosed == nil {
			return "browser url policy gate unavailable"
		}
		return failClosed(url, toolName)
	}

	denial, panicked := safeDenialCall(check, url, toolName)
	if panicked {
		if failClosed == nil {
			return "browser url policy gate crashed"
		}
		return failClosed(url, toolName)
	}
	return denial
}

// safeDenialCall 调用判定函数并捕获 panic。
func safeDenialCall(check func(url, toolName string) string, url,
	toolName string) (denial string, panicked bool) {

	defer func() {
		if recovered := recover(); recovered != nil {
			panicked = true
		}
	}()
	return check(url, toolName), false
}

// ---------- 应用外壳识别 ----------

// IsBrowserAppShell 判断一个页面是否是应用外壳而不是用户内容。
//
// 对应 `_is_app_shell`。**两条判据**：
//
//  1. `file:` 开头的页面是应用自己加载的本地资源
//  2. **scheme 与 netloc 都必须与 dev_url 相同**
//
// 第 2 条的两个 `bool(...)` 前置：`page_parts.scheme` 与
// `page_parts.netloc` 都必须**非空**。少了它，`about:blank`
// （scheme 有、netloc 空）会与一个同样 netloc 为空的 dev_url
// 比较成功。
//
// 比 netloc 而不比完整 URL：开发服务器的路径每次导航都变，
// 但 origin 不变。比 origin 才是「同一个应用」。
func IsBrowserAppShell(pageURL, devURL string) bool {
	if strings.HasPrefix(strings.ToLower(pageURL), "file:") {
		return true
	}

	dev := strings.TrimSpace(devURL)
	if dev == "" {
		return false
	}

	pageScheme, pageNetloc, pageOK := splitBrowserURL(pageURL)
	devScheme, devNetloc, devOK := splitBrowserURL(dev)
	if !pageOK || !devOK {
		return false
	}

	// **两者都必须非空**
	if pageScheme == "" || pageNetloc == "" {
		return false
	}
	return pageScheme == devScheme && pageNetloc == devNetloc
}

// splitBrowserURL 拆出 scheme 与 authority。
//
// 返回的第三个值表示是否解析成功。**不是标准 URL 解析**：
// 只需要 scheme 与 `//` 后面的第一段，用不着完整实现，
// 而完整实现会在畸形输入上抛。
func splitBrowserURL(raw string) (scheme, netloc string, ok bool) {
	index := strings.Index(raw, "://")
	if index < 0 {
		return "", "", false
	}
	scheme = strings.ToLower(strings.TrimSpace(raw[:index]))
	if scheme == "" {
		return "", "", false
	}

	rest := raw[index+3:]
	// authority 到第一个 `/` `?` `#` 为止
	end := len(rest)
	for offset, char := range rest {
		if char == '/' || char == '?' || char == '#' {
			end = offset
			break
		}
	}
	return scheme, rest[:end], true
}

// ---------- 高亮通知 ----------

// BrowserHighlightPayload 是高亮通知的载荷。
type BrowserHighlightPayload struct {
	Token    string
	Action   string
	Selector string
	Label    string
}

// ShouldNotifyHighlight 判断是否该发高亮通知。
//
// 对应 `_notify_highlight` 的门控。**url 与 token 都要有**：
// 缺任一个说明桌面端没配高亮通道，直接跳过。
//
// 高亮是**旁路效果**：它失败不影响工具结果，所以门控在这里
// 静默返回而不是报错。
func ShouldNotifyHighlight(url, token string) bool {
	return strings.TrimSpace(url) != "" && strings.TrimSpace(token) != ""
}

// BuildBrowserHighlightRequest 构造高亮通知的请求体。
//
// **四个字段**：token / action / selector / label。
// 序列化失败返回 nil（旁路失败不该抛出）。
func BuildBrowserHighlightRequest(payload BrowserHighlightPayload) []byte {
	body := map[string]any{
		"token":    payload.Token,
		"action":   payload.Action,
		"selector": payload.Selector,
		"label":    payload.Label,
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil
	}
	return encoded
}

// BrowserHighlightEndpoint 返回高亮通知的完整端点。
//
// **去掉尾部斜杠**：`http://h/` + `/highlight` 会变成
// `http://h//highlight`，有些服务器会因此 404。
func BrowserHighlightEndpoint(baseURL string) string {
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") + BrowserHighlightPath
}

// ---------- 工具参数校验 ----------

// BrowserArgError 是参数校验失败的消息。
type BrowserArgError string

// Error 实现 error。
func (e BrowserArgError) Error() string { return string(e) }

// ValidateBrowserArgs 校验一个浏览器工具的参数。
//
// 对应各入口开头的空参数检查。**每个工具要求的字段不同**：
//
//	browser_navigate     → url
//	browser_click        → selector
//	browser_type         → selector 与 text
//	browser_read         → selector
//	browser_tab_switch   → tab_id
//	browser_tab_close    → tab_id
//
// 返回 nil 表示通过。
func ValidateBrowserArgs(toolName string, args map[string]string) error {
	switch toolName {
	case "browser_navigate":
		if strings.TrimSpace(args["url"]) == "" {
			return BrowserArgError("url is required")
		}
	case "browser_click", "browser_read":
		if strings.TrimSpace(args["selector"]) == "" {
			return BrowserArgError("selector is required")
		}
	case "browser_type":
		if strings.TrimSpace(args["selector"]) == "" || strings.TrimSpace(args["text"]) == "" {
			return BrowserArgError("selector and text are required")
		}
	case "browser_tab_switch", "browser_tab_close":
		if strings.TrimSpace(args["tab_id"]) == "" {
			return BrowserArgError("tab_id is required")
		}
	case "browser_screenshot", "browser_scroll", "browser_get_state",
		"browser_tab_list", "browser_tab_create":
		// 无必填参数
		return nil
	}
	return nil
}

// ---------- 描述 ----------

// DescribeBrowserRuntime 返回运行时状态的一行描述。
func DescribeBrowserRuntime(status BrowserRuntimeStatus) string {
	available := "no"
	if status.Available {
		available = "yes"
	}
	return fmt.Sprintf("browser: source=%s available=%s playwright=%v bundled=%v",
		status.Source, available, status.PlaywrightInstalled, status.BundledAvailable)
}

// DescribeBrowserRedirectDenial 返回重定向拒绝的一行描述。
func DescribeBrowserRedirectDenial(denial *BrowserRedirectDenial) string {
	if denial == nil {
		return "browser redirect: allowed"
	}
	return fmt.Sprintf("browser redirect: denied tool=%s url=%s navigated=%v",
		denial.Tool, denial.URL, denial.Navigated)
}
