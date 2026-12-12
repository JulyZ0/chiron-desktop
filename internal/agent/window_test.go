package agent

import (
	"errors"
	"math"
	"strings"
	"testing"
)

// stubLookup 是测试用的数据源。
type stubLookup struct {
	window    int
	windowErr error
	output    *int
	outputErr error
}

func (s stubLookup) ContextWindow(string) (int, error) {
	return s.window, s.windowErr
}

func (s stubLookup) MaxOutputTokens(string) (*int, error) {
	return s.output, s.outputErr
}

func TestWindowConstants(t *testing.T) {
	// 与 model_window.py:12-17 一致
	if WindowCacheTTLSeconds != 300 {
		t.Fatalf("缓存 TTL 应为 300，实际 %d", WindowCacheTTLSeconds)
	}
	if DefaultContextWindow != 65536 {
		t.Fatalf("默认窗口应为 65536，实际 %d", DefaultContextWindow)
	}
	if MinMaxOutputTokens != 256 {
		t.Fatalf("最小输出应为 256，实际 %d", MinMaxOutputTokens)
	}
	if CompactTriggerRatio != 0.85 {
		t.Fatalf("触发比应为 0.85，实际 %v", CompactTriggerRatio)
	}
	if CompactKeepRatio != 0.10 {
		t.Fatalf("保留比应为 0.10，实际 %v", CompactKeepRatio)
	}
}

// ---------- 窗口缓存 ----------

func TestRememberWindow(t *testing.T) {
	ClearWindowCache()

	RememberWindow("model-a", 128000)
	if value, ok := CachedWindow("model-a"); !ok || value != 128000 {
		t.Fatalf("应缓存 128000，实际 %d %v", value, ok)
	}

	// 没缓存过的
	if _, ok := CachedWindow("model-b"); ok {
		t.Fatal("未缓存的不该命中")
	}

	// **非正值被忽略**：0 或负数会让压缩算出荒谬的预算
	RememberWindow("model-c", 0)
	RememberWindow("model-d", -100)
	if _, ok := CachedWindow("model-c"); ok {
		t.Fatal("0 不该被缓存")
	}
	if _, ok := CachedWindow("model-d"); ok {
		t.Fatal("负数不该被缓存")
	}

	// 空模型名
	RememberWindow("", 1000)
	if _, ok := CachedWindow(""); ok {
		t.Fatal("空模型名不该被缓存")
	}
}

func TestContextWindowFromCache(t *testing.T) {
	ClearWindowCache()
	RememberWindow("cached", 32000)

	// 有缓存时不查数据源
	lookup := stubLookup{window: 999999}
	if got := ContextWindow("cached", lookup); got != 32000 {
		t.Fatalf("应用缓存值 32000，实际 %d", got)
	}
}

func TestContextWindowFromLookup(t *testing.T) {
	ClearWindowCache()

	lookup := stubLookup{window: 200000}
	if got := ContextWindow("new-model", lookup); got != 200000 {
		t.Fatalf("应用查询值，实际 %d", got)
	}
	// 应被缓存
	if value, ok := CachedWindow("new-model"); !ok || value != 200000 {
		t.Fatalf("应缓存查询结果：%d %v", value, ok)
	}
}

// 查询失败时用默认值。
func TestContextWindowFallback(t *testing.T) {
	ClearWindowCache()

	// 查询报错
	lookup := stubLookup{windowErr: errors.New("DB 挂了")}
	if got := ContextWindow("m1", lookup); got != DefaultContextWindow {
		t.Fatalf("应用默认值，实际 %d", got)
	}

	// 查询返回 0
	lookup = stubLookup{window: 0}
	if got := ContextWindow("m2", lookup); got != DefaultContextWindow {
		t.Fatalf("应用默认值，实际 %d", got)
	}

	// 无数据源
	if got := ContextWindow("m3", nil); got != DefaultContextWindow {
		t.Fatalf("应用默认值，实际 %d", got)
	}

	// 空模型名直接返回默认
	if got := ContextWindow("", nil); got != DefaultContextWindow {
		t.Fatalf("空模型应用默认值，实际 %d", got)
	}
}

// ---------- 输出上限缓存 ----------

func TestRememberMaxOutput(t *testing.T) {
	ClearWindowCache()

	RememberMaxOutput("m1", 4096)
	got := MaxOutputTokens("m1", 999, nil)
	if got != 4096 {
		t.Fatalf("应用缓存值，实际 %d", got)
	}

	// 非正值被忽略
	RememberMaxOutput("m2", 0)
	if got := MaxOutputTokens("m2", 999, nil); got != 999 {
		t.Fatalf("0 不该被缓存，应用 fallback，实际 %d", got)
	}
}

func TestMaxOutputTokensFromLookup(t *testing.T) {
	ClearWindowCache()

	value := 8192
	lookup := stubLookup{output: &value}
	if got := MaxOutputTokens("m1", 999, lookup); got != 8192 {
		t.Fatalf("应用查询值，实际 %d", got)
	}
}

// nil 表示未配置，用 fallback。
func TestMaxOutputTokensNil(t *testing.T) {
	ClearWindowCache()

	lookup := stubLookup{output: nil}
	if got := MaxOutputTokens("m1", 500, lookup); got != 500 {
		t.Fatalf("应用 fallback，实际 %d", got)
	}

	// 空的 fallback
	if got := MaxOutputTokens("m2", DefaultMaxOutputTokens, nil); got != 0 {
		t.Fatalf("应是 0，实际 %d", got)
	}
}

// ---------- 字符计数 ----------

func TestCountChars(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": "你好"},
	}

	chars := CountChars(messages)
	if chars <= 0 {
		t.Fatalf("应算出正数，实际 %d", chars)
	}
	// JSON 里应含键名与值
	if chars < 10 {
		t.Fatalf("字符数太少：%d", chars)
	}

	// 空列表
	if got := CountChars(nil); got != 0 {
		t.Fatalf("空列表应为 0，实际 %d", got)
	}
}

// 用 rune 数而不是字节数：中文一字三字节，字节数会高估三倍。
func TestCountCharsUsesRunes(t *testing.T) {
	// 只有中文内容
	chinese := []map[string]any{{"content": "中中中中"}}
	latin := []map[string]any{{"content": "abcd"}}

	chineseChars := CountChars(chinese)
	latinChars := CountChars(latin)

	// 两者字符数应相近（都加上了相同的 JSON 结构开销）
	diff := chineseChars - latinChars
	if diff < -10 || diff > 10 {
		t.Fatalf("中文与等长英文的字符数应相近，实际差 %d", diff)
	}
}

// ---------- token 估计 ----------

func TestTokenEstimatorEstimate(t *testing.T) {
	estimator := NewTokenEstimator()

	messages := []map[string]any{{"content": strings.Repeat("a", 400)}}
	estimate := estimator.Estimate(messages, "m1")

	// 400 字符 + JSON 开销 ≈ 420 字符 / 4 ≈ 105 token
	if estimate < 90 || estimate > 130 {
		t.Fatalf("估算应在 90-130 之间，实际 %d", estimate)
	}
}

func TestTokenEstimatorDefaultScale(t *testing.T) {
	estimator := NewTokenEstimator()
	if got := estimator.Scale("unknown"); got != 1.0 {
		t.Fatalf("默认应为 1.0，实际 %v", got)
	}
}

// **校准是这个类型的全部价值**：每次拿到真实 token 数就修正一次。
func TestTokenEstimatorCalibrate(t *testing.T) {
	estimator := NewTokenEstimator()
	messages := []map[string]any{{"content": strings.Repeat("a", 400)}}

	baseline := estimator.Estimate(messages, "m1")
	chars := CountChars(messages)

	// 实际 token 是基线的两倍（比如中文场景）
	actual := baseline * 2
	estimator.Calibrate(messages, "m1", actual)

	// 校准后 scale 应上升
	scale := estimator.Scale("m1")
	if scale <= 1.0 {
		t.Fatalf("scale 应上升，实际 %v", scale)
	}

	// 平滑 0.3：新值只占 30%
	observed := float64(actual) / (float64(chars) / CharsPerToken)
	expected := 1.0*(1-TokenSmoothing) + observed*TokenSmoothing
	if math.Abs(scale-expected) > 0.001 {
		t.Fatalf("scale 应约 %v，实际 %v", expected, scale)
	}
}

// 重复校准应逐渐收敛。
func TestTokenEstimatorConvergence(t *testing.T) {
	estimator := NewTokenEstimator()
	messages := []map[string]any{{"content": strings.Repeat("a", 400)}}
	chars := CountChars(messages)

	// 真实比例是 2.0
	target := 2.0
	actual := int(float64(chars) / CharsPerToken * target)

	for i := 0; i < 20; i++ {
		estimator.Calibrate(messages, "m1", actual)
	}

	scale := estimator.Scale("m1")
	if math.Abs(scale-target) > 0.05 {
		t.Fatalf("20 次校准后应收敛到 %v，实际 %v", target, scale)
	}
}

// **一次异常读数不该污染标定**。
func TestTokenEstimatorRejectsOutliers(t *testing.T) {
	// 实际值 <= 0
	estimator := NewTokenEstimator()
	messages := []map[string]any{{"content": "test"}}
	estimator.Calibrate(messages, "m1", 0)
	if got := estimator.Scale("m1"); got != 1.0 {
		t.Fatalf("零值不该改变 scale，实际 %v", got)
	}

	estimator.Calibrate(messages, "m1", -100)
	if got := estimator.Scale("m1"); got != 1.0 {
		t.Fatalf("负值不该改变 scale，实际 %v", got)
	}

	// 观测比例超出上限
	estimator = NewTokenEstimator()
	chars := CountChars(messages)
	huge := int(float64(chars)/CharsPerToken*100) + 1 // 比例远超 10
	estimator.Calibrate(messages, "m2", huge)
	if got := estimator.Scale("m2"); got != 1.0 {
		t.Fatalf("超上限不该改变 scale，实际 %v", got)
	}

	// 观测比例低于下限：短消息的字符数太小，
	// actual=1 仍会落在 [0.1, 10] 内，要用长消息才能跌破 0.1
	estimator = NewTokenEstimator()
	longMessages := []map[string]any{{"content": strings.Repeat("a", 1000)}}
	// chars ≈ 1020，chars/4 ≈ 255，actual=1 → observed ≈ 0.004 < 0.1
	estimator.Calibrate(longMessages, "m3", 1)
	if got := estimator.Scale("m3"); got != 1.0 {
		t.Fatalf("低于下限不该改变 scale，实际 %v", got)
	}
}

// 空消息不校准（没有信息）。
func TestTokenEstimatorCalibrateEmpty(t *testing.T) {
	estimator := NewTokenEstimator()
	estimator.Calibrate(nil, "m1", 100)

	if got := estimator.Scale("m1"); got != 1.0 {
		t.Fatalf("空消息不该校准，实际 %v", got)
	}
}

func TestTokenEstimatorResetScale(t *testing.T) {
	estimator := NewTokenEstimator()
	messages := []map[string]any{{"content": strings.Repeat("a", 400)}}

	estimator.Calibrate(messages, "m1", 200)
	if estimator.Scale("m1") == 1.0 {
		t.Fatal("应被校准")
	}

	estimator.ResetScale("m1")
	if got := estimator.Scale("m1"); got != 1.0 {
		t.Fatalf("重置后应回 1.0，实际 %v", got)
	}
}

// 不同模型的 scale 独立。
func TestTokenEstimatorPerModel(t *testing.T) {
	estimator := NewTokenEstimator()
	messages := []map[string]any{{"content": strings.Repeat("a", 400)}}

	estimator.Calibrate(messages, "m1", 200)

	if estimator.Scale("m1") == 1.0 {
		t.Fatal("m1 应被校准")
	}
	if estimator.Scale("m2") != 1.0 {
		t.Fatal("m2 不该受影响")
	}
}

// ---------- 图片 token ----------

func TestIterImageURLs(t *testing.T) {
	messages := []map[string]any{
		{
			"role": "user",
			"content": []any{
				map[string]any{"type": "text", "text": "看图"},
				map[string]any{
					"type":      "image_url",
					"image_url": map[string]any{"url": "data:image/png;base64,xxx"},
				},
			},
		},
	}

	urls := IterImageURLs(messages)
	if len(urls) != 1 {
		t.Fatalf("应提取 1 个 URL：%v", urls)
	}
	if !strings.HasPrefix(urls[0], "data:image/png") {
		t.Fatalf("URL 不对：%q", urls[0])
	}
}

func TestIterImageURLsNoImages(t *testing.T) {
	messages := []map[string]any{{"content": "纯文本"}}
	if got := IterImageURLs(messages); len(got) != 0 {
		t.Fatalf("不该有 URL：%v", got)
	}

	// content 是数组但元素不是对象
	messages = []map[string]any{{"content": []any{"string", 42}}}
	if got := IterImageURLs(messages); len(got) != 0 {
		t.Fatalf("不该有 URL：%v", got)
	}
}

// 公式：ceil(width * height / 750)。
func TestImageTokens(t *testing.T) {
	messages := []map[string]any{
		{
			"content": []any{
				map[string]any{
					"image_url": map[string]any{"url": "data:image/png;base64,xxx"},
				},
			},
		},
	}

	// 750×750 的图 = 750 token
	sizeOf := func(string) *ImageSize {
		return &ImageSize{Width: 750, Height: 750}
	}
	got := ImageTokens(messages, 2048, sizeOf)
	if got != 750 {
		t.Fatalf("750x750 应为 750 token，实际 %d", got)
	}

	// 1000×1000 = 1000000/750 = 1334（向上取整）
	sizeOf = func(string) *ImageSize {
		return &ImageSize{Width: 1000, Height: 1000}
	}
	got = ImageTokens(messages, 2048, sizeOf)
	if got != 1334 {
		t.Fatalf("1000x1000 应为 1334，实际 %d", got)
	}
}

// **读不出尺寸时按最大尺寸估**：低估会让请求超限失败。
func TestImageTokensUnknownSize(t *testing.T) {
	messages := []map[string]any{
		{
			"content": []any{
				map[string]any{
					"image_url": map[string]any{"url": "https://example.com/img.png"},
				},
			},
		},
	}

	// sizeOf 返回 nil（读不出）
	got := ImageTokens(messages, 1000, func(string) *ImageSize { return nil })
	// 1000*1000/750 = 1334
	if got != 1334 {
		t.Fatalf("应按最大尺寸估 1334，实际 %d", got)
	}

	// 没有 sizeOf 也一样
	got = ImageTokens(messages, 1000, nil)
	if got != 1334 {
		t.Fatalf("应按最大尺寸估 1334，实际 %d", got)
	}
}

func TestImageTokensMultiple(t *testing.T) {
	messages := []map[string]any{
		{
			"content": []any{
				map[string]any{"image_url": map[string]any{"url": "a"}},
				map[string]any{"image_url": map[string]any{"url": "b"}},
			},
		},
	}

	sizeOf := func(string) *ImageSize { return &ImageSize{Width: 750, Height: 750} }
	got := ImageTokens(messages, 2048, sizeOf)
	if got != 1500 {
		t.Fatalf("两张各 750 应为 1500，实际 %d", got)
	}
}

func TestImageTokensNoImages(t *testing.T) {
	if got := ImageTokens([]map[string]any{{"content": "text"}}, 2048, nil); got != 0 {
		t.Fatalf("无图应为 0，实际 %d", got)
	}
}

func TestCeilDiv(t *testing.T) {
	cases := []struct{ n, d, want int }{
		{750, 750, 1},
		{751, 750, 2},
		{1000, 750, 2},
		{0, 750, 0},
		{100, 0, 0}, // 除零保护
	}
	for _, c := range cases {
		if got := ceilDiv(c.n, c.d); got != c.want {
			t.Errorf("ceilDiv(%d, %d) = %d，期望 %d", c.n, c.d, got, c.want)
		}
	}
}

// ---------- 预算 ----------

// 窗口 × 触发比 - 输出上限。
func TestEffectiveBudget(t *testing.T) {
	// 65536 * 0.85 = 55705（向下取整），减去输出 4096
	got := EffectiveBudget(65536, 4096)
	expected := int(math.Floor(65536*0.85)) - 4096
	if got != expected {
		t.Fatalf("应为 %d，实际 %d", expected, got)
	}

	// 默认窗口
	got = EffectiveBudget(0, 0)
	expected = int(math.Floor(DefaultContextWindow * 0.85))
	if got != expected {
		t.Fatalf("应为 %d，实际 %d", expected, got)
	}

	// 输出上限超过可用空间 → 0
	if got := EffectiveBudget(1000, 10000); got != 0 {
		t.Fatalf("应归 0，实际 %d", got)
	}
}

func TestShouldCompact(t *testing.T) {
	window := 10000
	trigger := float64(window) * CompactTriggerRatio // 8500

	if ShouldCompact(8000, window) {
		t.Fatal("8000 不该触发")
	}
	if !ShouldCompact(9000, window) {
		t.Fatal("9000 应触发")
	}
	// 边界
	if ShouldCompact(int(trigger), window) {
		t.Fatal("恰好等于不该触发")
	}
	if !ShouldCompact(int(trigger)+1, window) {
		t.Fatal("超过 1 应触发")
	}

	// 默认窗口
	if !ShouldCompact(100000, 0) {
		t.Fatal("100000 对默认窗口应触发")
	}
}

// ---------- 全局估计器 ----------

func TestGlobalEstimator(t *testing.T) {
	if Estimator() == nil {
		t.Fatal("全局估计器不该为 nil")
	}
	// 每次调用返回同一个实例
	first := Estimator()
	if Estimator() != first {
		t.Fatal("应是单例")
	}
}
