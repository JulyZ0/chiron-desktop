package pricing

import (
	"strings"
	"testing"
)

func TestNormalizeModel(t *testing.T) {
	// 注意 gpt-4 → gpt：源实现把所有末尾数字段都去掉，包括主版本号。
	// 这不是笔误，是 sync.py:114 的实际行为（用 Python 实测确认过：
	// "gpt-4".split("-") 末位 "4".isdigit() 为真，会被 pop）。
	// 与源保持一致，否则交叉验证的交集会不同。
	cases := map[string]string{
		"GPT-4":                      "gpt",
		"  gpt-4  ":                  "gpt",
		"gpt_4":                      "gpt",
		"gpt.4":                      "gpt",
		"gpt/4":                      "gpt",
		"gpt 4":                      "gpt",
		"gpt-4-0613":                 "gpt",
		"gpt-4-32k-0613":             "gpt-4-32k", // 去末尾 0613 后 "32k" 不是纯数字，停住
		"claude-3-5-sonnet-20241022": "claude-3-5-sonnet",
		"gpt-4-turbo":                "gpt-4-turbo",
		"gpt-4o":                     "gpt-4o",
		"":                           "",
		"---":                        "",
	}
	for in, want := range cases {
		if got := NormalizeModel(in); got != want {
			t.Errorf("NormalizeModel(%q) = %q，期望 %q", in, got, want)
		}
	}
}

// gpt-4 与 gpt-4-turbo 必须能区分：只去末尾数字，不动中间的。
func TestNormalizeModelKeepsDistinctVariants(t *testing.T) {
	base := NormalizeModel("gpt-4")
	turbo := NormalizeModel("gpt-4-turbo")
	o := NormalizeModel("gpt-4o")
	if base == turbo || base == o || turbo == o {
		t.Fatalf("不同变体不应归一成同一个键：%q / %q / %q", base, turbo, o)
	}
}

func TestSanitizeReasonStripsURLPath(t *testing.T) {
	raw := "fetch failed: https://api.example.com/v1/prices?token=abc123 timed out"
	got := SanitizeReason(raw, 0)
	if strings.Contains(got, "abc123") {
		t.Fatalf("URL 查询串里的 token 必须被去掉：%q", got)
	}
	if strings.Contains(got, "/v1/prices") {
		t.Fatalf("URL 路径应被去掉：%q", got)
	}
	if !strings.Contains(got, "https://api.example.com") {
		t.Fatalf("host 应保留：%q", got)
	}
}

func TestSanitizeReasonMasksSecrets(t *testing.T) {
	cases := []struct {
		raw  string
		gone string
	}{
		{"api_key=sk-1234567890 failed", "sk-1234567890"},
		{"Authorization: Bearer abcd1234", "abcd1234"},
		{"token=ghp_secret", "ghp_secret"},
		{"password: hunter2", "hunter2"},
	}
	for _, c := range cases {
		got := SanitizeReason(c.raw, 0)
		if strings.Contains(got, c.gone) {
			t.Errorf("SanitizeReason(%q) 泄漏了 %q：%q", c.raw, c.gone, got)
		}
		if !strings.Contains(got, "***") {
			t.Errorf("SanitizeReason(%q) 应留下打码标记：%q", c.raw, got)
		}
	}
}

func TestSanitizeReasonTruncates(t *testing.T) {
	raw := strings.Repeat("x", 500)
	got := SanitizeReason(raw, 50)
	// 按 rune 截断：50 个 rune 含省略号
	if runes := []rune(got); len(runes) != 50 {
		t.Fatalf("截断后应为 50 个字符，实际 %d", len(runes))
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("截断应带省略号：%q", got)
	}
}

func TestSanitizeReasonCollapsesWhitespace(t *testing.T) {
	got := SanitizeReason("a\n\t  b   c", 0)
	if got != "a b c" {
		t.Fatalf("空白应折叠成单空格，实际 %q", got)
	}
}

func TestToFloat(t *testing.T) {
	cases := []struct {
		in   any
		want float64
	}{
		{1.5, 1.5},
		{float32(2.5), 2.5},
		{3, 3.0},
		{int64(4), 4.0},
		{"5.5", 5.5},
		{"  6.5  ", 6.5},
		{"abc", 0},
		{nil, 0},
		{0.0, 0},  // 非正即 0
		{-1.0, 0}, // 负价无意义
		{true, 0}, // 布尔当数字是数据错误
	}
	for _, c := range cases {
		if got := toFloat(c.in); got != c.want {
			t.Errorf("toFloat(%v) = %v，期望 %v", c.in, got, c.want)
		}
	}
}

func TestParsePortkeyConvertsPerToken(t *testing.T) {
	payload := map[string]any{
		"gpt-4": map[string]any{
			"pricing_config": map[string]any{
				"pay_as_you_go": map[string]any{
					"request_token":  map[string]any{"price": 0.00003},
					"response_token": map[string]any{"price": 0.00006},
				},
			},
		},
		"unpriced": map[string]any{
			"pricing_config": map[string]any{
				"pay_as_you_go": map[string]any{
					"request_token":  map[string]any{"price": 0},
					"response_token": map[string]any{"price": 0},
				},
			},
		},
	}
	got := ParsePortkey(payload, "")
	if len(got) != 1 {
		t.Fatalf("应只解析出 1 条，实际 %d：%v", len(got), got)
	}
	price, ok := got["gpt"]
	if !ok {
		t.Fatalf("缺少 gpt（gpt-4 归一到 gpt）：%v", got)
	}
	// per-token × 10 = per-1k
	if diff := price.InputPer1K - 0.0003; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("输入价换算错误：%v", price.InputPer1K)
	}
	if diff := price.OutputPer1K - 0.0006; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("输出价换算错误：%v", price.OutputPer1K)
	}
	if price.Provider != "openai" {
		t.Fatalf("默认 provider 应为 openai，实际 %q", price.Provider)
	}
}

func TestParseLLMRatesSkipsNonUSD(t *testing.T) {
	payload := map[string]any{
		"models": []any{
			map[string]any{
				"name":     "gpt-4",
				"provider": map[string]any{"slug": "openai"},
				"prices": []any{
					map[string]any{"priceUnit": "EUR", "inputPricePerMillion": 30.0, "outputPricePerMillion": 60.0},
					map[string]any{"priceUnit": "USD", "inputPricePerMillion": 30.0, "outputPricePerMillion": 60.0},
				},
			},
		},
	}
	got := ParseLLMRates(payload, "")
	if got.SkippedCurrency != 1 {
		t.Fatalf("应跳过 1 条非 USD，实际 %d", got.SkippedCurrency)
	}
	price, ok := got.Prices["gpt"]
	if !ok {
		t.Fatalf("缺少 gpt（gpt-4 归一到 gpt）：%v", got.Prices)
	}
	// per-million ÷ 1000 = per-1k
	if diff := price.InputPer1K - 0.03; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("输入价换算错误：%v", price.InputPer1K)
	}
	if price.Provider != "openai" {
		t.Fatalf("provider 应取 entry 的 slug，实际 %q", price.Provider)
	}
}

func TestParseLLMRatesTakesFirstValidPrice(t *testing.T) {
	payload := map[string]any{
		"models": []any{
			map[string]any{
				"name": "m",
				"prices": []any{
					map[string]any{"priceUnit": "USD", "inputPricePerMillion": 10.0},
					map[string]any{"priceUnit": "USD", "inputPricePerMillion": 99.0},
				},
			},
		},
	}
	got := ParseLLMRates(payload, "")
	if diff := got.Prices["m"].InputPer1K - 0.01; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("应取第一个有效价格（0.01），实际 %v", got.Prices["m"].InputPer1K)
	}
}

func TestParsePriceTokenFiltersInactive(t *testing.T) {
	payload := map[string]any{
		"data": []any{
			map[string]any{"modelId": "active-model", "status": "active", "inputPerMTok": 10.0, "outputPerMTok": 20.0},
			map[string]any{"modelId": "retired-model", "status": "retired", "inputPerMTok": 5.0, "outputPerMTok": 10.0},
			// 没有 status 字段时按 active 处理
			map[string]any{"modelId": "implicit-model", "inputPerMTok": 3.0, "outputPerMTok": 6.0},
		},
	}
	got := ParsePriceToken(payload, "")
	if _, ok := got["retired-model"]; ok {
		t.Fatal("下架模型应被过滤")
	}
	if len(got) != 2 {
		t.Fatalf("应解析出 2 条，实际 %d：%v", len(got), got)
	}
}

func TestParsePriceTokenFallsBackToDisplayName(t *testing.T) {
	payload := map[string]any{
		"data": []any{
			map[string]any{"displayName": "Nice Model", "inputPerMTok": 10.0},
		},
	}
	got := ParsePriceToken(payload, "")
	if _, ok := got["nice-model"]; !ok {
		t.Fatalf("应使用 displayName 兜底：%v", got)
	}
}

func TestParsersIgnoreMalformedEntries(t *testing.T) {
	// 坏数据不该 panic，也不该产出条目。
	if got := ParsePortkey(map[string]any{"x": "not-a-map"}, ""); len(got) != 0 {
		t.Fatalf("非对象条目应跳过：%v", got)
	}
	if got := ParseLLMRates(map[string]any{"models": "not-a-list"}, ""); len(got.Prices) != 0 {
		t.Fatalf("非数组应跳过：%v", got.Prices)
	}
	if got := ParsePriceToken(map[string]any{"data": nil}, ""); len(got) != 0 {
		t.Fatalf("nil 数组应跳过：%v", got)
	}
}
