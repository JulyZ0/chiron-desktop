package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sampleRefs() []RuntimeRef {
	return []RuntimeRef{
		{Kind: KindNode, Version: "22.11.0", Components: map[string]string{"pnpm": "9.12.3"}},
		{Kind: KindPython, Version: "3.12.9"},
	}
}

func TestNewLockfileHashIsOrderIndependent(t *testing.T) {
	profile := LockProfile{ScopeKind: "project-root", ScopeID: `C:\proj\a`, Key: "abc"}
	first := NewLockfile(profile, sampleRefs(), LockProject{Manager: "pnpm"})

	reversed := []RuntimeRef{sampleRefs()[1], sampleRefs()[0]}
	second := NewLockfile(profile, reversed, LockProject{Manager: "pnpm"})

	if first.Hash == "" {
		t.Fatal("应当算出哈希")
	}
	if first.Hash != second.Hash {
		t.Fatalf("顺序不同不该改变哈希：%q ≠ %q", first.Hash, second.Hash)
	}
	// 内容变了哈希必须变
	third := NewLockfile(profile, []RuntimeRef{{Kind: KindPython, Version: "3.13.0"}},
		LockProject{Manager: "pnpm"})
	if third.Hash == first.Hash {
		t.Fatal("版本变化必须改变哈希")
	}
}

func TestLockfileRoundTrip(t *testing.T) {
	root := t.TempDir()
	profile := LockProfile{ScopeKind: "workspace", ScopeID: "ws-1", Key: ProfileKey("ws-1")}
	lock := NewLockfile(profile, sampleRefs(), LockProject{
		Language: "python", Manager: "uv", LockFile: "uv.lock", LockHash: "deadbeef",
	})
	if err := WriteLockfile(root, lock); err != nil {
		t.Fatalf("写锁文件失败：%v", err)
	}
	// 文件必须落在 <root>/.chiron/runtimes.lock.json
	if _, err := os.Stat(filepath.Join(root, ".chiron", "runtimes.lock.json")); err != nil {
		t.Fatalf("路径不对：%v", err)
	}
	read, err := ReadLockfile(root)
	if err != nil {
		t.Fatalf("读锁文件失败：%v", err)
	}
	if read == nil {
		t.Fatal("应当读回锁文件")
	}
	if read.Hash != lock.Hash {
		t.Fatalf("哈希不一致：%q ≠ %q", read.Hash, lock.Hash)
	}
	if len(read.Runtimes) != 2 || read.Runtimes[0].Kind != KindNode {
		t.Fatalf("排序不对：%+v", read.Runtimes)
	}
	if read.Runtimes[0].Components["pnpm"] != "9.12.3" {
		t.Fatal("子组件版本丢了")
	}
}

func TestReadLockfileMissingIsNotError(t *testing.T) {
	lock, err := ReadLockfile(t.TempDir())
	if err != nil {
		t.Fatalf("不存在不该报错：%v", err)
	}
	if lock != nil {
		t.Fatal("不存在应当返回 nil")
	}
}

func TestParseLockfileRejectsBadSchema(t *testing.T) {
	if _, err := ParseLockfile([]byte(`{"schema":9,"runtimes":[{"kind":"python","version":"3.12.9"}]}`)); err == nil {
		t.Fatal("schema 不符应当报错")
	}
	if _, err := ParseLockfile([]byte(`{"schema":1,"runtimes":[]}`)); err == nil {
		t.Fatal("空 runtimes 应当报错")
	}
	if _, err := ParseLockfile([]byte(`{"schema":1,"runtimes":[{"kind":"ruby","version":"3"}]}`)); err == nil {
		t.Fatal("未知 kind 应当报错")
	}
	if _, err := ParseLockfile([]byte(`{"schema":1,"runtimes":[{"kind":"python","version":""}]}`)); err == nil {
		t.Fatal("空版本应当报错")
	}
}

func TestVerifyLockFailsClosed(t *testing.T) {
	lock := NewLockfile(LockProfile{ScopeKind: "workspace", ScopeID: "ws"}, sampleRefs(), LockProject{})

	// 1) 全部可用
	available := map[Kind][]string{
		KindPython: {"3.12.9", "3.13.0"},
		KindNode:   {"22.11.0"},
	}
	if mismatches, err := VerifyLock(lock, available, nil); err != nil || len(mismatches) != 0 {
		t.Fatalf("可用时不该报错：%v %+v", err, mismatches)
	}

	// 2) 锁要求 python 3.11.0，但没装 → 必须报错并列出可用
	missing := NewLockfile(LockProfile{ScopeKind: "workspace", ScopeID: "ws"},
		[]RuntimeRef{{Kind: KindPython, Version: "3.11.0"}}, LockProject{})
	mismatches, err := VerifyLock(missing, available, nil)
	if err == nil {
		t.Fatal("缺版本必须报错（不静默换版本）")
	}
	if len(mismatches) != 1 || mismatches[0].Reason != "missing" {
		t.Fatalf("应当标记 missing：%+v", mismatches)
	}
	if !strings.Contains(err.Error(), "3.13.0") {
		t.Fatalf("错误应当列出可用版本：%v", err)
	}

	// 3) 版本装着但被策略禁用 → blocked（不能因为文件在就放行）
	blocked := map[Kind]map[string]bool{KindNode: {"22.11.0": true}}
	mismatches, err = VerifyLock(lock, available, blocked)
	if err == nil {
		t.Fatal("被禁用必须报错")
	}
	if len(mismatches) != 1 || mismatches[0].Reason != "blocked" {
		t.Fatalf("应当标记 blocked：%+v", mismatches)
	}
	if !strings.Contains(err.Error(), "禁用") {
		t.Fatalf("错误应当说明被禁用：%v", err)
	}
}

func TestLockMismatchMessageIsActionable(t *testing.T) {
	mismatch := LockMismatch{Kind: KindJDK, Version: "17.0.1", Available: []string{"21.0.5+11"}}
	message := mismatch.Error()
	for _, want := range []string{"jdk", "17.0.1", "21.0.5+11"} {
		if !strings.Contains(message, want) {
			t.Fatalf("错误信息应当包含 %q：%s", want, message)
		}
	}
}
