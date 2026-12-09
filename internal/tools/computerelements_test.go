package tools

import (
	"strings"
	"testing"
)

func TestComputerConstants(t *testing.T) {
	if ComputerMaxElements != 300 {
		t.Fatalf("元素上限应为 300，实际 %d", ComputerMaxElements)
	}
	if ComputerMaxDepth != 8 {
		t.Fatalf("深度上限应为 8，实际 %d", ComputerMaxDepth)
	}
	if ComputerMaxScrollAmount != 50 {
		t.Fatalf("滚动上限应为 50，实际 %d", ComputerMaxScrollAmount)
	}
	// **三处不同长度的截断**
	if ComputerMaxNameChars != 200 {
		t.Fatalf("名字上限应为 200，实际 %d", ComputerMaxNameChars)
	}
	if ComputerMaxIDChars != 120 {
		t.Fatalf("ID 上限应为 120，实际 %d", ComputerMaxIDChars)
	}
	if ComputerMaxNameChars <= ComputerMaxIDChars {
		t.Fatal("名字上限应宽于 ID")
	}
}

// ---------- 矩形 ----------

func TestBuildComputerRect(t *testing.T) {
	rect := BuildComputerRect(10, 20, 110, 220)

	if rect.X != 10 || rect.Y != 20 {
		t.Fatalf("原点不对：%+v", rect)
	}
	if rect.Width != 100 || rect.Height != 200 {
		t.Fatalf("尺寸不对：%+v", rect)
	}
}

// **负宽高夹到 0**。
func TestBuildComputerRectNegative(t *testing.T) {
	// 左右反了
	rect := BuildComputerRect(100, 200, 50, 100)

	if rect.Width != 0 {
		t.Fatalf("负宽应夹到 0：%d", rect.Width)
	}
	if rect.Height != 0 {
		t.Fatalf("负高应夹到 0：%d", rect.Height)
	}
	// 原点应保留原值
	if rect.X != 100 || rect.Y != 200 {
		t.Fatalf("原点应保留：%+v", rect)
	}
}

// 零尺寸是合法的。
func TestBuildComputerRectZero(t *testing.T) {
	rect := BuildComputerRect(5, 5, 5, 5)

	if rect.Width != 0 || rect.Height != 0 {
		t.Fatalf("应是零尺寸：%+v", rect)
	}
}

func TestComputerRectDict(t *testing.T) {
	dict := BuildComputerRect(1, 2, 3, 4).Dict()

	if dict["x"] != 1 || dict["width"] != 2 {
		t.Fatalf("字典不对：%v", dict)
	}
}

// ---------- 元素 ----------

// **三处不同长度的截断**。
func TestNormalizeComputerElement(t *testing.T) {
	longName := strings.Repeat("n", ComputerMaxNameChars+50)
	longID := strings.Repeat("i", ComputerMaxIDChars+50)

	element := NormalizeComputerElement("Button", longName, longID, longID,
		BuildComputerRect(0, 0, 10, 10), true)

	if len([]rune(element.Name)) != ComputerMaxNameChars {
		t.Fatalf("名字应截到 %d：%d", ComputerMaxNameChars, len([]rune(element.Name)))
	}
	if len([]rune(element.AutomationID)) != ComputerMaxIDChars {
		t.Fatalf("ID 应截到 %d：%d", ComputerMaxIDChars, len([]rune(element.AutomationID)))
	}
	if len([]rune(element.ClassName)) != ComputerMaxIDChars {
		t.Fatalf("类名应截到 %d：%d", ComputerMaxIDChars, len([]rune(element.ClassName)))
	}
}

// 短文本不该被改。
func TestNormalizeComputerElementShort(t *testing.T) {
	element := NormalizeComputerElement("Button", "OK", "btn1", "TButton",
		ComputerRect{}, false)

	if element.Name != "OK" || element.AutomationID != "btn1" {
		t.Fatalf("不该改：%+v", element)
	}
}

func TestComputerElementDict(t *testing.T) {
	// 有矩形
	withRect := ComputerElement{
		Role: "Button", Name: "OK", HasRect: true,
		Rect: BuildComputerRect(1, 2, 11, 22),
	}
	dict := withRect.Dict()
	rect := dict["rect"].(map[string]any)
	if rect["width"] != 10 {
		t.Fatalf("矩形不对：%v", rect)
	}

	// **无矩形时给空对象**
	noRect := ComputerElement{Role: "Pane", HasRect: false}
	if len(noRect.Dict()["rect"].(map[string]any)) != 0 {
		t.Fatalf("应是空对象：%v", noRect.Dict()["rect"])
	}
}

// ---------- 遍历控制 ----------

// **`>` 而不是 `>=`**：深度等于上限的节点仍被收集。
func TestShouldStopElementWalk(t *testing.T) {
	// 深度未超
	if ShouldStopElementWalk(0, ComputerMaxDepth, ComputerMaxDepth) {
		t.Fatal("深度等于上限不该停止")
	}
	// **超一层才停**
	if !ShouldStopElementWalk(0, ComputerMaxDepth+1, ComputerMaxDepth) {
		t.Fatal("超过一层应停止")
	}

	// 元素撞上限
	if !ShouldStopElementWalk(ComputerMaxElements, 0, ComputerMaxDepth) {
		t.Fatal("元素撞上限应停止")
	}
	if ShouldStopElementWalk(ComputerMaxElements-1, 0, ComputerMaxDepth) {
		t.Fatal("未撞上限不该停止")
	}
}

// 递归用 `depth < max_depth`。
func TestShouldRecurseChildren(t *testing.T) {
	// 未到上限
	if !ShouldRecurseChildren(0, 0, ComputerMaxDepth) {
		t.Fatal("应递归")
	}
	// 到上限
	if ShouldRecurseChildren(0, ComputerMaxDepth, ComputerMaxDepth) {
		t.Fatal("不该递归")
	}
	// 元素撞上限
	if ShouldRecurseChildren(ComputerMaxElements, 0, ComputerMaxDepth) {
		t.Fatal("撞上限不该递归")
	}
}

// **两处判断在边界上方向相反**。
func TestWalkBoundarySemantics(t *testing.T) {
	depth := ComputerMaxDepth

	// 收集：深度=上限时仍收
	if ShouldStopElementWalk(0, depth, ComputerMaxDepth) {
		t.Fatal("应仍收集")
	}
	// 递归：深度=上限时不再往下走
	if ShouldRecurseChildren(0, depth, ComputerMaxDepth) {
		t.Fatal("不该递归")
	}
}

// 深度归一。
func TestClampComputerDepth(t *testing.T) {
	if got := ClampComputerDepth(0); got != 0 {
		t.Fatalf("0 应保留：%d", got)
	}
	if got := ClampComputerDepth(-5); got != 0 {
		t.Fatalf("负数应夹到 0：%d", got)
	}
	if got := ClampComputerDepth(100); got != ComputerMaxDepth {
		t.Fatalf("应夹到 %d：%d", ComputerMaxDepth, got)
	}
	if got := ClampComputerDepth(3); got != 3 {
		t.Fatalf("应保留：%d", got)
	}
}

func TestClampComputerElements(t *testing.T) {
	if got := ClampComputerElements(-1); got != 0 {
		t.Fatalf("负数应夹到 0：%d", got)
	}
	if got := ClampComputerElements(500); got != ComputerMaxElements {
		t.Fatalf("应夹到 %d：%d", ComputerMaxElements, got)
	}
	if got := ClampComputerElements(50); got != 50 {
		t.Fatalf("应保留：%d", got)
	}
}

// ---------- 结果构造 ----------

func TestBuildComputerState(t *testing.T) {
	collected := make([]ComputerElement, 5)
	for i := range collected {
		collected[i] = ComputerElement{Role: "Button"}
	}

	state := BuildComputerState("My Window", collected, 10)

	if len(state.Elements) != 5 {
		t.Fatalf("应是 5：%d", len(state.Elements))
	}
	if state.Truncated {
		t.Fatal("不该截断")
	}
	if state.Window != "My Window" {
		t.Fatalf("窗口名不对：%q", state.Window)
	}
}

// **撞请求条数**。
func TestBuildComputerStateRequestedLimit(t *testing.T) {
	collected := make([]ComputerElement, 10)
	state := BuildComputerState("W", collected, 3)

	if len(state.Elements) != 3 {
		t.Fatalf("应截到 3：%d", len(state.Elements))
	}
	if !state.Truncated {
		t.Fatal("应标记截断")
	}
	if state.Reason != ComputerElementRequestedReached {
		t.Fatalf("原因不对：%q", state.Reason)
	}
}

// **撞全局上限**（`>=` 语义）。
func TestBuildComputerStateBudget(t *testing.T) {
	collected := make([]ComputerElement, ComputerMaxElements)
	state := BuildComputerState("W", collected, 1000)

	if !state.Truncated {
		t.Fatal("应标记截断")
	}
	if state.Reason != ComputerElementBudgetReached {
		t.Fatalf("原因不对：%q", state.Reason)
	}
}

// 全局上限优先于请求条数。
func TestBuildComputerStateBudgetWins(t *testing.T) {
	collected := make([]ComputerElement, ComputerMaxElements)
	state := BuildComputerState("W", collected, 10)

	// 两者都触发，原因应是全局预算
	if state.Reason != ComputerElementBudgetReached {
		t.Fatalf("全局预算应优先：%q", state.Reason)
	}
}

// 窗口名要截断。
func TestBuildComputerStateWindowName(t *testing.T) {
	long := strings.Repeat("w", ComputerMaxWindowNameChars+50)
	state := BuildComputerState(long, nil, 10)

	if len([]rune(state.Window)) != ComputerMaxWindowNameChars {
		t.Fatalf("窗口名应截断：%d", len([]rune(state.Window)))
	}
}

func TestComputerStateDict(t *testing.T) {
	state := ComputerState{
		Window:    "W",
		Elements:  []ComputerElement{{Role: "Button", HasRect: true}},
		Truncated: true,
		Reason:    ComputerElementBudgetReached,
	}

	dict := state.Dict()
	if dict["window"] != "W" {
		t.Fatalf("window 不对：%v", dict)
	}
	if dict["truncated"] != true {
		t.Fatalf("truncated 不对：%v", dict)
	}
	if dict["truncated_reason"] != ComputerElementBudgetReached {
		t.Fatalf("reason 不对：%v", dict)
	}

	// 未截断时省略原因
	clean := ComputerState{Window: "W"}
	if _, exists := clean.Dict()["truncated_reason"]; exists {
		t.Fatal("不该有原因")
	}
}

// ---------- 滚动 ----------

// **下限是 1 不是 0**。
func TestClampScrollAmount(t *testing.T) {
	if got := ClampScrollAmount(0); got != 1 {
		t.Fatalf("0 应变成 1：%d", got)
	}
	if got := ClampScrollAmount(-10); got != 1 {
		t.Fatalf("负数应变成 1：%d", got)
	}
	if got := ClampScrollAmount(10); got != 10 {
		t.Fatalf("应保留：%d", got)
	}
	if got := ClampScrollAmount(1000); got != ComputerMaxScrollAmount {
		t.Fatalf("应夹到 %d：%d", ComputerMaxScrollAmount, got)
	}
}

// **非法方向报错而不是默认值**。
func TestNormalizeScrollDirection(t *testing.T) {
	if got, err := NormalizeScrollDirection("up"); err != nil || got != "up" {
		t.Fatalf("up 应通过：%q/%v", got, err)
	}
	if got, err := NormalizeScrollDirection("down"); err != nil || got != "down" {
		t.Fatalf("down 应通过：%q/%v", got, err)
	}

	// 归一
	if got, _ := NormalizeScrollDirection("  UP  "); got != "up" {
		t.Fatalf("应归一：%q", got)
	}

	// **非法值报错**
	for _, bad := range []string{"left", "right", "", "updown"} {
		if _, err := NormalizeScrollDirection(bad); err == nil {
			t.Errorf("%q 应报错", bad)
		}
	}

	_, err := NormalizeScrollDirection("left")
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "up or down") {
		t.Fatalf("应说明：%v", err)
	}
}

func TestValidateScroll(t *testing.T) {
	request, err := ValidateScroll("down", 0)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if request.Direction != "down" {
		t.Fatalf("方向不对：%q", request.Direction)
	}
	// **0 变成 1**
	if request.Amount != 1 {
		t.Fatalf("数量应夹到 1：%d", request.Amount)
	}

	// 非法方向
	if _, err := ValidateScroll("sideways", 5); err == nil {
		t.Fatal("应报错")
	}
}

func TestComputerScrollRequestDict(t *testing.T) {
	request, _ := ValidateScroll("up", 5)
	dict := request.Dict()

	if dict["ok"] != true {
		t.Fatalf("ok 不对：%v", dict)
	}
	if dict["direction"] != "up" {
		t.Fatalf("direction 不对：%v", dict)
	}
	if dict["amount"] != 5 {
		t.Fatalf("amount 不对：%v", dict)
	}
}

func TestDescribeScroll(t *testing.T) {
	request, _ := ValidateScroll("down", 3)
	desc := DescribeScroll(request)

	if !strings.Contains(desc, "down") || !strings.Contains(desc, "3") {
		t.Fatalf("描述不对：%q", desc)
	}
}

func TestDescribeComputerState(t *testing.T) {
	state := BuildComputerState("W", []ComputerElement{{Role: "Button"}}, 10)
	desc := DescribeComputerState(state)

	if !strings.Contains(desc, "1 element") {
		t.Fatalf("应含数量：%q", desc)
	}

	// 截断时说明原因
	truncated := BuildComputerState("W", make([]ComputerElement, 10), 3)
	desc = DescribeComputerState(truncated)
	if !strings.Contains(desc, "truncated") {
		t.Fatalf("应说明截断：%q", desc)
	}
}

// ---------- 端到端 ----------

// 元素树读取的完整链路。
func TestComputerStateEndToEnd(t *testing.T) {
	// 1. 归一深度与条数
	depth := ClampComputerDepth(100)
	if depth != ComputerMaxDepth {
		t.Fatalf("深度应夹到 %d：%d", ComputerMaxDepth, depth)
	}

	// 2. 模拟遍历：深度 0..9，每层一个节点
	collected := make([]ComputerElement, 0, 20)
	for level := 0; level <= ComputerMaxDepth+1; level++ {
		if ShouldStopElementWalk(len(collected), level, depth) {
			break
		}
		collected = append(collected, NormalizeComputerElement(
			"Button", "Node", "", "", BuildComputerRect(0, 0, 10, 10), true))
		if !ShouldRecurseChildren(len(collected), level, depth) {
			break
		}
	}

	// **深度 0..8 共 9 个节点被收集**
	if len(collected) != ComputerMaxDepth+1 {
		t.Fatalf("应收集 %d 个：%d", ComputerMaxDepth+1, len(collected))
	}

	// 3. 构造结果
	state := BuildComputerState("Test Window", collected, 100)

	if state.Truncated {
		t.Fatal("不该截断")
	}
	if len(state.Elements) != ComputerMaxDepth+1 {
		t.Fatalf("元素数不对：%d", len(state.Elements))
	}
}

// 滚动的完整链路。
func TestScrollEndToEnd(t *testing.T) {
	// 1. 用户传 0（想用最少量）
	request, err := ValidateScroll("down", 0)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **变成 1**
	if request.Amount != 1 {
		t.Fatalf("应是 1：%d", request.Amount)
	}

	// 2. 用户传超大值
	request, _ = ValidateScroll("up", 999)
	if request.Amount != ComputerMaxScrollAmount {
		t.Fatalf("应夹到 %d：%d", ComputerMaxScrollAmount, request.Amount)
	}

	// 3. 用户传非法方向 → 报错，不静默执行
	if _, err := ValidateScroll("diagonal", 5); err == nil {
		t.Fatal("应报错")
	}

	// 4. 结果字典
	dict := request.Dict()
	if dict["ok"] != true || dict["direction"] != "up" {
		t.Fatalf("结果不对：%v", dict)
	}
}
