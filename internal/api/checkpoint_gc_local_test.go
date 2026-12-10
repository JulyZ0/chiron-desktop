package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

func TestCheckpointStateDirHonoursEnv(t *testing.T) {
	t.Setenv(checkpointGcStateDirEnv, `C:\custom\checkpoints`)
	if got := checkpointStateDir(); got != `C:\custom\checkpoints` {
		t.Fatalf("环境变量应当优先：%s", got)
	}
}

func TestCheckpointStateDirFallbacks(t *testing.T) {
	t.Setenv(checkpointGcStateDirEnv, "")
	t.Setenv("LOCALAPPDATA", `C:\Users\x\AppData\Local`)
	t.Setenv("XDG_STATE_HOME", "/xdg")
	got := checkpointStateDir()
	want := filepath.Join(`C:\Users\x\AppData\Local`, "chiron", "checkpoints")
	if got != want {
		t.Fatalf("应当用 LOCALAPPDATA：%s != %s", got, want)
	}

	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("XDG_STATE_HOME", "/xdg")
	if got := checkpointStateDir(); got != filepath.Join("/xdg", "chiron", "checkpoints") {
		t.Fatalf("应当回退到 XDG_STATE_HOME：%s", got)
	}

	t.Setenv("XDG_STATE_HOME", "")
	got = checkpointStateDir()
	if got == "" {
		t.Fatal("兜底不该为空")
	}
}

func TestKeysOfIsSorted(t *testing.T) {
	keys := keysOf(map[string]bool{"b": true, "a": true, "c": true})
	if len(keys) != 3 || keys[0] != "a" || keys[1] != "b" || keys[2] != "c" {
		t.Fatalf("应当有序：%v", keys)
	}
	if len(keysOf(nil)) != 0 {
		t.Fatal("空集合应当返回空切片")
	}
}

func TestGcStringField(t *testing.T) {
	row := map[string]interface{}{
		"s": "text",
		"b": []byte("bytes"),
		"n": 42,
		"z": nil,
	}
	if got := gcStringField(row, "s"); got != "text" {
		t.Fatalf("字符串取错：%q", got)
	}
	if got := gcStringField(row, "b"); got != "bytes" {
		t.Fatalf("字节取错：%q", got)
	}
	if got := gcStringField(row, "n"); got != "" {
		t.Fatalf("非字符串应当返回空：%q", got)
	}
	if got := gcStringField(row, "z"); got != "" {
		t.Fatalf("nil 应当返回空：%q", got)
	}
	if got := gcStringField(row, "missing"); got != "" {
		t.Fatalf("缺失应当返回空：%q", got)
	}
}

// TestCheckpointGcLocalRefusesWithoutDB 是这条路径最重要的断言：
// **读不到引用集就不许删**。
func TestCheckpointGcLocalRefusesWithoutDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	_, status, message := CheckpointGcLocal(context.Background(), checkpointGcRequest{
		RetentionDays: 0,
	})
	if status != http.StatusServiceUnavailable {
		t.Fatalf("数据库不可用应当 503：%d %s", status, message)
	}
	if message == "" {
		t.Fatal("应当带原因")
	}
}

// TestCheckpointGcLocalTooManyRoots 超过上限直接拒。
func TestCheckpointGcLocalTooManyRoots(t *testing.T) {
	roots := make([]string, checkpointGcMaxRoots+1)
	for i := range roots {
		roots[i] = os.TempDir()
	}
	_, status, _ := CheckpointGcLocal(context.Background(), checkpointGcRequest{Roots: roots})
	if status != http.StatusBadRequest {
		t.Fatalf("超过根目录上限应当 400：%d", status)
	}
}

// dbGlobalManagerForTest 临时把 GlobalDBManager 置空并在测试结束后还原。
func dbGlobalManagerForTest(t *testing.T) func() {
	t.Helper()
	previous := db.GlobalDBManager
	db.GlobalDBManager = nil
	return func() { db.GlobalDBManager = previous }
}
