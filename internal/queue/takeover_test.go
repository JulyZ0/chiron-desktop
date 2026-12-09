package queue

import (
	"strings"
	"testing"
	"time"
)

func TestTakeoverConstants(t *testing.T) {
	if TakeoverLeaseName != "engine:takeover:lease" {
		t.Fatalf("租约名不对：%q", TakeoverLeaseName)
	}
	if TakeoverLeaseTTLSeconds != 300 {
		t.Fatalf("租约 TTL 不对：%d", TakeoverLeaseTTLSeconds)
	}
	if TakeoverSegmentTTLSeconds != 1800 {
		t.Fatalf("段 TTL 不对：%d", TakeoverSegmentTTLSeconds)
	}
	if TakeoverPresenceTTLSeconds != 900 {
		t.Fatalf("在线 TTL 不对：%d", TakeoverPresenceTTLSeconds)
	}
	// **在线比段短一半**
	if TakeoverPresenceTTLSeconds*2 != TakeoverSegmentTTLSeconds {
		t.Fatal("在线 TTL 应是段的一半")
	}
	if TakeoverAuditFile != "takeover_audit.jsonl" {
		t.Fatalf("审计文件名不对：%q", TakeoverAuditFile)
	}
}

// ---------- 键 ----------

// **三个键都走 Rkey**。
func TestTakeoverKeys(t *testing.T) {
	// 租约
	lease := TakeoverLeaseKey()
	if !strings.Contains(lease, TakeoverLeaseName) {
		t.Fatalf("应含键名：%q", lease)
	}

	// 段
	segment := TakeoverSegmentKey("sess-1")
	if !strings.Contains(segment, TakeoverSegmentKeyPrefix) {
		t.Fatalf("应含前缀：%q", segment)
	}
	if !strings.HasSuffix(segment, "sess-1") {
		t.Fatalf("应含会话 ID：%q", segment)
	}

	// 在线
	presence := TakeoverPresenceKey("user-1")
	if !strings.Contains(presence, TakeoverPresenceKeyPrefix) {
		t.Fatalf("应含前缀：%q", presence)
	}
	if !strings.HasSuffix(presence, "user-1") {
		t.Fatalf("应含用户 ID：%q", presence)
	}

	// **两个不同会话的键不同**
	if TakeoverSegmentKey("a") == TakeoverSegmentKey("b") {
		t.Fatal("不同会话的键不该相同")
	}
}

// ---------- 时间戳归一 ----------

// **三种输入**。
func TestTakeoverEpoch(t *testing.T) {
	// nil
	if _, ok := TakeoverEpoch(nil); ok {
		t.Fatal("nil 应无值")
	}

	// 数字
	for _, value := range []any{100.5, int(200), int64(300), float32(400)} {
		if _, ok := TakeoverEpoch(value); !ok {
			t.Errorf("%v 应可解析", value)
		}
	}
	if got, _ := TakeoverEpoch(float64(100.5)); got != 100.5 {
		t.Fatalf("浮点不对：%v", got)
	}

	// time.Time
	moment := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	got, ok := TakeoverEpoch(moment)
	if !ok {
		t.Fatal("应可解析")
	}
	if got != float64(moment.Unix()) {
		t.Fatalf("时间戳不对：%v vs %v", got, moment.Unix())
	}

	// 其他类型
	for _, value := range []any{"2026-01-01", []int{1}, map[string]any{}} {
		if _, ok := TakeoverEpoch(value); ok {
			t.Errorf("%v 不该可解析", value)
		}
	}
}

// **无时区按 UTC**。
func TestTakeoverEpochUTC(t *testing.T) {
	// **本地时区的时间也要归到 UTC**
	local := time.Date(2026, 12, 10, 12, 0, 0, 0, time.FixedZone("X", 8*3600))

	got, ok := TakeoverEpoch(local)
	if !ok {
		t.Fatal("应可解析")
	}

	// **与 UTC 解释的同一时刻一致**
	utc := time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)
	if got != float64(utc.Unix()) {
		t.Fatalf("应归到 UTC：%v vs %v", got, utc.Unix())
	}
}

// ---------- 行取值 ----------

// **两处容错**。
func TestTakeoverRowInt(t *testing.T) {
	row := map[string]any{
		"a":       5,
		"b":       int64(7),
		"c":       float64(9),
		"d":       "11",
		"zero":    0,
		"bad":     "abc",
		"nil_val": nil,
	}

	if got := TakeoverRowInt(row, "a", -1); got != 5 {
		t.Fatalf("a 不对：%d", got)
	}
	if got := TakeoverRowInt(row, "b", -1); got != 7 {
		t.Fatalf("b 不对：%d", got)
	}
	if got := TakeoverRowInt(row, "c", -1); got != 9 {
		t.Fatalf("c 不对：%d", got)
	}
	if got := TakeoverRowInt(row, "d", -1); got != 11 {
		t.Fatalf("d 不对：%d", got)
	}
	// **显式的 0 与缺失不可区分**
	if got := TakeoverRowInt(row, "zero", -1); got != 0 {
		t.Fatalf("zero 应得 0：%d", got)
	}
	// **nil 值也当 0**
	if got := TakeoverRowInt(row, "nil_val", -1); got != 0 {
		t.Fatalf("nil 应得 0：%d", got)
	}
	// **转换失败退回 fallback**
	if got := TakeoverRowInt(row, "bad", -1); got != -1 {
		t.Fatalf("bad 应得 fallback：%d", got)
	}
	// 缺失键
	if got := TakeoverRowInt(row, "missing", -1); got != 0 {
		t.Fatalf("缺失应得 0：%d", got)
	}

	// nil 行
	if got := TakeoverRowInt(nil, "a", -1); got != -1 {
		t.Fatalf("nil 行应得 fallback：%d", got)
	}
}

// ---------- 日期 ----------

// **用 UTC**。
func TestTakeoverToday(t *testing.T) {
	// 2026-12-10 00:00:00 UTC
	stamp := float64(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC).Unix())

	if got := TakeoverToday(stamp); got != "2026-12-10" {
		t.Fatalf("日期不对：%q", got)
	}

	// **UTC 的 23:59 仍是当天**
	late := float64(time.Date(2026, 12, 10, 23, 59, 59, 0, time.UTC).Unix())
	if got := TakeoverToday(late); got != "2026-12-10" {
		t.Fatalf("应是同一天：%q", got)
	}

	// **UTC 的 00:00 是次日**
	next := float64(time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC).Unix())
	if got := TakeoverToday(next); got != "2026-12-11" {
		t.Fatalf("应是次日：%q", got)
	}
}

// ---------- 审计载荷 ----------

// **entry 可以覆盖 ts**。
func TestBuildTakeoverAuditPayload(t *testing.T) {
	payload := BuildTakeoverAuditPayload("2026-12-10T00:00:00Z",
		map[string]any{"event": "started"})

	if payload["ts"] != "2026-12-10T00:00:00Z" {
		t.Fatalf("ts 不对：%v", payload["ts"])
	}
	if payload["event"] != "started" {
		t.Fatalf("event 不对：%v", payload["event"])
	}
	if len(payload) != 2 {
		t.Fatalf("应有 2 个键：%d", len(payload))
	}

	// **entry 里的 ts 覆盖默认值**
	payload = BuildTakeoverAuditPayload("default",
		map[string]any{"ts": "explicit"})
	if payload["ts"] != "explicit" {
		t.Fatalf("应被覆盖：%v", payload["ts"])
	}

	// nil entry
	payload = BuildTakeoverAuditPayload("t", nil)
	if len(payload) != 1 {
		t.Fatalf("应只 1 个键：%d", len(payload))
	}
}

// ---------- 巡检统计 ----------

// **按原因分桶**。
func TestTakeoverTickResultSkip(t *testing.T) {
	result := NewTakeoverTickResult()

	result.Skip("too_soon")
	result.Skip("too_soon")
	result.Skip("pending_work")

	if result.Skipped["too_soon"] != 2 {
		t.Fatalf("too_soon 不对：%d", result.Skipped["too_soon"])
	}
	if result.Skipped["pending_work"] != 1 {
		t.Fatalf("pending_work 不对：%d", result.Skipped["pending_work"])
	}

	// Dict
	dict := result.Dict()
	skipped, _ := dict["skipped"].(map[string]any)
	if skipped["too_soon"] != 2 {
		t.Fatalf("Dict 不对：%v", dict["skipped"])
	}
}

// **SkippedGlobal 只在非空时出现**。
func TestTakeoverTickResultDict(t *testing.T) {
	result := NewTakeoverTickResult()
	result.Considered = 10
	result.Started = 3
	result.Failed = 1

	dict := result.Dict()
	if len(dict) != 4 {
		t.Fatalf("应有 4 个键：%d", len(dict))
	}

	// 有全局跳过
	result.SkippedGlobal = "lease_held"
	dict = result.Dict()
	if dict["skipped_global"] != "lease_held" {
		t.Fatalf("应含 skipped_global：%v", dict)
	}
	if len(dict) != 5 {
		t.Fatalf("应有 5 个键：%d", len(dict))
	}
}

// ---------- 令牌统计 ----------

// **`done` 优先**。
func TestTakeoverTokenTallyDonePriority(t *testing.T) {
	tally := NewTakeoverTokenTally()

	// 流式 usage
	tally.Observe("usage", "gpt-4", map[string]any{
		"input_tokens": 100, "output_tokens": 50,
	})
	// **最终 done**
	tally.Observe("done", "gpt-4", map[string]any{
		"input_tokens": 120, "output_tokens": 60,
	})

	if !tally.HasDone() {
		t.Fatal("应见过 done")
	}

	input, output := tally.Totals()
	// **用 done 的值**
	if input != 120 || output != 60 {
		t.Fatalf("应用 done：%d / %d", input, output)
	}
	if tally.Tokens() != 180 {
		t.Fatalf("总数不对：%d", tally.Tokens())
	}
}

// **没有 done 时用 fallback**。
func TestTakeoverTokenTallyFallback(t *testing.T) {
	tally := NewTakeoverTokenTally()

	tally.Observe("usage", "m", map[string]any{"input_tokens": 10, "output_tokens": 5})
	tally.Observe("usage", "m", map[string]any{"input_tokens": 20, "output_tokens": 10})

	if tally.HasDone() {
		t.Fatal("不该有 done")
	}
	input, output := tally.Totals()
	if input != 30 || output != 15 {
		t.Fatalf("应用 fallback：%d / %d", input, output)
	}
}

// **三项全零的 usage 不建 byModel 条目**。
func TestTakeoverTokenTallyZeroUsage(t *testing.T) {
	tally := NewTakeoverTokenTally()

	// 全零事件
	tally.Observe("usage", "gpt-4", map[string]any{})

	// **不该有条目**
	if len(tally.byModel) != 0 {
		t.Fatalf("全零不该建条目：%v", tally.byModel)
	}
	// Entries 也该是空
	if got := tally.Entries(); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// **`usage` 不更新 turnModel**。
func TestTakeoverTokenTallyTurnModel(t *testing.T) {
	tally := NewTakeoverTokenTally()

	// 非 usage 事件更新
	tally.Observe("message", "gpt-4", map[string]any{})
	if tally.turnModel != "gpt-4" {
		t.Fatalf("turnModel 不对：%q", tally.turnModel)
	}

	// **usage 事件不更新**
	tally.Observe("usage", "other-model", map[string]any{"input_tokens": 1})
	if tally.turnModel != "gpt-4" {
		t.Fatalf("usage 不该更新：%q", tally.turnModel)
	}

	// 空 model 不更新
	tally.Observe("message", "", map[string]any{})
	if tally.turnModel != "gpt-4" {
		t.Fatalf("空 model 不该更新：%q", tally.turnModel)
	}
}

// **负数夹到 0**。
func TestTakeoverTokenTallyNegative(t *testing.T) {
	tally := NewTakeoverTokenTally()

	tally.Observe("done", "m", map[string]any{
		"input_tokens": -100, "output_tokens": 50,
	})

	input, output := tally.Totals()
	if input != 0 {
		t.Fatalf("负数应夹到 0：%d", input)
	}
	if output != 50 {
		t.Fatalf("正数应保留：%d", output)
	}
}

// ---------- 明细 ----------

// **单一条目**。
func TestTakeoverTokenTallyEntriesSingle(t *testing.T) {
	tally := NewTakeoverTokenTally()

	tally.Observe("done", "gpt-4", map[string]any{
		"input_tokens": 100, "output_tokens": 50, "cached_tokens": 20,
	})

	entries := tally.Entries()

	if len(entries) != 1 {
		t.Fatalf("应 1 条：%v", entries)
	}
	if entries[0].Model != "gpt-4" {
		t.Fatalf("模型不对：%q", entries[0].Model)
	}
	if entries[0].InputTokens != 100 {
		t.Fatalf("输入不对：%d", entries[0].InputTokens)
	}
	if entries[0].CachedTokens != 20 {
		t.Fatalf("缓存不对：%d", entries[0].CachedTokens)
	}
}

// **多模型拆分**。
func TestTakeoverTokenTallyEntriesMultiModel(t *testing.T) {
	tally := NewTakeoverTokenTally()

	// 两个模型的 usage
	tally.Observe("usage", "model-b", map[string]any{"input_tokens": 30, "output_tokens": 10})
	tally.Observe("usage", "model-a", map[string]any{"input_tokens": 20, "output_tokens": 5})

	entries := tally.Entries()

	// **按模型名排序**
	if len(entries) != 2 {
		t.Fatalf("应 2 条：%v", entries)
	}
	if entries[0].Model != "model-a" {
		t.Fatalf("第一条应是 model-a：%q", entries[0].Model)
	}
	if entries[1].Model != "model-b" {
		t.Fatalf("第二条应是 model-b：%q", entries[1].Model)
	}
}

// **gap 合并进 turnModel**。
func TestTakeoverTokenTallyEntriesGapMerge(t *testing.T) {
	tally := NewTakeoverTokenTally()

	// 设 turnModel
	tally.Observe("message", "main-model", map[string]any{})
	// 有模型的 usage
	tally.Observe("usage", "sub-model", map[string]any{"input_tokens": 10})
	// **没模型的 usage**（不计入 byModel 的具体模型，但在 fallback 里）
	tally.Observe("usage", "", map[string]any{"input_tokens": 5})

	entries := tally.Entries()

	// fallback 总数 = 15，byModel 只有 sub-model=10 → gap=5
	var total int64
	for _, entry := range entries {
		total += entry.InputTokens
	}
	if total != 15 {
		t.Fatalf("总量应守恒：%d", total)
	}
	// **gap 应出现在某个条目里**
	if len(entries) < 1 {
		t.Fatal("应有条目")
	}
}

// **gap 为负 → 退回单一**。
func TestTakeoverTokenTallyEntriesNegativeGap(t *testing.T) {
	tally := NewTakeoverTokenTally()

	// **byModel 的累加超过 done 的总数**
	tally.Observe("usage", "a", map[string]any{"input_tokens": 1000})
	tally.Observe("done", "a", map[string]any{"input_tokens": 10})

	entries := tally.Entries()

	// **应退回单一聚合条目**
	if len(entries) != 1 {
		t.Fatalf("应 1 条：%v", entries)
	}
	// **用 done 的总数，不是 byModel 的 1000**
	if entries[0].InputTokens != 10 {
		t.Fatalf("应用 done 总数：%d", entries[0].InputTokens)
	}
}

// 空统计器。
func TestTakeoverTokenTallyEntriesEmpty(t *testing.T) {
	tally := NewTakeoverTokenTally()

	if got := tally.Entries(); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// **byModel 为空但有缓存值 → 单一条目**。
func TestTakeoverTokenTallyEntriesCacheOnly(t *testing.T) {
	tally := NewTakeoverTokenTally()

	tally.Observe("done", "m", map[string]any{"cached_tokens": 50})

	entries := tally.Entries()
	if len(entries) != 1 {
		t.Fatalf("应 1 条：%v", entries)
	}
	if entries[0].CachedTokens != 50 {
		t.Fatalf("缓存不对：%d", entries[0].CachedTokens)
	}
	if entries[0].InputTokens != 0 {
		t.Fatalf("输入应是 0：%d", entries[0].InputTokens)
	}
}

// ---------- 运行结果 ----------

func TestTakeoverRunOutcomeDict(t *testing.T) {
	dict := TakeoverRunOutcome{
		OK: true, Tokens: 150, Progressed: true,
	}.Dict()

	// **四个键**
	if len(dict) != 4 {
		t.Fatalf("应有 4 个键：%d", len(dict))
	}
	if dict["tokens"] != 150 {
		t.Fatalf("tokens 不对：%v", dict["tokens"])
	}
	if dict["progressed"] != true {
		t.Fatalf("progressed 不对：%v", dict["progressed"])
	}
}

// ---------- 描述 ----------

func TestDescribeTakeoverTick(t *testing.T) {
	if got := DescribeTakeoverTick(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说无：%q", got)
	}

	// 全局跳过
	result := NewTakeoverTickResult()
	result.SkippedGlobal = "lease_held"
	desc := DescribeTakeoverTick(result)
	if !strings.Contains(desc, "skipped globally") {
		t.Fatalf("应说全局跳过：%q", desc)
	}
	if !strings.Contains(desc, "lease_held") {
		t.Fatalf("应含原因：%q", desc)
	}

	// 正常
	result = NewTakeoverTickResult()
	result.Considered = 10
	result.Started = 3
	result.Failed = 1
	result.Skip("too_soon")
	desc = DescribeTakeoverTick(result)
	for _, expected := range []string{"10 considered", "3 started", "1 failed"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

func TestDescribeTakeoverUsage(t *testing.T) {
	if got := DescribeTakeoverUsage(nil); !strings.Contains(got, "none") {
		t.Fatalf("应说无：%q", got)
	}

	desc := DescribeTakeoverUsage([]TakeoverUsageEntry{
		{Model: "a", InputTokens: 100, OutputTokens: 50},
		{Model: "b", InputTokens: 20, OutputTokens: 10},
	})
	if !strings.Contains(desc, "2 entr") {
		t.Fatalf("应含条目数：%q", desc)
	}
	if !strings.Contains(desc, "120 input") {
		t.Fatalf("应含输入总量：%q", desc)
	}
	if !strings.Contains(desc, "60 output") {
		t.Fatalf("应含输出总量：%q", desc)
	}
}

// ---------- 端到端 ----------

// 一次接管的完整统计链。
func TestTakeoverTallyEndToEnd(t *testing.T) {
	tally := NewTakeoverTokenTally()

	// 1. 若干流式 usage
	tally.Observe("message", "primary", map[string]any{})
	tally.Observe("usage", "primary", map[string]any{
		"input_tokens": 500, "output_tokens": 200, "cached_tokens": 100,
	})
	tally.Observe("usage", "primary", map[string]any{
		"input_tokens": 300, "output_tokens": 150,
	})

	// 2. 最终 done
	tally.Observe("done", "primary", map[string]any{
		"input_tokens": 800, "output_tokens": 350, "cached_tokens": 100,
	})

	// 3. **用 done 的值**
	if tally.Tokens() != 1150 {
		t.Fatalf("令牌总数不对：%d", tally.Tokens())
	}

	// 4. 明细
	entries := tally.Entries()
	if len(entries) != 1 {
		t.Fatalf("应 1 条：%v", entries)
	}
	if entries[0].InputTokens != 800 {
		t.Fatalf("输入不对：%d", entries[0].InputTokens)
	}

	// 5. 描述
	desc := DescribeTakeoverUsage(entries)
	if !strings.Contains(desc, "800 input") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 巡检因拿不到租约而跳过的完整链。
func TestTakeoverTickEndToEnd(t *testing.T) {
	result := NewTakeoverTickResult()

	// 模拟：拿到租约，但有几条因各种原因跳过
	//
	// **四者互斥**：`considered = started + failed + sum(skipped)`。
	// 第一版我写了 5，但 2+1+3=6，数据不自洽。
	result.Considered = 6
	result.Started = 2
	result.Failed = 1
	result.Skip("too_soon")
	result.Skip("too_soon")
	result.Skip("pending_work")

	// **分桶统计**
	if result.Skipped["too_soon"] != 2 {
		t.Fatalf("too_soon 不对：%d", result.Skipped["too_soon"])
	}
	if result.Skipped["pending_work"] != 1 {
		t.Fatalf("pending_work 不对：%d", result.Skipped["pending_work"])
	}

	// **2 + 1 + 2 + 1 = 6**
	total := result.Started + result.Failed
	for _, count := range result.Skipped {
		total += count
	}
	if total != result.Considered {
		t.Fatalf("分类总和应等于考察数：%d vs %d", total, result.Considered)
	}

	// 描述可读
	desc := DescribeTakeoverTick(result)
	if !strings.Contains(desc, "6 considered") {
		t.Fatalf("描述不对：%q", desc)
	}
}
