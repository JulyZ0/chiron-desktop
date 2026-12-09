package knowledge

import (
	"context"
	"errors"
	"strings"
	"time"
)

// 统计指标的量纲与阈值。对应 metrics.py:10-21。
const (
	// MetricsTTLSeconds 是统计数据的存活时间（7 天）。
	MetricsTTLSeconds = 7 * 24 * 3600
	// MaxErrorMessage 是错误消息的截断长度。
	MaxErrorMessage = 120
	// MaxErrorFields 是错误字段的上限。
	MaxErrorFields = 40
)

// 检索失败的分类。对应 CATEGORY_*。
const (
	// CategoryDisabled 表示知识库被停用。
	CategoryDisabled = "disabled"
	// CategoryNotFound 表示知识库不存在。
	CategoryNotFound = "not_found"
	// CategoryProviderUnavailable 表示检索服务不可用。
	CategoryProviderUnavailable = "provider_unavailable"
	// CategoryServiceError 表示服务返回了错误。
	CategoryServiceError = "service_error"
	// CategoryTimeout 表示超时。
	CategoryTimeout = "timeout"
	// CategoryUnknown 表示未归类。
	CategoryUnknown = "unknown"
)

// hourFormat 是时间桶的键格式。对应 _HOUR_FORMAT。
const hourFormat = "2006010215"

// CategoryHints 是每个分类的排查建议。对应 CATEGORY_HINTS。
//
// 有了建议才能让人自己往下查；只报分类的话每次都要问一遍。
var CategoryHints = map[string]string{
	CategoryDisabled:            "知识库处于停用状态，检索被直接拦下；去详情页重新启用",
	CategoryNotFound:            "知识库已不存在（可能已被删除）；刷新列表",
	CategoryProviderUnavailable: "检索服务不可用（未启动 / 未配 key / 网络不通）；检查知识库设置",
	CategoryServiceError:        "检索服务返回了错误；看失败原因 Top5 里的消息",
	CategoryTimeout:             "检索超时（推理式检索耗时较长）；可缩小问题范围或重建索引",
	CategoryUnknown:             "未归类的检索失败；看失败原因 Top5",
}

// ClassifyError 把错误归入检索失败分类。
//
// 对应 classify_error。**判断顺序不能乱**：
// ProviderUnavailable 与 ProviderFailed 都是 KnowledgeError 的子类，
// 先判基类的话它们会被归成 unknown。
func ClassifyError(err error) string {
	if err == nil {
		return ""
	}

	// 最具体的先判
	if errors.Is(err, ErrProviderUnavailable) {
		return CategoryProviderUnavailable
	}
	if errors.Is(err, ErrProviderFailed) {
		return CategoryServiceError
	}
	if errors.Is(err, ErrKnowledge) {
		if strings.HasPrefix(err.Error(), "knowledge base not found") {
			return CategoryNotFound
		}
		return CategoryUnknown
	}

	// 超时：标准库的 DeadlineExceeded 与自定义的 Timeout 错误
	if errors.Is(err, context.DeadlineExceeded) {
		return CategoryTimeout
	}
	var timeoutErr interface{ Timeout() bool }
	if errors.As(err, &timeoutErr) && timeoutErr.Timeout() {
		return CategoryTimeout
	}
	// 消息里带 timeout（覆盖第三方库的自定义错误类型）。
	// Go 没有直接取类型名的低成本方式，而反射在这里不值得——
	// 超时错误的消息里几乎总会带这个词。
	if strings.Contains(strings.ToLower(err.Error()), "timeout") {
		return CategoryTimeout
	}

	return CategoryUnknown
}

// ErrorMessage 把错误转成可存的短消息。
//
// 对应 error_message：空白折叠 + 长度截断。截断按 rune，
// 按字节切会切碎中文。
func ErrorMessage(err error) string {
	if err == nil {
		return ""
	}

	text := strings.Join(strings.Fields(err.Error()), " ")
	if text == "" {
		return CategoryUnknown
	}

	runes := []rune(text)
	if len(runes) > MaxErrorMessage {
		return string(runes[:MaxErrorMessage]) + "…"
	}
	return text
}

// FailureDescription 是一次失败的分类与消息。对应 describe_failure 的返回。
type FailureDescription struct {
	Category string
	Message  string
}

// DescribeFailure 返回失败的分类与短消息。
func DescribeFailure(err error) FailureDescription {
	return FailureDescription{
		Category: ClassifyError(err),
		Message:  ErrorMessage(err),
	}
}

// ---------- 键构造 ----------

// MetricsKeyPrefix 是统计键的前缀（不含全局 redis 前缀）。
const MetricsKeyPrefix = "engine:kb:stats:"

// HourKey 构造某小时桶的键。
//
// 对应 hour_key。时间统一转 UTC：跨时区部署时统计不能按本地时区分桶，
// 否则同一小时的写入会落到两个桶里。
func HourKey(kbID, dim string, moment time.Time) string {
	return MetricsKeyPrefix + kbID + ":" + dim + ":" + moment.UTC().Format(hourFormat)
}

// ErrorsKey 构造错误统计的键。
func ErrorsKey(kbID, dim string) string {
	return MetricsKeyPrefix + kbID + ":" + dim + ":errors"
}

// DimOf 把用户 ID 转成统计维度。
//
// 对应 dim_of。空用户归到 `all`：否则每个匿名请求都会造一个新维度，
// 统计键会无限膨胀。
func DimOf(userID string) string {
	user := strings.TrimSpace(userID)
	if user == "" {
		return "all"
	}
	return "u:" + user
}

// Dimensions 返回要统计的维度列表。
//
// 对应 dimensions。总是含 `all`，有具体用户时再加一条：
// 查总量和查个人是两个不同的需求，一次写入同时更新两者。
func Dimensions(userID string) []string {
	dims := []string{"all"}
	if userDim := DimOf(userID); userDim != "all" {
		dims = append(dims, userDim)
	}
	return dims
}

// HourBuckets 返回最近 hours 个小时桶（从旧到新）。
//
// 对应 _hour_buckets。**从旧到新**的顺序：图表按时间正序画，
// 反过来会让调用方每次都要再排一次。
func HourBuckets(hours int, now time.Time) []time.Time {
	if hours <= 0 {
		return nil
	}

	base := now.UTC().Truncate(time.Hour)
	buckets := make([]time.Time, 0, hours)
	for i := hours - 1; i >= 0; i-- {
		buckets = append(buckets, base.Add(-time.Duration(i)*time.Hour))
	}
	return buckets
}

// ---------- 汇总 ----------

// RetrievalTotals 是某个维度的检索统计。
type RetrievalTotals struct {
	Queries      int64
	Hits         int64
	ZeroHit      int64
	Errors       int64
	LatencyTotal int64
	LatencyCount int64
}

// Summarize 计算派生指标。
//
// 对应 _sum_dim 尾部的计算。两处保护：
//   - 平均延迟在无样本时返回 0 而不是除零
//   - 零命中率的分母是「成功查询数」（queries - errors），
//     把失败的查询算进去会让命中率虚高
func (t RetrievalTotals) Summarize() RetrievalSummary {
	avgLatency := 0
	if t.LatencyCount > 0 {
		avgLatency = int(float64(t.LatencyTotal)/float64(t.LatencyCount) + 0.5)
	}

	successful := t.Queries - t.Errors
	zeroHitRate := 0.0
	if successful > 0 {
		zeroHitRate = float64(t.ZeroHit) / float64(successful)
	}

	return RetrievalSummary{
		Queries:      t.Queries,
		Hits:         t.Hits,
		ZeroHit:      t.ZeroHit,
		Errors:       t.Errors,
		AvgLatencyMS: avgLatency,
		ZeroHitRate:  zeroHitRate,
	}
}

// RetrievalSummary 是对外的统计摘要。
type RetrievalSummary struct {
	Queries      int64   `json:"queries"`
	Hits         int64   `json:"hits"`
	ZeroHit      int64   `json:"zero_hit"`
	Errors       int64   `json:"errors"`
	AvgLatencyMS int     `json:"avg_latency_ms"`
	ZeroHitRate  float64 `json:"zero_hit_rate"`
}

// ---------- 计时 ----------

// RetrievalTimer 是检索耗时的计时器。对应 RetrievalTimer。
//
// 用 time.Since 而不是自己记时间戳：单调时钟不受系统时间调整影响，
// 用户改时区或 NTP 校时都不会让耗时变成负数。
type RetrievalTimer struct {
	start time.Time
}

// NewRetrievalTimer 启动计时。
func NewRetrievalTimer() *RetrievalTimer {
	return &RetrievalTimer{start: time.Now()}
}

// ElapsedMS 返回已耗时的毫秒数。
//
// 负数按 0 处理（理论上不会发生，但单调时钟在虚拟机上偶有异常）。
func (t *RetrievalTimer) ElapsedMS() int {
	elapsed := time.Since(t.start).Milliseconds()
	if elapsed < 0 {
		return 0
	}
	return int(elapsed)
}

// Reset 重新开始计时。
func (t *RetrievalTimer) Reset() {
	t.start = time.Now()
}
