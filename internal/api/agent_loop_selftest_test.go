package api

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/gateway"
)

// selftestCaller 是自检用的假编排器：一轮调 ls，一轮收尾。
type selftestCaller struct{ step int }

func (c *selftestCaller) Chat(ctx context.Context, req gateway.ChatRequest) gateway.ChatResponse {
	c.step++
	if c.step == 1 {
		return gateway.ChatResponse{
			Content: "看一眼",
			ToolCalls: []gateway.ToolCall{
				{ID: "st-1", Name: "ls", Arguments: `{"path":"."}`},
			},
		}
	}
	return gateway.ChatResponse{Content: "自检完成", FinishReason: "stop"}
}

func TestSelfCheckReportsSwitchState(t *testing.T) {
	// 先重置全局默认状态：同包其它测试可能设置过 false，会污染这条断言。
	resetAgentLoopDefault()
	t.Setenv(GoAgentLoopEnv, "")
	handler := &SubmitHandler{eventHub: broadcast.NewHub(nil)}
	report := handler.RunAgentLoopSelfCheck(context.Background(), "")
	if !report.Enabled {
		t.Fatal("默认应当是**开**的（Go 是主路径）")
	}
	step := findStep(report, "switch")
	if step == nil || step.Detail == "" {
		t.Fatalf("应当报告开关状态：%+v", report.Steps)
	}
	// 没有工作区 → 该项应当 skipped 而不是失败。
	workspace := findStep(report, "workspace")
	if workspace == nil || !workspace.Skipped {
		t.Fatalf("没配工作区应当是 skipped：%+v", workspace)
	}
}

func TestSelfCheckWithoutOrchestratorFailsOrchestratorStep(t *testing.T) {
	t.Setenv(GoAgentLoopEnv, "1")
	handler := &SubmitHandler{eventHub: broadcast.NewHub(nil)}
	report := handler.RunAgentLoopSelfCheck(context.Background(), t.TempDir())
	step := findStep(report, "orchestrator")
	if step == nil || step.OK {
		t.Fatalf("没有编排器时该项必须失败：%+v", step)
	}
	// 没有编排器 → 干跑跳过。
	dry := findStep(report, "dry_run")
	if dry == nil || !dry.Skipped {
		t.Fatalf("没有编排器时干跑应当跳过：%+v", dry)
	}
	if report.OK {
		t.Fatal("有失败项时整体不该报 OK")
	}
}

func TestSelfCheckFullWithInjectedCaller(t *testing.T) {
	t.Setenv(GoAgentLoopEnv, "1")
	root := t.TempDir()
	handler := &SubmitHandler{
		eventHub:  broadcast.NewHub(nil),
		localChat: &selftestCaller{},
	}
	report := handler.RunAgentLoopSelfCheck(context.Background(), root)
	if !report.Enabled {
		t.Fatal("开关应当为开")
	}
	if !report.OK {
		t.Fatalf("注入编排器后应当整体通过：%+v", report.Steps)
	}
	for _, name := range []string{"switch", "orchestrator", "tool_catalog", "workspace", "dry_run"} {
		step := findStep(report, name)
		if step == nil {
			t.Fatalf("缺检查项 %s：%+v", name, report.Steps)
		}
		if step.Skipped || !step.OK {
			t.Fatalf("%s 应当通过：%+v", name, step)
		}
	}
	// 探针文件必须被清掉（不能在工作区留垃圾）。
	if _, err := os.Stat(filepath.Join(root, ".chiron-selftest-probe")); !os.IsNotExist(err) {
		t.Fatal("探针文件应当被删除")
	}
}

func TestProbeWritableDir(t *testing.T) {
	if !probeWritableDir(t.TempDir()) {
		t.Fatal("临时目录应当可写")
	}
	missing := filepath.Join(t.TempDir(), "nope")
	if probeWritableDir(missing) {
		t.Fatal("不存在的目录不该判为可写")
	}
}

func TestDryRunDetail(t *testing.T) {
	if got := dryRunDetail(&SubmitHandler{}); got == "" {
		t.Fatal("应当有说明")
	}
}

// findStep 找一项检查。
func findStep(report SelfCheckReport, name string) *SelfCheckStep {
	for index := range report.Steps {
		if report.Steps[index].Name == name {
			return &report.Steps[index]
		}
	}
	return nil
}
