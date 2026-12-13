package api

import (
	"context"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

func TestCheckpointStateDirEnvOverride(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CHIRON_CHECKPOINT_STATE_DIR", dir)
	if got := CheckpointStateDir(); got != dir {
		t.Fatalf("应使用环境变量目录，实际 %q", got)
	}
}

func TestPendingCheckpointRestoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CHIRON_CHECKPOINT_STATE_DIR", dir)

	if PendingCheckpointRestore() != nil {
		t.Fatal("初始不应有意图")
	}
	if _, err := agent.BeginRestoreIntent(dir, "cp-1", "head", dir, "tree"); err != nil {
		t.Fatalf("写意图失败：%v", err)
	}
	intent := PendingCheckpointRestore()
	if intent == nil || intent.CheckpointID != "cp-1" {
		t.Fatalf("应读到意图：%+v", intent)
	}
	agent.FinishRestoreIntent(dir)
	if PendingCheckpointRestore() != nil {
		t.Fatal("完成后应清空")
	}
}

// 读不到引用集时定时 GC 必须拒绝删除（503），不能静默成功。
func TestRunCheckpointGcOnceWithoutDatabase(t *testing.T) {
	previous := db.GlobalDBManager
	db.GlobalDBManager = nil
	defer func() { db.GlobalDBManager = previous }()

	_, status, message := RunCheckpointGcOnce(context.Background())
	if status != 503 {
		t.Fatalf("数据库不可用应返回 503，实际 %d (%s)", status, message)
	}
}
