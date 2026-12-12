package webview

// 浏览器视图：frontend-vue/electron/browser-view.cjs 的 Go 对等实现。
//
// 文件分两层：
//
//	1. 纯函数层：isAllowedNavigationUrl / toViewBounds / shouldShowView / cdpEndpoint /
//	   pickViewPage / shouldAllowNetworkRequest 的逐行移植。它们不碰 UI，行为由
//	   testdata/goldens.json（node 直接跑 .cjs 生成）逐例比对。
//	2. Host 状态机：createBrowserViewHost 的 attach/setBounds/setVisible/detach/destroy/
//	   navigate/executeJavaScript/setNetworkPolicy/status 的等价物，运行在 Viewport
//	   抽象上，因此可以用假 Viewport 完整单测。
//
// 与 Electron 的实质差异（能力缺口，见 docs/plans.md 附录 A 第 5 条）：
//   - WebContentsView 换成「独立 Wails 窗口 + Win32 重挂为子窗口」，见 viewport_windows.go；
//   - session partition 与 webRequest 拦截没有等价物，networkPolicy 只在导航层生效。

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

const (
	// BrowserPartition 抄自 browser-view.cjs:3。Wails 没有分区会话，这里保留常量只为
	// 记录原实现意图与给 EngineEnv 用（见 service.go 的说明）。
	BrowserPartition = "persist:chiron-browser"

	// viewBackground 抄自 browser-view.cjs:5 的 VIEW_BACKGROUND。
	viewBackground = "#ffffff"

	// defaultHostID 对应 .cjs 里 `String(hostId || 'default')`。
	defaultHostID = "default"

	// MainHostID 是本实现唯一使用的宿主：main.cjs:541/550/557/568/574/634 全部传 'main'。
	MainHostID = "main"

	// defaultNetworkPolicy 对应 browser-view.cjs:155 的 networkPolicy: 'inherit'。
	defaultNetworkPolicy = "inherit"

	// networkPolicyOffline 对应 browser-view.cjs:75 判定的唯一策略值。
	networkPolicyOffline = "offline"

	// urlLogLimit 对应 .cjs 里 `String(url).slice(0, 200)`。
	urlLogLimit = 200
)

// allowedProtocols 抄自 browser-view.cjs:7。
var allowedProtocols = map[string]struct{}{
	"http:":  {},
	"https:": {},
}

// Rect 是前端传来的 CSS 像素矩形（preload.cjs:184 的 rect），字段名不能改。
// 用 float64 是为了与 JS 的 Number 语义一致：toViewBounds 内部按 .cjs 的 Math.round 取整。
type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// PhysicalRect 是落到原生窗口上的物理像素矩形（Win32 坐标）。
type PhysicalRect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// Scale 是 toViewBounds 的 options：zoomFactor 来自窗口缩放，scaleFactor 来自显示器 DPI。
type Scale struct {
	Zoom        float64
	ScaleFactor float64
}

func hostKey(hostID string) string {
	if hostID == "" {
		return defaultHostID
	}
	return hostID
}

// num 对应 .cjs 的 `const num = (value) => Number.isFinite(Number(value)) ? Number(value) : 0`。
func num(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return value
}

// IsAllowedNavigationURL 逐行移植 browser-view.cjs:9-18。
func IsAllowedNavigationURL(rawURL string) bool {
	value := strings.TrimSpace(rawURL)
	if value == "" {
		return false
	}
	if value == "about:blank" {
		return true
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" {
		return false
	}
	// JS 的 protocol 小写化；Go 的 url.Parse 保留原样，这里统一。
	scheme := strings.ToLower(parsed.Scheme)
	// JS 的 new URL 会拒绝「有协议但空主机」的地址（"http://" 直接抛错），url.Parse 不会。
	if (scheme == "http" || scheme == "https") && parsed.Host == "" {
		return false
	}
	_, ok := allowedProtocols[scheme+":"]
	return ok
}

// ToViewBounds 逐行移植 browser-view.cjs:20-39。
//
// 注意两处 JS 语义：Number(x) 对非有限值给 0；Math.round 是「.5 向 +∞ 取整」，
// 不是 Go 的 math.Round（.5 远离零），所以用 floor(v+0.5)。
func ToViewBounds(cssRect Rect, options Scale) PhysicalRect {
	zoom := options.Zoom
	if !(zoom > 0) {
		zoom = 1
	}
	scale := options.ScaleFactor
	if !(scale > 0) {
		scale = 1
	}
	factor := zoom * scale
	round := func(value float64) int {
		return int(math.Floor(num(value)*factor + 0.5))
	}
	width := round(cssRect.Width)
	if width < 1 {
		width = 1
	}
	height := round(cssRect.Height)
	if height < 1 {
		height = 1
	}
	return PhysicalRect{
		X:      round(cssRect.X),
		Y:      round(cssRect.Y),
		Width:  width,
		Height: height,
	}
}

// ViewState 是 shouldShowView 的入参（main.cjs:557-561 的 {visible, minimized, bounds}）。
type ViewState struct {
	Visible   bool
	Minimized bool
	Bounds    *Rect
}

// ShouldShowView 逐行移植 browser-view.cjs:41-46。
func ShouldShowView(state ViewState) bool {
	if !state.Visible || state.Minimized {
		return false
	}
	if state.Bounds == nil {
		return false
	}
	return num(state.Bounds.Width) > 0 && num(state.Bounds.Height) > 0
}

// CDPEndpoint 逐行移植 browser-view.cjs:48-52。
func CDPEndpoint(port int) (string, bool) {
	if port <= 0 || port > 65535 {
		return "", false
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port), true
}

// ViewPage 是 pickViewPage 处理的 CDP target（对应 playwright 的 page 对象）。
// URL 是 page.url() 的快照；Match 对应 .cjs 的 options.matches(page)。
type ViewPage struct {
	URL   string
	Match func(ViewPage) bool
}

// PickViewOptions 对应 .cjs 的 options。
type PickViewOptions struct {
	// Matches 优先于 URL 比对（browser-view.cjs:58-62）。
	Matches func(ViewPage) bool
	// URL 是要认领的地址（browser-view.cjs:63-69）。
	URL string
}

// PickViewPage 逐行移植 browser-view.cjs:54-72：
// 先按 matches 找，再按 url 精确找，最后「只有一页就是它」，多页返回 nil。
func PickViewPage(pages []*ViewPage, options PickViewOptions) *ViewPage {
	list := make([]*ViewPage, 0, len(pages))
	for _, page := range pages {
		if page != nil {
			list = append(list, page)
		}
	}
	if len(list) == 0 {
		return nil
	}
	if options.Matches != nil {
		for _, page := range list {
			if options.Matches(*page) {
				return page
			}
		}
	}
	if wanted := strings.TrimSpace(options.URL); wanted != "" {
		for _, page := range list {
			if page.URL == wanted {
				return page
			}
		}
	}
	if len(list) == 1 {
		return list[0]
	}
	return nil
}

var (
	ipv4Loopback = regexp.MustCompile(`^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$`)
	ipv4Ten      = regexp.MustCompile(`^10\.`)
	ipv4Cgnat    = regexp.MustCompile(`^192\.168\.`)
	ipv4LinkLoc  = regexp.MustCompile(`^169\.254\.`)
	ipv4Private  = regexp.MustCompile(`^172\.(\d{1,3})\.`)
)

// ShouldAllowNetworkRequest 逐行移植 browser-view.cjs:74-100。
//
// 只有 policy === 'offline' 才会拦；放行 data:/blob:/about:、localhost、::1、0.0.0.0、
// 127.0.0.0/8、10/8、192.168/16、169.254/16、172.16/12。
func ShouldAllowNetworkRequest(rawURL, policy string) bool {
	if policy != networkPolicyOffline {
		return true
	}
	value := strings.TrimSpace(rawURL)
	if value == "" {
		return false
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" {
		// JS 的 new URL 对相对地址抛错 → 原实现返回 false。
		return false
	}
	protocol := strings.ToLower(parsed.Scheme) + ":"
	switch protocol {
	case "data:", "blob:", "about:":
		return true
	case "http:", "https:":
	default:
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "localhost" || host == "::1" || host == "0.0.0.0" {
		return true
	}
	if ipv4Loopback.MatchString(host) || ipv4Ten.MatchString(host) ||
		ipv4Cgnat.MatchString(host) || ipv4LinkLoc.MatchString(host) {
		return true
	}
	if m := ipv4Private.FindStringSubmatch(host); m != nil {
		var second int
		_, _ = fmt.Sscanf(m[1], "%d", &second)
		if second >= 16 && second <= 31 {
			return true
		}
	}
	return false
}

// ---- Host：createBrowserViewHost 的等价状态机 ----

// Viewport 是宿主背后真正的浏览器视图能力。实现见 viewport_windows.go（Wails 窗口）
// 与 viewport_other.go（非 Windows 直接报不支持）。
type Viewport interface {
	// WindowID 取代 Electron 的 webContents.id（G7：Wails 没有 webContents 概念）。
	WindowID() uint
	// Attach 把视图挂进主窗口（Windows：Win32 重挂为子窗口）。幂等。
	Attach() error
	// Detach 把视图从主窗口摘下（Windows：还原成隐藏的顶层窗口）。
	Detach() error
	// SetBounds 摆放视图，坐标相对主窗口客户区，单位物理像素。
	SetBounds(bounds PhysicalRect)
	// SetVisible 显隐视图。
	SetVisible(visible bool)
	// Navigate 导航并等页面就绪。
	Navigate(rawURL string) error
	// ExecJS 只发不收（对应 executeJavaScript 的 fire-and-forget 用法）。
	ExecJS(script string) error
	// Eval 执行 JS 并取回 JSON 结果（G6 的结果通道）。
	Eval(script string) ([]byte, error)
	// CurrentURL 返回「最后一次成功导航到的地址」。
	CurrentURL() string
	// Close 销毁视图。
	Close()
}

// ViewportFactory 造一个宿主视图。主机名（hostID）用于命名窗口。
type ViewportFactory func(hostID string) (Viewport, error)

// ErrViewportUnavailable 表示当前平台没有可用的内嵌视图后端。
var ErrViewportUnavailable = errors.New("browser view is not available on this platform")

// ErrViewNotFound 对应 .cjs 里的「视图不存在」分支。
var ErrViewNotFound = errors.New("browser view is not attached")

// AttachResult 对应 browser-view.cjs:168 的 { attached, webContentsId }。
type AttachResult struct {
	Attached bool `json:"attached"`
	// WebContentsID 语义已变（G7）：Wails 只有窗口 id，没有 webContents id。
	WebContentsID uint `json:"webContentsId"`
}

// StatusResult 对应 main.cjs:631-636 的 { attached, webContentsId, url }。
type StatusResult struct {
	Attached      bool   `json:"attached"`
	WebContentsID uint   `json:"webContentsId"`
	URL           string `json:"url"`
}

type hostEntry struct {
	view          Viewport
	attached      bool
	visible       bool
	networkPolicy string
	partition     string
}

// Host 是 createBrowserViewHost 的等价物。
type Host struct {
	mu      sync.Mutex
	entries map[string]*hostEntry
	factory ViewportFactory

	partition string
}

// NewHost 造一个宿主。factory 为 nil 时 Attach 会返回 ErrViewportUnavailable。
func NewHost(factory ViewportFactory) *Host {
	return &Host{
		entries:   make(map[string]*hostEntry),
		factory:   factory,
		partition: BrowserPartition,
	}
}

// Partition 对应 createBrowserViewHost 返回对象上的 partition 字段。
//
// 说明：Wails 没有分区会话，这个值只是「原实现想要的分区名」，不产生隔离效果（G8）。
func (h *Host) Partition() string { return h.partition }

func (h *Host) ensure(hostID string) (*hostEntry, error) {
	key := hostKey(hostID)
	h.mu.Lock()
	if entry, ok := h.entries[key]; ok {
		h.mu.Unlock()
		return entry, nil
	}
	factory := h.factory
	h.mu.Unlock()

	if factory == nil {
		return nil, ErrViewportUnavailable
	}
	view, err := factory(key)
	if err != nil {
		return nil, err
	}
	entry := &hostEntry{
		view:          view,
		networkPolicy: defaultNetworkPolicy,
		partition:     h.partition,
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if existing, ok := h.entries[key]; ok {
		// 并发下别人先建好了：丢弃自己这份。
		view.Close()
		return existing, nil
	}
	h.entries[key] = entry
	return entry, nil
}

func (h *Host) lookup(hostID string) *hostEntry {
	key := hostKey(hostID)
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.entries[key]
}

// Attach 逐行移植 browser-view.cjs:160-169。
func (h *Host) Attach(hostID string, cssRect Rect, scale Scale) (AttachResult, error) {
	entry, err := h.ensure(hostID)
	if err != nil {
		return AttachResult{}, err
	}
	if !entry.attached {
		if err := entry.view.Attach(); err != nil {
			return AttachResult{}, err
		}
		h.mu.Lock()
		entry.attached = true
		h.mu.Unlock()
	}
	entry.view.SetBounds(ToViewBounds(cssRect, scale))
	h.mu.Lock()
	entry.visible = true
	h.mu.Unlock()
	return AttachResult{Attached: true, WebContentsID: entry.view.WindowID()}, nil
}

// SetBounds 移植 browser-view.cjs:171-176：宿主不存在返回 false。
func (h *Host) SetBounds(hostID string, cssRect Rect, scale Scale) bool {
	entry := h.lookup(hostID)
	if entry == nil {
		return false
	}
	entry.view.SetBounds(ToViewBounds(cssRect, scale))
	return true
}

// SetVisible 移植 browser-view.cjs:178-186。
func (h *Host) SetVisible(hostID string, visible bool) bool {
	entry := h.lookup(hostID)
	if entry == nil {
		return false
	}
	h.mu.Lock()
	entry.visible = visible
	attached := entry.attached
	h.mu.Unlock()
	if attached {
		entry.view.SetVisible(visible)
	}
	return true
}

// Detach 移植 browser-view.cjs:188-197：未 attach 时返回 false（原实现 return false）。
func (h *Host) Detach(hostID string) (bool, error) {
	entry := h.lookup(hostID)
	if entry == nil {
		return false, nil
	}
	h.mu.Lock()
	attached := entry.attached
	h.mu.Unlock()
	if !attached {
		return false, nil
	}
	err := entry.view.Detach()
	h.mu.Lock()
	entry.attached = false
	h.mu.Unlock()
	return err == nil, err
}

// Destroy 移植 browser-view.cjs:199-210。
func (h *Host) Destroy(hostID string) bool {
	key := hostKey(hostID)
	h.mu.Lock()
	entry, ok := h.entries[key]
	if ok {
		delete(h.entries, key)
	}
	h.mu.Unlock()
	if !ok {
		return false
	}
	if entry.attached {
		if err := entry.view.Detach(); err != nil {
			slog.Debug("browser view detach failed", "err", err)
		}
	}
	entry.view.Close()
	return true
}

// DestroyAll 移植 browser-view.cjs:249-251。
func (h *Host) DestroyAll() {
	h.mu.Lock()
	keys := make([]string, 0, len(h.entries))
	for key := range h.entries {
		keys = append(keys, key)
	}
	h.mu.Unlock()
	for _, key := range keys {
		h.Destroy(key)
	}
}

// Navigate 移植 browser-view.cjs:212-219。
func (h *Host) Navigate(hostID, rawURL string) (string, error) {
	if !IsAllowedNavigationURL(rawURL) {
		return "", fmt.Errorf("不允许导航到该地址：%s", truncate(rawURL, 120))
	}
	entry, err := h.ensure(hostID)
	if err != nil {
		return "", err
	}
	if err := entry.view.Navigate(rawURL); err != nil {
		return "", err
	}
	return entry.view.CurrentURL(), nil
}

// ExecuteJavaScript 移植 browser-view.cjs:221-225。
func (h *Host) ExecuteJavaScript(hostID, script string) ([]byte, error) {
	entry := h.lookup(hostID)
	if entry == nil {
		return nil, fmt.Errorf("视图不存在：%s", hostID)
	}
	return entry.view.Eval(script)
}

// ExecJavaScriptOnly 是 executeJavaScript 的「不取结果」用法（高亮注入等）。
func (h *Host) ExecJavaScriptOnly(hostID, script string) error {
	entry := h.lookup(hostID)
	if entry == nil {
		return fmt.Errorf("视图不存在：%s", hostID)
	}
	return entry.view.ExecJS(script)
}

// SetNetworkPolicy 移植 browser-view.cjs:227-232。
//
// 差异（G8）：原实现把 policy 交给 onBeforeRequest 做请求级拦截；Wails 没有请求拦截
// 钩子，所以这里只保存策略，真正的执法在导航层（BrowserOps.navigate）与本方法的返回值。
func (h *Host) SetNetworkPolicy(hostID, policy string) bool {
	entry := h.lookup(hostID)
	if entry == nil {
		return false
	}
	if policy == "" {
		policy = defaultNetworkPolicy
	}
	h.mu.Lock()
	entry.networkPolicy = policy
	h.mu.Unlock()
	return true
}

// NetworkPolicy 返回当前策略（Electron 的 onBeforeRequest 闭包读的就是这个值）。
func (h *Host) NetworkPolicy(hostID string) string {
	entry := h.lookup(hostID)
	if entry == nil {
		return defaultNetworkPolicy
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return entry.networkPolicy
}

// View 对应 getView(hostId)。
func (h *Host) View(hostID string) Viewport {
	entry := h.lookup(hostID)
	if entry == nil {
		return nil
	}
	return entry.view
}

// WebContentsID 对应 browser-view.cjs:239-242。
func (h *Host) WebContentsID(hostID string) (uint, bool) {
	entry := h.lookup(hostID)
	if entry == nil {
		return 0, false
	}
	return entry.view.WindowID(), true
}

// CurrentURL 对应 browser-view.cjs:244-247（没有视图时返回空串）。
func (h *Host) CurrentURL(hostID string) string {
	entry := h.lookup(hostID)
	if entry == nil {
		return ""
	}
	return entry.view.CurrentURL()
}

// Status 对应 main.cjs:629-637：host 存在就报 attached:true，条目不存在时
// webContentsId=null、url=”（原实现就是这个语义，保持一致）。
func (h *Host) Status(hostID string) StatusResult {
	entry := h.lookup(hostID)
	if entry == nil {
		return StatusResult{Attached: true}
	}
	return StatusResult{
		Attached:      true,
		WebContentsID: entry.view.WindowID(),
		URL:           entry.view.CurrentURL(),
	}
}

func truncate(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}
