package memory

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestMemoryTypes(t *testing.T) {
	if len(MemoryTypes) != 5 {
		t.Fatalf("应有 5 种类型，实际 %d", len(MemoryTypes))
	}
	for _, want := range []string{"profile", "summary", "topic", "long_term", "short_term"} {
		found := false
		for _, known := range MemoryTypes {
			if known == want {
				found = true
			}
		}
		if !found {
			t.Errorf("缺少 %q", want)
		}
	}
}

func TestChannelConstants(t *testing.T) {
	channels := []string{ChannelWeb, ChannelAPI, ChannelQuickExecute, ChannelWorkflow}
	expected := []string{"web", "api", "quick_execute", "workflow"}
	for i, want := range expected {
		if channels[i] != want {
			t.Errorf("渠道 %d 应为 %q，实际 %q", i, want, channels[i])
		}
	}
}

// ---------- SessionMeta ----------

func TestSessionMetaMarkTurnComplete(t *testing.T) {
	meta := &SessionMeta{SessionID: "s1", TurnCount: 0}

	meta.MarkTurnComplete(100, 50)
	if meta.TurnCount != 1 {
		t.Fatalf("轮次应为 1，实际 %d", meta.TurnCount)
	}
	if meta.TotalTokensIn != 100 || meta.TotalTokensOut != 50 {
		t.Fatalf("token 累计不对：%d %d", meta.TotalTokensIn, meta.TotalTokensOut)
	}
	if meta.LastActiveAt == 0 {
		t.Fatal("应更新活跃时间")
	}

	// 累加
	meta.MarkTurnComplete(200, 100)
	if meta.TurnCount != 2 || meta.TotalTokensIn != 300 {
		t.Fatalf("应累加：%+v", meta)
	}
}

// 降级本身是布尔值，但「为什么降级」需要记下来。
func TestSessionMetaMarkDegraded(t *testing.T) {
	meta := &SessionMeta{}
	meta.MarkDegraded("redis 不可用")

	if !meta.Degraded {
		t.Fatal("应标记降级")
	}
	if meta.Flags["degraded_reason"] != "redis 不可用" {
		t.Fatalf("应记录原因：%v", meta.Flags)
	}

	// 无原因时不写 Flags
	other := &SessionMeta{}
	other.MarkDegraded("")
	if !other.Degraded {
		t.Fatal("仍应标记降级")
	}
	if _, ok := other.Flags["degraded_reason"]; ok {
		t.Fatal("无原因时不该写字段")
	}
}

// ---------- 枚举与时间 ----------

func TestEnumValue(t *testing.T) {
	if got := EnumValue("preference"); got != "preference" {
		t.Fatalf("字符串应原样：%q", got)
	}
	if got := EnumValue(nil); got != "" {
		t.Fatalf("nil 应返回空：%q", got)
	}
	if got := EnumValue("  fact  "); got != "fact" {
		t.Fatalf("应 trim：%q", got)
	}
}

func TestToISO(t *testing.T) {
	if got := ToISO(nil); got != nil {
		t.Fatal("nil 应返回 nil")
	}
	got := ToISO(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC))
	if got == nil || !strings.Contains(*got, "2026-12-09") {
		t.Fatalf("格式不对：%v", got)
	}
}

// ---------- 档案项 ----------

// ID 缺失时用 `slot:key` 兜底：档案项的唯一性由这两者共同决定。
func TestProfileItemDict(t *testing.T) {
	item := ProfileItem{
		Slot:       SlotPreference,
		ItemKey:    "theme",
		ItemValue:  "dark",
		Confidence: 80,
		Source:     SourceUserConfirmed,
		Version:    1,
	}

	dict := item.Dict()
	if dict["id"] != "preference:theme" {
		t.Fatalf("应兜底生成 id：%v", dict["id"])
	}
	if dict["slot"] != SlotPreference || dict["item_key"] != "theme" {
		t.Fatalf("字段不对：%v", dict)
	}

	// 有 ID 时用 ID
	item.ID = "mem_abc"
	if item.Dict()["id"] != "mem_abc" {
		t.Fatal("应用已有 ID")
	}
}

func TestConflictRefDict(t *testing.T) {
	ref := ConflictRef{
		ConflictID: "cfl_x",
		Slot:       SlotFact,
		ItemKey:    "k",
		OldValue:   "old",
		NewValue:   "new",
		OldSource:  SourceDerived,
	}

	dict := ref.Dict()
	if dict["conflict_id"] != "cfl_x" || dict["status"] != "pending" {
		t.Fatalf("字段不对：%v", dict)
	}
	if dict["old_source"] != SourceDerived {
		t.Fatalf("old_source 不对：%v", dict["old_source"])
	}
}

// ---------- 摘要 ----------

// 主题词要放在正文前面：向量检索对靠前的内容权重更高。
func TestSummaryEmbedText(t *testing.T) {
	entry := SummaryEntry{
		Content: "讨论了数据库选型",
		Topics:  []string{"数据库", "选型"},
	}

	text := entry.EmbedText()
	if !strings.HasPrefix(text, "数据库 选型") {
		t.Fatalf("主题词应在前面：%q", text)
	}
	if !strings.Contains(text, "讨论了数据库选型") {
		t.Fatalf("应含正文：%q", text)
	}

	// 无主题词时只用正文
	noTopics := SummaryEntry{Content: "只有正文"}
	if noTopics.EmbedText() != "只有正文" {
		t.Fatalf("无主题词应只用正文：%q", noTopics.EmbedText())
	}
}

func TestSummaryEntryDict(t *testing.T) {
	entry := SummaryEntry{
		ID:        "sum_1",
		SessionID: "s1",
		Content:   "内容",
		Topics:    []string{"a"},
		TurnStart: 1,
		TurnEnd:   5,
		Embedding: []float64{0.1},
	}

	dict := entry.Dict()
	if dict["id"] != "sum_1" {
		t.Fatalf("id 不对：%v", dict)
	}
	// turn_range 是两元素数组
	turnRange, ok := dict["turn_range"].([]int)
	if !ok || len(turnRange) != 2 || turnRange[0] != 1 || turnRange[1] != 5 {
		t.Fatalf("turn_range 不对：%v", dict["turn_range"])
	}
	if dict["has_embedding"] != true {
		t.Fatalf("应有 embedding：%v", dict["has_embedding"])
	}
}

// nil 的 topics / entities 要变成空集合而不是 null。
func TestSummaryEntryDictNilCollections(t *testing.T) {
	entry := SummaryEntry{ID: "sum_1"}
	dict := entry.Dict()

	if topics, ok := dict["topics"].([]string); !ok || len(topics) != 0 {
		t.Fatalf("topics 应是空数组：%v", dict["topics"])
	}
	if entities, ok := dict["entities"].(map[string][]string); !ok || len(entities) != 0 {
		t.Fatalf("entities 应是空 map：%v", dict["entities"])
	}
}

// **档案块要排除占位文案**：「暂无用户档案信息」不是内容。
func TestRecallResultHasContent(t *testing.T) {
	// 空结果
	empty := RecallResult{}
	if empty.HasContent() {
		t.Fatal("空结果不该有内容")
	}

	// 只有占位文案
	placeholder := RecallResult{ProfileBlock: "暂无用户档案信息"}
	if placeholder.HasContent() {
		t.Fatal("占位文案不算内容")
	}

	// 有真实档案
	real := RecallResult{ProfileBlock: "用户偏好深色主题"}
	if !real.HasContent() {
		t.Fatal("真实档案应有内容")
	}

	// 只有摘要
	withSummary := RecallResult{SummaryItems: []RecalledItem{{ID: "s1"}}}
	if !withSummary.HasContent() {
		t.Fatal("有摘要应有内容")
	}

	// 空白档案块
	blank := RecallResult{ProfileBlock: "   "}
	if blank.HasContent() {
		t.Fatal("空白不算内容")
	}
}

// ---------- TokenUsage ----------

func TestTokenUsage(t *testing.T) {
	usage := TokenUsage{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150}

	if usage.TokensIn() != 100 {
		t.Fatalf("输入不对：%d", usage.TokensIn())
	}
	if usage.TokensOut() != 50 {
		t.Fatalf("输出不对：%d", usage.TokensOut())
	}
}

// ---------- 向量计算 ----------

func TestDotProduct(t *testing.T) {
	if got := DotProduct([]float64{1, 2, 3}, []float64{4, 5, 6}); got != 32 {
		t.Fatalf("应为 32，实际 %v", got)
	}

	// 长度不一致返回 0
	if got := DotProduct([]float64{1, 2}, []float64{1, 2, 3}); got != 0 {
		t.Fatalf("长度不一致应返回 0，实际 %v", got)
	}
}

func TestVectorNorm(t *testing.T) {
	// 3-4-5
	if got := VectorNorm([]float64{3, 4}); math.Abs(got-5) > 1e-9 {
		t.Fatalf("应为 5，实际 %v", got)
	}
	if got := VectorNorm(nil); got != 0 {
		t.Fatalf("空向量应为 0，实际 %v", got)
	}
}

// 零向量与空向量返回 nil：归一化后没有意义，用它算相似度会得到 NaN。
func TestUnitVector(t *testing.T) {
	unit := UnitVector([]float64{3, 4})
	if math.Abs(unit[0]-0.6) > 1e-9 || math.Abs(unit[1]-0.8) > 1e-9 {
		t.Fatalf("归一化不对：%v", unit)
	}

	if got := UnitVector(nil); got != nil {
		t.Fatalf("空向量应返回 nil：%v", got)
	}
	if got := UnitVector([]float64{0, 0}); got != nil {
		t.Fatalf("零向量应返回 nil：%v", got)
	}
}

// 打分器预计算查询范数，多条候选时省掉重复计算。
func TestCosineScorer(t *testing.T) {
	scorer := NewCosineScorer([]float64{1, 0, 0})

	// 相同方向
	if got := scorer.Score([]float64{1, 0, 0}); math.Abs(got-1) > 1e-9 {
		t.Fatalf("应为 1，实际 %v", got)
	}
	// 正交
	if got := scorer.Score([]float64{0, 1, 0}); math.Abs(got) > 1e-9 {
		t.Fatalf("应为 0，实际 %v", got)
	}
	// 空候选
	if got := scorer.Score(nil); got != 0 {
		t.Fatalf("空候选应为 0，实际 %v", got)
	}
	// 零候选
	if got := scorer.Score([]float64{0, 0, 0}); got != 0 {
		t.Fatalf("零候选应为 0，实际 %v", got)
	}
}

// 查询向量要复制：调用方之后改原切片不该影响打分。
func TestCosineScorerCopiesQuery(t *testing.T) {
	query := []float64{1, 0}
	scorer := NewCosineScorer(query)

	first := scorer.Score([]float64{1, 0})
	query[0] = 0 // 改原切片
	query[1] = 1

	second := scorer.Score([]float64{1, 0})
	if math.Abs(first-second) > 1e-9 {
		t.Fatalf("改原切片不该影响打分：%v vs %v", first, second)
	}
}

func TestCosineSimilarity(t *testing.T) {
	// 相同
	if got := CosineSimilarity([]float64{1, 0}, []float64{1, 0}); math.Abs(got-1) > 1e-9 {
		t.Fatalf("应为 1，实际 %v", got)
	}
	// 相反
	if got := CosineSimilarity([]float64{1, 0}, []float64{-1, 0}); math.Abs(got+1) > 1e-9 {
		t.Fatalf("应为 -1，实际 %v", got)
	}
	// 长度不一致
	if got := CosineSimilarity([]float64{1, 2}, []float64{1, 2, 3}); got != 0 {
		t.Fatalf("长度不一致应为 0，实际 %v", got)
	}
	// 零向量
	if got := CosineSimilarity([]float64{0, 0}, []float64{1, 1}); got != 0 {
		t.Fatalf("零向量应为 0，实际 %v", got)
	}
}

// ---------- 重排 ----------

// 指数衰减：60 天前的记忆权重减半。
func TestRecencyDecay(t *testing.T) {
	now := time.Now()

	// 刚刚
	recent := RecencyDecay(&now, DefaultHalfLifeDays)
	if recent < 0.99 {
		t.Fatalf("刚发生的应接近 1，实际 %v", recent)
	}

	// 60 天前约 0.368（e^-1）
	past := now.Add(-60 * 24 * time.Hour)
	decayed := RecencyDecay(&past, DefaultHalfLifeDays)
	if math.Abs(decayed-math.Exp(-1)) > 0.01 {
		t.Fatalf("60 天前应约 0.368，实际 %v", decayed)
	}

	// 120 天前约 0.135（e^-2）
	older := now.Add(-120 * 24 * time.Hour)
	if got := RecencyDecay(&older, DefaultHalfLifeDays); math.Abs(got-math.Exp(-2)) > 0.01 {
		t.Fatalf("120 天前应约 0.135，实际 %v", got)
	}
}

// nil 返回 0.5（中性值），半衰期 <= 0 返回 0（禁用）。
func TestRecencyDecaySpecials(t *testing.T) {
	if got := RecencyDecay(nil, DefaultHalfLifeDays); got != 0.5 {
		t.Fatalf("nil 应返回 0.5，实际 %v", got)
	}

	now := time.Now()
	if got := RecencyDecay(&now, 0); got != 0 {
		t.Fatalf("半衰期 0 应返回 0，实际 %v", got)
	}
	if got := RecencyDecay(&now, -1); got != 0 {
		t.Fatalf("负半衰期应返回 0，实际 %v", got)
	}
}

// 未来时间当作现在：age 取 0，不该得到大于 1 的权重。
func TestRecencyDecayFuture(t *testing.T) {
	future := time.Now().Add(24 * time.Hour)
	got := RecencyDecay(&future, DefaultHalfLifeDays)

	if got > 1.0 {
		t.Fatalf("不该超过 1，实际 %v", got)
	}
	if got < 0.99 {
		t.Fatalf("未来时间应接近 1，实际 %v", got)
	}
}

// 三个分量加权：相似度 0.7 + 置信度 0.2 + 新近度 0.1。
func TestRerankScore(t *testing.T) {
	now := time.Now()

	// 满分：相似度 1、置信度 100、刚访问
	score := RerankScore(1.0, 100, &now, false)
	// 0.7*1 + 0.2*1 + 0.1*~1 = ~1.0
	if score < 0.99 || score > 1.01 {
		t.Fatalf("满分应约 1，实际 %v", score)
	}

	// 零分
	zero := RerankScore(0, 0, nil, false)
	// 0 + 0 + 0.1*0.5 = 0.05
	if zero < 0.04 || zero > 0.06 {
		t.Fatalf("应约 0.05，实际 %v", zero)
	}
}

// 归档打五折而不是直接排除：归档不等于作废。
func TestRerankScoreArchived(t *testing.T) {
	now := time.Now()

	active := RerankScore(0.8, 80, &now, false)
	archived := RerankScore(0.8, 80, &now, true)

	if math.Abs(archived-active*0.5) > 1e-9 {
		t.Fatalf("归档应打五折：active=%v archived=%v", active, archived)
	}
}

// 输入要夹到合法范围。
func TestRerankScoreClamps(t *testing.T) {
	now := time.Now()

	// 相似度超范围
	above := RerankScore(2.0, 100, &now, false)
	atOne := RerankScore(1.0, 100, &now, false)
	if math.Abs(above-atOne) > 1e-9 {
		t.Fatalf("相似度应夹到 1：%v vs %v", above, atOne)
	}

	below := RerankScore(-1.0, 0, &now, false)
	atZero := RerankScore(0, 0, &now, false)
	if math.Abs(below-atZero) > 1e-9 {
		t.Fatalf("相似度应夹到 0：%v vs %v", below, atZero)
	}

	// 置信度超范围
	highConf := RerankScore(0.5, 200, &now, false)
	maxConf := RerankScore(0.5, 100, &now, false)
	if math.Abs(highConf-maxConf) > 1e-9 {
		t.Fatalf("置信度应夹到 100：%v vs %v", highConf, maxConf)
	}
}
