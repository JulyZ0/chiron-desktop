package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

// writeStoreBlob 把内容写进 CAS store 并返回摘要。
func writeStoreBlob(t *testing.T, storeRoot string, content []byte) string {
	t.Helper()
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	shardDir := filepath.Join(storeRoot, digest[:2])
	if err := os.MkdirAll(shardDir, 0o755); err != nil {
		t.Fatalf("建 store 分片失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(shardDir, digest[2:]), content, 0o644); err != nil {
		t.Fatalf("写 store 失败：%v", err)
	}
	return digest
}

func writeWorkspaceFile(t *testing.T, root, rel string, content []byte) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(abs, content, 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
}

func TestRestorePlainDirectoryWritesAndAdds(t *testing.T) {
	root := t.TempDir()
	storeRoot := t.TempDir()
	digestA := writeStoreBlob(t, storeRoot, []byte("A-new"))
	digestB := writeStoreBlob(t, storeRoot, []byte("B-new"))

	writeWorkspaceFile(t, root, "a.txt", []byte("A-old"))

	result := RestorePlainDirectory(PlainRestoreOptions{
		Root: root, StoreRoot: storeRoot,
		Manifest: map[string]string{"a.txt": digestA, "dir/b.txt": digestB},
	})
	if len(result.Failed) != 0 {
		t.Fatalf("不该失败：%+v", result.Failed)
	}
	// a.txt 已存在 → written；dir/b.txt 新建 → added。
	if !reflect.DeepEqual(result.Written, []string{"a.txt"}) {
		t.Fatalf("written 不对：%v", result.Written)
	}
	if !reflect.DeepEqual(result.Added, []string{"dir/b.txt"}) {
		t.Fatalf("added 不对：%v", result.Added)
	}
	if body, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(body) != "A-new" {
		t.Fatalf("a.txt 内容不对：%q", body)
	}
	if body, _ := os.ReadFile(filepath.Join(root, "dir", "b.txt")); string(body) != "B-new" {
		t.Fatalf("dir/b.txt 内容不对：%q", body)
	}
}

func TestRestorePlainDirectorySkipsIdentical(t *testing.T) {
	root := t.TempDir()
	storeRoot := t.TempDir()
	digest := writeStoreBlob(t, storeRoot, []byte("same"))
	writeWorkspaceFile(t, root, "same.txt", []byte("same"))

	result := RestorePlainDirectory(PlainRestoreOptions{
		Root: root, StoreRoot: storeRoot,
		Manifest: map[string]string{"same.txt": digest},
	})
	if len(result.Written) != 0 || len(result.Added) != 0 {
		t.Fatalf("内容相同不该重写：%+v", result)
	}
}

func TestRestorePlainDirectoryDeleteRespectsAllowDelete(t *testing.T) {
	root := t.TempDir()
	storeRoot := t.TempDir()
	writeWorkspaceFile(t, root, "keep.txt", []byte("k"))
	writeWorkspaceFile(t, root, "extra/deep/x.txt", []byte("x"))

	// 不允许删除 → 记进 skipped_removed，文件还在。
	result := RestorePlainDirectory(PlainRestoreOptions{
		Root: root, StoreRoot: storeRoot, Manifest: map[string]string{},
	})
	if len(result.SkippedRemoved) != 2 {
		t.Fatalf("应当跳过 2 个：%v", result.SkippedRemoved)
	}
	if _, err := os.Stat(filepath.Join(root, "extra", "deep", "x.txt")); err != nil {
		t.Fatalf("不允许删除时文件应当还在：%v", err)
	}

	// 允许删除 → 删文件并清理空目录。
	allowed := RestorePlainDirectory(PlainRestoreOptions{
		Root: root, StoreRoot: storeRoot, Manifest: map[string]string{},
		AllowDelete: true,
	})
	if len(allowed.Deleted) != 2 {
		t.Fatalf("应当删 2 个：%v", allowed.Deleted)
	}
	if len(allowed.PrunedDirs) == 0 {
		t.Fatalf("应当清理空目录：%+v", allowed)
	}
	if _, err := os.Stat(filepath.Join(root, "extra")); !os.IsNotExist(err) {
		t.Fatalf("extra 目录应当被清掉：%v", err)
	}
}

func TestRestorePlainDirectoryProtectsPaths(t *testing.T) {
	root := t.TempDir()
	storeRoot := t.TempDir()
	writeWorkspaceFile(t, root, ".env", []byte("SECRET=1"))
	writeWorkspaceFile(t, root, ".git/config", []byte("[core]"))
	writeWorkspaceFile(t, root, "normal.txt", []byte("n"))

	result := RestorePlainDirectory(PlainRestoreOptions{
		Root: root, StoreRoot: storeRoot, Manifest: map[string]string{},
		AllowDelete: true,
	})
	// .env / .git/config 受保护，绝不删。
	if _, err := os.Stat(filepath.Join(root, ".env")); err != nil {
		t.Fatalf(".env 不该被删：%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".git", "config")); err != nil {
		t.Fatalf(".git/config 不该被删：%v", err)
	}
	protected := append([]string{}, result.ProtectedRemoved...)
	sort.Strings(protected)
	if len(protected) == 0 {
		t.Fatalf("应当记下受保护路径：%+v", result)
	}
	// 普通文件应当被删。
	if _, err := os.Stat(filepath.Join(root, "normal.txt")); !os.IsNotExist(err) {
		t.Fatalf("普通文件应当被删：%v", err)
	}
}

func TestRestorePlainDirectoryPathFilter(t *testing.T) {
	root := t.TempDir()
	storeRoot := t.TempDir()
	digestA := writeStoreBlob(t, storeRoot, []byte("A"))
	digestB := writeStoreBlob(t, storeRoot, []byte("B"))

	result := RestorePlainDirectory(PlainRestoreOptions{
		Root: root, StoreRoot: storeRoot,
		Manifest: map[string]string{"a.txt": digestA, "b.txt": digestB},
		Paths:    []string{"a.txt"},
	})
	if len(result.Added) != 1 || result.Added[0] != "a.txt" {
		t.Fatalf("只该处理 a.txt：%+v", result.Added)
	}
	if _, err := os.Stat(filepath.Join(root, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("b.txt 不该被写：%v", err)
	}
}

func TestRestorePlainDirectoryMissingBlobFails(t *testing.T) {
	root := t.TempDir()
	storeRoot := t.TempDir()
	result := RestorePlainDirectory(PlainRestoreOptions{
		Root: root, StoreRoot: storeRoot,
		Manifest: map[string]string{"a.txt": "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"},
	})
	if len(result.Failed) != 1 {
		t.Fatalf("缺 blob 应当失败：%+v", result)
	}
	if result.Failed[0].Path != "a.txt" {
		t.Fatalf("失败路径不对：%+v", result.Failed[0])
	}
}

func TestReadBlobFromStoreVerifiesDigest(t *testing.T) {
	storeRoot := t.TempDir()
	digest := writeStoreBlob(t, storeRoot, []byte("payload"))
	if _, err := readBlobFromStore(storeRoot, digest); err != nil {
		t.Fatalf("正常读取不该失败：%v", err)
	}

	// 内容被篡改 → 摘要不符 → 拒绝。
	shardDir := filepath.Join(storeRoot, digest[:2])
	if err := os.WriteFile(filepath.Join(shardDir, digest[2:]), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readBlobFromStore(storeRoot, digest); err == nil {
		t.Fatal("摘要不符必须报错")
	}

	if _, err := readBlobFromStore(storeRoot, "ab"); err == nil {
		t.Fatal("过短摘要应当报错")
	}
}

func TestRestorePlainDirectoryEmptyRoot(t *testing.T) {
	result := RestorePlainDirectory(PlainRestoreOptions{})
	if len(result.Failed) != 1 || result.Failed[0].Error != "empty root" {
		t.Fatalf("空根应当失败：%+v", result)
	}
}

func TestPlainRestoreResultDict(t *testing.T) {
	result := PlainRestoreResult{
		Written: []string{"a"}, Added: []string{"b"}, Deleted: []string{"c"},
		PrunedDirs: []string{"d"}, SkippedRemoved: []string{"e"}, ProtectedRemoved: []string{"f"},
		Failed: []PlainRestoreFailure{{Path: "g", Error: "boom"}},
	}
	dict := result.Dict()
	for _, key := range []string{
		"written", "added", "deleted", "pruned_dirs",
		"skipped_removed", "protected_removed", "failed",
	} {
		if _, ok := dict[key]; !ok {
			t.Fatalf("缺字段 %s：%+v", key, dict)
		}
	}
	failed := dict["failed"].([]map[string]any)
	if len(failed) != 1 || failed[0]["path"] != "g" {
		t.Fatalf("failed 形状不对：%+v", failed)
	}
}
