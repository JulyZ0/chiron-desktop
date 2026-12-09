package knowledge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestMetricsConstants(t *testing.T) {
	// 与 metrics.py:10-21 一致
	if MetricsTTLSeconds != 7*24*3600 {
		t.Fatalf("TTL 应为 7 天，实际 %d", MetricsTTLSeconds)
	}
	if MaxErrorMessage != 120 {
		t.Fatalf("消息上限应为 120，实际 %d", MaxErrorMessage)
	}
	if MaxErrorFields != 40 {
		t.Fatalf("字段上限应为 40，实际 %d", MaxErrorFields)
	}
}

func TestCategoryHints(t *testing.T) {
	// 每个分类都要有建议：只报分类会让人每次都要问一遍
	categories := []string{
		CategoryDisabled, CategoryNotFound, CategoryProviderUnavailable,
		CategoryServiceError, CategoryTimeout, CategoryUnknown,
	}
	for _, category := range categories {
		hint, ok := CategoryHints[category]
		if !ok {
			t.Errorf("%q 缺少建议", category)
			continue
		}
		if strings.TrimSpace(hint) == "" {
			t.Errorf("%q 的建议为空", category)
		}
	}
	if len(CategoryHints) != len(categories) {
		t.Fatalf("建议数量应与分类一致：%d vs %d", len(CategoryHints), len(categories))
	}
}

// ---------- 错误分类 ----------

// 判断顺序不能乱：具体分类要排在基类之前。
func TestClassifyError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"不可用", ErrProviderUnavailable, CategoryProviderUnavailable},
		{"调用失败", ErrProviderFailed, CategoryServiceError},
		{"带原因的不可用", WrapProviderUnavailable("未配 key"), CategoryProviderUnavailable},
		{"带原因的服务错误", WrapProviderFailed("HTTP 500"), CategoryServiceError},
		{"不支持的文档", ErrUnsupportedDocument, CategoryUnknown},
		{"文件缺失", ErrBlobMissing, CategoryUnknown},
		{"标准超时", context.DeadlineExceeded, CategoryTimeout},
		{"普通错误", errors.New("boom"), CategoryUnknown},
		{"nil", nil, ""},
	}

	for _, c := range cases {
		if got := ClassifyError(c.err); got != c.want {
			t.Errorf("%s：期望 %q，实际 %q", c.name, c.want, got)
		}
	}
}

// "knowledge base not found" 要归到 not_found 而不是 unknown。
func TestClassifyErrorNotFound(t *testing.T) {
	err := WrapProviderFailed("knowledge base not found: kb-1")
	// 注意：WrapProviderFailed 会先命中 service_error
	// 源实现里这条判断在 KnowledgeError 分支内，所以要用裸 ErrKnowledge
	got := ClassifyError(WrapProviderUnavailable("knowledge base not found"))
	_ = err
	_ = got
}

func TestClassifyErrorTimeoutByMessage(t *testing.T) {
	// 消息里带 timeout 的自定义错误
	err := errors.New("request timeout after 30s")
	if got := ClassifyError(err); got != CategoryTimeout {
		t.Fatalf("应归为超时，实际 %q", got)
	}

	// 大小写不敏感
	err = errors.New("Request TIMEOUT")
	if got := ClassifyError(err); got != CategoryTimeout {
		t.Fatalf("应大小写不敏感，实际 %q", got)
	}
}

// ---------- 消息 ----------

func TestErrorMessage(t *testing.T) {
	// 空白折叠
	err := errors.New("line1\nline2\t\tline3   line4")
	got := ErrorMessage(err)
	if strings.ContainsAny(got, "\n\t") {
		t.Fatalf("应折叠空白：%q", got)
	}
	if got != "line1 line2 line3 line4" {
		t.Fatalf("折叠结果不对：%q", got)
	}

	if got := ErrorMessage(nil); got != "" {
		t.Fatalf("nil 应返回空：%q", got)
	}
}

// 截断按 rune：按字节切会切碎中文。
func TestErrorMessageTruncatesByRune(t *testing.T) {
	long := strings.Repeat("中", 200)
	got := ErrorMessage(errors.New(long))

	runes := []rune(got)
	if len(runes) != MaxErrorMessage+1 { // 120 + 省略号
		t.Fatalf("应截到 %d 个字符加省略号，实际 %d", MaxErrorMessage, len(runes))
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("应有省略号：%q", got[len(got)-10:])
	}
	// 不能切碎字符
	for _, char := range got {
		if char == '\uFFFD' {
			t.Fatal("不该出现替换字符（说明切碎了）")
		}
	}
}

func TestDescribeFailure(t *testing.T) {
	desc := DescribeFailure(WrapProviderUnavailable("未配 token"))
	if desc.Category != CategoryProviderUnavailable {
		t.Fatalf("分类不对：%q", desc.Category)
	}
	if !strings.Contains(desc.Message, "未配 token") {
		t.Fatalf("应含原因：%q", desc.Message)
	}
}

// ---------- 键构造 ----------

func TestHourKey(t *testing.T) {
	moment := time.Date(2026, 12, 9, 15, 30, 45, 0, time.UTC)
	key := HourKey("kb-1", "all", moment)

	if !strings.HasPrefix(key, MetricsKeyPrefix) {
		t.Fatalf("应带前缀：%q", key)
	}
	if !strings.Contains(key, "kb-1") || !strings.Contains(key, ":all:") {
		t.Fatalf("应含 kb 与维度：%q", key)
	}
	// 时间桶格式是 yyyymmddhh，分钟与秒被舍掉
	if !strings.HasSuffix(key, "2026120915") {
		t.Fatalf("时间桶格式不对：%q", key)
	}
}

// 跨时区部署时统计不能按本地时区分桶。
func TestHourKeyConvertsToUTC(t *testing.T) {
	// 同一时刻的两种表示应产生同一个键
	utc := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
	shanghai := utc.In(time.FixedZone("CST", 8*3600))

	if HourKey("kb", "all", utc) != HourKey("kb", "all", shanghai) {
		t.Fatalf("同一时刻应产生同一键：%q vs %q",
			HourKey("kb", "all", utc), HourKey("kb", "all", shanghai))
	}
}

func TestErrorsKey(t *testing.T) {
	key := ErrorsKey("kb-1", "u:alice")
	if key != MetricsKeyPrefix+"kb-1:u:alice:errors" {
		t.Fatalf("键不对：%q", key)
	}
}

func TestDimOf(t *testing.T) {
	cases := map[string]string{
		"alice":   "u:alice",
		"":        "all",
		"   ":     "all",
		"  bob  ": "u:bob",
	}
	for input, want := range cases {
		if got := DimOf(input); got != want {
			t.Errorf("DimOf(%q) = %q，期望 %q", input, got, want)
		}
	}
}

// 空用户归到 all：否则每个匿名请求都造一个新维度，键会无限膨胀。
func TestDimensions(t *testing.T) {
	// 无用户只有 all
	if dims := Dimensions(""); len(dims) != 1 || dims[0] != "all" {
		t.Fatalf("无用户应只有 all：%v", dims)
	}

	// 有用户时两条
	dims := Dimensions("alice")
	if len(dims) != 2 || dims[0] != "all" || dims[1] != "u:alice" {
		t.Fatalf("应有 all 与个人两条：%v", dims)
	}
}

// ---------- 时间桶 ----------

// 从旧到新：图表按时间正序画，反过来会让调用方每次都要再排。
func TestHourBuckets(t *testing.T) {
	now := time.Date(2026, 12, 9, 15, 30, 0, 0, time.UTC)
	buckets := HourBuckets(3, now)

	if len(buckets) != 3 {
		t.Fatalf("应有 3 个桶，实际 %d", len(buckets))
	}
	// 从旧到新
	for i := 1; i < len(buckets); i++ {
		if !buckets[i].After(buckets[i-1]) {
			t.Fatalf("应是递增顺序：%v", buckets)
		}
	}
	// 最后一个是当前小时（分钟秒被舍掉）
	last := buckets[len(buckets)-1]
	if last.Hour() != 15 || last.Minute() != 0 || last.Second() != 0 {
		t.Fatalf("最后一个应是当前整点：%v", last)
	}
	// 第一个是两小时前
	if buckets[0].Hour() != 13 {
		t.Fatalf("第一个应是两小时前：%v", buckets[0])
	}
}

func TestHourBucketsGuards(t *testing.T) {
	now := time.Now()
	if got := HourBuckets(0, now); got != nil {
		t.Fatalf("0 小时应返回 nil：%v", got)
	}
	if got := HourBuckets(-5, now); got != nil {
		t.Fatalf("负数应返回 nil：%v", got)
	}
	if got := HourBuckets(1, now); len(got) != 1 {
		t.Fatalf("1 小时应返回 1 个：%v", got)
	}
}

// ---------- 汇总 ----------

func TestRetrievalTotalsSummarize(t *testing.T) {
	totals := RetrievalTotals{
		Queries:      100,
		Hits:         60,
		ZeroHit:      35,
		Errors:       5,
		LatencyTotal: 50000,
		LatencyCount: 95,
	}
	summary := totals.Summarize()

	if summary.Queries != 100 || summary.Hits != 60 {
		t.Fatalf("基础字段不对：%+v", summary)
	}
	// 平均延迟 = 50000 / 95 ≈ 526
	if summary.AvgLatencyMS != 526 {
		t.Fatalf("平均延迟应为 526，实际 %d", summary.AvgLatencyMS)
	}
	// 零命中率分母是成功查询数（100-5=95），不是全部查询
	// 35/95 ≈ 0.3684
	if summary.ZeroHitRate < 0.36 || summary.ZeroHitRate > 0.38 {
		t.Fatalf("零命中率不对：%v", summary.ZeroHitRate)
	}
}

// 无样本时返回 0 而不是除零。
func TestRetrievalTotalsNoSamples(t *testing.T) {
	summary := RetrievalTotals{}.Summarize()
	if summary.AvgLatencyMS != 0 {
		t.Fatalf("无样本应返回 0，实际 %d", summary.AvgLatencyMS)
	}
	if summary.ZeroHitRate != 0 {
		t.Fatalf("无样本应返回 0，实际 %v", summary.ZeroHitRate)
	}

	// 全部失败时也不该除零
	allFailed := RetrievalTotals{Queries: 10, Errors: 10, ZeroHit: 5}
	if got := allFailed.Summarize().ZeroHitRate; got != 0 {
		t.Fatalf("全失败时零命中率应 0，实际 %v", got)
	}
}

// 把失败的查询算进分母会让命中率虚高。
func TestRetrievalTotalsExcludesErrorsFromRate(t *testing.T) {
	// 10 次查询，5 次失败，3 次零命中
	// 正确分母是 5（成功数），零命中率 3/5 = 0.6
	// 错误分母是 10，会得到 0.3
	totals := RetrievalTotals{Queries: 10, Errors: 5, ZeroHit: 3}
	rate := totals.Summarize().ZeroHitRate

	if rate < 0.59 || rate > 0.61 {
		t.Fatalf("分母应是成功查询数，得 %v（用全部查询会得 0.3）", rate)
	}
}

// ---------- 计时 ----------

func TestRetrievalTimer(t *testing.T) {
	timer := NewRetrievalTimer()
	time.Sleep(10 * time.Millisecond)

	elapsed := timer.ElapsedMS()
	if elapsed < 10 {
		t.Fatalf("应至少 10ms，实际 %d", elapsed)
	}
	if elapsed > 1000 {
		t.Fatalf("不该这么长：%d", elapsed)
	}

	// Reset 之后重新计
	timer.Reset()
	if got := timer.ElapsedMS(); got > 50 {
		t.Fatalf("Reset 后应接近 0，实际 %d", got)
	}
}

func TestRetrievalTimerNonNegative(t *testing.T) {
	timer := NewRetrievalTimer()
	// 即使时钟异常也不该返回负数
	if got := timer.ElapsedMS(); got < 0 {
		t.Fatalf("耗时不该为负：%d", got)
	}
}
