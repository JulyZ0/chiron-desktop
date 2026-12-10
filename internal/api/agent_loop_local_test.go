package api

import (
	"context"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
	"github.com/JulyZ0/chiron-desktop/internal/llm"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

func TestGoAgentLoopEnabled(t *testing.T) {
	// 注意：**默认已开启**（Go 是主路径）。要验证关闭分支必须显式设 env=0。
	// 空串与无法识别的值都走"缺省"：**缺省是开**（Go 是主路径）。
	cases := map[string]bool{
		"1": true, "true": true, "YES": true, "on": true, " On ": true,
		"": true, "nope": true,
		"0": false, "false": false, "off": false,
	}
	for value, want := range cases {
		t.Setenv(GoAgentLoopEnv, value)
		if got := goAgentLoopEnabled(); got != want {
			t.Fatalf("%q 应当 %v，实际 %v", value, want, got)
		}
	}
}

func TestLocalApprovalGate(t *testing.T) {
	// 破坏性工具必须拦。
	for _, name := range []string{"delete_file", "edit_file", "write_file", "execute_command"} {
		if !localApprovalGate(name, nil) {
			t.Fatalf("%s 应当需要审批", name)
		}
	}
	// 只读工具不该拦（逐次确认会毁掉体验）。
	for _, name := range []string{"read_file", "ls", "glob_files", "grep_files", "web_search"} {
		if localApprovalGate(name, nil) {
			t.Fatalf("%s 不该需要审批", name)
		}
	}
}

func TestBuildLoopMessages(t *testing.T) {
	history := []map[string]string{
		{"role": "user", "content": "第一问"},
		{"role": "assistant", "content": "第一答"},
		{"role": "system", "content": "不该出现"},
		{"role": "user", "content": "   "},
	}
	messages := buildLoopMessages(history, "第二问")
	if len(messages) != 3 {
		t.Fatalf("应当过滤 system 与空内容：%+v", messages)
	}
	last := messages[len(messages)-1]
	if last["role"] != "user" || last["content"] != "第二问" {
		t.Fatalf("本轮内容应当在最后：%+v", last)
	}
}

func TestBuildLoopMessagesTruncatesHistory(t *testing.T) {
	history := make([]map[string]string, 0, 20)
	for i := 0; i < 20; i++ {
		history = append(history, map[string]string{"role": "user", "content": "m"})
	}
	messages := buildLoopMessages(history, "最后")
	if len(messages) != 9 {
		t.Fatalf("历史应当截断到 8 条再加本轮：%d", len(messages))
	}
}

func TestOpenAIToolDictsParametersAreObjects(t *testing.T) {
	dicts := openAIToolDicts(tools.ToOpenAITools)
	if len(dicts) == 0 {
		t.Fatal("工具目录不该为空")
	}
	for _, dict := range dicts {
		function, ok := dict["function"].(map[string]any)
		if !ok {
			t.Fatalf("缺 function：%+v", dict)
		}
		if name, _ := function["name"].(string); name == "" {
			t.Fatalf("工具名不该为空：%+v", function)
		}
		// **parameters 必须是对象**：字符串化的 schema 模型解析不了。
		if _, ok := function["parameters"].(map[string]any); !ok {
			t.Fatalf("%v 的 parameters 不是对象：%T", function["name"], function["parameters"])
		}
	}
}

func TestRunLocalAgentTurnRequiresRootAndChat(t *testing.T) {
	handler := &SubmitHandler{eventHub: broadcast.NewHub(nil)}
	chat := func(ctx context.Context, messages []map[string]any) (agent.ChatTurn, error) {
		return agent.ChatTurn{Content: "hi"}, nil
	}
	if _, err := handler.RunLocalAgentTurn(context.Background(), "u", "s", "c", "", nil, nil, chat); err == nil {
		t.Fatal("没有工作区根应当报错")
	}
	if _, err := handler.RunLocalAgentTurn(context.Background(), "u", "s", "c", t.TempDir(), nil, nil, nil); err == nil {
		t.Fatal("没有 chat 应当报错")
	}
}

func TestRunLocalAgentTurnEndToEnd(t *testing.T) {
	root := t.TempDir()
	hub := broadcast.NewHub(nil)
	handler := &SubmitHandler{eventHub: hub}

	// 假编排器：先 ls（只读，不触发审批），再收尾。
	caller := &readOnlyCaller{}
	turn := llm.ChatTurnAdapter(caller, llm.ChatTurnOptions{Model: "fake"})

	outcome, err := handler.RunLocalAgentTurn(
		context.Background(), "u1", "loop-sess", "看看目录", root, nil, nil, turn)
	if err != nil {
		t.Fatalf("循环失败：%v", err)
	}
	if outcome.StopReason != agent.StopCompleted {
		t.Fatalf("应当自然结束：%+v", outcome)
	}
	if outcome.Content != "完成" {
		t.Fatalf("最终内容不对：%q", outcome.Content)
	}
	if outcome.ToolCalls != 1 {
		t.Fatalf("应当执行一个工具：%d", outcome.ToolCalls)
	}
	if outcome.Turns != 2 {
		t.Fatalf("应当两轮：%d", outcome.Turns)
	}
	// 循环结束后摘册，会话可以再次启动。
	if _, found := agent.DefaultRunRegistry().Lookup("loop-sess"); found {
		t.Fatal("循环结束后应当摘册")
	}
}

func TestRunLocalAgentTurnRejectsDuplicateRun(t *testing.T) {
	root := t.TempDir()
	handler := &SubmitHandler{eventHub: broadcast.NewHub(nil)}

	// 手工占住会话，模拟"已经在跑"。
	if _, err := agent.DefaultRunRegistry().Register(context.Background(), "dup-sess", "u1"); err != nil {
		t.Fatal(err)
	}
	defer agent.DefaultRunRegistry().Release("dup-sess")

	caller := &readOnlyCaller{}
	turn := llm.ChatTurnAdapter(caller, llm.ChatTurnOptions{})
	if _, err := handler.RunLocalAgentTurn(
		context.Background(), "u1", "dup-sess", "x", root, nil, nil, turn); err == nil {
		t.Fatal("同一会话已有运行时不该再开一轮")
	}
}

// readOnlyCaller 是本地循环测试用的假编排器（只用只读工具，避免审批阻塞）。
type readOnlyCaller struct{ step int }

func (c *readOnlyCaller) Chat(ctx context.Context, req gateway.ChatRequest) gateway.ChatResponse {
	c.step++
	if c.step == 1 {
		return gateway.ChatResponse{
			Content: "看一眼目录",
			ToolCalls: []gateway.ToolCall{
				{ID: "tc-1", Name: "ls", Arguments: `{"path":"."}`},
			},
		}
	}
	return gateway.ChatResponse{Content: "完成", FinishReason: "stop"}
}
