package tools

import (
	"strings"
	"testing"
)

func TestComputerInputConstants(t *testing.T) {
	if ComputerMaxKeysChars != 120 {
		t.Fatalf("按键上限不对：%d", ComputerMaxKeysChars)
	}
	if ComputerMaxTextChars != 200 {
		t.Fatalf("文本上限不对：%d", ComputerMaxTextChars)
	}
	if ComputerMaxValueChars != 200 {
		t.Fatalf("值上限不对：%d", ComputerMaxValueChars)
	}
	if ComputerControlSearchDepth != 12 {
		t.Fatalf("搜索深度不对：%d", ComputerControlSearchDepth)
	}
	if ComputerWindowControlType != "WindowControl" {
		t.Fatalf("窗口类型名不对：%q", ComputerWindowControlType)
	}
	if ComputerScreenshotMIME != "image/png" {
		t.Fatalf("MIME 不对：%q", ComputerScreenshotMIME)
	}
}

// ---------- 控件查找 ----------

// **两个都空时不需要查找**。
func TestComputerFindInputNeedsLookup(t *testing.T) {
	// 都不空
	if !(ComputerFindInput{Name: "ok"}).NeedsControlLookup() {
		t.Fatal("有 name 应查找")
	}
	if !(ComputerFindInput{AutomationID: "btn1"}).NeedsControlLookup() {
		t.Fatal("有 id 应查找")
	}

	// **都空 → 用根控件**
	if (ComputerFindInput{Window: "记事本"}).NeedsControlLookup() {
		t.Fatal("只有 window 不该查找")
	}
	if (ComputerFindInput{}).NeedsControlLookup() {
		t.Fatal("全空不该查找")
	}
}

// **只列非空部分**。
func TestDescribeComputerFind(t *testing.T) {
	// 三样都有
	desc := DescribeComputerFind(ComputerFindInput{
		Window: "记事本", Name: "保存", AutomationID: "btn-save",
	})
	for _, expected := range []string{
		`window="记事本"`, `name="保存"`, `automation_id="btn-save"`,
	} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}

	// **只有 name**
	desc = DescribeComputerFind(ComputerFindInput{Name: "确定"})
	if desc != `name="确定"` {
		t.Fatalf("应只有 name：%q", desc)
	}
	if strings.Contains(desc, "window=") {
		t.Fatalf("不该有空的 window：%q", desc)
	}

	// 全空
	if got := DescribeComputerFind(ComputerFindInput{}); got != "" {
		t.Fatalf("应是空：%q", got)
	}
}

func TestComputerControlNotFound(t *testing.T) {
	// 带目标
	msg := ComputerControlNotFound(ComputerFindInput{
		Window: "记事本", Name: "保存",
	})
	if !strings.Contains(msg, "control not found") {
		t.Fatalf("应含前缀：%q", msg)
	}
	if !strings.Contains(msg, "保存") {
		t.Fatalf("应含查找目标：%q", msg)
	}

	// 无目标
	if got := ComputerControlNotFound(ComputerFindInput{}); got != "control not found" {
		t.Fatalf("不该有冒号后缀：%q", got)
	}
}

func TestComputerWindowNotFound(t *testing.T) {
	msg := ComputerWindowNotFound("记事本")

	if msg != `window not found: "记事本"` {
		t.Fatalf("格式不对：%q", msg)
	}
}

// ---------- 窗口过滤 ----------

// **两道过滤**。
func TestShouldIncludeComputerWindow(t *testing.T) {
	// 通过
	if !ShouldIncludeComputerWindow(ComputerWindowCandidate{
		ControlType: "WindowControl", Name: "记事本",
	}) {
		t.Fatal("应保留")
	}

	// **类型不对**
	if ShouldIncludeComputerWindow(ComputerWindowCandidate{
		ControlType: "PaneControl", Name: "面板",
	}) {
		t.Fatal("不该保留")
	}
	// **类型用相等而不是包含**
	if ShouldIncludeComputerWindow(ComputerWindowCandidate{
		ControlType: "WindowControlEx", Name: "x",
	}) {
		t.Fatal("不该用包含匹配")
	}
	// **名字空**
	if ShouldIncludeComputerWindow(ComputerWindowCandidate{
		ControlType: "WindowControl", Name: "",
	}) {
		t.Fatal("无名字不该保留")
	}
}

// **三处截断**。
func TestBuildComputerWindowList(t *testing.T) {
	longName := strings.Repeat("窗", 300)
	longClass := strings.Repeat("c", 200)

	windows := BuildComputerWindowList([]ComputerWindowCandidate{
		{
			ControlType: "WindowControl", Name: longName,
			ClassName: longClass, AutomationID: longClass, Handle: 42,
		},
		// 被过滤
		{ControlType: "PaneControl", Name: "面板"},
		{ControlType: "WindowControl", Name: ""},
	})

	if len(windows) != 1 {
		t.Fatalf("应只 1 个：%d", len(windows))
	}
	// **name 截到 200 字符**
	if len([]rune(windows[0].Name)) != ComputerMaxNameChars {
		t.Fatalf("name 应截到 200：%d", len([]rune(windows[0].Name)))
	}
	// **class 截到 120**
	if len(windows[0].ClassName) != ComputerMaxIDChars {
		t.Fatalf("class 应截到 120：%d", len(windows[0].ClassName))
	}
	if len(windows[0].AutomationID) != ComputerMaxIDChars {
		t.Fatalf("id 应截到 120：%d", len(windows[0].AutomationID))
	}
	if windows[0].Handle != 42 {
		t.Fatalf("句柄不对：%d", windows[0].Handle)
	}
}

// **整个列表截到 300**。
func TestBuildComputerWindowListBounds(t *testing.T) {
	candidates := make([]ComputerWindowCandidate, 400)
	for index := range candidates {
		candidates[index] = ComputerWindowCandidate{
			ControlType: "WindowControl", Name: "w",
		}
	}

	windows := BuildComputerWindowList(candidates)

	if len(windows) != ComputerMaxElements {
		t.Fatalf("应截到 300：%d", len(windows))
	}
}

// Dict 形状。
func TestComputerWindowInfoDict(t *testing.T) {
	info := ComputerWindowInfo{
		Name: "记事本", ClassName: "Notepad", AutomationID: "np",
		Handle: 100, Rect: ComputerRect{X: 1, Y: 2, Width: 3, Height: 4},
	}

	dict := info.Dict()

	// **五个键**
	if len(dict) != 5 {
		t.Fatalf("应有 5 个键：%d", len(dict))
	}
	if dict["name"] != "记事本" {
		t.Fatalf("name 不对：%v", dict["name"])
	}
	if dict["handle"] != int64(100) {
		t.Fatalf("handle 不对：%v", dict["handle"])
	}
}

// ---------- 点击规划 ----------

// **坐标优先**。
func TestPlanComputerClick(t *testing.T) {
	// 坐标有效 → 坐标点击（即使同时给了控件名）
	plan, err := PlanComputerClick(ComputerFindInput{
		Window: "记事本", Name: "保存",
	}, 100, 200)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if plan.Mode != ComputerClickCoordinate {
		t.Fatalf("应走坐标：%q", plan.Mode)
	}
	if plan.X != 100 || plan.Y != 200 {
		t.Fatalf("坐标不对：%d %d", plan.X, plan.Y)
	}

	// 无坐标 → 控件查找
	plan, err = PlanComputerClick(ComputerFindInput{Window: "记事本"}, 0, 0)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if plan.Mode != ComputerClickControl {
		t.Fatalf("应走控件：%q", plan.Mode)
	}
	if plan.Lookup.Window != "记事本" {
		t.Fatalf("查找输入不对：%+v", plan.Lookup)
	}
}

// **全空 → 报错并给指路**。
func TestPlanComputerClickNeedsTarget(t *testing.T) {
	_, err := PlanComputerClick(ComputerFindInput{}, 0, 0)

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "provide window/name/automation_id or x/y") {
		t.Fatalf("消息不对：%v", err)
	}
}

// **`x > 0 && y > 0` 而不是 `>= 0`**。
func TestPlanComputerClickZeroCoordinate(t *testing.T) {
	// x=0 不算有效坐标
	_, err := PlanComputerClick(ComputerFindInput{}, 0, 100)
	if err == nil {
		t.Fatal("x=0 应视为未给坐标")
	}

	// y=0 同样
	_, err = PlanComputerClick(ComputerFindInput{}, 100, 0)
	if err == nil {
		t.Fatal("y=0 应视为未给坐标")
	}

	// 负数
	_, err = PlanComputerClick(ComputerFindInput{}, -10, -10)
	if err == nil {
		t.Fatal("负数应视为未给坐标")
	}
}

// **回退方案**。
func TestComputerClickFallbackPlan(t *testing.T) {
	// 有可点位置
	plan, ok := ComputerClickFallbackPlan(50, 60, true)
	if !ok {
		t.Fatal("应给出回退")
	}
	if plan.Mode != ComputerClickFallback {
		t.Fatalf("模式不对：%q", plan.Mode)
	}
	if plan.X != 50 || plan.Y != 60 {
		t.Fatalf("坐标不对：%d %d", plan.X, plan.Y)
	}

	// **没有可点位置 → 无回退**
	_, ok = ComputerClickFallbackPlan(0, 0, false)
	if ok {
		t.Fatal("不该有回退")
	}
}

// ---------- SetValue 与输入 ----------

// **截断回包而不是写入值**。
func TestBuildComputerSetValueResult(t *testing.T) {
	long := strings.Repeat("值", 300)

	result := BuildComputerSetValueResult(long)

	if len([]rune(result.Value)) != ComputerMaxValueChars {
		t.Fatalf("应截到 200 字符：%d", len([]rune(result.Value)))
	}
	dict := result.Dict()
	if dict["ok"] != true {
		t.Fatalf("ok 不对：%v", dict["ok"])
	}
}

func TestComputerSetValueUnsupported(t *testing.T) {
	msg := ComputerSetValueUnsupported()

	if !strings.Contains(msg, "does not support SetValue") {
		t.Fatalf("应说明原因：%q", msg)
	}
	// **必须给替代方案**
	if !strings.Contains(msg, "use computer_type instead") {
		t.Fatalf("应指路：%q", msg)
	}
}

func TestBuildComputerTypeResult(t *testing.T) {
	long := strings.Repeat("文", 300)

	dict := BuildComputerTypeResult(long)

	text, _ := dict["text"].(string)
	if len([]rune(text)) != ComputerMaxTextChars {
		t.Fatalf("应截到 200：%d", len([]rune(text)))
	}
}

func TestBuildComputerKeyResult(t *testing.T) {
	long := strings.Repeat("k", 200)

	dict := BuildComputerKeyResult(long)

	keys, _ := dict["keys"].(string)
	if len([]rune(keys)) != ComputerMaxKeysChars {
		t.Fatalf("应截到 120：%d", len([]rune(keys)))
	}
}

// ---------- 截图 ----------

// **五个字段**。
func TestBuildComputerScreenshotResult(t *testing.T) {
	data := []byte("PNGDATA")

	result := BuildComputerScreenshotResult(data, 1920, 1080, func(raw []byte) string {
		return "base64:" + string(raw)
	})

	dict := result.Dict()

	if len(dict) != 5 {
		t.Fatalf("应有 5 个键：%d", len(dict))
	}
	if dict["mime"] != ComputerScreenshotMIME {
		t.Fatalf("mime 不对：%v", dict["mime"])
	}
	if dict["bytes"] != len(data) {
		t.Fatalf("bytes 不对：%v", dict["bytes"])
	}
	if dict["width"] != 1920 || dict["height"] != 1080 {
		t.Fatalf("尺寸不对：%v %v", dict["width"], dict["height"])
	}
	if dict["image_base64"] != "base64:PNGDATA" {
		t.Fatalf("base64 不对：%v", dict["image_base64"])
	}
}

// nil 编码器安全。
func TestBuildComputerScreenshotResultNilEncoder(t *testing.T) {
	result := BuildComputerScreenshotResult([]byte("x"), 10, 20, nil)

	if result.Base64 != "" {
		t.Fatalf("应是空：%q", result.Base64)
	}
	// **其他字段仍应有值**
	if result.Bytes != 1 {
		t.Fatalf("bytes 不对：%d", result.Bytes)
	}
}

// **错误里带上实际平台**。
func TestComputerPlatformError(t *testing.T) {
	msg := ComputerPlatformError("linux")

	if !strings.Contains(msg, "Windows-only") {
		t.Fatalf("应说明限制：%q", msg)
	}
	if !strings.Contains(msg, "linux") {
		t.Fatalf("应含实际平台：%q", msg)
	}
}

// ---------- 描述 ----------

func TestDescribeComputerClickPlan(t *testing.T) {
	// 坐标
	desc := DescribeComputerClickPlan(ComputerClickPlan{
		Mode: ComputerClickCoordinate, X: 10, Y: 20,
	})
	if !strings.Contains(desc, "(10, 20)") {
		t.Fatalf("应含坐标：%q", desc)
	}

	// 回退
	desc = DescribeComputerClickPlan(ComputerClickPlan{
		Mode: ComputerClickFallback, X: 30, Y: 40,
	})
	if !strings.Contains(desc, "fallback") {
		t.Fatalf("应说回退：%q", desc)
	}

	// 控件
	desc = DescribeComputerClickPlan(ComputerClickPlan{
		Mode:   ComputerClickControl,
		Lookup: ComputerFindInput{Name: "保存"},
	})
	if !strings.Contains(desc, `name="保存"`) {
		t.Fatalf("应含查找目标：%q", desc)
	}
}

func TestDescribeComputerWindowList(t *testing.T) {
	if got := DescribeComputerWindowList(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说无：%q", got)
	}

	desc := DescribeComputerWindowList([]ComputerWindowInfo{{Name: "a"}, {Name: "b"}})
	if !strings.Contains(desc, "2 window") {
		t.Fatalf("应含数量：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次点击的完整规划链。
func TestComputerClickEndToEnd(t *testing.T) {
	// 1. **没给目标**
	if _, err := PlanComputerClick(ComputerFindInput{}, 0, 0); err == nil {
		t.Fatal("应报错")
	}

	// 2. 给控件名
	plan, err := PlanComputerClick(ComputerFindInput{Name: "保存"}, 0, 0)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if plan.Mode != ComputerClickControl {
		t.Fatalf("应走控件：%q", plan.Mode)
	}

	// 3. 查找失败 → 错误消息含目标
	msg := ComputerControlNotFound(plan.Lookup)
	if !strings.Contains(msg, "保存") {
		t.Fatalf("应含目标：%q", msg)
	}

	// 4. **控件不支持 Click → 回退坐标**
	fallbackPlan, ok := ComputerClickFallbackPlan(300, 400, true)
	if !ok {
		t.Fatal("应给出回退")
	}
	if fallbackPlan.Mode != ComputerClickFallback {
		t.Fatalf("模式不对：%q", fallbackPlan.Mode)
	}

	// 5. **连可点位置都没有 → 只能报错**
	if _, ok := ComputerClickFallbackPlan(0, 0, false); ok {
		t.Fatal("不该有回退")
	}
}

// 窗口枚举的完整链。
func TestComputerWindowListEndToEnd(t *testing.T) {
	candidates := []ComputerWindowCandidate{
		{ControlType: "WindowControl", Name: "记事本", Handle: 1,
			Rect: ComputerRect{X: 0, Y: 0, Width: 800, Height: 600}},
		{ControlType: "PaneControl", Name: "面板", Handle: 2},
		{ControlType: "WindowControl", Name: "", Handle: 3},
		{ControlType: "WindowControl", Name: "浏览器", Handle: 4,
			Rect: ComputerRect{X: 100, Y: 100, Width: 1920, Height: 1080}},
	}

	windows := BuildComputerWindowList(candidates)

	// **只保留两个有名字的 WindowControl**
	if len(windows) != 2 {
		t.Fatalf("应保留 2 个：%d", len(windows))
	}
	if windows[0].Name != "记事本" {
		t.Fatalf("第一个不对：%q", windows[0].Name)
	}
	if windows[1].Handle != 4 {
		t.Fatalf("第二个不对：%d", windows[1].Handle)
	}

	// 描述
	desc := DescribeComputerWindowList(windows)
	if !strings.Contains(desc, "2 window") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 输入类操作的完整链。
func TestComputerInputEndToEnd(t *testing.T) {
	// 1. type
	typeResult := BuildComputerTypeResult("你好世界")
	if typeResult["text"] != "你好世界" {
		t.Fatalf("文本不对：%v", typeResult["text"])
	}

	// 2. key
	keyResult := BuildComputerKeyResult("^s")
	if keyResult["keys"] != "^s" {
		t.Fatalf("按键不对：%v", keyResult["keys"])
	}

	// 3. set_value 成功
	valueResult := BuildComputerSetValueResult("新值")
	if valueResult.Dict()["value"] != "新值" {
		t.Fatalf("值不对：%v", valueResult.Dict())
	}

	// 4. **set_value 不支持 → 指路到 type**
	if !strings.Contains(ComputerSetValueUnsupported(), "computer_type") {
		t.Fatal("应指路")
	}

	// 5. 截图
	shot := BuildComputerScreenshotResult([]byte("png"), 800, 600,
		func(raw []byte) string { return "encoded" })
	if shot.Width != 800 {
		t.Fatalf("宽度不对：%d", shot.Width)
	}
}
