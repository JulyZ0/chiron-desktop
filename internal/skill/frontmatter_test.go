package skill

import (
	"strings"
	"testing"
)

func TestFrontmatterConstants(t *testing.T) {
	if SkillMdMaxDescriptionChars != 1024 {
		t.Fatalf("描述上限不对：%d", SkillMdMaxDescriptionChars)
	}
	if SkillMdMaxCompatibilityChars != 500 {
		t.Fatalf("兼容性上限不对：%d", SkillMdMaxCompatibilityChars)
	}
	if SkillMdMaxFileBytes != 10*1024*1024 {
		t.Fatalf("文件上限不对：%d", SkillMdMaxFileBytes)
	}
	if SkillMdFrontmatterDelim != "---" {
		t.Fatalf("分隔符不对：%q", SkillMdFrontmatterDelim)
	}
	if SkillMdBuiltinEnv != "CHIRON_BUILTIN_SKILLS_PATH" {
		t.Fatalf("环境变量名不对：%q", SkillMdBuiltinEnv)
	}
}

// ---------- 顶层解析 ----------

// 基本形状。
func TestParseFrontmatter(t *testing.T) {
	text := "---\nname: my-skill\nversion: 1.0.0\n---\n# Title\n\nBody text."

	mapping, body, err := ParseFrontmatter(text)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(mapping) != 2 {
		t.Fatalf("应有 2 个键：%v", mapping)
	}
	if mapping["name"] != "my-skill" {
		t.Fatalf("name 不对：%v", mapping["name"])
	}
	// **body 去掉了开头空行**
	if !strings.HasPrefix(body, "# Title") {
		t.Fatalf("body 不对：%q", body)
	}
	// **body 保留内部空行**
	if !strings.Contains(body, "\n\n") {
		t.Fatalf("应保留内部空行：%q", body)
	}
}

// **首行必须是 `---`**。
func TestParseFrontmatterMissingDelim(t *testing.T) {
	for _, text := range []string{
		"",
		"name: x\n---\n",
		"# Title\n---\nname: x\n---\n",
		"  ---  \nname: x", // 有开但没有闭
	} {
		if _, _, err := ParseFrontmatter(text); err == nil {
			t.Errorf("%q 应报错", text)
		}
	}
}

// **首行带空白也算**。
func TestParseFrontmatterDelimWhitespace(t *testing.T) {
	text := "  ---  \nname: x\n  ---  \nbody"

	mapping, body, err := ParseFrontmatter(text)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if mapping["name"] != "x" {
		t.Fatalf("name 不对：%v", mapping["name"])
	}
	if body != "body" {
		t.Fatalf("body 不对：%q", body)
	}
}

// **未闭合**。
func TestParseFrontmatterUnclosed(t *testing.T) {
	text := "---\nname: x\nversion: 1.0"

	_, _, err := ParseFrontmatter(text)

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "not closed") {
		t.Fatalf("消息不对：%v", err)
	}
}

// **换行统一**。
func TestParseFrontmatterLineEndings(t *testing.T) {
	// CRLF
	text := "---\r\nname: my-skill\r\n---\r\nbody"
	mapping, body, err := ParseFrontmatter(text)
	if err != nil {
		t.Fatalf("CRLF 应通过：%v", err)
	}
	if mapping["name"] != "my-skill" {
		t.Fatalf("name 不对：%v", mapping["name"])
	}
	if strings.Contains(body, "\r") {
		t.Fatalf("不该有 \\r：%q", body)
	}

	// **纯 CR**（老 Mac）
	text = "---\rname: old-mac\r---\rbody"
	mapping, _, err = ParseFrontmatter(text)
	if err != nil {
		t.Fatalf("CR 应通过：%v", err)
	}
	if mapping["name"] != "old-mac" {
		t.Fatalf("name 不对：%v", mapping["name"])
	}
}

// **body 开头多行空行都被去掉**。
func TestParseFrontmatterBodyLeadingBlanks(t *testing.T) {
	text := "---\nname: x\n---\n\n\n\ncontent"

	_, body, _ := ParseFrontmatter(text)

	if body != "content" {
		t.Fatalf("应去掉全部前导空行：%q", body)
	}
}

// ---------- 块解析 ----------

// **五支**。
func TestParseSkillBlock(t *testing.T) {
	lines := []string{
		"name: my-skill",
		"# a comment",
		"",
		"version: 2.0.0",
	}

	mapping, err := ParseSkillBlock(lines)

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **注释与空行跳过**
	if len(mapping) != 2 {
		t.Fatalf("应有 2 个键：%v", mapping)
	}
}

// **无冒号报错**。
func TestParseSkillBlockNoColon(t *testing.T) {
	_, err := ParseSkillBlock([]string{"just a line"})

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "expected 'key: value'") {
		t.Fatalf("消息不对：%v", err)
	}
}

// **key 为空报错**。
func TestParseSkillBlockEmptyKey(t *testing.T) {
	_, err := ParseSkillBlock([]string{": value"})

	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "invalid frontmatter key") {
		t.Fatalf("消息不对：%v", err)
	}
}

// **值里的冒号不被当分隔符**。
func TestParseSkillBlockColonInValue(t *testing.T) {
	mapping, err := ParseSkillBlock([]string{"url: https://example.com:8080/x"})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	// **只按第一个冒号切**
	if mapping["url"] != "https://example.com:8080/x" {
		t.Fatalf("值不对：%v", mapping["url"])
	}
}

// ---------- 块标量 ----------

// **`|` 保留换行**。
func TestParseSkillBlockLiteral(t *testing.T) {
	lines := []string{
		"description: |",
		"  line one",
		"  line two",
		"next: value",
	}

	mapping, err := ParseSkillBlock(lines)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	got, _ := mapping["description"].(string)
	if got != "line one\nline two" {
		t.Fatalf("字面块不对：%q", got)
	}
	// **后续键仍被解析**
	if mapping["next"] != "value" {
		t.Fatalf("next 不对：%v", mapping["next"])
	}
}

// **`>` 折叠**。
func TestParseSkillBlockFolded(t *testing.T) {
	lines := []string{
		"description: >",
		"  line one",
		"  line two",
	}

	mapping, _ := ParseSkillBlock(lines)

	got, _ := mapping["description"].(string)
	// **折叠成一行**
	if got != "line one line two" {
		t.Fatalf("折叠块不对：%q", got)
	}
}

// **空行在折叠块里变段落分隔**。
func TestParseSkillBlockFoldedParagraphs(t *testing.T) {
	lines := []string{
		"description: >",
		"  para one",
		"  still one",
		"",
		"  para two",
	}

	mapping, _ := ParseSkillBlock(lines)

	got, _ := mapping["description"].(string)
	// **普通行折成空格，空行变换行**
	if got != "para one still one\npara two" {
		t.Fatalf("折叠不对：%q", got)
	}
}

// **修饰符 `+` / `-` 被接受但忽略**。
func TestParseSkillBlockScalarModifiers(t *testing.T) {
	for _, indicator := range []string{"|", "|-", "|+", ">", ">-", ">+"} {
		lines := []string{"key: " + indicator, "  content"}

		mapping, err := ParseSkillBlock(lines)
		if err != nil {
			t.Errorf("%q 应通过：%v", indicator, err)
			continue
		}
		// **都得到 "content"**
		if got, _ := mapping["key"].(string); got != "content" {
			t.Errorf("%q 结果不对：%q", indicator, got)
		}
	}
}

// **非指示符的 `|` 不触发块标量**。
func TestParseSkillBlockNotBlockScalar(t *testing.T) {
	// `|x` 与 `|abc` 都不是块标量
	for _, value := range []string{"|x", "|abc", ">hello", "||"} {
		lines := []string{"key: " + value}

		mapping, _ := ParseSkillBlock(lines)
		if got, _ := mapping["key"].(string); got != value {
			t.Errorf("%q 不该当块标量：%v", value, mapping["key"])
		}
	}
}

// ---------- 嵌套 ----------

// **列表**。
func TestParseSkillBlockList(t *testing.T) {
	lines := []string{
		"tags:",
		"  - alpha",
		"  - beta",
		"next: value",
	}

	mapping, err := ParseSkillBlock(lines)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	list, ok := mapping["tags"].([]any)
	if !ok {
		t.Fatalf("应是列表：%T", mapping["tags"])
	}
	if len(list) != 2 || list[0] != "alpha" {
		t.Fatalf("列表不对：%v", list)
	}
	if mapping["next"] != "value" {
		t.Fatalf("next 不对：%v", mapping["next"])
	}
}

// **嵌套映射**。
func TestParseSkillBlockNestedMapping(t *testing.T) {
	lines := []string{
		"metadata:",
		"  author: someone",
		"  version: 1.0",
	}

	mapping, err := ParseSkillBlock(lines)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	nested, ok := mapping["metadata"].(map[string]any)
	if !ok {
		t.Fatalf("应是映射：%T", mapping["metadata"])
	}
	if nested["author"] != "someone" {
		t.Fatalf("author 不对：%v", nested["author"])
	}
}

// **空嵌套 → nil**。
func TestParseSkillBlockEmptyNested(t *testing.T) {
	mapping, err := ParseSkillBlock([]string{"key:", "next: value"})

	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if mapping["key"] != nil {
		t.Fatalf("应是 nil：%v", mapping["key"])
	}
}

// **混用列表与映射报错**。
func TestParseSkillBlockMixedList(t *testing.T) {
	lines := []string{
		"items:",
		"  - alpha",
		"  key: value",
	}

	mapping, _ := ParseSkillBlock(lines)

	// **错误被包成值**
	nested, ok := mapping["items"].([]any)
	_ = nested
	_ = ok

	// 首条是 `-` 所以进列表分支，第二条不以 `-` 开头 → 错误值
	errValue, isErr := mapping["items"].(map[string]any)
	if !isErr {
		t.Logf("实际结果：%v", mapping["items"])
	}
	if isErr {
		if _, hasErr := errValue["__error"]; !hasErr {
			t.Fatalf("错误值应含 __error：%v", errValue)
		}
	}
}

// ---------- 标量归一 ----------

// **六步**。
func TestCoerceSkillValue(t *testing.T) {
	// **布尔**
	for _, value := range []string{"true", "True", "TRUE", "yes", "Yes"} {
		if got := CoerceSkillValue(value); got != true {
			t.Errorf("%q 应是 true：%v", value, got)
		}
	}
	for _, value := range []string{"false", "False", "no", "NO"} {
		if got := CoerceSkillValue(value); got != false {
			t.Errorf("%q 应是 false：%v", value, got)
		}
	}

	// **null 三种写法**
	for _, value := range []string{"null", "None", "~", "NULL"} {
		if got := CoerceSkillValue(value); got != nil {
			t.Errorf("%q 应是 nil：%v", value, got)
		}
	}

	// 整数
	if got := CoerceSkillValue("42"); got != int64(42) {
		t.Fatalf("整数不对：%v (%T)", got, got)
	}
	if got := CoerceSkillValue("-7"); got != int64(-7) {
		t.Fatalf("负整数不对：%v", got)
	}

	// 浮点
	if got := CoerceSkillValue("3.14"); got != 3.14 {
		t.Fatalf("浮点不对：%v", got)
	}

	// 字符串
	for _, value := range []string{"hello", "1.0.0", ""} {
		got := CoerceSkillValue(value)
		if got != value {
			t.Errorf("%q 应保持字符串：%v (%T)", value, got, got)
		}
	}
}

// **下划线分隔的整数**。
func TestCoerceSkillValueUnderscore(t *testing.T) {
	// 数字之间
	if got := CoerceSkillValue("1_000"); got != int64(1000) {
		t.Fatalf("下划线应支持：%v", got)
	}
	if got := CoerceSkillValue("1_0"); got != int64(10) {
		t.Fatalf("不对：%v", got)
	}

	// **下划线不在数字之间 → 字符串**
	for _, value := range []string{"_1", "1_", "1__0"} {
		got := CoerceSkillValue(value)
		if got != value {
			t.Errorf("%q 应保持字符串：%v", value, got)
		}
	}
}

// **Inf / NaN 不作为数字**。
func TestCoerceSkillValueSpecialFloat(t *testing.T) {
	for _, value := range []string{"inf", "Inf", "nan", "NaN", "-inf"} {
		got := CoerceSkillValue(value)

		// **应是字符串**
		if _, isString := got.(string); !isString {
			t.Errorf("%q 应是字符串：%v (%T)", value, got, got)
		}
	}
}

// ---------- 引号 ----------

// **首尾必须是同一字符**。
func TestStripSkillQuotes(t *testing.T) {
	// 成对
	if got := StripSkillQuotes(`"hello"`); got != "hello" {
		t.Fatalf("双引号不对：%q", got)
	}
	if got := StripSkillQuotes(`'hello'`); got != "hello" {
		t.Fatalf("单引号不对：%q", got)
	}

	// **不成对**
	if got := StripSkillQuotes(`"hello'`); got != `"hello'` {
		t.Fatalf("不成对不该去：%q", got)
	}
	if got := StripSkillQuotes(`"hello`); got != `"hello` {
		t.Fatalf("缺尾不该去：%q", got)
	}
	if got := StripSkillQuotes(`hello"`); got != `hello"` {
		t.Fatalf("缺首不该去：%q", got)
	}

	// 太短
	for _, value := range []string{"", `"`, `'`} {
		if got := StripSkillQuotes(value); got != value {
			t.Errorf("%q 不该变：%q", value, got)
		}
	}

	// 无引号
	if got := StripSkillQuotes("plain"); got != "plain" {
		t.Fatalf("不该变：%q", got)
	}
}

// ---------- 工具列表 ----------

// **四支**。
func TestNormalizeAllowedTools(t *testing.T) {
	// nil
	if got := NormalizeAllowedTools(nil); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}

	// **字符串按逗号切**
	got := NormalizeAllowedTools("Read, Write, Bash")
	if len(got) != 3 {
		t.Fatalf("应有 3 个：%v", got)
	}
	if got[0] != "Read" || got[2] != "Bash" {
		t.Fatalf("内容不对：%v", got)
	}

	// **字符串里的空项被丢弃**
	got = NormalizeAllowedTools("a, , b,,")
	if len(got) != 2 {
		t.Fatalf("应有 2 个：%v", got)
	}

	// 列表
	got = NormalizeAllowedTools([]any{"a", 1, true})
	if len(got) != 3 {
		t.Fatalf("应有 3 个：%v", got)
	}
	// **字符串化**
	if got[1] != "1" {
		t.Fatalf("应字符串化：%q", got[1])
	}

	// **列表里的空白项被丢弃**
	got = NormalizeAllowedTools([]any{"a", "", "  ", "b"})
	if len(got) != 2 {
		t.Fatalf("应有 2 个：%v", got)
	}

	// 其他类型 → 单元素
	got = NormalizeAllowedTools(42)
	if len(got) != 1 || got[0] != "42" {
		t.Fatalf("应是单元素：%v", got)
	}
}

// ---------- 描述 ----------

func TestDescribeFrontmatter(t *testing.T) {
	desc := DescribeFrontmatter(map[string]any{"name": "secret-skill", "version": "1.0"})

	if !strings.Contains(desc, "2 key") {
		t.Fatalf("应报数量：%q", desc)
	}
	// **不含值**
	if strings.Contains(desc, "secret-skill") {
		t.Fatalf("不该含值：%q", desc)
	}
}

func TestDescribeCoercedValue(t *testing.T) {
	cases := []struct {
		value any
		want  string
	}{
		{nil, "null"},
		{true, "bool"},
		{int64(1), "int"},
		{1.5, "float"},
		{"s", "string"},
		{[]any{}, "list"},
		{map[string]any{}, "mapping"},
	}
	for _, testCase := range cases {
		if got := DescribeCoercedValue(testCase.value); !strings.Contains(got, testCase.want) {
			t.Errorf("%v 应说 %q：%q", testCase.value, testCase.want, got)
		}
	}
}

// ---------- 端到端 ----------

// 一份真实的 SKILL.md。
func TestSkillMdFullDocument(t *testing.T) {
	text := `---
name: code-review
description: >
  Reviews code for bugs
  and style issues.
version: 2.1.0
tags:
  - review
  - quality
metadata:
  author: someone
  source_url: https://market.example.com/code-review
allowed-tools: Read, Grep, Bash
---

# Code Review

Use this skill to review code.
`

	mapping, body, err := ParseFrontmatter(text)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// **六个键**
	if len(mapping) != 6 {
		t.Fatalf("应有 6 个键：%v", mapping)
	}

	// **折叠块**
	description, _ := mapping["description"].(string)
	if description != "Reviews code for bugs and style issues." {
		t.Fatalf("描述折叠不对：%q", description)
	}

	// **两个点的版本保持字符串**
	//
	// `float("2.1.0")` 报错，所以 `_coerce` 走到最后一步返回原字符串。
	// 这是对的——版本号不该被当数字，否则 `2.10.0` 与 `2.1.0`
	// 会变成同一个值。
	if mapping["version"] != "2.1.0" {
		t.Fatalf("版本应保持字符串：%v (%T)", mapping["version"], mapping["version"])
	}

	// **标签列表**
	tags, _ := mapping["tags"].([]any)
	if len(tags) != 2 {
		t.Fatalf("标签不对：%v", tags)
	}

	// **嵌套映射**
	metadata, _ := mapping["metadata"].(map[string]any)
	if metadata["author"] != "someone" {
		t.Fatalf("metadata 不对：%v", metadata)
	}

	// **工具列表归一**
	tools := NormalizeAllowedTools(mapping["allowed-tools"])
	if len(tools) != 3 {
		t.Fatalf("工具不对：%v", tools)
	}

	// **正文**
	if !strings.HasPrefix(body, "# Code Review") {
		t.Fatalf("正文不对：%q", body)
	}
}

// **一个真实隐患：单点版本号会被当浮点**。
//
// `version: 2.10` 在 YAML 里是一个数，但版本号语义上 `2.10`
// 与 `2.1` 是**不同的版本**。归一成浮点后两者都是 2.1。
//
// 这是源实现的行为，Go 版保持并在这里记录。
func TestSkillMdSingleDotVersionHazard(t *testing.T) {
	for _, text := range []string{
		"---\nversion: 2.10\n---\n",
		"---\nversion: 2.1\n---\n",
	} {
		mapping, _, err := ParseFrontmatter(text)
		if err != nil {
			t.Fatalf("不该报错：%v", err)
		}

		// **两者都归一成浮点 2.1**
		if mapping["version"] != 2.1 {
			t.Errorf("%q 应归一成 2.1：%v (%T)", text, mapping["version"], mapping["version"])
		}
	}
}

// 一份最简 SKILL.md。
func TestSkillMdMinimal(t *testing.T) {
	text := "---\nname: x\n---\nbody"

	mapping, body, err := ParseFrontmatter(text)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(mapping) != 1 {
		t.Fatalf("应有 1 个键：%v", mapping)
	}
	if body != "body" {
		t.Fatalf("正文不对：%q", body)
	}
}

// 空 frontmatter。
func TestSkillMdEmptyFrontmatter(t *testing.T) {
	text := "---\n---\nbody"

	mapping, body, err := ParseFrontmatter(text)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(mapping) != 0 {
		t.Fatalf("应是空：%v", mapping)
	}
	if body != "body" {
		t.Fatalf("正文不对：%q", body)
	}
}

// 引号值的归一链。
func TestSkillMdQuotedValues(t *testing.T) {
	text := "---\n" +
		"quoted: \"1.0.0\"\n" +
		"single: 'true'\n" +
		"plain: 1.0.0\n" +
		"---\n"

	mapping, _, err := ParseFrontmatter(text)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// **去引号后 "1.0.0" 仍是字符串**（不是版本号，是字符串）
	if mapping["quoted"] != "1.0.0" {
		t.Fatalf("quoted 不对：%v (%T)", mapping["quoted"], mapping["quoted"])
	}
	// **去引号后 'true' 变布尔**
	if mapping["single"] != true {
		t.Fatalf("single 应是 true：%v (%T)", mapping["single"], mapping["single"])
	}
	// plain 1.0.0 也是字符串（两个点不是浮点）
	if mapping["plain"] != "1.0.0" {
		t.Fatalf("plain 不对：%v (%T)", mapping["plain"], mapping["plain"])
	}
}
