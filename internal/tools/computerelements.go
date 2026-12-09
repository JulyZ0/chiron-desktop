package tools

import (
	"fmt"
	"strings"
)

// 桌面自动化的上限。对应 tools/computer.py:14 与调用点的字面量。
const (
	// ComputerMaxElements 是元素树的全局上限。
	//
	// 300：一个窗口的控件树可能上万节点。全量返回会让响应
	// 撑到几 MB，而对模型有用的通常只是前几十个交互控件。
	ComputerMaxElements = 300
	// ComputerMaxDepth 是元素树的深度上限。
	//
	// 8：超过 8 层通常是框架内部结构（列表项的容器套容器），
	// 对定位交互目标没有帮助。
	ComputerMaxDepth = 8
	// ComputerMaxScrollAmount 是单次滚动的最大格数。
	ComputerMaxScrollAmount = 50
	// ComputerMaxNameChars 是控件名的截断长度。
	ComputerMaxNameChars = 200
	// ComputerMaxIDChars 是 AutomationId / ClassName 的截断长度。
	ComputerMaxIDChars = 120
	// ComputerMaxWindowNameChars 是窗口名的截断长度。
	ComputerMaxWindowNameChars = 200
)

// 滚动方向。
const (
	// ComputerScrollUp 向上滚。
	ComputerScrollUp = "up"
	// ComputerScrollDown 向下滚。
	ComputerScrollDown = "down"
)

// 元素树的上限常量。
const (
	// ComputerElementBudgetReached 表示撞上全局上限。
	ComputerElementBudgetReached = "budget"
	// ComputerElementRequestedReached 表示撞上请求的条数。
	ComputerElementRequestedReached = "requested"
)

// ComputerRect 是控件的屏幕矩形。
type ComputerRect struct {
	X      int
	Y      int
	Width  int
	Height int
}

// Dict 转成对外字典。
func (r ComputerRect) Dict() map[string]any {
	return map[string]any{
		"x":      r.X,
		"y":      r.Y,
		"width":  r.Width,
		"height": r.Height,
	}
}

// BuildComputerRect 由边界构造矩形。
//
// 对应 _rect。**宽高负值夹到 0**：某些控件的
// `BoundingRectangle` 返回左右/上下反了的坐标（尤其是
// 未布局完成时），直接相减会得到负数。
//
// 负宽高传出去会让下游的点击计算变成「点在框外」。
func BuildComputerRect(left, top, right, bottom int) ComputerRect {
	return ComputerRect{
		X:      left,
		Y:      top,
		Width:  maxIntValue(0, right-left),
		Height: maxIntValue(0, bottom-top),
	}
}

// maxIntValue 返回较大值。
func maxIntValue(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// minIntValue 返回较小值。
func minIntValue(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ComputerElement 是元素树里的一个节点。
type ComputerElement struct {
	Role         string
	Name         string
	AutomationID string
	ClassName    string
	Rect         ComputerRect
	// HasRect 表示矩形可用（有些控件没有）。
	HasRect bool
}

// Dict 转成对外字典。
func (e ComputerElement) Dict() map[string]any {
	out := map[string]any{
		"role":          e.Role,
		"name":          e.Name,
		"automation_id": e.AutomationID,
		"class_name":    e.ClassName,
	}
	if e.HasRect {
		out["rect"] = e.Rect.Dict()
	} else {
		out["rect"] = map[string]any{}
	}
	return out
}

// NormalizeComputerElement 归一一个元素节点的文本字段。
//
// 对应 _describe 里的字典构造。**三处不同长度的截断**：
// 名字 200、ID 与类名 120。
//
// 名字更长是因为它是人写的（可能是一整句提示），
// ID 与类名是标识符，120 已经绰绰有余。
func NormalizeComputerElement(role, name, automationID, className string,
	rect ComputerRect, hasRect bool) ComputerElement {

	return ComputerElement{
		Role:         role,
		Name:         truncateRuneText(name, ComputerMaxNameChars),
		AutomationID: truncateRuneText(automationID, ComputerMaxIDChars),
		ClassName:    truncateRuneText(className, ComputerMaxIDChars),
		Rect:         rect,
		HasRect:      hasRect,
	}
}

// ShouldStopElementWalk 判断是否应停止遍历。
//
// 对应 `if len(out) >= _MAX_ELEMENTS or depth > max_depth: return`。
//
// **深度判断用 `>` 而不是 `>=`**：`depth > max_depth` 意味着
// 深度等于上限的节点仍会被收集。这个 `>` 与另一处
// `depth >= max_depth`（决定是否继续递归）成对出现——
// 前者是「要不要收」，后者是「要不要往下走」。
func ShouldStopElementWalk(collected, depth, maxDepth int) bool {
	return collected >= ComputerMaxElements || depth > maxDepth
}

// ShouldRecurseChildren 判断是否继续递归子节点。
//
// 对应 `if depth >= max_depth or len(out) >= _MAX_ELEMENTS: return`
// 之后不再遍历子节点。
func ShouldRecurseChildren(collected, depth, maxDepth int) bool {
	return depth < maxDepth && collected < ComputerMaxElements
}

// ClampComputerDepth 归一请求深度。
//
// 对应 `max(0, min(depth, 8))`。**负数夹到 0**：深度 0
// 表示只要根节点，是一个合法请求。
func ClampComputerDepth(depth int) int {
	return maxIntValue(0, minIntValue(depth, ComputerMaxDepth))
}

// ClampComputerElements 归一请求条数。
//
// 负数或 0 夹到 0（表示「不要元素」是合法的），
// 上限夹到 ComputerMaxElements。
func ClampComputerElements(count int) int {
	return maxIntValue(0, minIntValue(count, ComputerMaxElements))
}

// ComputerState 是一次元素树读取的结果。
type ComputerState struct {
	Window    string
	Elements  []ComputerElement
	Truncated bool
	// Reason 说明为什么截断（budget / requested / 空）。
	Reason string
}

// Dict 转成对外字典。
func (s ComputerState) Dict() map[string]any {
	elements := make([]map[string]any, 0, len(s.Elements))
	for _, element := range s.Elements {
		elements = append(elements, element.Dict())
	}
	out := map[string]any{
		"window":    s.Window,
		"elements":  elements,
		"truncated": s.Truncated,
	}
	if s.Reason != "" {
		out["truncated_reason"] = s.Reason
	}
	return out
}

// BuildComputerState 构造元素树结果。
//
// 对应 _state_sync。**truncated 的两个条件**：
//
//	len(out) > max_elements  → 撞上请求的条数
//	len(out) >= _MAX_ELEMENTS → 撞上全局上限
//
// 两个条件的运算符不同（`>` vs `>=`）：收集阶段在达到
// 全局上限时就停止追加，所以「等于上限」也意味着被截断了。
// 而已收集的数量恰好等于请求条数时，未必还有更多。
func BuildComputerState(windowName string, collected []ComputerElement,
	maxElements int) ComputerState {

	limit := ClampComputerElements(maxElements)
	elements := collected
	reason := ""

	if len(elements) > limit {
		elements = elements[:limit]
		reason = ComputerElementRequestedReached
	}
	if len(collected) >= ComputerMaxElements {
		reason = ComputerElementBudgetReached
	}

	return ComputerState{
		Window:    truncateRuneText(windowName, ComputerMaxWindowNameChars),
		Elements:  elements,
		Truncated: reason != "",
		Reason:    reason,
	}
}

// ---------- 滚动 ----------

// ComputerScrollRequest 是一次滚动请求。
type ComputerScrollRequest struct {
	Direction string
	Amount    int
}

// ClampScrollAmount 归一滚动格数。
//
// 对应 `max(1, min(amount, 50))`。**下限是 1 不是 0**：
// 滚 0 次是个无意义请求，用户传 0 的意思是「用最少的量」，
// 而不是「什么都不做」。
func ClampScrollAmount(amount int) int {
	return maxIntValue(1, minIntValue(amount, ComputerMaxScrollAmount))
}

// NormalizeScrollDirection 归一滚动方向。
//
// 对应 `if direction == "down" ... elif "up" ... else raise`。
// **非法方向返回错误而不是默认值**：静默当成 down 会让
// 「想往上翻却往下翻」，用户看到的是反方向滚动。
func NormalizeScrollDirection(direction string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(direction)) {
	case ComputerScrollUp:
		return ComputerScrollUp, nil
	case ComputerScrollDown:
		return ComputerScrollDown, nil
	default:
		return "", fmt.Errorf("direction must be up or down")
	}
}

// ValidateScroll 校验并归一滚动请求。
func ValidateScroll(direction string, amount int) (ComputerScrollRequest, error) {
	normalized, err := NormalizeScrollDirection(direction)
	if err != nil {
		return ComputerScrollRequest{}, err
	}
	return ComputerScrollRequest{
		Direction: normalized,
		Amount:    ClampScrollAmount(amount),
	}, nil
}

// Dict 转成对外字典。
func (r ComputerScrollRequest) Dict() map[string]any {
	return map[string]any{
		"ok":        true,
		"direction": r.Direction,
		"amount":    r.Amount,
	}
}

// DescribeComputerState 返回元素树结果的一行描述。
func DescribeComputerState(state ComputerState) string {
	desc := fmt.Sprintf("window %q: %d element(s)", state.Window, len(state.Elements))
	if state.Truncated {
		desc += " (truncated: " + state.Reason + ")"
	}
	return desc
}

// DescribeScroll 返回滚动的一行描述。
func DescribeScroll(request ComputerScrollRequest) string {
	return fmt.Sprintf("scroll %s x%d", request.Direction, request.Amount)
}
