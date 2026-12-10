package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRestoreIntentRoundTrip(t *testing.T) {
	stateDir := t.TempDir()
	intent, err := BeginRestoreIntent(stateDir, "cp-1", "head-sha", "/work/root", "tree-sha")
	if err != nil {
		t.Fatalf("写意图失败：%v", err)
	}
	if intent.Schema != RestoreIntentSchema {
		t.Fatalf("schema 不对：%d", intent.Schema)
	}
	if intent.StartedAt <= 0 {
		t.Fatalf("开始时间应当是正数：%f", intent.StartedAt)
	}

	pending := PendingRestoreIntent(stateDir)
	if pending == nil {
		t.Fatal("应当读到待处理意图")
	}
	if pending.CheckpointID != "cp-1" || pending.StartedHead != "head-sha" ||
		pending.Root != "/work/root" || pending.TargetTree != "tree-sha" {
		t.Fatalf("字段没回来：%+v", pending)
	}
	// AgeSeconds 不该是负数（时钟回拨也要夹到 0）。
	if age := pending.AgeSeconds(); age < 0 {
		t.Fatalf("age 不该为负：%f", age)
	}
}

func TestRestoreIntentFinishRemoves(t *testing.T) {
	stateDir := t.TempDir()
	if _, err := BeginRestoreIntent(stateDir, "cp-2", "", "/r", ""); err != nil {
		t.Fatal(err)
	}
	if !FinishRestoreIntent(stateDir) {
		t.Fatal("应当删掉意图文件")
	}
	if PendingRestoreIntent(stateDir) != nil {
		t.Fatal("删掉之后不该还能读到")
	}
	// 再删一次返回 false（文件已不在）。
	if FinishRestoreIntent(stateDir) {
		t.Fatal("文件不存在时应当返回 false")
	}
}

func TestPendingRestoreIntentMissing(t *testing.T) {
	if PendingRestoreIntent(t.TempDir()) != nil {
		t.Fatal("没有文件应当是 nil")
	}
}

func TestPendingRestoreIntentCorrupt(t *testing.T) {
	stateDir := t.TempDir()
	path := RestoreIntentPath(stateDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// 坏 JSON：不能 panic，也不能报错阻断，只是当没有。
	if err := os.WriteFile(path, []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if PendingRestoreIntent(stateDir) != nil {
		t.Fatal("坏 JSON 应当是 nil")
	}

	// schema 缺失：同样当没有。
	payload, _ := json.Marshal(map[string]any{"started_at": 1.0})
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if PendingRestoreIntent(stateDir) != nil {
		t.Fatal("缺 schema 应当是 nil")
	}

	// schema=0 也当没有。
	payload, _ = json.Marshal(map[string]any{"schema": 0, "started_at": 1.0})
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if PendingRestoreIntent(stateDir) != nil {
		t.Fatal("schema=0 应当是 nil")
	}
}

func TestRestoreIntentPathLayout(t *testing.T) {
	stateDir := "/state"
	want := filepath.Join(stateDir, RestoreIntentDir, RestoreIntentFilename)
	if got := RestoreIntentPath(stateDir); got != want {
		t.Fatalf("路径布局不对：%s", got)
	}
	if RestoreIntentDir != "restore-intent" || RestoreIntentFilename != "pending.json" {
		t.Fatal("常量必须与 Python 侧一致")
	}
}

func TestBeginRestoreIntentAtomicLeavesNoTemp(t *testing.T) {
	stateDir := t.TempDir()
	if _, err := BeginRestoreIntent(stateDir, "cp-3", "", "/r", ""); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(stateDir, RestoreIntentDir))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != RestoreIntentFilename {
		t.Fatalf("目录里不该留下临时文件：%v", entries)
	}
}

func TestRestoreIntentAgeSecondsClampsClockSkew(t *testing.T) {
	// 开始时间在未来（时钟回拨）→ 夹到 0，不返回负数。
	future := &RestoreIntent{StartedAt: float64(time.Now().Add(time.Hour).UnixNano()) / 1e9}
	if age := future.AgeSeconds(); age != 0 {
		t.Fatalf("时钟回拨应当夹到 0：%f", age)
	}
}
