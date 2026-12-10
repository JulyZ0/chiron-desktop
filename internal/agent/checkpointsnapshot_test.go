package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func TestCreatePlainSnapshotStoresBlobs(t *testing.T) {
	root := t.TempDir()
	storeRoot := t.TempDir()
	writeWorkspaceFile(t, root, "a.txt", []byte("alpha"))
	writeWorkspaceFile(t, root, "sub/b.txt", []byte("beta"))

	snapshot, err := CreatePlainSnapshot(root, storeRoot, DefaultCheckpointLimits())
	if err != nil {
		t.Fatalf("快照失败：%v", err)
	}
	if snapshot.FileCount != 2 || len(snapshot.Entries) != 2 {
		t.Fatalf("应当有 2 个文件：%+v", snapshot.Entries)
	}
	if snapshot.ByteSize != int64(len("alpha")+len("beta")) {
		t.Fatalf("字节数不对：%d", snapshot.ByteSize)
	}
	// 清单按路径排序，且内容能从 CAS 读回来。
	paths := []string{snapshot.Entries[0].Path, snapshot.Entries[1].Path}
	if !reflect.DeepEqual(paths, []string{"a.txt", "sub/b.txt"}) {
		t.Fatalf("路径排序不对：%v", paths)
	}
	for _, entry := range snapshot.Entries {
		blob, readErr := readBlobFromStore(storeRoot, entry.SHA256)
		if readErr != nil {
			t.Fatalf("%s 的 blob 读不回来：%v", entry.Path, readErr)
		}
		if int64(len(blob)) != entry.Size {
			t.Fatalf("%s 大小不一致：%d vs %d", entry.Path, len(blob), entry.Size)
		}
	}
}

func TestCreatePlainSnapshotSkipsProtected(t *testing.T) {
	root := t.TempDir()
	storeRoot := t.TempDir()
	writeWorkspaceFile(t, root, "keep.txt", []byte("k"))
	writeWorkspaceFile(t, root, ".env", []byte("SECRET=1"))
	writeWorkspaceFile(t, root, ".git/config", []byte("[core]"))

	snapshot, err := CreatePlainSnapshot(root, storeRoot, DefaultCheckpointLimits())
	if err != nil {
		t.Fatalf("快照失败：%v", err)
	}
	if snapshot.FileCount != 1 || snapshot.Entries[0].Path != "keep.txt" {
		t.Fatalf("受保护路径不该进快照：%+v", snapshot.Entries)
	}
	secrets := append([]string{}, snapshot.SkippedSecrets...)
	sort.Strings(secrets)
	if len(secrets) != 1 || secrets[0] != ".env" {
		t.Fatalf("应当记下被跳过的敏感文件：%v", secrets)
	}
}

func TestCreatePlainSnapshotSkipsOversized(t *testing.T) {
	root := t.TempDir()
	storeRoot := t.TempDir()
	writeWorkspaceFile(t, root, "small.txt", []byte("s"))
	big := make([]byte, 2048)
	for i := range big {
		big[i] = 'x'
	}
	writeWorkspaceFile(t, root, "big.bin", big)

	limits := DefaultCheckpointLimits()
	limits.MaxFileBytes = 1024
	snapshot, err := CreatePlainSnapshot(root, storeRoot, limits)
	if err != nil {
		t.Fatalf("快照失败：%v", err)
	}
	if snapshot.FileCount != 1 || snapshot.Entries[0].Path != "small.txt" {
		t.Fatalf("超大文件不该进快照：%+v", snapshot.Entries)
	}
	if len(snapshot.SkippedOversized) != 1 || snapshot.SkippedOversized[0] != "big.bin" {
		t.Fatalf("应当记下超大文件：%v", snapshot.SkippedOversized)
	}
}

func TestCreatePlainSnapshotEmptyRoot(t *testing.T) {
	if _, err := CreatePlainSnapshot("", t.TempDir(), DefaultCheckpointLimits()); err == nil {
		t.Fatal("空根应当报错")
	}
	if _, err := CreatePlainSnapshot(t.TempDir(), "", DefaultCheckpointLimits()); err == nil {
		t.Fatal("空 store 根应当报错")
	}
	missing := filepath.Join(t.TempDir(), "not-there")
	if _, err := CreatePlainSnapshot(missing, t.TempDir(), DefaultCheckpointLimits()); err == nil {
		t.Fatal("不存在的根应当报错")
	}
}

func TestStoreUntrackedBlobDeduplicates(t *testing.T) {
	storeRoot := t.TempDir()
	first, err := StoreUntrackedBlob(storeRoot, []byte("same"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := StoreUntrackedBlob(storeRoot, []byte("same"))
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("相同内容应当是同一摘要：%s vs %s", first, second)
	}
	// 分片目录里应当只有一个文件（没有临时文件残留）。
	entries, err := os.ReadDir(filepath.Join(storeRoot, first[:2]))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("分片里不该有临时文件：%v", entries)
	}
}

func TestCreatePlainSnapshotIsRestorable(t *testing.T) {
	// 端到端：拍快照 → 改坏工作区 → 用清单还原 → 内容回来。
	root := t.TempDir()
	storeRoot := t.TempDir()
	writeWorkspaceFile(t, root, "doc.md", []byte("v1"))

	snapshot, err := CreatePlainSnapshot(root, storeRoot, DefaultCheckpointLimits())
	if err != nil {
		t.Fatal(err)
	}
	manifest := map[string]string{}
	for _, entry := range snapshot.Entries {
		manifest[entry.Path] = entry.SHA256
	}

	writeWorkspaceFile(t, root, "doc.md", []byte("v2"))

	result := RestorePlainDirectory(PlainRestoreOptions{
		Root: root, StoreRoot: storeRoot, Manifest: manifest, AllowDelete: true,
	})
	if len(result.Failed) != 0 {
		t.Fatalf("还原失败：%+v", result.Failed)
	}
	if body, _ := os.ReadFile(filepath.Join(root, "doc.md")); string(body) != "v1" {
		t.Fatalf("内容没回到快照版本：%q", body)
	}
}
