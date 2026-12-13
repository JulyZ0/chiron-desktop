package agent

import (
	"strings"
	"testing"
)

func TestBuildSystemPromptIncludesWorkspaceAndApproval(t *testing.T) {
	prompt := BuildSystemPrompt(SystemPromptInput{
		Mode:       ModeCode,
		WorkingDir: `D:\work\demo`,
		Tools:      []string{"todo_write", "subagent", "run_in_background"},
		ToolsMode:  SessionModeAsk,
	})
	for _, want := range []string{
		"Workspace root: `D:\\work\\demo`",
		"Approval mode is `ask`",
		"`todo_write`", // 规划指引按工具集注入
		CodeModePersona,
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("提示缺少 %q：\n%s", want, prompt)
		}
	}
}

func TestBuildSystemPromptEmptyInputIsUsable(t *testing.T) {
	prompt := BuildSystemPrompt(SystemPromptInput{})
	if !strings.Contains(prompt, "sandboxed workspace") {
		t.Fatalf("空输入也应当有基础规则：\n%s", prompt)
	}
	if strings.Contains(prompt, "Approval mode") {
		t.Fatalf("未设置审批模式时不该编造：\n%s", prompt)
	}
}

func TestBuildSystemPromptAppendsPersonaAndPlanning(t *testing.T) {
	prompt := BuildSystemPrompt(SystemPromptInput{
		Mode:      ModeNormal,
		Persona:   "Always answer in haiku.",
		PlanPhase: PlanPhasePlanning,
	})
	if !strings.Contains(prompt, "Always answer in haiku.") {
		t.Fatalf("自定义人格没有追加：\n%s", prompt)
	}
	if !strings.Contains(prompt, "planning phase") {
		t.Fatalf("规划阶段约束缺失：\n%s", prompt)
	}
}

func TestBuildSystemPromptOffline(t *testing.T) {
	prompt := BuildSystemPrompt(SystemPromptInput{Offline: true})
	if !strings.Contains(prompt, "offline") {
		t.Fatalf("离线策略没有告知模型：\n%s", prompt)
	}
}

func TestSortedToolsDeduplicates(t *testing.T) {
	got := SortedTools([]string{"b", "a", "b", ""})
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("排序去重失败：%v", got)
	}
}
