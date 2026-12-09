package tools

import (
	"fmt"
	"strings"
)

// 计算机操作的常量。对应 tools/computer.py:14 / 55-58 / 148 / 181 / 195 / 201。
const (
	// ComputerMaxKeysChars 是按键表达式的截断长度。
	ComputerMaxKeysChars = 120
	// ComputerMaxTextChars 是输入文本的截断长度。
	ComputerMaxTextChars = 200
	// ComputerMaxValueChars 是 SetValue 值的截断长度。
	ComputerMaxValueChars = 200
	// ComputerControlSearchDepth 是控件搜索的深度。
	ComputerControlSearchDepth = 12
	// ComputerWindowControlType 是窗口控件的类型名。
	ComputerWindowControlType = "WindowControl"
	// ComputerScreenshotMIME 是截图的 MIME。
	ComputerScreenshotMIME = "image/png"
	// ComputerClickNeedsTargetMessage 是缺少点击目标时的错误。
	ComputerClickNeedsTargetMessage = "provide window/name/automation_id or x/y"
)

// ---------- 控件查找错误 ----------

// ComputerFindInput 是一次控件查找的输入。
type ComputerFindInput struct {
	Window       string
	Name         string
	AutomationID string
}

// NeedsControlLookup 判断是否需要按名字查找控件。
//
// 对应 `_find` 里的 `if not name and not automation_id: return root`。
// 两个都空时直接用根控件——那是「操作整个窗口」的意思。
func (in ComputerFindInput) NeedsControlLookup() bool {
	return in.Name != "" || in.AutomationID != ""
}

// DescribeComputerFind 构造控件查找目标的描述。
//
// 对应 `_find` 里那段 `", ".join(part for part in (...) if part)`。
// **只列出非空的部分**：把三个字段都写出来会得到
// `window=”, name='ok', automation_id=”`，读的人要自己筛掉空值
// 才知道到底在找什么。
func DescribeComputerFind(input ComputerFindInput) string {
	parts := make([]string, 0, 3)
	if input.Window != "" {
		parts = append(parts, fmt.Sprintf("window=%q", input.Window))
	}
	if input.Name != "" {
		parts = append(parts, fmt.Sprintf("name=%q", input.Name))
	}
	if input.AutomationID != "" {
		parts = append(parts, fmt.Sprintf("automation_id=%q", input.AutomationID))
	}
	return strings.Join(parts, ", ")
}

// ComputerControlNotFound 构造「控件不存在」的错误消息。
//
// **消息里带上完整的查找目标**：同一个窗口里可能有十几个
// 「确定」按钮，只说「控件不存在」用户不知道该改哪个条件。
func ComputerControlNotFound(input ComputerFindInput) string {
	described := DescribeComputerFind(input)
	if described == "" {
		return "control not found"
	}
	return "control not found: " + described
}

// ComputerWindowNotFound 构造「窗口不存在」的错误消息。
func ComputerWindowNotFound(window string) string {
	return fmt.Sprintf("window not found: %q", window)
}

// ---------- 窗口列表 ----------

// ComputerWindowCandidate 是一个候选窗口。
type ComputerWindowCandidate struct {
	ControlType  string
	Name         string
	ClassName    string
	AutomationID string
	Handle       int64
	Rect         ComputerRect
}

// ShouldIncludeComputerWindow 判断一个候选是否该进窗口列表。
//
// 对应 `_list_windows_sync` 的两道过滤：
//
//  1. `ControlTypeName` 必须**恰好**是 `WindowControl`
//  2. **名字不能为空**
//
// 第 1 条用相等而不是包含：`WindowControl` 与
// `PaneControl` 是不同层级，包含匹配会把面板也当成窗口。
//
// 第 2 条：无标题的窗口（隐藏的宿主窗口、输入法候选框）
// 对用户没有意义，而且它们的名字在列表里是一串空。
func ShouldIncludeComputerWindow(candidate ComputerWindowCandidate) bool {
	if candidate.ControlType != ComputerWindowControlType {
		return false
	}
	return candidate.Name != ""
}

// ComputerWindowInfo 是窗口列表里的一项。
type ComputerWindowInfo struct {
	Name         string
	ClassName    string
	AutomationID string
	Handle       int64
	Rect         ComputerRect
}

// Dict 转成对外字典。
func (w ComputerWindowInfo) Dict() map[string]any {
	return map[string]any{
		"name":          w.Name,
		"class_name":    w.ClassName,
		"automation_id": w.AutomationID,
		"handle":        w.Handle,
		"rect":          w.Rect.Dict(),
	}
}

// BuildComputerWindowList 过滤并截断窗口列表。
//
// 对应 `_list_windows_sync`。**三处截断**：
//
//	name → 200 字符
//	class_name / automation_id → 120 字符
//	**整个列表 → 300 项**
//
// 列表上限与元素树共用 `ComputerMaxElements`：一次 `list_windows`
// 的回包和一次 `get_app_state` 一样会撑爆上下文。
func BuildComputerWindowList(candidates []ComputerWindowCandidate) []ComputerWindowInfo {
	out := make([]ComputerWindowInfo, 0, len(candidates))
	for _, candidate := range candidates {
		if !ShouldIncludeComputerWindow(candidate) {
			continue
		}
		out = append(out, ComputerWindowInfo{
			Name:         truncateRuneText(candidate.Name, ComputerMaxNameChars),
			ClassName:    truncateRuneText(candidate.ClassName, ComputerMaxIDChars),
			AutomationID: truncateRuneText(candidate.AutomationID, ComputerMaxIDChars),
			Handle:       candidate.Handle,
			Rect:         candidate.Rect,
		})
		if len(out) >= ComputerMaxElements {
			break
		}
	}
	return out
}

// ---------- 点击路径 ----------

// 点击方式。
const (
	// ComputerClickCoordinate 表示按坐标点击。
	ComputerClickCoordinate = "coordinate"
	// ComputerClickControl 表示按控件点击。
	ComputerClickControl = "control"
	// ComputerClickFallback 表示控件不支持 Click 时的坐标回退。
	ComputerClickFallback = "fallback"
)

// ComputerClickPlan 是一次点击的路径规划。
type ComputerClickPlan struct {
	// Mode 是点击方式。
	Mode string
	// X / Y 是坐标（Mode 为 coordinate 或 fallback 时有效）。
	X int
	Y int
	// Lookup 是按控件点击时的查找输入。
	Lookup ComputerFindInput
}

// PlanComputerClick 规划一次点击的路径。
//
// 对应 `_click_sync` 与 `computer_click` 的判定。**两条主路径**：
//
//	坐标有效（x > 0 且 y > 0）→ **直接按坐标点**
//	否则 → 按控件查，Click 失败再回退到 GetClickablePoint
//
// 坐标优先是刻意的：用户同时给了坐标与控件名时，坐标是他
// **明确量过**的位置，而控件查找可能命中一个不同层级的同名控件。
//
// 注意 `x > 0 && y > 0` 而不是 `>= 0`：屏幕原点 (0,0) 是
// 标题栏角落，几乎不可能是用户的意图，而它恰好是 Python 里
// 的默认值。
func PlanComputerClick(input ComputerFindInput, x, y int) (ComputerClickPlan, error) {
	if x > 0 && y > 0 {
		return ComputerClickPlan{Mode: ComputerClickCoordinate, X: x, Y: y}, nil
	}
	if input.Window == "" && !input.NeedsControlLookup() {
		return ComputerClickPlan{}, BrowserArgError(ComputerClickNeedsTargetMessage)
	}
	return ComputerClickPlan{Mode: ComputerClickControl, Lookup: input}, nil
}

// ComputerClickFallbackPlan 在控件不支持 Click 时给出回退方案。
//
// 返回的 ok=false 表示控件连可点位置都没有——那时只能报错。
// **回退不是可选优化**：很多自定义控件（自绘的列表项、
// 第三方 UI 框架的面板）不实现 Invoke 模式，`Click()` 会抛。
// 不做回退的话这些控件就永远点不到。
func ComputerClickFallbackPlan(clickX, clickY int, hasPoint bool) (ComputerClickPlan, bool) {
	if !hasPoint {
		return ComputerClickPlan{}, false
	}
	return ComputerClickPlan{
		Mode: ComputerClickFallback, X: clickX, Y: clickY,
	}, true
}

// ---------- SetValue ----------

// ComputerSetValueResult 是一次 SetValue 的成功结果。
type ComputerSetValueResult struct {
	Value string
}

// BuildComputerSetValueResult 构造 SetValue 的结果。
//
// 对应 `{"ok": True, "value": value[:200]}`。**截断的是回包
// 而不是写入值**：写进去的是完整值，回包里只放前 200 字符。
// 回显完整值会让一次大段文本输入把上下文撑爆。
func BuildComputerSetValueResult(value string) ComputerSetValueResult {
	return ComputerSetValueResult{Value: truncateRuneText(value, ComputerMaxValueChars)}
}

// Dict 转成对外字典。
func (r ComputerSetValueResult) Dict() map[string]any {
	return map[string]any{"ok": true, "value": r.Value}
}

// ComputerSetValueUnsupported 是控件不支持 SetValue 的错误。
//
// **消息里给出替代方案**：`use computer_type instead`。
// 不说的话用户会反复重试同一个调用。
func ComputerSetValueUnsupported() string {
	return "control does not support SetValue; use computer_type instead"
}

// ---------- 键盘与文本 ----------

// BuildComputerTypeResult 构造输入文本的结果。
func BuildComputerTypeResult(text string) map[string]any {
	return map[string]any{
		"ok":   true,
		"text": truncateRuneText(text, ComputerMaxTextChars),
	}
}

// BuildComputerKeyResult 构造按键的结果。
func BuildComputerKeyResult(keys string) map[string]any {
	return map[string]any{
		"ok":   true,
		"keys": truncateRuneText(keys, ComputerMaxKeysChars),
	}
}

// ---------- 截图 ----------

// ComputerScreenshotResult 是一次截图的结果。
type ComputerScreenshotResult struct {
	MIME   string
	Bytes  int
	Width  int
	Height int
	Base64 string
}

// Dict 转成对外字典。
func (s ComputerScreenshotResult) Dict() map[string]any {
	return map[string]any{
		"mime":         s.MIME,
		"bytes":        s.Bytes,
		"width":        s.Width,
		"height":       s.Height,
		"image_base64": s.Base64,
	}
}

// BuildComputerScreenshotResult 构造截图结果。
//
// 对应 `_screenshot_sync` 的返回。**五个字段**，`bytes` 与
// `base64` 同时给出：`bytes` 让调用方不必解码就知道大小，
// 从而在超大截图时提前拒绝。
func BuildComputerScreenshotResult(data []byte, width, height int,
	encodeBase64 func([]byte) string) ComputerScreenshotResult {

	encoded := ""
	if encodeBase64 != nil {
		encoded = encodeBase64(data)
	}
	return ComputerScreenshotResult{
		MIME:   ComputerScreenshotMIME,
		Bytes:  len(data),
		Width:  width,
		Height: height,
		Base64: encoded,
	}
}

// ComputerPlatformError 构造非 Windows 平台的错误。
//
// 对应 `"computer-use is Windows-only; this host is " + sys.platform`。
// **把实际平台写进消息**：只说「仅支持 Windows」用户不知道
// 自己现在在什么平台上，也就没法判断是不是部署错了。
func ComputerPlatformError(platform string) string {
	return "computer-use is Windows-only; this host is " + platform
}

// ---------- 描述 ----------

// DescribeComputerClickPlan 返回点击规划的一行描述。
func DescribeComputerClickPlan(plan ComputerClickPlan) string {
	switch plan.Mode {
	case ComputerClickCoordinate:
		return fmt.Sprintf("computer click: coordinate (%d, %d)", plan.X, plan.Y)
	case ComputerClickFallback:
		return fmt.Sprintf("computer click: fallback to (%d, %d)", plan.X, plan.Y)
	default:
		return "computer click: control " + DescribeComputerFind(plan.Lookup)
	}
}

// DescribeComputerWindowList 返回窗口列表的一行描述。
func DescribeComputerWindowList(windows []ComputerWindowInfo) string {
	if len(windows) == 0 {
		return "computer windows: none"
	}
	return fmt.Sprintf("computer windows: %d window(s), max %d",
		len(windows), ComputerMaxElements)
}
