package providers

import (
	"strings"
	"testing"
)

func TestNormalizeReasoningEffort(t *testing.T) {
	cases := []struct {
		raw  any
		want string
	}{
		// 关闭类 → 空串（不发这个参数）
		{"off", ""},
		{"disabled", ""},
		{"false", ""},
		{"none", ""},
		{"no_think", ""},
		{"no-think", ""},
		{"nothink", ""},
		{"0", ""},
		{"closed", ""},
		{"OFF", ""},
		// 开启类 → medium
		{"on", "medium"},
		{"true", "medium"},
		{"yes", "medium"},
		{"1", "medium"},
		{"auto", "medium"},
		{"default", "medium"},
		{"enabled", "medium"},
		// 别名
		{"max", "high"},
		{"highest", "high"},
		{"min", "minimal"},
		{"lowest", "low"},
		// 直接值
		{"minimal", "minimal"},
		{"low", "low"},
		{"medium", "medium"},
		{"high", "high"},
		{"HIGH", "high"},
		{"  low  ", "low"},
		// 非法
		{"extreme", ""},
		{"", ""},
		{nil, ""},
		{42, ""},
	}
	for _, c := range cases {
		if got := NormalizeReasoningEffort(c.raw); got != c.want {
			t.Errorf("NormalizeReasoningEffort(%v) = %q，期望 %q", c.raw, got, c.want)
		}
	}
}

// 空串是「不说」，medium 是「明确要求中等」——这两者行为不同，不能混。
func TestEmptyEffortDiffersFromMedium(t *testing.T) {
	if NormalizeReasoningEffort("off") == NormalizeReasoningEffort("on") {
		t.Fatal("关闭与开启不该得到同一结果")
	}
}

func TestReasonings(t *testing.T) {
	levels := Reasonings()
	if len(levels) != 4 {
		t.Fatalf("应有 4 档，实际 %d", len(levels))
	}
	// 每档都应被 Normalize 接受
	for _, level := range levels {
		if got := NormalizeReasoningEffort(level); got != level {
			t.Errorf("%q 应被接受，实际得到 %q", level, got)
		}
	}
}

func TestNormalizeReasoningLanguage(t *testing.T) {
	cases := []struct {
		raw  any
		want string
	}{
		{"auto", "auto"},
		{"zh-CN", "zh-CN"},
		{"en-US", "en-US"},
		{"ar", "ar"},
		// 大小写与下划线容忍
		{"zh-cn", "zh-CN"},
		{"zh_CN", "zh-CN"},
		{"en_us", "en-US"},
		{"ZH-CN", "zh-CN"},
		// 空白容忍
		{"  en-US  ", "en-US"},
		// 不支持的回落到 auto
		{"fr-FR", "auto"},
		{"", "auto"},
		{nil, "auto"},
	}
	for _, c := range cases {
		if got := NormalizeReasoningLanguage(c.raw); got != c.want {
			t.Errorf("NormalizeReasoningLanguage(%v) = %q，期望 %q", c.raw, got, c.want)
		}
	}
}

func TestReasoningLanguageInstruction(t *testing.T) {
	// auto 不干预
	if got := ReasoningLanguageInstruction("auto"); got != "" {
		t.Fatalf("auto 应返回空串，实际 %q", got)
	}

	instruction := ReasoningLanguageInstruction("zh-CN")
	if !strings.Contains(instruction, "Simplified Chinese") {
		t.Fatalf("应含语言名：%q", instruction)
	}
	if !strings.Contains(instruction, "zh-CN") {
		t.Fatalf("应含语言代码：%q", instruction)
	}
	// 必须区分「可见推理」与「最终回答」
	if !strings.Contains(instruction, "visible reasoning") {
		t.Fatalf("应说明只影响推理：%q", instruction)
	}
	if !strings.Contains(instruction, "final answer") {
		t.Fatalf("应说明最终回答另由回复语言决定：%q", instruction)
	}
}

func TestReasoningLanguageInstructionUnknownFallsBack(t *testing.T) {
	// 未知语言回落到 auto，指令为空
	if got := ReasoningLanguageInstruction("fr-FR"); got != "" {
		t.Fatalf("未知语言应返回空串，实际 %q", got)
	}
}

func TestDescribeReasoningLanguages(t *testing.T) {
	options := DescribeReasoningLanguages()
	if len(options) != 4 {
		t.Fatalf("应有 4 项，实际 %d", len(options))
	}
	seen := map[string]bool{}
	for _, option := range options {
		if option.Value == "" || option.I18n == "" {
			t.Errorf("每项都应有 value 与 i18n：%+v", option)
		}
		if seen[option.Value] {
			t.Errorf("value 重复：%q", option.Value)
		}
		seen[option.Value] = true
	}
	if !seen[LanguageAuto] {
		t.Fatal("应包含 auto")
	}
}

// ---------- sdk_compat ----------

func TestDropUnsupportedParams(t *testing.T) {
	params := map[string]any{
		"model":       "gpt-4",
		"temperature": 0.7,
		"legacy_opt":  true,
		"another_old": 42,
	}

	got := DropUnsupportedParams([]string{"model", "temperature", "max_tokens"}, params)
	if len(got) != 2 {
		t.Fatalf("应只剩 2 个，实际 %d：%v", len(got), got)
	}
	if _, ok := got["legacy_opt"]; ok {
		t.Fatal("不支持的应被删除")
	}
	if got["model"] != "gpt-4" {
		t.Fatal("支持的应保留")
	}
}

// nil 接受列表等价于 Python 版的 **kwargs：全接受。
func TestDropUnsupportedParamsNilMeansAll(t *testing.T) {
	params := map[string]any{"a": 1, "b": 2}
	got := DropUnsupportedParams(nil, params)
	if len(got) != 2 {
		t.Fatalf("nil 应全保留，实际 %v", got)
	}
}

func TestDropUnsupportedParamsEmpty(t *testing.T) {
	if got := DropUnsupportedParams([]string{"a"}, nil); got != nil {
		t.Fatalf("nil 参数应原样返回 nil，实际 %v", got)
	}
}

// 「先看再删」：有些调用方只想记录不想删。
func TestUnsupportedParamsLists(t *testing.T) {
	params := map[string]any{"keep": 1, "old_b": 2, "old_a": 3}
	dropped := UnsupportedParams([]string{"keep"}, params)

	if len(dropped) != 2 {
		t.Fatalf("应列出 2 个，实际 %v", dropped)
	}
	// 排序：日志与测试需要可复现顺序
	if dropped[0] != "old_a" || dropped[1] != "old_b" {
		t.Fatalf("应按字母序：%v", dropped)
	}
	// 原 map 不该被改动
	if len(params) != 3 {
		t.Fatal("UnsupportedParams 不该修改入参")
	}
}

func TestUnsupportedParamsNilAccepted(t *testing.T) {
	if got := UnsupportedParams(nil, map[string]any{"a": 1}); got != nil {
		t.Fatalf("nil 接受列表应返回 nil，实际 %v", got)
	}
}

// 依赖升级后上游悄悄废掉某参数时，这条日志是唯一线索。
func TestDropUnsupportedParamsReportsDropped(t *testing.T) {
	params := map[string]any{"model": "x", "deprecated_flag": true}
	dropped := UnsupportedParams([]string{"model"}, params)
	if len(dropped) != 1 || dropped[0] != "deprecated_flag" {
		t.Fatalf("应报告被丢弃的参数：%v", dropped)
	}
}
