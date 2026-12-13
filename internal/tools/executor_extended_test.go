package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExecuteContextReadsStoredResult(t *testing.T) {
	root := t.TempDir()
	if !FileResultStore(root, "s1")("s1", "sp_demo", "hello world") {
		t.Fatal("写结果失败")
	}
	executor, err := NewExecutor(root)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	executor.Deps = &Deps{
		SessionID: "s1",
		ReadResult: func(ref string, offset, limit int) (map[string]any, error) {
			return ReadStoredResult(root, "s1", ref, offset, limit)
		},
	}
	result, err := executor.ExecuteContext(context.Background(), "read_tool_result",
		map[string]any{"result_ref": "sp_demo"})
	if err != nil {
		t.Fatalf("ExecuteContext: %v", err)
	}
	if result["content"] != "hello world" {
		t.Fatalf("content = %v", result["content"])
	}
}

func TestExecuteContextAskUser(t *testing.T) {
	executor, err := NewExecutor(t.TempDir())
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	executor.Deps = &Deps{
		AskUser: func(ctx context.Context, question string, options []string) (string, error) {
			if question != "继续吗？" {
				t.Fatalf("question = %q", question)
			}
			if len(options) != 2 {
				t.Fatalf("options = %v", options)
			}
			return "继续", nil
		},
	}
	result, err := executor.ExecuteContext(context.Background(), "ask_user", map[string]any{
		"question": "继续吗？",
		"options":  []any{"继续", "停止"},
	})
	if err != nil {
		t.Fatalf("ExecuteContext: %v", err)
	}
	if result["answer"] != "继续" || result["answered"] != true {
		t.Fatalf("result = %v", result)
	}
}

func TestExecuteContextExtendedUnavailable(t *testing.T) {
	executor, err := NewExecutor(t.TempDir())
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	result, err := executor.ExecuteContext(context.Background(), "remember", map[string]any{
		"key": "k", "value": "v",
	})
	if err != nil {
		t.Fatalf("ExecuteContext: %v", err)
	}
	message, _ := result["error"].(string)
	if !strings.Contains(message, "unavailable") {
		t.Fatalf("未装配时应当返回结构化错误：%v", result)
	}
}

func TestExecuteContextCanceled(t *testing.T) {
	executor, err := NewExecutor(t.TempDir())
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := executor.ExecuteContext(ctx, "ls", map[string]any{}); err == nil {
		t.Fatal("已取消的 ctx 应当直接返回错误")
	}
}

func TestBestOfNUsesChatFallback(t *testing.T) {
	executor, err := NewExecutor(t.TempDir())
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	generated := 0
	executor.Deps = &Deps{
		Chat: func(ctx context.Context, system, user, model string, maxTokens int) (string, error) {
			if strings.Contains(system, "候选方案生成器") {
				generated++
				return "方案正文", nil
			}
			return "WINNER: 2", nil
		},
	}
	result, err := executor.ExecuteContext(context.Background(), "best_of_n", map[string]any{
		"task": "写一个函数",
		"n":    2,
	})
	if err != nil {
		t.Fatalf("ExecuteContext: %v", err)
	}
	if generated != 2 {
		t.Fatalf("应当生成 2 个候选：%d", generated)
	}
	if result["winner_index"] != 1 {
		t.Fatalf("winner_index = %v", result["winner_index"])
	}
	if result["winner"] != "方案正文" {
		t.Fatalf("winner = %v", result["winner"])
	}
}

type fixedPMGateway struct{ content string }

func (g fixedPMGateway) Chat(messages []map[string]string, model string, maxTokens int) (string, string, error) {
	return g.content, "stop", nil
}

func TestExecWorkflowWritesArtifact(t *testing.T) {
	root := t.TempDir()
	executor, err := NewExecutor(root)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	executor.Deps = &Deps{PM: func() PMGateway {
		return fixedPMGateway{content: "# PRD\n\n需求"}
	}}

	result, err := executor.Execute("prd_generate", map[string]any{"description": "一个产品"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if result["written"] != true {
		t.Fatalf("应当写入文件：%+v", result)
	}
	if result["prd"] != "# PRD\n\n需求" {
		t.Fatalf("prd = %v", result["prd"])
	}
	artifact, _ := result["artifact_path"].(string)
	if artifact == "" {
		t.Fatalf("缺少 artifact_path：%+v", result)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(artifact)))
	if err != nil {
		t.Fatalf("读回产物：%v", err)
	}
	if !strings.Contains(string(data), "# PRD") {
		t.Fatalf("产物内容 = %q", data)
	}
}

func TestExecWorkflowRequiresGateway(t *testing.T) {
	executor, err := NewExecutor(t.TempDir())
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	result, err := executor.Execute("tech_design", map[string]any{"prd": "x"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	message, _ := result["error"].(string)
	if !strings.Contains(message, "unavailable") {
		t.Fatalf("error = %v", result["error"])
	}
}

func TestExecToolSearchUsesAliases(t *testing.T) {
	executor, err := NewExecutor(t.TempDir())
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	result, err := executor.Execute("tool_search", map[string]any{"query": "子代理", "limit": 5})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	matches, ok := result["matches"].([]map[string]any)
	if !ok {
		t.Fatalf("matches 类型 = %T", result["matches"])
	}
	found := false
	for _, match := range matches {
		if match["name"] != "subagent" {
			continue
		}
		found = true
		if match["available"] != true {
			t.Fatalf("subagent 应标记为可执行：%+v", match)
		}
	}
	if !found {
		t.Fatalf("中文别名应命中 subagent：%+v", result)
	}
	if result["note"] != ToolSearchActivatedNote {
		t.Fatalf("note = %v", result["note"])
	}
}

func TestReportBlockedTool(t *testing.T) {
	e, err := NewExecutor(t.TempDir())
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	res, err := e.Execute("report_blocked", map[string]any{
		"reason":      " 缺少 API 密钥 ",
		"suggestions": []any{"配置密钥后重试"},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if blocked, _ := res["blocked"].(bool); !blocked {
		t.Fatalf("应当标记 blocked：%+v", res)
	}
	if res["reason"] != "缺少 API 密钥" {
		t.Fatalf("reason 应当去空白：%+v", res)
	}
	if _, ok := res["suggestions"]; !ok {
		t.Fatalf("suggestions 应原样返回：%+v", res)
	}

	bad, err := e.Execute("report_blocked", map[string]any{})
	if err != nil {
		t.Fatalf("空 reason 不应返回 Go 错误：%v", err)
	}
	if _, ok := bad["error"]; !ok {
		t.Fatalf("空 reason 应返回工具错误：%+v", bad)
	}
}
