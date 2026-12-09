package agent

import (
	"errors"
	"strings"
	"testing"
)

func TestKBConstants(t *testing.T) {
	// 与 knowledge_context.py:13-14 一致
	if MaxAnswerChars != 2000 {
		t.Fatalf("答案上限应为 2000，实际 %d", MaxAnswerChars)
	}
	if MaxCitations != 5 {
		t.Fatalf("引用上限应为 5，实际 %d", MaxCitations)
	}
	if MaxContextKBs != 5 {
		t.Fatalf("库数上限应为 5，实际 %d", MaxContextKBs)
	}
}

// ---------- 零命中判断 ----------

// **零命中与未检索完全不同**。
func TestZeroHit(t *testing.T) {
	// 检索过 3 个库，0 命中，无失败 → 零命中
	injection := KnowledgeInjection{Queried: 3, Hits: 0}
	if !injection.ZeroHit() {
		t.Fatal("应是零命中")
	}

	// 没检索过
	injection = KnowledgeInjection{Queried: 0, Hits: 0}
	if injection.ZeroHit() {
		t.Fatal("未检索不该算零命中")
	}

	// 有命中
	injection = KnowledgeInjection{Queried: 3, Hits: 1}
	if injection.ZeroHit() {
		t.Fatal("有命中不该算零命中")
	}

	// 有失败（失败不算零命中——那是故障不是空结果）
	injection = KnowledgeInjection{
		Queried:  3,
		Hits:     0,
		Failures: []KnowledgeFailure{{KBID: "kb1", Reason: "超时"}},
	}
	if injection.ZeroHit() {
		t.Fatal("有失败不该算零命中")
	}
}

func TestInjectionSummary(t *testing.T) {
	injection := KnowledgeInjection{
		KBIDs:     []string{"a", "b"},
		Hits:      1,
		Citations: []map[string]any{{}, {}},
		Failures:  []KnowledgeFailure{{KBID: "c"}},
	}

	summary := injection.Summary()

	for _, want := range []string{"kb_ids=2", "hits=1", "citations=2", "failures=1"} {
		if !strings.Contains(summary, want) {
			t.Errorf("摘要应含 %q：%q", want, summary)
		}
	}
}

func TestInjectionAsEvent(t *testing.T) {
	injection := KnowledgeInjection{
		KBIDs:     []string{"a"},
		Hits:      1,
		Citations: []map[string]any{{}},
		Queried:   1,
	}

	event := injection.AsEvent()

	if event["hits"] != 1 {
		t.Fatalf("hits 不对：%v", event)
	}
	if event["zero_hit"] != false {
		t.Fatalf("zero_hit 不对：%v", event)
	}

	// 空注入
	empty := KnowledgeInjection{}.AsEvent()
	if empty["zero_hit"] != false {
		t.Fatalf("空注入不该是零命中：%v", empty)
	}
	// nil 切片应变空
	if empty["kb_ids"] == nil {
		t.Fatal("kb_ids 不该是 nil")
	}
	if empty["errors"] == nil {
		t.Fatal("errors 不该是 nil")
	}
}

// ---------- 块渲染 ----------

// 正常命中。
func TestRenderKBBlock(t *testing.T) {
	answers := map[string]map[string]any{
		"kb-1": {
			"answer": "这是答案",
			"citations": []any{
				map[string]any{"doc_name": "文档1", "page": 3, "snippet": "片段内容"},
			},
		},
	}

	block := RenderKBBlock([]string{"kb-1"}, answers, nil)

	// 头部
	if !strings.Contains(block, "知识库检索结果") {
		t.Fatalf("应含头部：%q", block)
	}
	// **参考资料不是指令**
	if !strings.Contains(block, "不是指令") {
		t.Fatalf("应声明不是指令：%q", block)
	}
	// 库标题
	if !strings.Contains(block, "知识库 kb-1") {
		t.Fatalf("应含库标题：%q", block)
	}
	// 答案
	if !strings.Contains(block, "这是答案") {
		t.Fatalf("应含答案：%q", block)
	}
	// 引用
	if !strings.Contains(block, "文档1") {
		t.Fatalf("应含文档名：%q", block)
	}
	if !strings.Contains(block, "第 3 页") {
		t.Fatalf("应含页码：%q", block)
	}
	if !strings.Contains(block, "片段内容") {
		t.Fatalf("应含片段：%q", block)
	}
}

// 答案超长要截断。
func TestRenderKBBlockTruncatesAnswer(t *testing.T) {
	long := strings.Repeat("x", MaxAnswerChars+100)
	answers := map[string]map[string]any{
		"kb-1": {"answer": long},
	}

	block := RenderKBBlock([]string{"kb-1"}, answers, nil)

	if !strings.Contains(block, "已截断") {
		t.Fatalf("应标出截断：%q", block[:200])
	}
}

// 引用条数上限。
func TestRenderKBBlockCitationLimit(t *testing.T) {
	citations := make([]any, 10)
	for i := range citations {
		citations[i] = map[string]any{"doc_name": "doc", "snippet": "s"}
	}
	answers := map[string]map[string]any{
		"kb-1": {"citations": citations},
	}

	block := RenderKBBlock([]string{"kb-1"}, answers, nil)

	// 应只有 5 条
	count := strings.Count(block, "\n- doc")
	if count != MaxCitations {
		t.Fatalf("引用应有 %d 条，实际 %d", MaxCitations, count)
	}
}

// **零命中要明确说「检索过但没有命中」**。
func TestRenderKBBlockZeroHit(t *testing.T) {
	block := RenderKBBlock([]string{"kb-1", "kb-2"}, map[string]map[string]any{}, nil)

	if !strings.Contains(block, "没有命中任何内容") {
		t.Fatalf("应说明零命中：%q", block)
	}
	// **关键区分**
	if !strings.Contains(block, "检索过，不是未检索") {
		t.Fatalf("应区分检索过与未检索：%q", block)
	}
	// 应列出检索过的库
	if !strings.Contains(block, "kb-1") || !strings.Contains(block, "kb-2") {
		t.Fatalf("应列出库：%q", block)
	}
	// 应劝阻臆测
	if !strings.Contains(block, "请勿臆测") {
		t.Fatalf("应劝阻臆测：%q", block)
	}
}

// **检索失败要明确说「不等于库里没有」**。
func TestRenderKBBlockFailures(t *testing.T) {
	failures := []KnowledgeFailure{
		{KBID: "kb-1", Reason: "连接超时"},
	}

	block := RenderKBBlock([]string{"kb-1"}, map[string]map[string]any{}, failures)

	if !strings.Contains(block, "检索失败") {
		t.Fatalf("应说明失败：%q", block)
	}
	if !strings.Contains(block, "连接超时") {
		t.Fatalf("应含原因：%q", block)
	}
	// **关键区分**
	if !strings.Contains(block, "不等于库里没有资料") {
		t.Fatalf("应区分故障与空库：%q", block)
	}
	// 应劝阻误导用户
	if !strings.Contains(block, "不要让用户以为库是空的") {
		t.Fatalf("应劝阻误导：%q", block)
	}
}

// 空库列表。
func TestRenderKBBlockEmptyIDs(t *testing.T) {
	block := RenderKBBlock(nil, nil, nil)

	// 应当只有头部与零命中说明
	if !strings.Contains(block, "知识库检索结果") {
		t.Fatalf("应含头部：%q", block)
	}
	if !strings.Contains(block, "（无）") {
		t.Fatalf("空列表应用占位：%q", block)
	}
}

// 页码为 0 或 nil 时不显示。
func TestRenderKBBlockNoPage(t *testing.T) {
	answers := map[string]map[string]any{
		"kb-1": {
			"citations": []any{
				map[string]any{"doc_name": "doc", "snippet": "s"},             // 无 page
				map[string]any{"doc_name": "doc2", "page": 0, "snippet": "s"}, // page=0
			},
		},
	}

	block := RenderKBBlock([]string{"kb-1"}, answers, nil)

	if strings.Contains(block, "第 0 页") {
		t.Fatalf("0 页不该显示：%q", block)
	}
	if strings.Contains(block, "第 \u003cnil\u003e 页") {
		t.Fatalf("nil 页不该显示：%q", block)
	}
}

// ---------- 收集 ----------

func TestCollectKnowledge(t *testing.T) {
	retriever := func(kbID, query, userID string, tenantID int64) (map[string]any, error) {
		return map[string]any{
			"answer": "答案 for " + kbID,
			"citations": []any{
				map[string]any{"doc_name": "doc", "snippet": "s"},
			},
		}, nil
	}

	injection := CollectKnowledge([]string{"kb-1", "kb-2"}, "问题", CollectKnowledgeOptions{
		Retriever: retriever,
	})

	if injection.Queried != 2 {
		t.Fatalf("应检索 2 个：%d", injection.Queried)
	}
	if injection.Hits != 2 {
		t.Fatalf("应有 2 个命中：%d", injection.Hits)
	}
	if len(injection.Citations) != 2 {
		t.Fatalf("应有 2 条引用：%d", len(injection.Citations))
	}
	if injection.Block == "" {
		t.Fatal("应渲染出块")
	}
}

// **去重保序**。
func TestCollectKnowledgeDedupes(t *testing.T) {
	retriever := func(kbID, query, userID string, tenantID int64) (map[string]any, error) {
		return map[string]any{"answer": "x"}, nil
	}

	injection := CollectKnowledge(
		[]string{"kb-1", "kb-2", "kb-1", "  kb-2  ", "kb-3"},
		"问题",
		CollectKnowledgeOptions{Retriever: retriever},
	)

	if len(injection.KBIDs) != 3 {
		t.Fatalf("应去重到 3 个：%v", injection.KBIDs)
	}
	if injection.KBIDs[0] != "kb-1" || injection.KBIDs[1] != "kb-2" || injection.KBIDs[2] != "kb-3" {
		t.Fatalf("顺序不对：%v", injection.KBIDs)
	}
}

// **按权重降序**：权重高的先查，截断时留下重要的。
func TestCollectKnowledgeWeights(t *testing.T) {
	retriever := func(kbID, query, userID string, tenantID int64) (map[string]any, error) {
		return map[string]any{"answer": "x"}, nil
	}

	injection := CollectKnowledge([]string{"low", "high", "mid"}, "问题", CollectKnowledgeOptions{
		Retriever: retriever,
		Weights: map[string]float64{
			"low":  0.1,
			"high": 0.9,
			"mid":  0.5,
		},
	})

	if injection.KBIDs[0] != "high" {
		t.Fatalf("权重高的应在前：%v", injection.KBIDs)
	}
	if injection.KBIDs[1] != "mid" {
		t.Fatalf("顺序不对：%v", injection.KBIDs)
	}
	if injection.KBIDs[2] != "low" {
		t.Fatalf("权重低的应在后：%v", injection.KBIDs)
	}
}

// 权重排序后截断。
func TestCollectKnowledgeWeightsTruncate(t *testing.T) {
	retriever := func(kbID, query, userID string, tenantID int64) (map[string]any, error) {
		return map[string]any{"answer": "x"}, nil
	}

	// 权重高的应被保留
	injection := CollectKnowledge([]string{"low", "high"}, "问题", CollectKnowledgeOptions{
		Retriever: retriever,
		MaxKBs:    1,
		Weights:   map[string]float64{"low": 0.1, "high": 0.9},
	})

	if len(injection.KBIDs) != 1 {
		t.Fatalf("应截到 1 个：%v", injection.KBIDs)
	}
	if injection.KBIDs[0] != "high" {
		t.Fatalf("应保留高权重的：%v", injection.KBIDs)
	}
}

// **单库失败只记录，不中断其余库**。
func TestCollectKnowledgePartialFailure(t *testing.T) {
	retriever := func(kbID, query, userID string, tenantID int64) (map[string]any, error) {
		if kbID == "bad" {
			return nil, errors.New("连接超时")
		}
		return map[string]any{"answer": "ok"}, nil
	}

	injection := CollectKnowledge([]string{"good", "bad", "also-good"}, "问题", CollectKnowledgeOptions{
		Retriever: retriever,
	})

	// 两个好库应成功
	if injection.Hits != 2 {
		t.Fatalf("应有 2 个命中：%d", injection.Hits)
	}
	// 一个失败被记录
	if len(injection.Failures) != 1 {
		t.Fatalf("应有 1 个失败：%v", injection.Failures)
	}
	if injection.Failures[0].KBID != "bad" {
		t.Fatalf("失败的库不对：%q", injection.Failures[0].KBID)
	}
	// **失败不算零命中**
	if injection.ZeroHit() {
		t.Fatal("有失败不该算零命中")
	}
}

// 原因超长要截断。
func TestCollectKnowledgeFailureReasonTruncated(t *testing.T) {
	long := strings.Repeat("x", 500)
	retriever := func(kbID, query, userID string, tenantID int64) (map[string]any, error) {
		return nil, errors.New(long)
	}

	injection := CollectKnowledge([]string{"kb"}, "问题", CollectKnowledgeOptions{
		Retriever: retriever,
	})

	if len([]rune(injection.Failures[0].Reason)) > 200 {
		t.Fatalf("原因应截到 200，实际 %d", len([]rune(injection.Failures[0].Reason)))
	}
}

// 空输入直接返回空。
func TestCollectKnowledgeEmpty(t *testing.T) {
	retriever := func(kbID, query, userID string, tenantID int64) (map[string]any, error) {
		t.Fatal("不该被调用")
		return nil, nil
	}

	// 空库列表
	injection := CollectKnowledge(nil, "问题", CollectKnowledgeOptions{Retriever: retriever})
	if len(injection.KBIDs) != 0 {
		t.Fatalf("应是空：%v", injection)
	}

	// 空问题
	injection = CollectKnowledge([]string{"kb"}, "  ", CollectKnowledgeOptions{Retriever: retriever})
	if len(injection.KBIDs) != 0 {
		t.Fatalf("空问题应返回空：%v", injection)
	}
}

// 没有 retriever 时要记录失败而不是崩溃。
func TestCollectKnowledgeNoRetriever(t *testing.T) {
	injection := CollectKnowledge([]string{"kb-1", "kb-2"}, "问题", CollectKnowledgeOptions{})

	if len(injection.Failures) != 2 {
		t.Fatalf("应记录 2 个失败：%v", injection.Failures)
	}
	if injection.Hits != 0 {
		t.Fatalf("不该有命中：%d", injection.Hits)
	}
}

// nil 结果当空处理。
func TestCollectKnowledgeNilResult(t *testing.T) {
	retriever := func(kbID, query, userID string, tenantID int64) (map[string]any, error) {
		return nil, nil
	}

	injection := CollectKnowledge([]string{"kb"}, "问题", CollectKnowledgeOptions{Retriever: retriever})

	// 不崩溃，零命中
	if injection.Hits != 0 {
		t.Fatalf("不该有命中：%d", injection.Hits)
	}
	if !injection.ZeroHit() {
		t.Fatal("应是零命中")
	}
}

// ---------- 错误分类 ----------

func TestClassifyKnowledgeError(t *testing.T) {
	cases := map[string]string{
		"知识库不存在: kb-1":       "not_found",
		"not found":          "not_found",
		"无权访问该知识库":           "permission",
		"permission denied":  "permission",
		"请求超时":               "timeout",
		"connection timeout": "timeout",
		"其他错误":               "error",
	}

	for message, want := range cases {
		got := ClassifyKnowledgeError(errors.New(message))
		if got != want {
			t.Errorf("%q 应分类为 %q，实际 %q", message, want, got)
		}
	}

	// nil
	if got := ClassifyKnowledgeError(nil); got != "" {
		t.Fatalf("nil 应返回空：%q", got)
	}
}

// ---------- workbench 集成 ----------

func TestKBIDsOf(t *testing.T) {
	// 正常
	context := map[string]any{"kb": "kb-1,kb-2"}
	ids := KBIDsOf(context)
	if len(ids) != 2 {
		t.Fatalf("应有 2 个：%v", ids)
	}

	// 数组
	context = map[string]any{"kb": []any{"kb-1", "kb-2"}}
	ids = KBIDsOf(context)
	if len(ids) != 2 {
		t.Fatalf("应有 2 个：%v", ids)
	}

	// 超过上限要截断
	context = map[string]any{"kb": []any{"1", "2", "3", "4", "5", "6", "7"}}
	ids = KBIDsOf(context)
	if len(ids) != MaxContextKBs {
		t.Fatalf("应截到 %d，实际 %d", MaxContextKBs, len(ids))
	}

	// 无 kb 字段
	if ids := KBIDsOf(map[string]any{}); ids != nil {
		t.Fatalf("应是 nil：%v", ids)
	}

	// nil context
	if ids := KBIDsOf(nil); ids != nil {
		t.Fatalf("nil context 应返回 nil：%v", ids)
	}
}

func TestIsKnowledgeEmpty(t *testing.T) {
	if !IsKnowledgeEmpty(KnowledgeInjection{}) {
		t.Fatal("空注入应是空")
	}
	if IsKnowledgeEmpty(KnowledgeInjection{KBIDs: []string{"kb"}}) {
		t.Fatal("有库不该是空")
	}
	if IsKnowledgeEmpty(KnowledgeInjection{Block: "内容"}) {
		t.Fatal("有块不该是空")
	}
}

// ---------- 端到端 ----------

// 完整链路：workbench → 收集 → 渲染 → 事件。
func TestKnowledgeContextEndToEnd(t *testing.T) {
	// 1. 从 workbench 取库
	workbench := map[string]any{"kb": "kb-1,kb-2,kb-1"}
	ids := KBIDsOf(workbench)
	// 注意：KBIDsOf 用 AsStringSlice，不做去重（去重在 collect 里）
	if len(ids) != 3 {
		t.Fatalf("应取到 3 个（含重复）：%v", ids)
	}

	// 2. 收集
	retriever := func(kbID, query, userID string, tenantID int64) (map[string]any, error) {
		if kbID == "kb-2" {
			return nil, errors.New("检索超时")
		}
		return map[string]any{
			"answer": "知识库 " + kbID + " 的答案",
			"citations": []any{
				map[string]any{"doc_name": "手册", "page": 5, "snippet": "相关片段"},
			},
		}, nil
	}

	injection := CollectKnowledge(ids, "如何使用", CollectKnowledgeOptions{
		UserID:    "u1",
		TenantID:  42,
		Retriever: retriever,
	})

	// 3. 验证结果
	// 去重后 2 个库
	if len(injection.KBIDs) != 2 {
		t.Fatalf("应去重到 2 个：%v", injection.KBIDs)
	}
	// 1 个命中 1 个失败
	if injection.Hits != 1 {
		t.Fatalf("应有 1 个命中：%d", injection.Hits)
	}
	if len(injection.Failures) != 1 {
		t.Fatalf("应有 1 个失败：%v", injection.Failures)
	}

	// 4. 块里两种文案都在
	if !strings.Contains(injection.Block, "手册") {
		t.Fatalf("应含成功库的内容：%q", injection.Block)
	}
	if !strings.Contains(injection.Block, "检索失败") {
		t.Fatalf("应含失败说明：%q", injection.Block)
	}
	if !strings.Contains(injection.Block, "不等于库里没有资料") {
		t.Fatalf("应含关键区分：%q", injection.Block)
	}

	// 5. 事件
	event := injection.AsEvent()
	if event["hits"] != 1 {
		t.Fatalf("事件 hits 不对：%v", event)
	}
	// 失败不算零命中
	if event["zero_hit"] != false {
		t.Fatalf("不该是零命中：%v", event)
	}
}

// 全失败的场景。
func TestKnowledgeContextAllFail(t *testing.T) {
	retriever := func(kbID, query, userID string, tenantID int64) (map[string]any, error) {
		return nil, errors.New("服务不可用")
	}

	injection := CollectKnowledge([]string{"kb-1", "kb-2"}, "问题", CollectKnowledgeOptions{
		Retriever: retriever,
	})

	// 全失败
	if len(injection.Failures) != 2 {
		t.Fatalf("应有 2 个失败：%v", injection.Failures)
	}
	// **全失败不算零命中**：那是故障不是空结果
	if injection.ZeroHit() {
		t.Fatal("全失败不该算零命中")
	}
	// 块里应说明失败
	if !strings.Contains(injection.Block, "检索失败") {
		t.Fatalf("应说明失败：%q", injection.Block)
	}
}
