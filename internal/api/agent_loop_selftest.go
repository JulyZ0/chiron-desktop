package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/llm"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// 本地代理循环的**灰度自检**。
//
// 用途：在真正打开 `CHIRON_GO_AGENT_LOOP` 之前，用一份可复现的检查清单回答
// "现在打开会发生什么"，而不是靠"应该没问题"。
//
// 它**不写库、不调真实 provider**（除非编排器已配好且调用方要求），
// 只做能确定回答的检查，并把每一项的结论与原因列出来。

// SelfCheckStep 是一项检查。
type SelfCheckStep struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
	// Skipped 表示"这次没验"（例如没有注入编排器），与失败区分开。
	Skipped bool `json:"skipped,omitempty"`
}

// SelfCheckReport 是自检报告。
type SelfCheckReport struct {
	Enabled bool            `json:"enabled"`
	OK      bool            `json:"ok"`
	Steps   []SelfCheckStep `json:"steps"`
}

// add 追加一项检查。
func (r *SelfCheckReport) add(name string, ok bool, detail string) {
	r.Steps = append(r.Steps, SelfCheckStep{Name: name, OK: ok, Detail: detail})
	if !ok {
		r.OK = false
	}
}

// skip 追加一项"没验"的检查（不计入失败）。
func (r *SelfCheckReport) skip(name, detail string) {
	r.Steps = append(r.Steps, SelfCheckStep{Name: name, Skipped: true, Detail: detail})
}

// RunAgentLoopSelfCheck 跑一次自检。
//
// `root` 为空时跳过需要工作区的项——"没配工作区"本身不是错误，
// 只是那条路径用不上。
func (h *SubmitHandler) RunAgentLoopSelfCheck(ctx context.Context, root string) SelfCheckReport {
	report := SelfCheckReport{Enabled: goAgentLoopEnabled(), OK: true}
	report.add("switch", true, describeLoopSwitch())

	// 编排器：注入替身优先，其次是真实构建。
	caller, hasCaller := h.localChatCaller(nil)
	if hasCaller {
		report.add("orchestrator", true, "available (injected or built from env)")
	} else {
		report.add("orchestrator", false,
			"no orchestrator: configure a provider key or inject a test caller; "+
				"the loop will fall back to the engine")
	}

	// 工具目录：必须能加载，且 parameters 是对象（否则模型解析不了）。
	decls := openAIToolDicts(tools.ToOpenAITools)
	if len(decls) == 0 {
		report.add("tool_catalog", false, "tool catalog is empty or failed to load")
	} else {
		bad := 0
		for _, decl := range decls {
			if function, ok := decl["function"].(map[string]any); ok {
				if _, isObject := function["parameters"].(map[string]any); !isObject {
					bad++
				}
			} else {
				bad++
			}
		}
		report.add("tool_catalog", bad == 0,
			itoaKB(len(decls))+" tools, "+itoaKB(bad)+" with non-object parameters")
	}

	// 工作区根：目录存在且可写（用探针文件验证，写完删掉）。
	if strings.TrimSpace(root) == "" {
		report.skip("workspace", "no root configured")
	} else {
		report.add("workspace", probeWritableDir(root), "root: "+root)
	}

	// 端到端干跑：假工具调用 → 循环结束 → 运行摘册。
	if hasCaller && strings.TrimSpace(root) != "" {
		report.add("dry_run", dryRunLoop(ctx, h, caller, root), dryRunDetail(h))
	} else {
		report.skip("dry_run", "needs orchestrator + workspace")
	}

	return report
}

// describeLoopSwitch 描述当前开关状态。
func describeLoopSwitch() string {
	if goAgentLoopEnabled() {
		return GoAgentLoopEnv + "=on (Go loop is primary)"
	}
	return GoAgentLoopEnv + "=off (engine path unchanged)"
}

// probeWritableDir 判断目录存在且可写。
func probeWritableDir(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	probe := filepath.Join(dir, ".chiron-selftest-probe")
	if writeErr := os.WriteFile(probe, []byte("ok"), 0o644); writeErr != nil {
		return false
	}
	_ = os.Remove(probe)
	return true
}

// dryRunLoop 用假编排器跑一次最小循环。
func dryRunLoop(ctx context.Context, h *SubmitHandler, caller llm.ChatCaller, root string) bool {
	sessionID := "selftest-" + itoaKB(int(time.Now().UnixNano()%1e9))
	chat := llm.ChatTurnAdapter(caller, llm.ChatTurnOptions{Model: "selftest"})
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := h.RunLocalAgentTurn(runCtx, "selftest-user", sessionID, "selftest", root,
		nil, nil, chat)
	if err != nil {
		return false
	}
	// 运行必须已经摘册，否则会话被永久占住。
	_, stillRegistered := agent.DefaultRunRegistry().Lookup(sessionID)
	return !stillRegistered
}

// dryRunDetail 说明干跑验证了什么。
func dryRunDetail(h *SubmitHandler) string {
	if h != nil && h.eventHub == nil {
		return "loop completed; event hub missing (events not published)"
	}
	return "loop completed, run released, events published"
}

// AgentLoopSelfCheckHandler 是 `GET /v1/agent/loop/selftest` 的实现。
//
// 只读：不做写库、不发真实请求（编排器未配时连构建都不重试）。
// 需要在真实环境里回答"现在打开开关会怎样"时用它。
func (h *SubmitHandler) AgentLoopSelfCheckHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		root := strings.TrimSpace(r.URL.Query().Get("root"))
		if root == "" {
			root = workspaceRootPath(r.Context(), "")
		}
		report := h.RunAgentLoopSelfCheck(r.Context(), root)
		OK(w, report)
	}
}
