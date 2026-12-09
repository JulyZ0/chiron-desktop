package tools

import (
	"errors"
	"strings"
	"testing"
)

func TestSkillRunConstants(t *testing.T) {
	// 四种执行类型
	if len(SkillExecTypes) != 4 {
		t.Fatalf("应有 4 种：%v", SkillExecTypes)
	}
	for _, name := range []string{SkillExecPrompt, SkillExecPython, SkillExecShell, SkillExecHTTP} {
		if !IsValidSkillExecType(name) {
			t.Errorf("%q 应合法", name)
		}
	}
	// **skill / skills 不是合法执行类型**
	if IsValidSkillExecType("skills") {
		t.Fatal("skills 不该合法")
	}
	if SkillRunToolName != "skill_run" {
		t.Fatalf("工具名不对：%q", SkillRunToolName)
	}
}

func TestSkillErrorMessages(t *testing.T) {
	if got := SkillNotFoundMessage("my-skill"); !strings.Contains(got, "my-skill") {
		t.Fatalf("应含名字：%q", got)
	}
	if got := SkillDisabledMessage("x"); !strings.Contains(got, "disabled") {
		t.Fatalf("应说明禁用：%q", got)
	}
	if got := SkillUnsupportedMessage("bogus"); !strings.Contains(got, "bogus") {
		t.Fatalf("应含类型：%q", got)
	}
}

// ---------- 参数解析 ----------

func TestParseSkillParamsJSON(t *testing.T) {
	params := ParseSkillParams(`{"city":"北京","days":3}`)

	if params["city"] != "北京" {
		t.Fatalf("city 不对：%v", params)
	}
	if params["days"] != float64(3) {
		t.Fatalf("days 不对：%v", params["days"])
	}
}

// **解析失败 → 包成 input**。
func TestParseSkillParamsNonJSON(t *testing.T) {
	params := ParseSkillParams("明天天气怎么样")

	if params["input"] != "明天天气怎么样" {
		t.Fatalf("应包成 input：%v", params)
	}
}

// **解析出非对象 → 也包成 input**。
func TestParseSkillParamsNonObjectJSON(t *testing.T) {
	// JSON 数组
	params := ParseSkillParams(`[1,2,3]`)
	if _, exists := params["input"]; !exists {
		t.Fatalf("应包成 input：%v", params)
	}

	// JSON 字符串
	params = ParseSkillParams(`"just a string"`)
	if _, exists := params["input"]; !exists {
		t.Fatalf("应包成 input：%v", params)
	}
}

// nil 与空。
func TestParseSkillParamsEmpty(t *testing.T) {
	if params := ParseSkillParams(nil); len(params) != 0 {
		t.Fatalf("nil 应是空：%v", params)
	}
	// **空字符串不是合法 JSON 对象 → 包成 input**
	params := ParseSkillParams("")
	if params["input"] != "" {
		t.Fatalf("空字符串应包成 input：%v", params)
	}
}

// 对象原样。
func TestParseSkillParamsObject(t *testing.T) {
	original := map[string]any{"a": 1}
	params := ParseSkillParams(original)

	if params["a"] != 1 {
		t.Fatalf("应原样：%v", params)
	}
}

// 其他类型包成 input。
func TestParseSkillParamsOther(t *testing.T) {
	params := ParseSkillParams(42)
	if params["input"] != 42 {
		t.Fatalf("应包成 input：%v", params)
	}
}

// ---------- 模板渲染 ----------

func TestRenderSkillTemplate(t *testing.T) {
	rendered := RenderSkillTemplate(
		"查询 {city} 未来 {days} 天的天气",
		map[string]any{"city": "北京", "days": 3},
		nil,
	)

	if rendered != "查询 北京 未来 3 天的天气" {
		t.Fatalf("渲染不对：%q", rendered)
	}
}

// **默认值来自声明**。
func TestRenderSkillTemplateDefaults(t *testing.T) {
	parameters := []SkillParameter{
		{Name: "city", Default: "上海", HasDefault: true},
		{Name: "days", Default: 7, HasDefault: true},
	}

	rendered := RenderSkillTemplate("查询 {city} 未来 {days} 天", nil, parameters)

	if rendered != "查询 上海 未来 7 天" {
		t.Fatalf("应用默认值：%q", rendered)
	}
}

// **调用参数覆盖默认值**。
func TestRenderSkillTemplateOverride(t *testing.T) {
	parameters := []SkillParameter{
		{Name: "city", Default: "上海", HasDefault: true},
	}

	rendered := RenderSkillTemplate("查询 {city}", map[string]any{"city": "深圳"}, parameters)

	if rendered != "查询 深圳" {
		t.Fatalf("应覆盖：%q", rendered)
	}
}

// **只有 HasDefault 时才取默认值**。
func TestRenderSkillTemplateNoDefault(t *testing.T) {
	parameters := []SkillParameter{
		{Name: "city", Default: "值但不该用", HasDefault: false},
	}

	rendered := RenderSkillTemplate("查询 {city}", nil, parameters)

	// 占位符应保留
	if rendered != "查询 {city}" {
		t.Fatalf("不该替换：%q", rendered)
	}
}

// **未在参数里的占位符保留**。
func TestRenderSkillTemplateUnknownPlaceholder(t *testing.T) {
	rendered := RenderSkillTemplate("查 {city} 和 {unknown}", map[string]any{"city": "北京"}, nil)

	if !strings.Contains(rendered, "北京") {
		t.Fatalf("已知应替换：%q", rendered)
	}
	if !strings.Contains(rendered, "{unknown}") {
		t.Fatalf("未知应保留：%q", rendered)
	}
}

// **顺序替换：后面注入的占位符会被替换**。
//
// 这是源实现的真实语义（不是我们想要的严格性），
// 但改成一遍扫描会改变可观测行为。
func TestRenderSkillTemplateSequentialReplace(t *testing.T) {
	// a 的值里含 {b}，b 在 a 之后处理
	rendered := RenderSkillTemplate(
		"值：{a}",
		map[string]any{"a": "含 {b} 在这里", "b": "替换后"},
		nil,
	)

	// a 先替换 → "值：含 {b} 在这里"，然后 b 再被替换
	if !strings.Contains(rendered, "替换后") {
		t.Fatalf("顺序替换应生效：%q", rendered)
	}
}

// 值转字符串。
func TestRenderSkillTemplateValueTypes(t *testing.T) {
	rendered := RenderSkillTemplate(
		"{a}|{b}|{c}|{d}",
		map[string]any{"a": 1, "b": true, "c": 1.5, "d": nil},
		nil,
	)

	// nil 转成 "<nil>"（Go 的 fmt.Sprint）
	if !strings.Contains(rendered, "1") {
		t.Fatalf("数字应渲染：%q", rendered)
	}
	if !strings.Contains(rendered, "true") {
		t.Fatalf("布尔应渲染：%q", rendered)
	}
}

// 空键名跳过。
func TestRenderSkillTemplateEmptyKey(t *testing.T) {
	// 空键替换 "{}" —— 源实现会这么做，但 Go 侧跳过更安全
	rendered := RenderSkillTemplate("空{}占位", map[string]any{"": "X"}, nil)

	// 不该把 {} 替换掉
	if rendered != "空{}占位" {
		t.Fatalf("空键应跳过：%q", rendered)
	}
}

// 中文占位符。
func TestRenderSkillTemplateChinese(t *testing.T) {
	rendered := RenderSkillTemplate("查询{城市}的天气", map[string]any{"城市": "北京"}, nil)

	if rendered != "查询北京的天气" {
		t.Fatalf("中文键应可用：%q", rendered)
	}
}

// ---------- 结果构造 ----------

func TestBuildSkillRunResult(t *testing.T) {
	result := BuildSkillRunResult("输出内容", "my-skill", SkillExecPrompt)

	if result["output"] != "输出内容" {
		t.Fatalf("output 不对：%v", result)
	}
	if result["skill"] != "my-skill" {
		t.Fatalf("skill 不对：%v", result)
	}
	if result["exec_type"] != SkillExecPrompt {
		t.Fatalf("exec_type 不对：%v", result)
	}
}

func TestBuildSkillRunError(t *testing.T) {
	result := BuildSkillRunError("出错了")

	if result["error"] != "出错了" {
		t.Fatalf("error 不对：%v", result)
	}
}

// **异常以结构化结果返回**。
func TestFormatSkillRunFailure(t *testing.T) {
	got := FormatSkillRunFailure(errors.New("除零"))

	if !strings.HasPrefix(got, SkillExecutionFailedPrefix) {
		t.Fatalf("应有前缀：%q", got)
	}
	if !strings.Contains(got, "除零") {
		t.Fatalf("应含原因：%q", got)
	}

	// nil 不 panic
	if got := FormatSkillRunFailure(nil); got != SkillExecutionFailedPrefix {
		t.Fatalf("nil 应只给前缀：%q", got)
	}
}

// ---------- 输出组装 ----------

func TestFormatShellSkillOutput(t *testing.T) {
	// 只有 stdout
	if got := FormatShellSkillOutput("结果", ""); got != "结果" {
		t.Fatalf("应是结果：%q", got)
	}

	// 只有 stderr
	got := FormatShellSkillOutput("", "警告")
	if got != "[stderr] 警告" {
		t.Fatalf("应有前缀：%q", got)
	}

	// 两者都有
	got = FormatShellSkillOutput("结果", "警告")
	if !strings.Contains(got, "结果") || !strings.Contains(got, "[stderr] 警告") {
		t.Fatalf("应都有：%q", got)
	}
	// stdout 在前
	if strings.Index(got, "结果") > strings.Index(got, "[stderr]") {
		t.Fatalf("stdout 应在前：%q", got)
	}

	// **都空 → 占位**
	if got := FormatShellSkillOutput("  ", "\n"); got != "(empty output)" {
		t.Fatalf("应用占位：%q", got)
	}
}

func TestFormatPythonSkillOutput(t *testing.T) {
	// 出错
	got := FormatPythonSkillOutput(PythonSkillResult{IsError: true, Message: "报错了"})
	if got != "error: 报错了" {
		t.Fatalf("应是错误：%q", got)
	}
	// 出错但无消息
	got = FormatPythonSkillOutput(PythonSkillResult{IsError: true})
	if !strings.Contains(got, "execution failed") {
		t.Fatalf("应用兜底：%q", got)
	}

	// result 优先
	got = FormatPythonSkillOutput(PythonSkillResult{
		Result: "结果值", Output: "输出值", Logs: "日志",
	})
	if got != "结果值" {
		t.Fatalf("应用 result：%q", got)
	}

	// result 空 → output
	got = FormatPythonSkillOutput(PythonSkillResult{
		Result: "", Output: "输出值", Logs: "日志",
	})
	if got != "输出值" {
		t.Fatalf("应用 output：%q", got)
	}

	// 都空 → logs
	got = FormatPythonSkillOutput(PythonSkillResult{
		Result: nil, Output: nil, Logs: "日志内容",
	})
	if got != "日志内容" {
		t.Fatalf("应用 logs：%q", got)
	}

	// 全空 → 占位
	got = FormatPythonSkillOutput(PythonSkillResult{})
	if got != "(no output)" {
		t.Fatalf("应用占位：%q", got)
	}
}

// **0 与 false 是有效输出，不该被日志顶掉**。
func TestFormatPythonSkillOutputFalsy(t *testing.T) {
	// 0
	got := FormatPythonSkillOutput(PythonSkillResult{
		Result: 0, Logs: "日志",
	})
	if got != "0" {
		t.Fatalf("0 应是有效输出：%q", got)
	}

	// false
	got = FormatPythonSkillOutput(PythonSkillResult{
		Result: false, Logs: "日志",
	})
	if got != "false" {
		t.Fatalf("false 应是有效输出：%q", got)
	}
}

func TestIsEmptySkillValue(t *testing.T) {
	if !isEmptySkillValue(nil) {
		t.Fatal("nil 应是空")
	}
	if !isEmptySkillValue("") {
		t.Fatal("空串应是空")
	}
	// **0 与 false 不是空**
	if isEmptySkillValue(0) {
		t.Fatal("0 不该是空")
	}
	if isEmptySkillValue(false) {
		t.Fatal("false 不该是空")
	}
	if isEmptySkillValue("x") {
		t.Fatal("x 不该是空")
	}
}

func TestDescribeSkillRun(t *testing.T) {
	desc := DescribeSkillRun("weather", SkillExecPrompt, "三段内容")

	if !strings.Contains(desc, "weather") {
		t.Fatalf("应含名字：%q", desc)
	}
	if !strings.Contains(desc, "prompt") {
		t.Fatalf("应含类型：%q", desc)
	}
	if !strings.Contains(desc, "4 chars") {
		t.Fatalf("应含长度：%q", desc)
	}
}

// ---------- 端到端 ----------

// 技能执行的完整链路：参数 → 模板 → 输出。
func TestSkillRunEndToEnd(t *testing.T) {
	// 1. 调用方传一段自然语言
	params := ParseSkillParams("北京")

	// 2. 模板与参数声明
	parameters := []SkillParameter{
		{Name: "city", Default: "上海", HasDefault: true},
		{Name: "input", Default: "", HasDefault: true},
	}
	source := "查 {city} 天气（原始输入：{input}）"

	// 3. 渲染
	rendered := RenderSkillTemplate(source, params, parameters)

	if !strings.Contains(rendered, "北京") {
		t.Fatalf("应渲染参数：%q", rendered)
	}
	// **city 用默认值，input 用传入值**
	if !strings.Contains(rendered, "上海") {
		t.Fatalf("city 应用默认：%q", rendered)
	}

	// 4. 构造结果
	result := BuildSkillRunResult(rendered, "weather", SkillExecPrompt)
	if result["skill"] != "weather" {
		t.Fatalf("结果不对：%v", result)
	}
}

// shell 技能的错误链路。
func TestSkillRunShellErrorEndToEnd(t *testing.T) {
	// 1. 命令渲染
	command := RenderSkillTemplate("rm -rf {path}", map[string]any{"path": "/tmp/x"}, nil)
	if command != "rm -rf /tmp/x" {
		t.Fatalf("渲染不对：%q", command)
	}

	// 2. 执行失败（stderr 有内容）
	output := FormatShellSkillOutput("", "permission denied")

	if !strings.Contains(output, "[stderr]") {
		t.Fatalf("应标记来源：%q", output)
	}
	if !strings.Contains(output, "permission denied") {
		t.Fatalf("应含错误：%q", output)
	}
}

// 只有日志的 Python 技能链路。
func TestSkillRunPythonLogsOnlyEndToEnd(t *testing.T) {
	// 脚本只打印了日志，没有返回值
	result := PythonSkillResult{
		Logs: "处理了 5 条记录\n完成",
	}

	output := FormatPythonSkillOutput(result)

	if !strings.Contains(output, "处理了 5 条记录") {
		t.Fatalf("应用日志：%q", output)
	}
	// 不该是占位
	if output == "(no output)" {
		t.Fatal("有日志时不该用占位")
	}
}
