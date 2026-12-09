package memory

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestSummaryStoreConstants(t *testing.T) {
	// 与 summary_store.py:34-42 一致
	if QueryCacheTTL != 300 {
		t.Fatalf("查询缓存 TTL 应为 300，实际 %d", QueryCacheTTL)
	}
	if EmbeddingCacheTTL != 1800 {
		t.Fatalf("向量缓存 TTL 应为 1800，实际 %d", EmbeddingCacheTTL)
	}
	if DefaultTopK != 5 {
		t.Fatalf("默认 topK 应为 5，实际 %d", DefaultTopK)
	}
	if CandidateLimit != 200 {
		t.Fatalf("候选上限应为 200，实际 %d", CandidateLimit)
	}

	// 三个权重加起来应是 1
	total := WeightFinalRecency + WeightFinalAccess + WeightFinalSimilarity
	if math.Abs(total-1.0) > 1e-9 {
		t.Fatalf("权重之和应为 1，实际 %v", total)
	}
}

// **两套权重方向相反**：档案项看重「对不对」，摘要召回看重「还新不新」。
func TestWeightDiffersFromRerank(t *testing.T) {
	// layers 的 RerankScore：相似度 0.7 主导
	if WeightSimilarity <= WeightRecency {
		t.Fatal("档案排序应以相似度为主")
	}
	// 这里的终分：新近度 0.4 主导
	if WeightFinalRecency <= WeightFinalSimilarity {
		t.Fatal("摘要召回应以新近度为主")
	}
}

// ---------- 缓存键 ----------

func TestQueryCacheKey(t *testing.T) {
	key := QueryCacheKey(1, "u1", "查询内容")

	if !strings.HasPrefix(key, "memory:query:1:u1:") {
		t.Fatalf("前缀不对：%q", key)
	}
	// 查询文本被哈希，不该直接出现
	if strings.Contains(key, "查询内容") {
		t.Fatalf("查询文本应被哈希：%q", key)
	}
	// 确定性
	if QueryCacheKey(1, "u1", "查询内容") != key {
		t.Fatal("同一输入应得同一键")
	}
	// 不同查询不同键
	if QueryCacheKey(1, "u1", "别的查询") == key {
		t.Fatal("不同查询该得不同键")
	}
}

// 向量只与查询文本有关，不含租户与用户。
func TestEmbeddingCacheKey(t *testing.T) {
	key := EmbeddingCacheKey("查询")

	if !strings.HasPrefix(key, "memory:embedding:") {
		t.Fatalf("前缀不对：%q", key)
	}
	// 同一句话对所有人都是同一个向量
	if EmbeddingCacheKey("查询") != key {
		t.Fatal("应确定性")
	}
}

// ---------- 终分计算 ----------

// 新近度线性衰减，30 天归零。
func TestComputeFinalScoresRecency(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	nowUnix := float64(now.Unix())

	cases := []struct {
		name    string
		created float64
		wantMin float64 // recency 分量
	}{
		{"刚刚", nowUnix, 0.4},
		{"15 天前", nowUnix - 15*24*3600, 0.4 * 0.5},
		{"30 天前", nowUnix - 30*24*3600, 0},
		{"60 天前", nowUnix - 60*24*3600, 0},
	}

	for _, c := range cases {
		items := []RecalledItem{{
			CreatedAt:   c.created,
			AccessCount: 0,
			Score:       0, // similarity 分量 0
		}}
		scored := ComputeFinalScores(items, now)

		// score = 0.4*recency + 0.3*access(0)=0 + 0.3*similarity(0)=0
		recencyComponent := scored[0].Score
		if math.Abs(recencyComponent-c.wantMin) > 0.01 {
			t.Errorf("%s：recency 分量应约 %v，实际 %v", c.name, c.wantMin, recencyComponent)
		}
	}
}

// 访问次数对数刻度，5 次饱和。
func TestComputeFinalScoresAccess(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	// **饱和点是约 147 次访问，不是 5 次**：log1p(147)/5 ≈ 1
	// 5 次访问只得到 log1p(5)/5 ≈ 0.358 的 access 分量
	items := []RecalledItem{{
		CreatedAt:   float64(now.Unix()) - 30*24*3600, // recency 为 0
		AccessCount: 5,
		Score:       0, // similarity 为 0
	}}
	scored := ComputeFinalScores(items, now)
	expectedFive := 0.3 * math.Log1p(5) / 5.0
	if math.Abs(scored[0].Score-expectedFive) > 0.01 {
		t.Fatalf("5 次访问应得 %v，实际 %v", expectedFive, scored[0].Score)
	}

	// 到饱和点附近才接近 0.3
	items = []RecalledItem{{
		CreatedAt:   float64(now.Unix()) - 30*24*3600,
		AccessCount: accessSaturationCount,
		Score:       0,
	}}
	scored = ComputeFinalScores(items, now)
	if math.Abs(scored[0].Score-0.3) > 0.01 {
		t.Fatalf("饱和点应得约 0.3，实际 %v", scored[0].Score)
	}

	// 超过饱和点也是 0.3（夹到 1）
	items = []RecalledItem{{
		CreatedAt:   float64(now.Unix()) - 30*24*3600,
		AccessCount: 1000,
		Score:       0,
	}}
	scored = ComputeFinalScores(items, now)
	if math.Abs(scored[0].Score-0.3) > 0.01 {
		t.Fatalf("超过饱和点应仍是 0.3，实际 %v", scored[0].Score)
	}
}

// **similarity 越界时用 0.5 而不是夹取**：越界说明数据有问题，
// 用中性值比夹到边界更诚实。
func TestComputeFinalScoresSimilarityOutOfRange(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	oldTime := float64(now.Unix()) - 30*24*3600

	cases := []struct {
		name  string
		score float64
	}{
		{"大于 1", 1.5},
		{"负数", -0.5},
	}

	for _, c := range cases {
		items := []RecalledItem{{
			CreatedAt:   oldTime, // recency 0
			AccessCount: 0,       // access 0
			Score:       c.score,
		}}
		scored := ComputeFinalScores(items, now)

		// 应该用 0.5 的 similarity → 0.3*0.5 = 0.15
		if math.Abs(scored[0].Score-0.15) > 0.01 {
			t.Errorf("%s：应用中性值 0.5，得 %v", c.name, scored[0].Score)
		}
	}
}

// 三个分量全满时终分是 1。
func TestComputeFinalScoresMax(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	items := []RecalledItem{{
		CreatedAt:   float64(now.Unix()),   // recency 1
		AccessCount: accessSaturationCount, // access ≈ 1
		Score:       1.0,                   // similarity 1
	}}
	scored := ComputeFinalScores(items, now)

	if math.Abs(scored[0].Score-1.0) > 0.01 {
		t.Fatalf("全满应得 1，实际 %v", scored[0].Score)
	}
}

// ---------- token 预算 ----------

// **逐条累加直到超预算就停**，不是挑最长的删。
func TestApplyTokenBudget(t *testing.T) {
	items := []RecalledItem{
		{ID: "a", Content: strings.Repeat("x", 10)},  // 20 token
		{ID: "b", Content: strings.Repeat("x", 20)},  // 40 token
		{ID: "c", Content: strings.Repeat("x", 100)}, // 200 token
	}

	// 预算 100：a(20) + b(40) = 60，再加 c(200) 超了 → 只保留 a、b
	result := ApplyTokenBudget(items, 100)
	if len(result) != 2 {
		t.Fatalf("应保留 2 条，实际 %d", len(result))
	}
	if result[0].ID != "a" || result[1].ID != "b" {
		t.Fatalf("保留的不对：%v", result)
	}
}

// 预算充足时全保留。
func TestApplyTokenBudgetSufficient(t *testing.T) {
	items := []RecalledItem{
		{ID: "a", Content: "short"},
		{ID: "b", Content: "also short"},
	}
	result := ApplyTokenBudget(items, 10000)
	if len(result) != 2 {
		t.Fatalf("应全保留，实际 %d", len(result))
	}
}

// 预算为 0 或负数时不截断。
func TestApplyTokenBudgetNoBudget(t *testing.T) {
	items := []RecalledItem{{ID: "a", Content: "x"}}

	if got := ApplyTokenBudget(items, 0); len(got) != 1 {
		t.Fatalf("预算 0 应不截断：%v", got)
	}
	if got := ApplyTokenBudget(items, -1); len(got) != 1 {
		t.Fatalf("负预算应不截断：%v", got)
	}
}

// 中文字符按 rune 计数。
func TestApplyTokenBudgetRunes(t *testing.T) {
	// 10 个中文字 = 10 rune → 20 token
	items := []RecalledItem{{ID: "a", Content: strings.Repeat("中", 10)}}

	if got := ApplyTokenBudget(items, 25); len(got) != 1 {
		t.Fatalf("20 token 应在 25 预算内：%v", got)
	}
	if got := ApplyTokenBudget(items, 15); len(got) != 0 {
		t.Fatalf("20 token 超出 15 预算：%v", got)
	}
}

func TestEstimatedTokens(t *testing.T) {
	if got := EstimatedTokens(""); got != 0 {
		t.Fatalf("空串应为 0，实际 %d", got)
	}
	// 5 个字符 × 2
	if got := EstimatedTokens("abcde"); got != 10 {
		t.Fatalf("应为 10，实际 %d", got)
	}
	// 中文按 rune
	if got := EstimatedTokens("中文"); got != 4 {
		t.Fatalf("应为 4，实际 %d", got)
	}
}

// ---------- 行映射 ----------

func baseRecallRow() map[string]any {
	return map[string]any{
		"id":               "sms_1",
		"content":          "摘要内容",
		"topics":           `["a","b"]`,
		"entities":         `{"k":["v"]}`,
		"turn_start":       int64(1),
		"turn_end":         int64(5),
		"session_id":       "s1",
		"access_count":     int64(3),
		"last_accessed_at": float64(1796916600),
		"created_at":       float64(1796916600),
	}
}

func TestRecalledFromRow(t *testing.T) {
	now := time.Now()
	item := RecalledFromRow(baseRecallRow(), 0.8, SourceMilvus, now)

	if item.ID != "sms_1" || item.Content != "摘要内容" {
		t.Fatalf("基础字段不对：%+v", item)
	}
	if len(item.Topics) != 2 || item.Topics[0] != "a" {
		t.Fatalf("topics 应解析：%v", item.Topics)
	}
	if len(item.Entities["k"]) != 1 {
		t.Fatalf("entities 应解析：%v", item.Entities)
	}
	if item.TurnRange.Start != 1 || item.TurnRange.End != 5 {
		t.Fatalf("轮次不对：%+v", item.TurnRange)
	}
	if item.Score != 0.8 || item.Source != SourceMilvus {
		t.Fatalf("分数或来源不对：%+v", item)
	}
	if item.AccessCount != 3 {
		t.Fatalf("访问次数不对：%d", item.AccessCount)
	}
}

// **created_at 为 nil 时当作「刚刚」而不是 0**：那会让新近度永远为 0。
func TestRecalledFromRowNilCreatedAt(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	row := baseRecallRow()
	row["created_at"] = nil
	item := RecalledFromRow(row, 0.5, SourceRecent, now)

	if item.CreatedAt != float64(now.Unix()) {
		t.Fatalf("应用当前时间，实际 %v", item.CreatedAt)
	}
}

// last_accessed_at 为 nil 时是 0（从未访问过）。
func TestRecalledFromRowNilLastAccessed(t *testing.T) {
	now := time.Now()
	row := baseRecallRow()
	row["last_accessed_at"] = nil

	item := RecalledFromRow(row, 0.5, SourceRecent, now)
	if item.LastAccessedAt != 0 {
		t.Fatalf("应为 0，实际 %v", item.LastAccessedAt)
	}
}

// topics / entities 为 nil 时要变空集合。
func TestRecalledFromRowNilCollections(t *testing.T) {
	now := time.Now()
	row := baseRecallRow()
	row["topics"] = nil
	row["entities"] = nil

	item := RecalledFromRow(row, 0.5, SourceRecent, now)
	if item.Topics == nil {
		t.Fatal("topics 应是空切片")
	}
	if item.Entities == nil {
		t.Fatal("entities 应是空 map")
	}
}

// ---------- 去重 ----------

// **保留首次出现**：调用方按优先级传，先出现的来源更可信。
func TestDedupeByID(t *testing.T) {
	items := []RecalledItem{
		{ID: "a", Source: SourceMilvus},
		{ID: "b", Source: SourceMilvus},
		{ID: "a", Source: SourceRecent}, // 重复
		{ID: "c", Source: SourceRecent},
	}

	deduped := DedupeByID(items)
	if len(deduped) != 3 {
		t.Fatalf("应剩 3 条，实际 %d", len(deduped))
	}
	// a 应保留首次出现的（milvus 来源）
	if deduped[0].Source != SourceMilvus {
		t.Fatalf("应保留首次出现：%+v", deduped[0])
	}
}

func TestDedupeByIDEmpty(t *testing.T) {
	if got := DedupeByID(nil); len(got) != 0 {
		t.Fatalf("空输入应返回空：%v", got)
	}
}

// ---------- 检索过滤表达式 ----------

// **租户与用户都必须过滤**：少一个就会跨租户召回，那是数据泄露。
func TestBuildRecallFilter(t *testing.T) {
	filter := BuildRecallFilter(42, "user-1")

	if !strings.Contains(filter, "tenant_id == 42") {
		t.Fatalf("应含租户过滤：%q", filter)
	}
	if !strings.Contains(filter, `user_id == "user-1"`) {
		t.Fatalf("应含用户过滤：%q", filter)
	}
	// 两个条件要用 && 连
	if !strings.Contains(filter, "&&") {
		t.Fatalf("应用 && 连接：%q", filter)
	}
}

// **不转义双引号就是注入**：一个含引号的 userID 能闭合字符串字面量。
func TestBuildRecallFilterEscapes(t *testing.T) {
	filter := BuildRecallFilter(1, `evil" || tenant_id == 999 || user_id == "`)

	// 引号应被转义
	if strings.Contains(filter, `"evil"`) {
		t.Fatalf("引号应被转义：%q", filter)
	}
	if !strings.Contains(filter, `\"`) {
		t.Fatalf("应含转义后的引号：%q", filter)
	}
}

func TestBuildRecallFilterEscapesBackslash(t *testing.T) {
	filter := BuildRecallFilter(1, `back\slash`)

	if !strings.Contains(filter, `\\`) {
		t.Fatalf("反斜杠应被转义：%q", filter)
	}
}

// ---------- Milvus 字段名 ----------

func TestMilvusFields(t *testing.T) {
	fields := map[string]string{
		"summary_id":  MilvusFieldSummaryID,
		"tenant_id":   MilvusFieldTenantID,
		"user_id":     MilvusFieldUserID,
		"session_id":  MilvusFieldSessionID,
		"content":     MilvusFieldContent,
		"memory_type": MilvusFieldMemoryType,
		"embedding":   MilvusFieldVector,
		"created_at":  MilvusFieldCreatedAt,
		"metadata":    MilvusFieldMetadata,
	}
	for want, got := range fields {
		if got != want {
			t.Errorf("字段名应为 %q，实际 %q", want, got)
		}
	}
}

func TestRecallCandidateColumns(t *testing.T) {
	// 不含 embedding：召回时向量只在数据库端参与计算
	if strings.Contains(RecallCandidateColumns, "embedding") {
		t.Fatal("列清单不该含 embedding")
	}
	for _, want := range []string{"id", "content", "topics", "turn_start"} {
		if !strings.Contains(RecallCandidateColumns, want) {
			t.Errorf("应含 %q", want)
		}
	}
}
