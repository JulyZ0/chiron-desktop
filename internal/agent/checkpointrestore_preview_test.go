package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// PreviewPlainRestore 是 diff 预览的底座：分类必须与 RestorePlainDirectory
// 一致，但**一个字节都不能动**。
func TestPreviewPlainRestoreClassifiesWithoutWriting(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	write("keep.txt", "same")
	write("edit.txt", "changed on disk")
	write("gone.txt", "not in snapshot")
	write(".env", "secret")

	current, _ := plainManifest(root, nil)
	if current["keep.txt"] == "" {
		t.Fatal("plainManifest did not hash keep.txt")
	}

	manifest := map[string]string{
		"keep.txt": current["keep.txt"],     // 一致 → 不动
		"edit.txt": strings.Repeat("0", 64), // 存在但不同 → restored
		"new.txt":  strings.Repeat("1", 64), // 缺失 → added
		"deep/a/b": strings.Repeat("2", 64), // 缺失（需建目录）→ added
	}

	preview := PreviewPlainRestore(PlainRestoreOptions{
		Root:           root,
		Manifest:       manifest,
		StoreRoot:      filepath.Join(root, "store"),
		ProtectedGlobs: []string{".env"},
	})

	if len(preview.Failed) != 0 {
		t.Fatalf("preview failed: %+v", preview.Failed)
	}
	if !equalStrings(preview.Written, []string{"edit.txt"}) {
		t.Fatalf("written = %v, want [edit.txt]", preview.Written)
	}
	if !equalStrings(preview.Added, []string{"deep/a/b", "new.txt"}) {
		t.Fatalf("added = %v, want [deep/a/b new.txt]", preview.Added)
	}
	if !equalStrings(preview.Deleted, []string{"gone.txt"}) {
		t.Fatalf("deleted = %v, want [gone.txt]", preview.Deleted)
	}
	if !equalStrings(preview.ProtectedRemoved, []string{".env"}) {
		t.Fatalf("protected_removed = %v, want [.env]", preview.ProtectedRemoved)
	}

	// 磁盘必须原样：预览不写、不删、不建目录。
	if data, err := os.ReadFile(filepath.Join(root, "gone.txt")); err != nil || string(data) != "not in snapshot" {
		t.Fatalf("gone.txt changed: %q %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "edit.txt")); err != nil || string(data) != "changed on disk" {
		t.Fatalf("edit.txt changed: %q %v", data, err)
	}
	for _, rel := range []string{"new.txt", "deep/a/b"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Fatalf("%s must not exist after preview (err=%v)", rel, err)
		}
	}
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
