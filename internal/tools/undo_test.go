package tools

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// fakeUndoStore 记录 Push 的内容，并可按需失败。
type fakeUndoStore struct {
	snapshots []UndoSnapshot
	failPush  bool
	sessions  []string
}

func (f *fakeUndoStore) Push(ctx context.Context, sessionID string, snapshot UndoSnapshot) error {
	if f.failPush {
		return context.DeadlineExceeded
	}
	f.sessions = append(f.sessions, sessionID)
	f.snapshots = append(f.snapshots, snapshot)
	return nil
}

func (f *fakeUndoStore) List(ctx context.Context, sessionID string) ([]UndoSnapshot, error) {
	return f.snapshots, nil
}

func TestUndoSnapshotExistingFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(target, []byte("原始内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := &fakeUndoStore{}
	stack := &UndoStack{Store: store}

	warning := stack.SnapshotBeforeWrite(context.Background(), "s1", target, "write_file")
	if warning != "" {
		t.Fatalf("正常快照不该有告警：%q", warning)
	}
	if len(store.snapshots) != 1 {
		t.Fatalf("应当有 1 条快照：%d", len(store.snapshots))
	}
	snapshot := store.snapshots[0]
	if !snapshot.Existed || snapshot.Tool != "write_file" || snapshot.Path != target {
		t.Fatalf("快照字段不对：%+v", snapshot)
	}
	decoded, err := base64.StdEncoding.DecodeString(snapshot.ContentB64)
	if err != nil || string(decoded) != "原始内容" {
		t.Fatalf("快照内容不对：%v %q", err, string(decoded))
	}
	if store.sessions[0] != "s1" {
		t.Fatalf("会话隔离不对：%v", store.sessions)
	}
	if !strings.Contains(snapshot.Describe(), "write_file") {
		t.Fatalf("描述不对：%s", snapshot.Describe())
	}
}

func TestUndoSnapshotMissingFile(t *testing.T) {
	dir := t.TempDir()
	store := &fakeUndoStore{}
	stack := &UndoStack{Store: store}

	warning := stack.SnapshotBeforeWrite(context.Background(), "s1", filepath.Join(dir, "new.txt"), "write_file")
	if warning != "" {
		t.Fatalf("新建文件也该能快照：%q", warning)
	}
	if len(store.snapshots) != 1 || store.snapshots[0].Existed {
		t.Fatalf("应当记一条 existed=false：%+v", store.snapshots)
	}
	if !strings.Contains(store.snapshots[0].Describe(), "此前不存在") {
		t.Fatalf("描述应当说明此前不存在：%s", store.snapshots[0].Describe())
	}
}

func TestUndoSnapshotTooLarge(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "big.bin")
	payload := make([]byte, MaxUndoSnapshotBytes+1024)
	if err := os.WriteFile(target, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	store := &fakeUndoStore{}
	stack := &UndoStack{Store: store}

	warning := stack.SnapshotBeforeWrite(context.Background(), "s1", target, "write_file")
	if warning == "" {
		t.Fatal("超过上限必须给出告警")
	}
	if !strings.Contains(warning, "NOT be undoable") || !strings.Contains(warning, "256KB") {
		t.Fatalf("告警文案不对：%q", warning)
	}
	if len(store.snapshots) != 0 {
		t.Fatalf("超限时不该存快照：%+v", store.snapshots)
	}
}

func TestUndoSnapshotStoreFailure(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := &fakeUndoStore{failPush: true}
	stack := &UndoStack{Store: store}

	warning := stack.SnapshotBeforeWrite(context.Background(), "s1", target, "write_file")
	if !strings.Contains(warning, "store unavailable") {
		t.Fatalf("存储失败时应当告警：%q", warning)
	}
}

func TestUndoSnapshotNilStore(t *testing.T) {
	stack := &UndoStack{}
	if warning := stack.SnapshotBeforeWrite(context.Background(), "s", "x", "write_file"); warning == "" {
		t.Fatal("没有存储时必须告警")
	}
	if warning := (*UndoStack)(nil).SnapshotBeforeWrite(context.Background(), "s", "x", "write_file"); warning == "" {
		t.Fatal("nil 栈也必须告警而不是 panic")
	}
}

// TestWriteFileEmitsUndoWarning 验证写路径确实把告警带进结果。
func TestWriteFileEmitsUndoWarning(t *testing.T) {
	exec := newTestWorkspace(t)
	exec.undo = &UndoStack{Store: &fakeUndoStore{failPush: true}}
	exec.sessionID = "s1"

	result, err := exec.Execute("write_file", map[string]any{"path": "n.txt", "content": "x"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if result["undo_warning"] == nil {
		t.Fatalf("存储失败时应当带 undo_warning：%+v", result)
	}

	// 存储正常时不出现该字段（Python 同行为）。
	exec2 := newTestWorkspace(t)
	exec2.undo = &UndoStack{Store: &fakeUndoStore{}}
	ok, err := exec2.Execute("write_file", map[string]any{"path": "n.txt", "content": "x"})
	if err != nil {
		t.Fatalf("失败：%v", err)
	}
	if _, present := ok["undo_warning"]; present {
		t.Fatalf("快照成功时不该出现 undo_warning：%+v", ok)
	}
}

// TestUndoSnapshotCapsAtLimit 验证真实 Redis 存储的裁剪行为。
//
// 需要 CHIRON_TEST_REDIS_ADDR（例如 127.0.0.1:6379），否则跳过。
func TestUndoSnapshotCapsAtLimit(t *testing.T) {
	addr := strings.TrimSpace(os.Getenv("CHIRON_TEST_REDIS_ADDR"))
	if addr == "" {
		t.Skip("未设置 CHIRON_TEST_REDIS_ADDR，跳过真实 Redis 测试")
	}
	client := newRedisClientForTest(t, addr)
	store := &RedisUndoStore{Client: client}
	ctx := context.Background()
	session := "cap-test"
	_ = client.Del(ctx, undoKey(session)).Err()

	for i := 0; i < MaxUndoSnapshots+5; i++ {
		if err := store.Push(ctx, session, UndoSnapshot{Path: "f", Tool: "write_file", Existed: true}); err != nil {
			t.Fatalf("Push 失败：%v", err)
		}
	}
	list, err := store.List(ctx, session)
	if err != nil {
		t.Fatalf("List 失败：%v", err)
	}
	if len(list) != MaxUndoSnapshots {
		t.Fatalf("应当裁剪到 %d 条，实际 %d", MaxUndoSnapshots, len(list))
	}
	_ = client.Del(ctx, undoKey(session)).Err()
}

// newRedisClientForTest 建一个测试用 Redis 客户端（连不上就跳过）。
func newRedisClientForTest(t *testing.T, addr string) *redis.Client {
	t.Helper()
	client := redis.NewClient(&redis.Options{Addr: addr})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		t.Skipf("连不上 Redis %s：%v", addr, err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}
