package api

import (
	"context"
	"strings"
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

func TestLocalToolGuardModes(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name string
		mode string
		tool string
		args map[string]any
		want string
	}{
		{"ask 写文件要确认", ModeAsk, "write_file", map[string]any{"path": "a.go", "content": "x"}, agent.VerdictConfirm},
		{"ask 删文件要确认", ModeAsk, "delete_file", map[string]any{"path": "a.go"}, agent.VerdictConfirm},
		{"ask 读文件不问", ModeAsk, "read_file", map[string]any{"path": "a.go"}, agent.VerdictAllow},
		{"auto 写文件不问", ModeAuto, "write_file", map[string]any{"path": "a.go", "content": "x"}, agent.VerdictAllow},
		{"auto 删文件要确认", ModeAuto, "delete_file", map[string]any{"path": "a.go"}, agent.VerdictConfirm},
		{"auto 外部调用要确认", ModeAuto, "web_search", map[string]any{"query": "x"}, agent.VerdictConfirm},
		{"yolo 删文件不问", ModeYOLO, "delete_file", map[string]any{"path": "a.go"}, agent.VerdictAllow},
		{"yolo 外部调用不问", ModeYOLO, "web_search", map[string]any{"query": "x"}, agent.VerdictAllow},
		{"ask 未知工具按 write 问", ModeAsk, "brand_new_tool", nil, agent.VerdictConfirm},
		{"auto 未知工具不问", ModeAuto, "brand_new_tool", nil, agent.VerdictAllow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verdict := localToolGuardFor(tc.mode, "", root)(tc.tool, tc.args)
			if verdict.Action != tc.want {
				t.Fatalf("%s 实际 %s（%s），应当 %s", tc.tool, verdict.Action, verdict.Reason, tc.want)
			}
		})
	}
}

func TestLocalToolGuardBlocksDangerousCommand(t *testing.T) {
	root := t.TempDir()
	guard := localToolGuardFor(ModeYOLO, "", root)
	// 命令文本检查先于模式判定：yolo 也不能放行逃逸命令。
	for _, command := range []string{"rm -rf /", `cd C:\Windows && dir`} {
		verdict := guard("execute_command", map[string]any{"command": command})
		if verdict.Action != agent.VerdictBlock {
			t.Fatalf("%q 应当被 block，实际 %s（%s）", command, verdict.Action, verdict.Reason)
		}
	}
	// 安全命令在 yolo 下直接放行（不再无条件确认）。
	if verdict := guard("execute_command", map[string]any{"command": "ls"}); verdict.Action != agent.VerdictAllow {
		t.Fatalf("yolo 下安全命令应当放行：%s（%s）", verdict.Action, verdict.Reason)
	}
	// ask 下安全命令仍按 write 等级确认。
	if verdict := localToolGuardFor(ModeAsk, "", root)("execute_command",
		map[string]any{"command": "ls"}); verdict.Action != agent.VerdictConfirm {
		t.Fatalf("ask 下命令应当确认：%s（%s）", verdict.Action, verdict.Reason)
	}
}

func TestBuildLoopMessagesWithSystem(t *testing.T) {
	history := []map[string]string{
		{"role": "user", "content": "第一问"},
	}
	messages := buildLoopMessagesWithSystem(history, "第二问", "你是助手")
	if len(messages) != 3 {
		t.Fatalf("应当 system + 历史 + 本轮：%+v", messages)
	}
	if messages[0]["role"] != "system" || messages[0]["content"] != "你是助手" {
		t.Fatalf("system 必须在首位：%+v", messages[0])
	}
	// 空白 system 等价于不传（旧调用点行为不变）。
	if got := buildLoopMessagesWithSystem(history, "第三问", "  "); len(got) != 2 {
		t.Fatalf("空白 system 不该插入消息：%+v", got)
	}
}

func TestLocalSystemPromptReadsConfig(t *testing.T) {
	llmConfig := map[string]interface{}{
		"mode":           agent.ModeCode,
		"tools_mode":     "ask",
		"persona_prompt": "说中文",
	}
	prompt := localSystemPrompt(llmConfig, `C:\repo`, "")
	for _, want := range []string{"Approval mode is `ask`", "说中文", "Workspace root: `C:\\repo`"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("提示缺少 %q：\n%s", want, prompt)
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

func TestLocalSystemPromptAppendsSkillCatalog(t *testing.T) {
	catalog := "<available_skills>\n- demo: 演示技能\n</available_skills>"
	prompt := localSystemPrompt(nil, `C:\repo`, catalog)
	if !strings.Contains(prompt, catalog) {
		t.Fatalf("技能目录应追加到系统提示：\n%s", prompt)
	}
	plain := localSystemPrompt(nil, `C:\repo`, "")
	if plain == prompt {
		t.Fatal("空目录不该产生技能文本")
	}
	if strings.Contains(plain, "<available_skills>") {
		t.Fatalf("空目录不该有技能块：\n%s", plain)
	}
}
