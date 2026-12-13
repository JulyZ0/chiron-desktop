package api

import (
	"context"
	"log/slog"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
)

// 检查点生命周期的三个接线点（P1-10）。
//
// 实现早就在 `internal/agent`：`PendingRestoreIntent` 判断上次还原是否
// 半途而废，`BuildCrashReport` 生成退出取证，`ExecuteCheckpointGc` 清理
// 过期快照。这里只负责把它们暴露给桌面壳，并补上「谁在什么时候调用」。

// CheckpointStateDir 返回检查点状态目录。
//
// 与 GC 共用同一套解析（环境变量 → LOCALAPPDATA → XDG → HOME → 临时目录）；
// 启动时检查还原意图必须读同一个目录，否则会漏掉上次留下的 pending.json。
func CheckpointStateDir() string {
	return checkpointStateDir()
}

// PendingCheckpointRestore 返回上次未完成的还原意图；没有或损坏返回 nil。
//
// **只读、不自动重放**：意图只说明「上次还原没走完」，自动重放会覆盖
// 用户之后的新改动。调用方负责告警并让用户确认工作区状态。
func PendingCheckpointRestore() *agent.RestoreIntent {
	return agent.PendingRestoreIntent(checkpointStateDir())
}

// RunCheckpointGcOnce 跑一次真实（非 dry-run）的检查点 GC。
//
// 数据库不可用时 `CheckpointGcLocal` 会拒绝删除并返回 503——这条硬规则
// 在定时任务里同样成立：读不到引用集就不许按天随机清库。
func RunCheckpointGcOnce(ctx context.Context) (map[string]any, int, string) {
	dryRun := false
	return CheckpointGcLocal(ctx, checkpointGcRequest{DryRun: &dryRun})
}

// StartCheckpointMaintenance 在后台跑 GC：启动时一次，之后每 24 小时一次。
//
// 放在后台而不是启动路径上：全量扫描要遍历存储目录并查两张表，
// 不该占住首帧。ctx 取消（应用退出）时定时器随之结束。
func StartCheckpointMaintenance(ctx context.Context) {
	go func() {
		run := func() {
			report, status, message := RunCheckpointGcOnce(ctx)
			if status != 200 {
				slog.Warn("检查点 GC 未执行", "status", status, "message", message)
				return
			}
			slog.Info("检查点 GC 完成", "report", report)
		}

		run()
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				run()
			}
		}
	}()
}
