package tools

import (
	"fmt"
	"strings"
	"testing"
)

func TestToolResultConstants(t *testing.T) {
	// 与 tool_result.py:12-13 一致
	if DefaultToolResultLimit != 8000 {
		t.Fatalf("默认限制应为 8000，实际 %d", DefaultToolResultLimit)
	}
	if MaxToolResultLimit != 32000 {
		t.Fatalf("上限应为 32000，实际 %d", MaxToolResultLimit)
	}
	if ToolResultTTLHours != 2 {
		t.Fatalf("TTL 应为 2 小时，实际 %d", ToolResultTTLHours)
	}

	// 提示应说明可翻页
	if !strings.Contains(ToolResultNote, "offset") {
		t.Fatalf("应说明翻页方式：%q", ToolResultNote)
	}
}

// ---------- 长度夹取 ----------

// **下限是 1 而不是默认值**。
func TestClampToolResultSpan(t *testing.T) {
	// 0 与负数 → 默认
	if got := ClampToolResultSpan(0); got != DefaultToolResultLimit {
		t.Fatalf("0 应用默认：%d", got)
	}
	if got := ClampToolResultSpan(-100); got != DefaultToolResultLimit {
		t.Fatalf("负数应用默认：%d", got)
	}

	// 正常
	if got := ClampToolResultSpan(1); got != 1 {
		t.Fatalf("1 应保留：%d", got)
	}
	if got := ClampToolResultSpan(5000); got != 5000 {
		t.Fatalf("5000 应保留：%d", got)
	}

	// 上限
	if got := ClampToolResultSpan(100000); got != MaxToolResultLimit {
		t.Fatalf("应夹到 %d：%d", MaxToolResultLimit, got)
	}
	if got := ClampToolResultSpan(MaxToolResultLimit); got != MaxToolResultLimit {
		t.Fatalf("恰好上限应保留：%d", got)
	}
}

// ---------- 参数校验 ----------

func TestValidateToolResultArgs(t *testing.T) {
	// 正常
	ref, offset, span, errMsg := ValidateToolResultArgs("ref-1", 0, 8000)
	if errMsg != "" {
		t.Fatalf("不该报错：%q", errMsg)
	}
	if ref != "ref-1" || offset != 0 || span != 8000 {
		t.Fatalf("参数不对：%q %d %d", ref, offset, span)
	}

	// 去空白
	ref, _, _, _ = ValidateToolResultArgs("  ref-1  ", 0, 100)
	if ref != "ref-1" {
		t.Fatalf("应去空白：%q", ref)
	}
}

// **ref 必需**。
func TestValidateToolResultArgsMissingRef(t *testing.T) {
	for _, ref := range []string{"", "   "} {
		_, _, _, errMsg := ValidateToolResultArgs(ref, 0, 8000)
		if errMsg == "" {
			t.Errorf("%q 应报错", ref)
		}
		if !strings.Contains(errMsg, "required") {
			t.Errorf("应说明必需：%q", errMsg)
		}
	}
}

// **转换失败要报错，不能静默用默认值**。
func TestValidateToolResultArgsBadNumbers(t *testing.T) {
	// offset 非数字
	_, _, _, errMsg := ValidateToolResultArgs("ref", "abc", 8000)
	if errMsg == "" {
		t.Fatal("offset 应报错")
	}
	if !strings.Contains(errMsg, "integers") {
		t.Fatalf("应说明：%q", errMsg)
	}

	// limit 非数字
	_, _, _, errMsg = ValidateToolResultArgs("ref", 0, "xyz")
	if errMsg == "" {
		t.Fatal("limit 应报错")
	}
}

// 字符串数字要能转换。
func TestValidateToolResultArgsStringNumbers(t *testing.T) {
	_, offset, span, errMsg := ValidateToolResultArgs("ref", "100", "500")
	if errMsg != "" {
		t.Fatalf("不该报错：%q", errMsg)
	}
	if offset != 100 || span != 500 {
		t.Fatalf("转换不对：%d %d", offset, span)
	}
}

// **负 offset 夹到 0**。
func TestValidateToolResultArgsNegativeOffset(t *testing.T) {
	_, offset, _, errMsg := ValidateToolResultArgs("ref", -50, 8000)
	if errMsg != "" {
		t.Fatalf("不该报错：%q", errMsg)
	}
	if offset != 0 {
		t.Fatalf("负 offset 应夹到 0：%d", offset)
	}
}

// nil 与空串按 0 处理。
func TestValidateToolResultArgsNil(t *testing.T) {
	_, offset, span, errMsg := ValidateToolResultArgs("ref", nil, nil)
	if errMsg != "" {
		t.Fatalf("不该报错：%q", errMsg)
	}
	if offset != 0 {
		t.Fatalf("nil offset 应是 0：%d", offset)
	}
	// nil limit → 0 → 默认
	if span != DefaultToolResultLimit {
		t.Fatalf("nil limit 应用默认：%d", span)
	}
}

// bool 不算整数。
func TestValidateToolResultArgsBool(t *testing.T) {
	_, _, _, errMsg := ValidateToolResultArgs("ref", true, 8000)
	if errMsg == "" {
		t.Fatal("bool 应报错")
	}
}

// ---------- 结果构造 ----------

func TestBuildToolResultRead(t *testing.T) {
	result := BuildToolResultRead("ref-1", 100, 500, "返回的内容")

	if result.ResultRef != "ref-1" {
		t.Fatalf("ref 不对：%q", result.ResultRef)
	}
	if result.ReturnedChars != len([]rune("返回的内容")) {
		t.Fatalf("应数字符：%d", result.ReturnedChars)
	}
}

// **ReturnedChars 用 rune 数不是字节数**。
func TestBuildToolResultReadChinese(t *testing.T) {
	text := "中文内容"
	result := BuildToolResultRead("ref", 0, 100, text)

	if result.ReturnedChars != 4 {
		t.Fatalf("应是 4 个字符，实际 %d", result.ReturnedChars)
	}
	// 字节数是 12
	if len(text) != 12 {
		t.Fatalf("测试前提：字节数应是 12，实际 %d", len(text))
	}
}

func TestBuildToolResultMissing(t *testing.T) {
	result := BuildToolResultMissing("ref-9")

	if result.ErrMsg == "" {
		t.Fatal("应有错误")
	}
	if !strings.Contains(result.ErrMsg, "ref-9") {
		t.Fatalf("应含 ref：%q", result.ErrMsg)
	}
	// **应说明保留时长**
	if !strings.Contains(result.ErrMsg, "2 小时") {
		t.Fatalf("应说明 TTL：%q", result.ErrMsg)
	}
	// 应给出指引
	if !strings.Contains(result.ErrMsg, "重新执行") {
		t.Fatalf("应给出指引：%q", result.ErrMsg)
	}
}

func TestToolResultReadResultDict(t *testing.T) {
	// 成功
	result := BuildToolResultRead("ref-1", 0, 100, "内容")
	dict := result.Dict()

	if dict["result_ref"] != "ref-1" {
		t.Fatalf("ref 不对：%v", dict)
	}
	if dict["note"] != ToolResultNote {
		t.Fatalf("note 不对：%v", dict)
	}
	if dict["content"] != "内容" {
		t.Fatalf("content 不对：%v", dict)
	}

	// 失败时只输出 error
	failed := BuildToolResultMissing("ref-9")
	failedDict := failed.Dict()
	if failedDict["error"] == nil {
		t.Fatal("应有 error")
	}
	if len(failedDict) != 1 {
		t.Fatalf("失败时只该有 error：%v", failedDict)
	}
}

// ---------- 文本切片 ----------

// **按 rune 切**：按字节切会把中文切乱。
func TestSliceResultTextChinese(t *testing.T) {
	text := "零一二三四五六七八九"

	// 取 3..6
	got := SliceResultText(text, 3, 3)

	if got != "三四五" {
		t.Fatalf("切片不对：%q", got)
	}
}

// 越界返回空串（翻页终点）。
func TestSliceResultTextOutOfRange(t *testing.T) {
	text := "短文本"

	if got := SliceResultText(text, 100, 10); got != "" {
		t.Fatalf("越界应返回空：%q", got)
	}

	// 负 offset 夹到 0
	got := SliceResultText(text, -5, 2)
	if got != "短文" {
		t.Fatalf("负 offset 应从 0 开始：%q", got)
	}
}

// 长度超出剩余部分时截到末尾。
func TestSliceResultTextPartial(t *testing.T) {
	text := "一二三"

	got := SliceResultText(text, 1, 100)

	if got != "二三" {
		t.Fatalf("应截到末尾：%q", got)
	}
}

func TestSliceResultTextEmpty(t *testing.T) {
	if got := SliceResultText("", 0, 100); got != "" {
		t.Fatalf("空文本应返回空：%q", got)
	}
}

func TestHasMoreResult(t *testing.T) {
	text := "0123456789" // 10 个字符

	// 读完前 5 个，还有
	if !HasMoreResult(text, 0, 5) {
		t.Fatal("应还有内容")
	}

	// 读完全部
	if HasMoreResult(text, 0, 10) {
		t.Fatal("应没有内容了")
	}

	// 超过总数
	if HasMoreResult(text, 5, 100) {
		t.Fatal("应没有内容了")
	}

	// 空文本
	if HasMoreResult("", 0, 10) {
		t.Fatal("空文本不该有内容")
	}
}

func TestDescribeToolResultRead(t *testing.T) {
	// 成功
	desc := DescribeToolResultRead(BuildToolResultRead("ref-1", 0, 10, "内容"))
	if !strings.Contains(desc, "ref-1") {
		t.Fatalf("应含 ref：%q", desc)
	}

	// 失败
	desc = DescribeToolResultRead(BuildToolResultMissing("ref-9"))
	if !strings.Contains(desc, "error") {
		t.Fatalf("应说明错误：%q", desc)
	}
}

// ---------- 端到端 ----------

// 从全文分批读取的完整链路。
func TestToolResultEndToEnd(t *testing.T) {
	// 一段 20000 字符的文本。
	// 注意：不能用周期性数据（如 strings.Repeat("abc", N)）——
	// 那样不同偏移的切片会完全相同，测不出切片是否真的生效。
	var builder strings.Builder
	for i := 0; builder.Len() < 20000; i++ {
		fmt.Fprintf(&builder, "%05d-", i)
	}
	full := builder.String()[:20000]

	// 1. 校验参数
	ref, offset, span, errMsg := ValidateToolResultArgs("ref-1", 0, DefaultToolResultLimit)
	if errMsg != "" {
		t.Fatalf("不该报错：%q", errMsg)
	}

	// 2. 切出第一段
	first := SliceResultText(full, offset, span)
	result := BuildToolResultRead(ref, offset, span, first)

	if result.ReturnedChars != DefaultToolResultLimit {
		t.Fatalf("应返回 %d 字符：%d", DefaultToolResultLimit, result.ReturnedChars)
	}
	if !HasMoreResult(full, offset, span) {
		t.Fatal("应还有内容")
	}

	// 3. 翻到第二段
	nextOffset := offset + result.ReturnedChars
	_, nextOffset, nextSpan, _ := ValidateToolResultArgs("ref-1", nextOffset, DefaultToolResultLimit)
	second := SliceResultText(full, nextOffset, nextSpan)

	if second == first {
		t.Fatal("第二段不该与第一段相同")
	}

	// 4. 读到末尾
	_, lastOffset, lastSpan, _ := ValidateToolResultArgs("ref-1", 19990, MaxToolResultLimit)
	last := SliceResultText(full, lastOffset, lastSpan)

	if len(last) != 10 {
		t.Fatalf("末尾应是 10 字符：%d", len(last))
	}
	if HasMoreResult(full, lastOffset, lastSpan) {
		t.Fatal("末尾不该还有内容")
	}

	// 5. 再往后是空的
	if got := SliceResultText(full, 50000, 100); got != "" {
		t.Fatalf("越界应是空：%q", got)
	}
}
