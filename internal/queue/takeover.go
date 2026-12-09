package queue

import (
	"fmt"
	"sort"
	"strconv"
	"time"
)

// 接管作业的常量。对应 queue/takeover_job.py:15-24。
const (
	// TakeoverLeaseName 是全局租约的键名。
	TakeoverLeaseName = "engine:takeover:lease"
	// TakeoverLeaseTTLSeconds 是租约的存活时长。
	//
	// **300 秒**：巡检循环的间隔远小于它，所以正常情况下
	// 每次都能续上；而进程崩溃后最多 5 分钟别人就能接手。
	TakeoverLeaseTTLSeconds = 300
	// TakeoverSegmentKeyPrefix 是会话段记录的前缀。
	TakeoverSegmentKeyPrefix = "engine:takeover:segment:"
	// TakeoverSegmentTTLSeconds 是会话段的存活时长。
	//
	// **30 分钟**：一次接管的完整跑动时长上限。
	TakeoverSegmentTTLSeconds = 30 * 60
	// TakeoverPresenceKeyPrefix 是用户在线状态的前缀。
	TakeoverPresenceKeyPrefix = "engine:takeover:presence:"
	// TakeoverPresenceTTLSeconds 是在线状态的存活时长。
	//
	// **15 分钟**：用户停止操作一刻钟就算「不在」，
	// 于是接管可以替他继续。比段短一半——人还在的话会不断续期。
	TakeoverPresenceTTLSeconds = 15 * 60
	// TakeoverAuditFile 是审计日志的文件名。
	TakeoverAuditFile = "takeover_audit.jsonl"
)

// TakeoverLeaseKey 返回全局租约的键。
func TakeoverLeaseKey() string { return Rkey(TakeoverLeaseName) }

// TakeoverSegmentKey 返回一个会话段的键。
func TakeoverSegmentKey(sessionID string) string {
	return Rkey(TakeoverSegmentKeyPrefix + sessionID)
}

// TakeoverPresenceKey 返回一个用户在线状态的键。
func TakeoverPresenceKey(userID string) string {
	return Rkey(TakeoverPresenceKeyPrefix + userID)
}

// ---------- 结果类型 ----------

// TakeoverRunOutcome 是一次接管运行的结果。
type TakeoverRunOutcome struct {
	OK         bool
	Tokens     int
	Error      string
	Progressed bool
}

// Dict 转成对外字典。
func (o TakeoverRunOutcome) Dict() map[string]any {
	return map[string]any{
		"ok":         o.OK,
		"tokens":     o.Tokens,
		"error":      o.Error,
		"progressed": o.Progressed,
	}
}

// TakeoverTickResult 是一次巡检的统计。
type TakeoverTickResult struct {
	Considered int
	Started    int
	Skipped    map[string]int
	Failed     int
	// SkippedGlobal 是全局跳过的原因（空表示没跳过）。
	SkippedGlobal string
}

// NewTakeoverTickResult 返回一个空的巡检统计。
func NewTakeoverTickResult() *TakeoverTickResult {
	return &TakeoverTickResult{Skipped: map[string]int{}}
}

// Skip 记一次跳过。
//
// 对应 `skip(reason)`。**按原因分桶**：只记总数的话，运维
// 看到「跳过 40 个」却不知道是「没到时间」还是「有未完成工作」
// ——而这两种情况的处理方式完全不同。
func (r *TakeoverTickResult) Skip(reason string) {
	r.Skipped[reason] = r.Skipped[reason] + 1
}

// Dict 转成对外字典。
func (r *TakeoverTickResult) Dict() map[string]any {
	skipped := make(map[string]any, len(r.Skipped))
	for reason, count := range r.Skipped {
		skipped[reason] = count
	}
	out := map[string]any{
		"considered": r.Considered,
		"started":    r.Started,
		"skipped":    skipped,
		"failed":     r.Failed,
	}
	if r.SkippedGlobal != "" {
		out["skipped_global"] = r.SkippedGlobal
	}
	return out
}

// DescribeTakeoverTick 返回巡检统计的一行描述。
func DescribeTakeoverTick(result *TakeoverTickResult) string {
	if result == nil {
		return "takeover tick: none"
	}
	if result.SkippedGlobal != "" {
		return "takeover tick: skipped globally (" + result.SkippedGlobal + ")"
	}
	return fmt.Sprintf("takeover tick: %d considered, %d started, %d failed, %d skipped",
		result.Considered, result.Started, result.Failed, len(result.Skipped))
}

// ---------- 时间戳归一 ----------

// TakeoverEpoch 把一个值归一成 Unix 时间戳。
//
// 对应 `_epoch`。**三种输入，一处细节**：
//
//	nil       → 无值
//	数字      → 直接转
//	time.Time → 取 Unix 秒
//
// 那处细节是**不带时区的时间按 UTC 解释**：源实现写
// `value.replace(tzinfo=UTC)`。数据库驱动返回的时间戳有时
// 会丢掉时区，按本地时区解释会让「最后一条消息的时间」
// 偏移好几个小时，而那个时间正是「该不该接管」的判据。
func TakeoverEpoch(value any) (float64, bool) {
	switch typed := value.(type) {
	case nil:
		return 0, false
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case time.Time:
		// **无时区按 UTC**
		if typed.Location() == time.UTC {
			return float64(typed.Unix()), true
		}
		return float64(typed.UTC().Unix()), true
	default:
		return 0, false
	}
}

// TakeoverRowInt 从一行里取整数。
//
// 对应 `_row_int`。**两处容错**：`value or 0`（nil 与 0 都当
// 0），以及转换失败退回 `fallback`。
//
// 注意 `or 0` 的语义：值为 0、空串、nil 都变成 0，所以
// 「显式的 0」与「没有值」在这里不可区分——那正是源实现的
// 意图，因为这些字段都是计数。
func TakeoverRowInt(row map[string]any, key string, fallback int) int {
	if row == nil {
		return fallback
	}
	raw, exists := row[key]
	if !exists || raw == nil {
		return 0
	}
	switch typed := raw.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case string:
		parsed, err := strconv.Atoi(typed)
		if err != nil {
			return fallback
		}
		return parsed
	default:
		return fallback
	}
}

// TakeoverToday 返回一个时间戳对应的 UTC 日期（YYYY-MM-DD）。
//
// 对应 `_today`。**用 UTC 而不是本地时区**：审计与配额按天
// 汇总时，多实例部署在不同时区会让「今天的用量」各算各的。
func TakeoverToday(now float64) string {
	return time.Unix(int64(now), 0).UTC().Format("2006-01-02")
}

// BuildTakeoverAuditPayload 构造一条审计记录。
//
// 对应 `{"ts": utc_timestamp(), **entry}`。**时间戳在最前，
// 但 entry 可以覆盖它**——Python 的字典展开顺序就是这个语义。
// 这里刻意保持：调用方显式传 `ts` 时用它的值。
func BuildTakeoverAuditPayload(timestamp string, entry map[string]any) map[string]any {
	out := make(map[string]any, len(entry)+1)
	out["ts"] = timestamp
	for key, value := range entry {
		out[key] = value
	}
	return out
}

// ---------- 令牌统计 ----------

// TakeoverTokenTally 累计一次接管运行的令牌用量。
//
// 对应 `_TokenTally`。**两套计数并存**：
//
//	`done_*`      ← `done` 事件（权威的最终用量）
//	`fallback_*`  ← `usage` 事件（流式累加，可能重复计数）
//
// `totals()` 优先用 `done_*`：它出现时说明运行已经结束，
// 那个数字是服务端给的最终值，而流式累加只是估算。
type TakeoverTokenTally struct {
	doneInput      int64
	doneOutput     int64
	doneCached     int64
	fallbackInput  int64
	fallbackOutput int64
	fallbackCached int64
	// byModel 是按模型拆分的累计。
	byModel map[string][3]int64
	// turnModel 是当前轮的模型名。
	turnModel string
}

// NewTakeoverTokenTally 返回一个空的统计器。
func NewTakeoverTokenTally() *TakeoverTokenTally {
	return &TakeoverTokenTally{byModel: map[string][3]int64{}}
}

// tallyInt 归一一个计数值。
//
// 对应 `max(int(value or 0), 0)`。**负数夹到 0**：
// 用量不可能是负的，出现负数说明上游算错了，而把它累加进去
// 会让总数变小。
func tallyInt(value any) int64 {
	switch typed := value.(type) {
	case nil:
		return 0
	case int:
		if typed > 0 {
			return int64(typed)
		}
		return 0
	case int64:
		if typed > 0 {
			return typed
		}
		return 0
	case float64:
		if typed > 0 {
			return int64(typed)
		}
		return 0
	case string:
		parsed, err := strconv.ParseInt(typed, 10, 64)
		if err != nil || parsed <= 0 {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

// Observe 观察一个事件。
//
// 对应 `observe`。**三处顺序**：
//
//  1. **非 `usage` 事件才更新 `turnModel`** —— `usage` 是
//     逐模型报的，用它覆盖会让「当前轮的模型」变成最后
//     报明细的那个
//  2. `usage` → 累加 fallback；**三项全零时不建 byModel 条目**
//  3. `done` → 累加 done
//
// 第 2 步的全零跳过：流式协议会为每条消息发一个 usage 事件，
// 大多数是零。不跳过的话 byModel 里会堆满零值条目，而
// `Entries()` 的输出长度会失真。
func (t *TakeoverTokenTally) Observe(eventType, model string, event map[string]any) {
	trimmedModel := model
	if trimmedModel != "" && eventType != "usage" {
		t.turnModel = trimmedModel
	}

	input := tallyInt(event["input_tokens"])
	output := tallyInt(event["output_tokens"])
	cached := tallyInt(event["cached_tokens"])

	switch eventType {
	case "usage":
		t.fallbackInput += input
		t.fallbackOutput += output
		t.fallbackCached += cached
		// **三项全零不建条目**
		if input == 0 && output == 0 && cached == 0 {
			return
		}
		slot := t.byModel[trimmedModel]
		slot[0] += input
		slot[1] += output
		slot[2] += cached
		t.byModel[trimmedModel] = slot
	case "done":
		t.doneInput += input
		t.doneOutput += output
		t.doneCached += cached
	}
}

// HasDone 判断是否见过 `done` 事件。
func (t *TakeoverTokenTally) HasDone() bool {
	return t.doneInput != 0 || t.doneOutput != 0 || t.doneCached != 0
}

// Totals 返回 (输入, 输出) 的权威值。
//
// **`done` 优先**：它出现时说明运行已经结束，那是服务端给的
// 最终值；而流式累加只是估算，可能因为重试而偏高。
func (t *TakeoverTokenTally) Totals() (int64, int64) {
	if t.HasDone() {
		return t.doneInput, t.doneOutput
	}
	return t.fallbackInput, t.fallbackOutput
}

// Tokens 返回输入 + 输出。
func (t *TakeoverTokenTally) Tokens() int64 {
	input, output := t.Totals()
	return input + output
}

// TakeoverUsageEntry 是一条按模型的用量。
type TakeoverUsageEntry struct {
	Model        string
	InputTokens  int64
	OutputTokens int64
	CachedTokens int64
}

// Dict 转成对外字典。
func (e TakeoverUsageEntry) Dict() map[string]any {
	return map[string]any{
		"model":         e.Model,
		"input_tokens":  e.InputTokens,
		"output_tokens": e.OutputTokens,
		"cached_tokens": e.CachedTokens,
	}
}

// Entries 返回按模型拆分的用量明细。
//
// 对应 `entries()`。**四段逻辑**：
//
//  1. 什么都没观察到 → 空列表
//  2. **`byModel` 为空 → 单一条目**（用 `turnModel`）
//  3. **任一 gap 为负 → 退回单一条目**
//  4. 否则 `byModel` 各行 + 把 gap 合并进 `turnModel` 那行
//
// 第 3 步是关键：gap 是 `totals - sum(byModel)`。为负说明
// **按模型的累加超过了总数**——通常是因为 `done` 事件少报，
// 或者 `usage` 事件重复。这时按模型拆分的明细不可信，退回
// 单一聚合条目才诚实。
//
// 第 4 步的「合并进 turnModel 那行」处理的是：流式 usage 里
// 有些事件不带 model（空串），它们的用量在 totals 里但不在
// byModel 的具体模型下。差额归给当前轮的模型。
func (t *TakeoverTokenTally) Entries() []TakeoverUsageEntry {
	input, output := t.Totals()
	cached := t.fallbackCached
	if t.HasDone() {
		cached = t.doneCached
	}

	if input == 0 && output == 0 && cached == 0 && len(t.byModel) == 0 {
		return nil
	}

	single := func() []TakeoverUsageEntry {
		return []TakeoverUsageEntry{{
			Model:        t.turnModel,
			InputTokens:  input,
			OutputTokens: output,
			CachedTokens: cached,
		}}
	}

	if len(t.byModel) == 0 {
		return single()
	}

	// **排序让输出稳定**
	models := make([]string, 0, len(t.byModel))
	for model := range t.byModel {
		models = append(models, model)
	}
	sort.Strings(models)

	var sumInput, sumOutput, sumCached int64
	for _, model := range models {
		slot := t.byModel[model]
		sumInput += slot[0]
		sumOutput += slot[1]
		sumCached += slot[2]
	}

	gapInput := input - sumInput
	gapOutput := output - sumOutput
	gapCached := cached - sumCached

	// **任一为负 → 明细不可信，退回单一**
	if gapInput < 0 || gapOutput < 0 || gapCached < 0 {
		return single()
	}

	rows := make([]TakeoverUsageEntry, 0, len(models)+1)
	for _, model := range models {
		slot := t.byModel[model]
		rows = append(rows, TakeoverUsageEntry{
			Model:        model,
			InputTokens:  slot[0],
			OutputTokens: slot[1],
			CachedTokens: slot[2],
		})
	}

	if gapInput != 0 || gapOutput != 0 || gapCached != 0 {
		merged := false
		for index := range rows {
			if rows[index].Model != t.turnModel {
				continue
			}
			rows[index].InputTokens += gapInput
			rows[index].OutputTokens += gapOutput
			rows[index].CachedTokens += gapCached
			merged = true
			break
		}
		if !merged {
			rows = append(rows, TakeoverUsageEntry{
				Model:        t.turnModel,
				InputTokens:  gapInput,
				OutputTokens: gapOutput,
				CachedTokens: gapCached,
			})
		}
	}
	return rows
}

// DescribeTakeoverUsage 返回用量明细的一行描述。
func DescribeTakeoverUsage(entries []TakeoverUsageEntry) string {
	if len(entries) == 0 {
		return "takeover usage: none"
	}
	var input, output int64
	for _, entry := range entries {
		input += entry.InputTokens
		output += entry.OutputTokens
	}
	return fmt.Sprintf("takeover usage: %d entr(ies), %d input, %d output",
		len(entries), input, output)
}
