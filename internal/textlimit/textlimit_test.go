package textlimit

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// **三步**。
func TestBytes(t *testing.T) {
	// **limit <= 0 → 空串**
	for _, limit := range []int{0, -1, -100} {
		if got := Bytes("abc", limit); got != "" {
			t.Errorf("limit=%d 应是空串：%q", limit, got)
		}
	}

	// **够短 → 原样**
	if got := Bytes("abc", 10); got != "abc" {
		t.Fatalf("不该变：%q", got)
	}
	// **恰好等于**
	if got := Bytes("abc", 3); got != "abc" {
		t.Fatalf("恰好不该变：%q", got)
	}

	// 超限截断
	if got := Bytes("abcdef", 3); got != "abc" {
		t.Fatalf("不对：%q", got)
	}
}

// **不切断多字节字符**。
func TestBytesCharBoundary(t *testing.T) {
	// 每个中文三字节
	text := "中文字" // 9 字节

	// **截在 4 字节 → 只能容下 1 个完整字符**
	if got := Bytes(text, 4); got != "中" {
		t.Fatalf("应回退到字符边界：%q (bytes=%d)", got, len(got))
	}

	// 截在 7 字节 → 2 个完整字符
	if got := Bytes(text, 7); got != "中文" {
		t.Fatalf("应得 2 字：%q", got)
	}

	// **结果必须合法且不超限**
	for limit := 1; limit <= 12; limit++ {
		result := Bytes(text, limit)
		if !utf8.ValidString(result) {
			t.Errorf("limit=%d 产生了非法 UTF-8：%q", limit, result)
		}
		if len(result) > limit {
			t.Errorf("limit=%d 超限：%d 字节", limit, len(result))
		}
	}
}

// **emoji 四字节**。
func TestBytesEmoji(t *testing.T) {
	text := "😀😀" // 每个 4 字节

	// **截在 5 字节** → 只能容下 1 个 emoji
	got := Bytes(text, 5)
	if got != "😀" {
		t.Fatalf("应是 1 个 emoji：%q (bytes=%d)", got, len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatal("应合法 UTF-8")
	}
}

// **混合文本**。
func TestBytesMixed(t *testing.T) {
	text := "a中b文c" // 1+3+1+3+1 = 9 字节

	for limit := 1; limit <= 9; limit++ {
		result := Bytes(text, limit)
		if !utf8.ValidString(result) {
			t.Errorf("limit=%d 非法：%q", limit, result)
		}
		if len(result) > limit {
			t.Errorf("limit=%d 超限", limit)
		}
	}
}

// **可能比 limit 少 1–3 字节**。
func TestBytesMayUndershoot(t *testing.T) {
	text := "中文" // 6 字节

	// **limit=5 → 只能取 3 字节（1 个字符）**
	got := Bytes(text, 5)
	if len(got) != 3 {
		t.Fatalf("应是 3 字节：%d", len(got))
	}
	// **确实少于 limit**
	if len(got) >= 5 {
		t.Fatalf("应少于 5：%d", len(got))
	}
}

// **纯 ASCII 不浪费**。
func TestBytesASCII(t *testing.T) {
	// **ASCII 每字节一个字符 → 精确截到 limit**
	if got := Bytes("abcdefgh", 5); got != "abcde" {
		t.Fatalf("ASCII 应精确：%q", got)
	}
}

// 空串。
func TestBytesEmpty(t *testing.T) {
	if got := Bytes("", 10); got != "" {
		t.Fatalf("应是空：%q", got)
	}
}

// ---------- 带后缀 ----------

// **后缀计入 limit**。
func TestBytesWithSuffix(t *testing.T) {
	// **总字节不超过 limit**
	got := BytesWithSuffix("abcdefghij", 8, "…")

	if len(got) > 8 {
		t.Fatalf("总长应不超 8：%d (%q)", len(got), got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("应有后缀：%q", got)
	}
}

// **后缀是中文时按字节算**。
func TestBytesWithSuffixCJK(t *testing.T) {
	// `…` 是三字节
	got := BytesWithSuffix("这是一段很长的中文文本", 20, "…")

	if len(got) > 20 {
		t.Fatalf("应不超 20 字节：%d", len(got))
	}
	if !utf8.ValidString(got) {
		t.Fatal("应合法 UTF-8")
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("应有后缀：%q", got)
	}
}

// **后缀比 limit 长时只返回后缀**。
func TestBytesWithSuffixSuffixTooLong(t *testing.T) {
	got := BytesWithSuffix("abcdef", 3, "long-suffix")

	if got != "long-suffix" {
		t.Fatalf("应只返回后缀：%q", got)
	}
}

// 够短时不加后缀。
func TestBytesWithSuffixNoTruncation(t *testing.T) {
	got := BytesWithSuffix("abc", 10, "…")

	if got != "abc" {
		t.Fatalf("不该加后缀：%q", got)
	}
}

// limit <= 0。
func TestBytesWithSuffixZeroLimit(t *testing.T) {
	for _, limit := range []int{0, -1} {
		if got := BytesWithSuffix("abc", limit, "…"); got != "" {
			t.Errorf("limit=%d 应是空：%q", limit, got)
		}
	}
}

// ---------- 按字符 ----------

// **按字符数**。
func TestRunes(t *testing.T) {
	text := "中文字" // 3 个字符，9 字节

	// **截到 2 字符**
	if got := Runes(text, 2); got != "中文" {
		t.Fatalf("应是 2 字：%q", got)
	}

	// **对照：按字节截 2 只得到 0 字符**
	if got := Bytes(text, 2); got != "" {
		t.Fatalf("按字节截 2 应得空：%q", got)
	}
}

// **ASCII 两者一致**。
func TestRunesASCII(t *testing.T) {
	if got := Runes("abcdef", 3); got != "abc" {
		t.Fatalf("不对：%q", got)
	}
}

// limit <= 0。
func TestRunesZeroLimit(t *testing.T) {
	for _, limit := range []int{0, -1} {
		if got := Runes("abc", limit); got != "" {
			t.Errorf("limit=%d 应是空：%q", limit, got)
		}
	}
}

// **带后缀按字符计**。
func TestRunesWithSuffix(t *testing.T) {
	text := "这是一段很长的中文文本"

	got := RunesWithSuffix(text, 5, "…")

	// **总字符数不超 5**
	if len([]rune(got)) > 5 {
		t.Fatalf("应不超 5 字符：%d (%q)", len([]rune(got)), got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("应有后缀：%q", got)
	}
}

// 后缀太长。
func TestRunesWithSuffixTooLong(t *testing.T) {
	got := RunesWithSuffix("abc", 2, "verylong")

	if got != "verylong" {
		t.Fatalf("应只返回后缀：%q", got)
	}
}

// ---------- 别名 ----------

func TestTrimToBytes(t *testing.T) {
	if got := TrimToBytes("中文字", 4); got != "中" {
		t.Fatalf("别名应同 Bytes：%q", got)
	}
}

// ---------- 端到端 ----------

// 一次「配额约束」的完整链。
func TestBytesQuotaEndToEnd(t *testing.T) {
	// 模拟：一个 100 字节的日志字段上限
	const quota = 100
	text := strings.Repeat("中文日志", 30) // 4 字 × 30 = 120 字符，360 字节

	result := Bytes(text, quota)

	// **不超配额**
	if len(result) > quota {
		t.Fatalf("超配额：%d > %d", len(result), quota)
	}
	// **合法 UTF-8**
	if !utf8.ValidString(result) {
		t.Fatal("应合法 UTF-8")
	}
	// **尽量用满**（误差不超过 3 字节）
	if quota-len(result) > 3 {
		t.Fatalf("浪费太多：%d 字节", quota-len(result))
	}
}

// 一次「展示约束」的完整链。
func TestRunesDisplayEndToEnd(t *testing.T) {
	text := "这是一段需要在界面上显示的较长中文标题"

	result := RunesWithSuffix(text, 10, "…")

	// **不超 10 字符**
	if len([]rune(result)) > 10 {
		t.Fatalf("超 10 字符：%d", len([]rune(result)))
	}
	// **有后缀**
	if !strings.HasSuffix(result, "…") {
		t.Fatalf("应有后缀：%q", result)
	}
	// **内容正确**（前 9 字 + 后缀）
	want := string([]rune(text)[:9]) + "…"
	if result != want {
		t.Fatalf("内容不对：%q vs %q", result, want)
	}
}

// **两种约束不能混用**。
func TestByteVsRuneConstraints(t *testing.T) {
	text := "五十个字的标题" // 短但含中文

	// **按字节 10** → 只能容下 3 个字符（9 字节）
	byBytes := Bytes(text, 10)
	// **按字符 10** → 全部容下（6 字符）
	byRunes := Runes(text, 10)

	if len(byBytes) > 10 {
		t.Fatalf("字节截断超限：%d", len(byBytes))
	}
	if byRunes != text {
		t.Fatalf("字符截断不该丢内容：%q", byRunes)
	}
	// **两者结果不同**
	if byBytes == byRunes {
		t.Fatal("两种约束应得到不同结果")
	}
}
