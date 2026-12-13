package agent

import (
	"context"
	"strings"
	"testing"
)

// recordingCompactor 记录压缩调用次数与方式。
type recordingCompactor struct {
	compactCalls int
	forceCalls   int
	result       HistoryCompact
}

func (r *recordingCompactor) Compact(ctx context.Context, messages []map[string]any) HistoryCompact {
	r.compactCalls++
	// 自动压缩在本测试里不生效，只观察强制压缩那一次。
	return HistoryCompact{}
}

func (r *recordingCompactor) CompactForce(ctx context.Context,
	messages []map[string]any, keepRecent int) HistoryCompact {
	r.forceCalls++
	return r.result
}

func TestRunLoopInterceptsCompactConversation(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{Content: "先压缩", ToolCalls: []ToolCallRequest{
			{ID: "tc-compact", Name: "compact_conversation", Arguments: `{"keep_recent":2}`},
		}},
		{Content: "完成"},
	}}
	runner := &fakeRunner{}
	compactor := &recordingCompactor{result: HistoryCompact{
		Messages: []map[string]any{{"role": "system", "content": "摘要"}},
		Changed:  true,
		Detail:   "forced",
	}}

	result := RunLoop(context.Background(), chat.fn, runner, LoopOptions{Compactor: compactor})

	if len(runner.calls) != 0 {
		t.Fatalf("compact_conversation 不该进执行器：%v", runner.calls)
	}
	if compactor.forceCalls != 1 {
		t.Fatalf("compact_conversation 应当走强制压缩：force=%d compact=%d",
			compactor.forceCalls, compactor.compactCalls)
	}
	if result.Compactions != 1 {
		t.Fatalf("Compactions = %d", result.Compactions)
	}
	if result.StopReason != StopCompleted {
		t.Fatalf("StopReason = %s", result.StopReason)
	}
	// 摘要必须回到消息里，且本轮的 assistant.tool_calls 不能丢。
	foundSummary := false
	foundCall := false
	for _, message := range result.Messages {
		if message["role"] == "system" && message["content"] == "摘要" {
			foundSummary = true
		}
		if _, ok := message["tool_calls"]; ok {
			foundCall = true
		}
	}
	if !foundSummary || !foundCall {
		t.Fatalf("压缩后消息结构不对：%v", result.Messages)
	}
}

func TestRunLoopSpillsOversizedToolResult(t *testing.T) {
	big := strings.Repeat("x", SpillThreshold+500)
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{
			{ID: "tc-big", Name: "read_file", Arguments: `{"path":"big"}`},
		}},
		{Content: "done"},
	}}
	runner := &fakeRunner{results: map[string]map[string]any{
		"read_file": {"content": big},
	}}
	var spilledID, spilledText string
	result := RunLoop(context.Background(), chat.fn, runner, LoopOptions{
		SessionID: "s1",
		Spill: func(sessionID, callID, text string) (string, bool) {
			spilledID, spilledText = callID, text
			return "sp_big", true
		},
	})

	if spilledID != "tc-big" || spilledText == "" {
		t.Fatalf("应当落盘完整结果：id=%q len=%d", spilledID, len(spilledText))
	}
	toolContent := ""
	for _, message := range result.Messages {
		if message["role"] == "tool" {
			toolContent, _ = message["content"].(string)
		}
	}
	if !strings.Contains(toolContent, "sp_big") || !strings.Contains(toolContent, "read_tool_result") {
		t.Fatalf("回灌内容应带引用与指引：%q", toolContent)
	}
	if len([]rune(toolContent)) >= len([]rune(big)) {
		t.Fatalf("回灌内容没有被裁剪：%d", len([]rune(toolContent)))
	}
}

// ctxProbeRunner 记录执行时 ctx 里的工具调用 id。
type ctxProbeRunner struct {
	id string
}

func (p *ctxProbeRunner) Run(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	p.id = ToolCallIDFromContext(ctx)
	return map[string]any{"ok": true}, nil
}

func TestRunLoopPassesToolCallID(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{
			{ID: "tc-42", Name: "ask_user", Arguments: `{"question":"继续？"}`},
		}},
		{Content: "done"},
	}}
	probe := &ctxProbeRunner{}
	RunLoop(context.Background(), chat.fn, probe, LoopOptions{})
	if probe.id != "tc-42" {
		t.Fatalf("执行器应当拿到 tool_call_id：%q", probe.id)
	}
}

func TestCompactConversationArchivesOriginalHistory(t *testing.T) {
	chat := &fakeChat{turns: []ChatTurn{
		{ToolCalls: []ToolCallRequest{
			{ID: "tc-archive", Name: "compact_conversation", Arguments: `{}`},
		}},
		{Content: "done"},
	}}
	compactor := &recordingCompactor{result: HistoryCompact{
		Messages: []map[string]any{{"role": "system", "content": "摘要"}},
		Changed:  true,
		Detail:   "forced",
	}}
	var archived string
	result := RunLoop(context.Background(), chat.fn, &fakeRunner{}, LoopOptions{
		Messages:  []map[string]any{{"role": "user", "content": "之前的历史"}},
		Compactor: compactor,
		SessionID: "s1",
		Archive: func(sessionID, text string) (string, bool) {
			archived = text
			return "ar_123", true
		},
	})

	if !strings.Contains(archived, `"role"`) {
		t.Fatalf("归档内容应当是原始消息：%q", archived)
	}
	found := false
	for _, message := range result.Messages {
		if message["role"] != "system" {
			continue
		}
		content, _ := message["content"].(string)
		if strings.Contains(content, "ar_123") {
			found = true
		}
	}
	if !found {
		t.Fatalf("摘要里应当带归档 ref：%v", result.Messages)
	}
}
