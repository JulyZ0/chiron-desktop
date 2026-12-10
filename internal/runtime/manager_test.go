package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countingServer 提供 zip 并记录被下载次数（用于验证"并发只下一次"）。
type countingServer struct {
	server *httptest.Server
	hits   atomic.Int32
}

func newCountingServer(t *testing.T, entries map[string]string) (*countingServer, Spec) {
	t.Helper()
	dir := t.TempDir()
	archive := filepath.Join(dir, "payload.zip")
	writeZip(t, archive, entries)
	raw, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	sum := hexSHA256(raw)

	holder := &countingServer{}
	holder.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		holder.hits.Add(1)
		_, _ = w.Write(raw)
	}))
	t.Cleanup(holder.server.Close)

	spec := Spec{
		Kind: KindPython, Version: "3.12.9", Platform: "windows-x86_64",
		URL: holder.server.URL + "/payload.zip", SHA256: sum, SizeBytes: int64(len(raw)),
		Root: "cpython-3.12.9", Entry: "python.exe", PathDirs: []string{"."},
	}
	return holder, spec
}

// fakeBindings 是可编程的引用来源。
type fakeBindings struct {
	refs map[string]int
}

func (f fakeBindings) key(kind Kind, version, platform string) string {
	return stateKey(kind, version, platform)
}

func (f fakeBindings) RefCount(kind Kind, version, platform string) (int, error) {
	return f.refs[f.key(kind, version, platform)], nil
}

func (f fakeBindings) Refs(kind Kind, version, platform string) ([]string, error) {
	count := f.refs[f.key(kind, version, platform)]
	out := make([]string, 0, count)
	for index := 0; index < count; index++ {
		out = append(out, "ws-"+string(rune('a'+index)))
	}
	return out, nil
}

func newTestManager(t *testing.T, prefix string) *Manager {
	t.Helper()
	return NewManager(NewLayout(prefix), ManagerOptions{
		Now:            time.Now,
		LockStaleAfter: time.Minute,
		LockTimeout:    500 * time.Millisecond,
	})
}

func TestManagerEnsureWritesStateAndIndex(t *testing.T) {
	_, spec := newCountingServer(t, map[string]string{
		"cpython-3.12.9/python.exe": "MZ",
	})
	prefix := t.TempDir()
	manager := newTestManager(t, prefix)

	outcome, err := manager.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatalf("安装失败：%v", err)
	}
	if outcome.State != StateInstalled || outcome.Reused {
		t.Fatalf("首次安装结果不对：%+v", outcome)
	}

	state, err := ReadState(manager.Layout())
	if err != nil {
		t.Fatalf("读状态失败：%v", err)
	}
	entry, ok := state.Get(KindPython, "3.12.9", "windows-x86_64")
	if !ok || entry.State != StateInstalled {
		t.Fatalf("状态没落盘：%+v %v", entry, ok)
	}

	index, err := ReadIndex(manager.Layout())
	if err != nil {
		t.Fatalf("读索引失败：%v", err)
	}
	if len(index.Entries) != 1 {
		t.Fatalf("索引应当有一条：%+v", index.Entries)
	}
	// 入口大小必须被记录：它是 Verify 最便宜的完整性信号
	if index.Entries[0].EntrySizeBytes <= 0 {
		t.Fatal("应当记录入口大小")
	}
	if index.Entries[0].SizeOnDiskBytes <= 0 {
		t.Fatal("应当记录目录占用")
	}
}

func TestManagerEnsureDownloadsOnceUnderConcurrency(t *testing.T) {
	holder, spec := newCountingServer(t, map[string]string{
		"cpython-3.12.9/python.exe": "MZ",
	})
	prefix := t.TempDir()
	manager := newTestManager(t, prefix)

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for index := 0; index < 4; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			_, errs[slot] = manager.Ensure(context.Background(), spec)
		}(index)
	}
	wg.Wait()

	for index, err := range errs {
		if err != nil {
			t.Fatalf("第 %d 个并发安装失败：%v", index, err)
		}
	}
	if hits := holder.hits.Load(); hits != 1 {
		t.Fatalf("并发安装只该下载一次，实际 %d 次", hits)
	}
}

func TestManagerEnsureReusesWithoutDownload(t *testing.T) {
	holder, spec := newCountingServer(t, map[string]string{
		"cpython-3.12.9/python.exe": "MZ",
	})
	prefix := t.TempDir()
	manager := newTestManager(t, prefix)

	if _, err := manager.Ensure(context.Background(), spec); err != nil {
		t.Fatalf("首次安装失败：%v", err)
	}
	before := holder.hits.Load()
	outcome, err := manager.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatalf("复用失败：%v", err)
	}
	if !outcome.Reused {
		t.Fatal("第二次应当复用")
	}
	if holder.hits.Load() != before {
		t.Fatal("复用不该再下载")
	}
}

func TestManagerUninstallRefusesWhenReferenced(t *testing.T) {
	_, spec := newCountingServer(t, map[string]string{"cpython-3.12.9/python.exe": "MZ"})
	prefix := t.TempDir()
	manager := NewManager(NewLayout(prefix), ManagerOptions{
		Now:            time.Now,
		LockStaleAfter: time.Minute,
		LockTimeout:    time.Second,
		Bindings: fakeBindings{refs: map[string]int{
			stateKey(KindPython, "3.12.9", "windows-x86_64"): 2,
		}},
	})
	if _, err := manager.Ensure(context.Background(), spec); err != nil {
		t.Fatalf("安装失败：%v", err)
	}

	err := manager.Uninstall(KindPython, "3.12.9", "windows-x86_64", false)
	if !errors.Is(err, ErrRuntimeReferenced) {
		t.Fatalf("有引用时必须拒绝（ErrRuntimeReferenced）：%v", err)
	}
	// 目录还在
	if _, statErr := os.Stat(manager.Layout().Dir(KindPython, "3.12.9")); statErr != nil {
		t.Fatalf("拒绝卸载时不该删目录：%v", statErr)
	}

	// force 才允许删
	if err := manager.Uninstall(KindPython, "3.12.9", "windows-x86_64", true); err != nil {
		t.Fatalf("force 卸载应当成功：%v", err)
	}
	if _, statErr := os.Stat(manager.Layout().Dir(KindPython, "3.12.9")); statErr == nil {
		t.Fatal("force 之后目录应当被删")
	}
	// 状态与索引都要清掉（否则会留下"已装但目录不存在"的假记录）
	index, _ := ReadIndex(manager.Layout())
	if len(index.Entries) != 0 {
		t.Fatalf("索引应当清空：%+v", index.Entries)
	}
	state, _ := ReadState(manager.Layout())
	if _, ok := state.Get(KindPython, "3.12.9", "windows-x86_64"); ok {
		t.Fatal("状态记录应当移除")
	}
}

func TestManagerVerifyDetectsBrokenAndRepairs(t *testing.T) {
	_, spec := newCountingServer(t, map[string]string{"cpython-3.12.9/python.exe": "MZ"})
	prefix := t.TempDir()
	manager := newTestManager(t, prefix)
	outcome, err := manager.Ensure(context.Background(), spec)
	if err != nil {
		t.Fatalf("安装失败：%v", err)
	}

	// 正常时应当 installed
	result, err := manager.Verify(context.Background(), KindPython, "3.12.9", "windows-x86_64", VerifyOptions{})
	if err != nil {
		t.Fatalf("校验失败：%v", err)
	}
	if result.State != StateInstalled || result.Reason != "" {
		t.Fatalf("正常时应当 installed：%+v", result)
	}

	// 删掉入口 → 必须判 broken
	if err := os.Remove(outcome.EntryPath); err != nil {
		t.Fatal(err)
	}
	result, err = manager.Verify(context.Background(), KindPython, "3.12.9", "windows-x86_64", VerifyOptions{})
	if err != nil {
		t.Fatalf("校验失败：%v", err)
	}
	if result.State != StateBroken || result.Reason == "" {
		t.Fatalf("缺入口必须判 broken 并给出原因：%+v", result)
	}

	// 带 Repair 时应当修好
	result, err = manager.Verify(context.Background(), KindPython, "3.12.9", "windows-x86_64",
		VerifyOptions{Repair: true, Spec: &spec})
	if err != nil {
		t.Fatalf("修复失败：%v", err)
	}
	if result.State != StateInstalled || !result.Repaired {
		t.Fatalf("修复后应当 installed + Repaired：%+v", result)
	}
}

func TestManagerVerifyFlagsMissingIndexEntry(t *testing.T) {
	prefix := t.TempDir()
	manager := newTestManager(t, prefix)
	result, err := manager.Verify(context.Background(), KindNode, "22.11.0", "", VerifyOptions{})
	if err != nil {
		t.Fatalf("校验失败：%v", err)
	}
	if result.State != StateBroken {
		t.Fatalf("索引里没有记录应当判 broken：%+v", result)
	}
}

func TestManagerDiskUsageAndReclaim(t *testing.T) {
	_, pythonSpec := newCountingServer(t, map[string]string{"cpython-3.12.9/python.exe": "MZ"})
	nodeHolder, nodeSpec := newCountingServer(t, map[string]string{"node-22.11.0/node.exe": "MZ"})
	nodeSpec.Kind = KindNode
	nodeSpec.Version = "22.11.0"
	nodeSpec.Root = "node-22.11.0"
	nodeSpec.Entry = "node.exe"
	_ = nodeHolder

	prefix := t.TempDir()
	manager := NewManager(NewLayout(prefix), ManagerOptions{
		Now:            time.Now,
		LockStaleAfter: time.Minute,
		LockTimeout:    time.Second,
		// 只"回收"被引用的 node，python 无引用
		Bindings: fakeBindings{refs: map[string]int{
			stateKey(KindNode, "22.11.0", "windows-x86_64"): 1,
		}},
		// 磁盘永远不够用 → 触发回收
		FreeBytes: func(string) (int64, error) { return 0, nil },
	})
	if _, err := manager.Ensure(context.Background(), pythonSpec); err != nil {
		t.Fatalf("装 python 失败：%v", err)
	}
	if _, err := manager.Ensure(context.Background(), nodeSpec); err != nil {
		t.Fatalf("装 node 失败：%v", err)
	}

	usage, err := manager.DiskUsage()
	if err != nil {
		t.Fatalf("统计失败：%v", err)
	}
	if len(usage) != 2 {
		t.Fatalf("应当有两条：%+v", usage)
	}

	result, err := manager.Reclaim(1 << 30)
	if err != nil {
		t.Fatalf("回收失败：%v", err)
	}
	// python 无引用 → 删；node 有引用 → 跳过
	if len(result.Removed) != 1 || result.Removed[0].Kind != KindPython {
		t.Fatalf("应当只回收 python：%+v", result.Removed)
	}
	if len(result.Skipped) != 1 || result.Skipped[0].Kind != KindNode {
		t.Fatalf("有引用的 node 应当被跳过：%+v", result.Skipped)
	}
	if result.FreedBytes <= 0 {
		t.Fatal("应当统计释放的字节数")
	}
}

func TestManagerReclaimWithoutFreeBytesProbeDoesNothing(t *testing.T) {
	prefix := t.TempDir()
	manager := newTestManager(t, prefix)
	result, err := manager.Reclaim(1 << 30)
	if err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if len(result.Removed) != 0 {
		t.Fatal("没有磁盘探测能力时不该猜着删")
	}
}

func TestManagerEnsureRejectsBadSpec(t *testing.T) {
	manager := newTestManager(t, t.TempDir())
	if _, err := manager.Ensure(context.Background(), Spec{Kind: KindPython}); err == nil {
		t.Fatal("非法 spec 应当报错")
	}
}

// hexSHA256 计算字节的 sha256 十六进制串。
func hexSHA256(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
