package skill

import (
	"strings"
	"testing"
)

func TestRenderConstants(t *testing.T) {
	// **五个类型**
	types := []string{SkillTypePrompt, SkillTypePython, SkillTypeShell,
		SkillTypeHTTP, SkillTypeMCP}
	for _, skillType := range types {
		if !IsKnownSkillType(skillType) {
			t.Errorf("%q 应是合法类型", skillType)
		}
	}
	if IsKnownSkillType("bash") {
		t.Fatal("bash 不是合法类型")
	}

	// **三个状态**
	for _, status := range []string{SkillStatusActive, SkillStatusInactive,
		SkillStatusError} {
		if !IsKnownSkillStatus(status) {
			t.Errorf("%q 应是合法状态", status)
		}
	}
	if IsKnownSkillStatus("running") {
		t.Fatal("running 不是合法状态")
	}

	// **两处版本缺省不同**
	if SkillDefaultMetaVersion == SkillDefaultVersion {
		t.Fatal("两个缺省版本应不同（源实现的历史遗留）")
	}
}

// ---------- shell 元字符 ----------

// **九个字符全部被拦**。
func TestValidateSkillShellParams(t *testing.T) {
	for _, meta := range []string{"|", "&", ";", "`", "$", "(", ")", "<", ">", "#", "\n"} {
		params := map[string]any{"arg": "value" + meta + "tail"}

		_, err := ValidateSkillShellParams(params)
		if err == nil {
			t.Errorf("元字符 %q 应被拦", meta)
		}
	}
}

// **安全参数通过**。
func TestValidateSkillShellParamsSafe(t *testing.T) {
	params := map[string]any{
		"name":    "my-file.txt",
		"count":   42,
		"path":    "/tmp/work",
		"percent": "100%",
		"star":    "*.go",
		"quoted":  `"a"`,
	}

	safe, err := ValidateSkillShellParams(params)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(safe) != 6 {
		t.Fatalf("应有 6 个：%v", safe)
	}
	// **全部字符串化**
	if safe["count"] != "42" {
		t.Fatalf("应字符串化：%q", safe["count"])
	}
}

// **非字符串值先转换再检查**。
func TestValidateSkillShellParamsCoerceThenCheck(t *testing.T) {
	// 一个列表字符串化后含引号与方括号，里面的 `;` 在禁止集合里
	params := map[string]any{"items": []any{"a;b"}}

	_, err := ValidateSkillShellParams(params)

	if err == nil {
		t.Fatal("容器里的元字符应被拦")
	}
	if !strings.Contains(err.Error(), "items") {
		t.Fatalf("错误应含参数名：%v", err)
	}
}

// **错误里报出具体字符**。
func TestValidateSkillShellParamsErrorDetail(t *testing.T) {
	params := map[string]any{"arg": "a;b"}

	_, err := ValidateSkillShellParams(params)

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "';'") {
		t.Fatalf("应报出字符：%v", err)
	}
}

// **多参数时错误顺序稳定**。
func TestValidateSkillShellParamsStableOrder(t *testing.T) {
	params := map[string]any{
		"zeta":  "a;b",
		"alpha": "c;d",
		"mid":   "ok",
	}

	// **排序后 alpha 先被检查**
	var firstError string
	for iteration := 0; iteration < 20; iteration++ {
		_, err := ValidateSkillShellParams(params)
		if err == nil {
			t.Fatal("应报错")
		}
		if firstError == "" {
			firstError = err.Error()
		} else if firstError != err.Error() {
			t.Fatalf("错误不稳定：%q vs %q", firstError, err.Error())
		}
	}
	if !strings.Contains(firstError, "alpha") {
		t.Fatalf("应先报 alpha：%q", firstError)
	}
}

// 空参数表。
func TestValidateSkillShellParamsEmpty(t *testing.T) {
	safe, err := ValidateSkillShellParams(map[string]any{})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(safe) != 0 {
		t.Fatalf("应是空：%v", safe)
	}
}

func TestHasSkillShellMetaChars(t *testing.T) {
	if !HasSkillShellMetaChars("a;b") {
		t.Fatal("应检出")
	}
	if HasSkillShellMetaChars("plain-name_123") {
		t.Fatal("不该检出")
	}
	if HasSkillShellMetaChars("") {
		t.Fatal("空串不该检出")
	}
}

// ---------- shell 渲染 ----------

// **`{name}` 替换**。
func TestRenderSkillShellCommand(t *testing.T) {
	command, err := RenderSkillShellCommand(
		"echo {name} --count {count}",
		map[string]string{"name": "file.txt", "count": "42"})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if command != "echo file.txt --count 42" {
		t.Fatalf("命令不对：%q", command)
	}
}

// **缺失参数报错**。
func TestRenderSkillShellCommandMissing(t *testing.T) {
	_, err := RenderSkillShellCommand(
		"echo {name} {missing}",
		map[string]string{"name": "x"})

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "missing parameter") {
		t.Fatalf("消息不对：%v", err)
	}
	if !strings.Contains(err.Error(), "missing") {
		t.Fatalf("应报参数名：%v", err)
	}
}

// **`{{` 与 `}}` 转义**。
func TestRenderSkillShellCommandEscapes(t *testing.T) {
	command, err := RenderSkillShellCommand(
		"echo {{literal}} {name}",
		map[string]string{"name": "x"})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if command != "echo {literal} x" {
		t.Fatalf("转义不对：%q", command)
	}
}

// **未闭合的花括号报错**。
func TestRenderSkillShellCommandUnclosed(t *testing.T) {
	_, err := RenderSkillShellCommand("echo {name", map[string]string{"name": "x"})

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "single '{'") {
		t.Fatalf("消息不对：%v", err)
	}
}

// 无占位符。
func TestRenderSkillShellCommandNoPlaceholders(t *testing.T) {
	command, err := RenderSkillShellCommand("ls -la", nil)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if command != "ls -la" {
		t.Fatalf("命令不对：%q", command)
	}
}

// ---------- 提示模板 ----------

// **`$name` 语法**。
func TestRenderSkillPromptDollar(t *testing.T) {
	text := RenderSkillPromptTemplate(
		"Hello $name, you have $count items",
		map[string]any{"name": "Alice", "count": 3})

	if text != "Hello Alice, you have 3 items" {
		t.Fatalf("渲染不对：%q", text)
	}
}

// **`${name}` 语法**。
func TestRenderSkillPromptBracedDollar(t *testing.T) {
	text := RenderSkillPromptTemplate(
		"Value: ${name}!",
		map[string]any{"name": "x"})

	if text != "Value: x!" {
		t.Fatalf("渲染不对：%q", text)
	}
}

// **`{name}` 语法**。
func TestRenderSkillPromptCurly(t *testing.T) {
	text := RenderSkillPromptTemplate(
		"Hello {name}, count {count}",
		map[string]any{"name": "Bob", "count": 7})

	if text != "Hello Bob, count 7" {
		t.Fatalf("渲染不对：%q", text)
	}
}

// **缺失保持原样，不报错**。
func TestRenderSkillPromptMissingKept(t *testing.T) {
	// `$` 语法
	text := RenderSkillPromptTemplate("Hello $missing", map[string]any{})
	if text != "Hello $missing" {
		t.Fatalf("应保持原样：%q", text)
	}

	// `${}` 语法
	text = RenderSkillPromptTemplate("Hello ${missing}", map[string]any{})
	if text != "Hello ${missing}" {
		t.Fatalf("应保持原样：%q", text)
	}

	// `{}` 语法
	text = RenderSkillPromptTemplate("Hello {missing}", map[string]any{})
	if text != "Hello {missing}" {
		t.Fatalf("应保持原样：%q", text)
	}
}

// **`$$` 转义成 `$`**。
func TestRenderSkillPromptDollarEscape(t *testing.T) {
	text := RenderSkillPromptTemplate("cost is $$5", map[string]any{})

	if text != "cost is $5" {
		t.Fatalf("转义不对：%q", text)
	}
}

// **非标识符的花括号块保持原样**。
func TestRenderSkillPromptNonIdentifier(t *testing.T) {
	cases := []string{"{a-b}", "{1}", "{}", "{a b}", "{a.b}"}

	for _, raw := range cases {
		text := RenderSkillPromptTemplate(raw, map[string]any{"a": "x", "a-b": "y"})
		if text != raw {
			t.Errorf("%q 应保持原样：%q", raw, text)
		}
	}
}

// **未闭合的花括号保持原样**（不报错）。
func TestRenderSkillPromptUnclosed(t *testing.T) {
	text := RenderSkillPromptTemplate("Hello {name", map[string]any{"name": "x"})

	if text != "Hello {name" {
		t.Fatalf("应保持原样：%q", text)
	}
}

// **末尾的 `$`**。
func TestRenderSkillPromptTrailingDollar(t *testing.T) {
	text := RenderSkillPromptTemplate("cost $", map[string]any{})

	if text != "cost $" {
		t.Fatalf("应保持：%q", text)
	}
}

// **`$` 后跟非标识符**。
func TestRenderSkillPromptDollarNonIdent(t *testing.T) {
	text := RenderSkillPromptTemplate("$1 and $-", map[string]any{})

	if text != "$1 and $-" {
		t.Fatalf("应保持：%q", text)
	}
}

// **两套语法同时存在**。
func TestRenderSkillPromptBothSyntaxes(t *testing.T) {
	text := RenderSkillPromptTemplate(
		"$a and {b} and ${c}",
		map[string]any{"a": "1", "b": "2", "c": "3"})

	if text != "1 and 2 and 3" {
		t.Fatalf("渲染不对：%q", text)
	}
}

// **顺序：先 `$` 后花括号**。
func TestRenderSkillPromptOrder(t *testing.T) {
	// `$a` 的值里含 `{b}`
	text := RenderSkillPromptTemplate(
		"$a",
		map[string]any{"a": "{b}", "b": "SECOND"})

	// **第二步会把 `{b}` 也替换掉**
	if text != "SECOND" {
		t.Fatalf("应先 $ 后花括号：%q", text)
	}
}

// 非字符串值字符串化。
func TestRenderSkillPromptCoerce(t *testing.T) {
	text := RenderSkillPromptTemplate(
		"b={flag} n={num}",
		map[string]any{"flag": true, "num": 3.5})

	if !strings.Contains(text, "true") {
		t.Fatalf("布尔应字符串化：%q", text)
	}
	if !strings.Contains(text, "3.5") {
		t.Fatalf("浮点应字符串化：%q", text)
	}
}

// 变量名带下划线与数字。
func TestRenderSkillPromptVarNames(t *testing.T) {
	text := RenderSkillPromptTemplate(
		"$_a {b_1} ${_c2}",
		map[string]any{"_a": "1", "b_1": "2", "_c2": "3"})

	if text != "1 2 3" {
		t.Fatalf("渲染不对：%q", text)
	}
}

// ---------- 元数据 ----------

// **缺省值**。
func TestNewSkillMetadata(t *testing.T) {
	metadata := NewSkillMetadata("tid:name", "name", "desc", SkillTypePrompt, 1000.0)

	if metadata.Version != SkillDefaultMetaVersion {
		t.Fatalf("版本应缺省：%q", metadata.Version)
	}
	if metadata.Status != SkillStatusActive {
		t.Fatalf("状态应缺省 active：%q", metadata.Status)
	}
	// **updated_at 是 0，不是 created_at**
	if metadata.UpdatedAt != 0 {
		t.Fatalf("updated_at 应是 0：%v", metadata.UpdatedAt)
	}
	if metadata.CreatedAt != 1000.0 {
		t.Fatalf("created_at 不对：%v", metadata.CreatedAt)
	}
	// **空集合不是 nil**
	if metadata.Tags == nil || metadata.InputSchema == nil || metadata.Config == nil {
		t.Fatal("空集合应是空表不是 nil")
	}
}

// **十四个字段**。
func TestSkillMetadataDict(t *testing.T) {
	metadata := NewSkillMetadata("id", "n", "d", SkillTypeShell, 1.0)
	dict := metadata.Dict()

	if len(dict) != 14 {
		t.Fatalf("应有 14 个字段：%d (%v)", len(dict), dict)
	}
	// **tags 是数组**
	if _, ok := dict["tags"].([]any); !ok {
		t.Fatalf("tags 应是数组：%T", dict["tags"])
	}
}

// ---------- 执行结果 ----------

// **九个字段，metadata 不为 nil**。
func TestSkillExecutionResultDict(t *testing.T) {
	result := SkillExecutionResult{
		SkillID: "id", SkillName: "n", Success: true, Output: "out",
		DurationMS: 100, TraceID: "t", TenantID: 7,
	}
	dict := result.Dict()

	if len(dict) != 9 {
		t.Fatalf("应有 9 个字段：%d", len(dict))
	}
	// **nil metadata 变空表**
	if _, ok := dict["metadata"].(map[string]any); !ok {
		t.Fatalf("metadata 应是对象：%T", dict["metadata"])
	}
}

// ---------- shell 成功判定 ----------

// **两种判据**。
func TestResolveSkillShellSuccess(t *testing.T) {
	zero := 0
	one := 1

	// exit_code 0 → 成功
	if !ResolveSkillShellSuccess(false, &zero) {
		t.Fatal("exit 0 应成功")
	}
	// exit_code 1 → 失败
	if ResolveSkillShellSuccess(false, &one) {
		t.Fatal("exit 1 应失败")
	}
	// **有 error 键 → 失败（不论 exit_code）**
	if ResolveSkillShellSuccess(true, &zero) {
		t.Fatal("有 error 应失败")
	}
	// **缺 exit_code → 失败**
	if ResolveSkillShellSuccess(false, nil) {
		t.Fatal("缺 exit_code 应失败")
	}
}

// ---------- 超时 ----------

// **缺省 120**。
func TestResolveSkillShellTimeout(t *testing.T) {
	if got := ResolveSkillShellTimeout(nil); got != SkillDefaultShellTimeoutSeconds {
		t.Fatalf("缺配置应缺省：%d", got)
	}
	if got := ResolveSkillShellTimeout(map[string]any{}); got != SkillDefaultShellTimeoutSeconds {
		t.Fatalf("缺字段应缺省：%d", got)
	}
	if got := ResolveSkillShellTimeout(map[string]any{"timeout": 300}); got != 300 {
		t.Fatalf("应取值：%d", got)
	}
	// **非正数回落缺省**
	for _, value := range []any{0, -1, -100} {
		if got := ResolveSkillShellTimeout(map[string]any{"timeout": value}); got != SkillDefaultShellTimeoutSeconds {
			t.Errorf("timeout=%v 应回落：%d", value, got)
		}
	}
	// **bool 不当整数**
	if got := ResolveSkillShellTimeout(map[string]any{"timeout": true}); got != SkillDefaultShellTimeoutSeconds {
		t.Fatalf("bool 应回落缺省：%d", got)
	}
	// 字符串数字
	if got := ResolveSkillShellTimeout(map[string]any{"timeout": "60"}); got != 60 {
		t.Fatalf("字符串应解析：%d", got)
	}
	// 浮点截断
	if got := ResolveSkillShellTimeout(map[string]any{"timeout": 30.9}); got != 30 {
		t.Fatalf("浮点应截断：%d", got)
	}
}

// ---------- 描述 ----------

func TestDescribeSkillShellRender(t *testing.T) {
	// 失败
	desc := DescribeSkillShellRender(false, "missing parameter")
	if !strings.Contains(desc, "failed") {
		t.Fatalf("应说失败：%q", desc)
	}

	// 成功
	desc = DescribeSkillShellRender(true, "")
	if !strings.Contains(desc, "rendered") {
		t.Fatalf("应说已渲染：%q", desc)
	}
}

func TestDescribeSkillMetadata(t *testing.T) {
	metadata := NewSkillMetadata("id", "n", "d", SkillTypeShell, 1.0)
	desc := DescribeSkillMetadata(metadata)

	for _, expected := range []string{"id", "shell", "active"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

// ---------- 端到端 ----------

// 一次 shell 技能执行的完整链。
func TestSkillShellExecutionEndToEnd(t *testing.T) {
	// 1. **配置**
	config := map[string]any{
		"command": "echo {message} --count {count}",
		"timeout": 60,
	}
	timeout := ResolveSkillShellTimeout(config)
	if timeout != 60 {
		t.Fatalf("超时不对：%d", timeout)
	}

	// 2. **参数校验**
	params := map[string]any{"message": "hello", "count": 3}
	safe, err := ValidateSkillShellParams(params)
	if err != nil {
		t.Fatalf("参数应通过：%v", err)
	}

	// 3. **渲染**
	command, err := RenderSkillShellCommand(
		skillText(config["command"]), safe)
	if err != nil {
		t.Fatalf("渲染应成功：%v", err)
	}
	if command != "echo hello --count 3" {
		t.Fatalf("命令不对：%q", command)
	}

	// 4. **成功判定**
	exitCode := 0
	if !ResolveSkillShellSuccess(false, &exitCode) {
		t.Fatal("应成功")
	}
}

// 命令注入尝试被拦。
func TestSkillShellInjectionBlocked(t *testing.T) {
	// 攻击者试图注入
	params := map[string]any{
		"message": "hello; rm -rf /tmp/x",
	}

	_, err := ValidateSkillShellParams(params)

	// **被拦**
	if err == nil {
		t.Fatal("注入应被拦")
	}
	if !strings.Contains(err.Error(), "message") {
		t.Fatalf("应报参数名：%v", err)
	}

	// **对照：安全的值通过**
	safe, err := ValidateSkillShellParams(map[string]any{"message": "hello"})
	if err != nil {
		t.Fatalf("安全值应通过：%v", err)
	}
	if safe["message"] != "hello" {
		t.Fatalf("值不对：%q", safe["message"])
	}
}

// 命令替换注入尝试。
func TestSkillShellSubstitutionInjection(t *testing.T) {
	// 六种注入形态
	attacks := []string{
		"$(whoami)",
		"`id`",
		"${IFS}cat",
		"a && b",
		"a | b",
		"a\nb",
	}

	for _, attack := range attacks {
		_, err := ValidateSkillShellParams(map[string]any{"arg": attack})
		if err == nil {
			t.Errorf("%q 应被拦", attack)
		}
	}
}

// 提示模板渲染的完整链。
func TestSkillPromptRenderEndToEnd(t *testing.T) {
	prompt := "Review {path} for $owner.\nIssues: {issues}"

	params := map[string]any{"path": "src/main.go", "owner": "alice"}

	rendered := RenderSkillPromptTemplate(prompt, params)

	// **替换了存在的**
	if !strings.Contains(rendered, "src/main.go") {
		t.Fatalf("path 应替换：%q", rendered)
	}
	if !strings.Contains(rendered, "alice") {
		t.Fatalf("owner 应替换：%q", rendered)
	}
	// **缺失的保持原样**
	if !strings.Contains(rendered, "{issues}") {
		t.Fatalf("issues 应保持：%q", rendered)
	}
}
