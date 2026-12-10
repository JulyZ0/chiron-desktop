package api

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

// 把检查点创建挂到代理循环的"破坏性工具执行前"。
//
// 复用已完成的 `CreatePlainCheckpointLocal`（plain 快照 + 事务写库），
// 所以这里只做三件事：判断能不能拍、拍、报告结果。
//
// **失败策略**：记录并继续（不阻断工具执行）。理由与 Python 一致——
// 检查点是安全网，磁盘满/DB 抖动时把用户的编辑全拦住，比"这次没有回滚点"更糟。
// 但失败必须**可见**：`OnCheckpoint` 会把错误推成事件/日志，不假装拍到了。

// loopCheckpointHook 是 `agent.CheckpointHook` 的实现。
type loopCheckpointHook struct {
	sessionID   string
	workspaceID string
	tenantID    string
	userID      string
	root        string

	// disabled 一旦确定"环境不支持"就锁住，避免每条工具调用重试一遍。
	mu       sync.Mutex
	disabled bool
}

// newLoopCheckpointHook 构造钩子；`enabled=false` 时返回 nil（循环里自然跳过）。
func newLoopCheckpointHook(enabled bool, sessionID, workspaceID, tenantID, userID,
	root string) agent.CheckpointHook {

	if !enabled {
		return nil
	}
	return &loopCheckpointHook{
		sessionID: sessionID, workspaceID: workspaceID,
		tenantID: tenantID, userID: userID, root: root,
	}
}

// BeforeMutation 拍一张 `kind=pre_tool` 的快照。
func (h *loopCheckpointHook) BeforeMutation(ctx context.Context, toolName string,
	args map[string]any) error {

	if h == nil {
		return nil
	}
	h.mu.Lock()
	disabled := h.disabled
	h.mu.Unlock()
	if disabled {
		return nil
	}
	if strings.TrimSpace(h.root) == "" {
		return nil
	}

	if db.GlobalDBManager == nil {
		// 没有数据库就没有可回滚的记录，标一次就停，不要每条工具都重试。
		h.mu.Lock()
		h.disabled = true
		h.mu.Unlock()
		slog.Info("agent loop checkpoints disabled: database unavailable",
			"session", h.sessionID)
		return nil
	}

	result := CreatePlainCheckpointLocal(ctx, CheckpointCreateOptions{
		Root:        h.root,
		SessionID:   h.sessionID,
		WorkspaceID: h.workspaceID,
		TenantID:    h.tenantID,
		UserID:      h.userID,
		Kind:        "pre_tool",
		Label:       "before " + toolName,
	})
	if result.Status == 200 {
		return nil
	}
	return loopCheckpointError(result)
}

// loopCheckpointError 把创建失败转成 error（带错误码，便于排查）。
func loopCheckpointError(result CheckpointCreateResult) error {
	detail := strings.TrimSpace(result.Error)
	if detail == "" {
		detail = "checkpoint creation failed"
	}
	return &loopCheckpointFailure{code: result.Code, detail: detail}
}

// loopCheckpointFailure 是检查点失败错误。
type loopCheckpointFailure struct {
	code   string
	detail string
}

func (e *loopCheckpointFailure) Error() string {
	if e.code == "" {
		return e.detail
	}
	return e.code + ": " + e.detail
}

// checkpointsEnabledForLoop 判断是否给循环挂检查点。
//
// 与代理循环开关联动：只有走 Go 循环时才需要（引擎路径自己会拍）。
// `CHIRON_GO_AGENT_CHECKPOINTS=0` 可单独关掉，用于"确认不是检查点拖慢"的排查。
func checkpointsEnabledForLoop() bool {
	if !goAgentLoopEnabled() {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(envLookup("CHIRON_GO_AGENT_CHECKPOINTS"))) {
	case "0", "false", "off", "no":
		return false
	}
	return true
}

// envLookup 读环境变量（单独包一层便于测试替换）。
func envLookup(name string) string { return os.Getenv(name) }
