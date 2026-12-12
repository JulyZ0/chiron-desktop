package device

// openguard_test.go 覆盖 open-path-guard.cjs 的判定链：分类、白名单、声明根与二次确认。

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExtensionOf(t *testing.T) {
	cases := [][2]string{
		{`C:\a\b.TXT`, "txt"},
		{`/a/b.tar.gz`, "gz"},
		{`C:\a\.env`, ""},
		{`C:\a\foo.`, ""},
		{`C:\a\noext`, ""},
	}
	for _, c := range cases {
		if got := extensionOf(c[0]); got != c[1] {
			t.Errorf("extensionOf(%q)=%q，期望 %q", c[0], got, c[1])
		}
	}
}

func TestClassifyTarget(t *testing.T) {
	cases := []struct {
		target string
		isDir  bool
		mode   os.FileMode
		want   string
	}{
		{`C:\a`, true, os.ModeDir, "dir"},
		{`C:\a\run.exe`, false, 0o644, "executable"},
		{`C:\a\page.HTML`, false, 0o644, "executable"},
		{`C:\a\doc.pdf`, false, 0o644, "document"},
		{`C:\a\blob.bin`, false, 0o644, "unknown"},
		{`C:\a\other`, false, 0o644, "unknown"},
	}
	for _, c := range cases {
		if got := classifyTarget(c.target, c.isDir, c.mode); got != c.want {
			t.Errorf("classifyTarget(%q,dir=%v)=%q，期望 %q", c.target, c.isDir, got, c.want)
		}
	}
}

// 判定链的每条拒绝理由与两条放行路径。
func TestAuthorizeOpenPath(t *testing.T) {
	root := t.TempDir()
	insideDoc := filepath.Join(root, "note.txt")
	insideExe := filepath.Join(root, "run.exe")
	insideDir := filepath.Join(root, "sub")
	outside := filepath.Join(t.TempDir(), "secret.txt")
	for _, file := range []string{insideDoc, insideExe, outside} {
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(insideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	approved := []string{root}

	neverRoot := func(ConfirmRootRequest) bool { return false }
	alwaysRoot := func(ConfirmRootRequest) bool { return true }

	t.Run("空路径", func(t *testing.T) {
		got := authorizeOpenPath(OpenPathRequest{Target: "  "}, approved, os.Stat, alwaysRoot, nil)
		if got.OK || got.Reason != "empty-path" {
			t.Fatalf("得到 %+v", got)
		}
	})
	t.Run("UNC", func(t *testing.T) {
		got := authorizeOpenPath(OpenPathRequest{Target: `\\srv\share\x.txt`}, approved, os.Stat, alwaysRoot, nil)
		if got.OK || got.Reason != "unc-path" {
			t.Fatalf("得到 %+v", got)
		}
	})
	t.Run("相对路径", func(t *testing.T) {
		got := authorizeOpenPath(OpenPathRequest{Target: "x.txt"}, approved, os.Stat, alwaysRoot, nil)
		if got.OK || got.Reason != "not-absolute" {
			t.Fatalf("得到 %+v", got)
		}
	})
	t.Run("盘符相对", func(t *testing.T) {
		if !hostWindows {
			t.Skip("仅 Windows 有盘符相对路径")
		}
		got := authorizeOpenPath(OpenPathRequest{Target: `C:`}, approved, os.Stat, alwaysRoot, nil)
		if got.OK || got.Reason != "not-absolute" {
			t.Fatalf("得到 %+v", got)
		}
	})
	t.Run("不存在", func(t *testing.T) {
		got := authorizeOpenPath(OpenPathRequest{Target: filepath.Join(root, "nope.txt")}, approved, os.Stat, alwaysRoot, nil)
		if got.OK || got.Reason != "missing" {
			t.Fatalf("得到 %+v", got)
		}
	})
	t.Run("白名单外且未声明根", func(t *testing.T) {
		got := authorizeOpenPath(OpenPathRequest{Target: outside}, approved, os.Stat, alwaysRoot, nil)
		if got.OK || got.Reason != "outside-approved-root" {
			t.Fatalf("得到 %+v", got)
		}
		if got.Kind != "blocked" {
			t.Fatalf("被拦的 kind 应当是 blocked，得到 %q", got.Kind)
		}
	})
	t.Run("白名单外且声明根被拒", func(t *testing.T) {
		declared := filepath.Dir(outside)
		got := authorizeOpenPath(OpenPathRequest{Target: outside, Root: declared}, approved, os.Stat, neverRoot, nil)
		if got.OK || got.Reason != "root-not-approved" {
			t.Fatalf("得到 %+v", got)
		}
	})
	t.Run("白名单外但用户批准声明根", func(t *testing.T) {
		declared := filepath.Dir(outside)
		got := authorizeOpenPath(OpenPathRequest{Target: outside, Root: declared}, approved, os.Stat, alwaysRoot, nil)
		if !got.OK || got.Action != "open" {
			t.Fatalf("得到 %+v", got)
		}
		if compareKey(got.ApprovedRoot) != compareKey(canonicalizeDir(declared)) {
			t.Fatalf("approvedRoot=%q，期望 %q", got.ApprovedRoot, declared)
		}
	})
	t.Run("声明根过宽", func(t *testing.T) {
		if !hostWindows {
			t.Skip("盘根只在 Windows 上有意义")
		}
		target := filepath.Join(`C:\Windows`, "win.ini")
		got := authorizeOpenPath(OpenPathRequest{Target: target, Root: `C:\`}, approved, os.Stat, alwaysRoot, nil)
		if got.OK || got.Reason != "outside-approved-root" {
			t.Fatalf("盘根不能作为声明根放行，得到 %+v", got)
		}
	})
	t.Run("白名单内文档直通", func(t *testing.T) {
		got := authorizeOpenPath(OpenPathRequest{Target: insideDoc}, approved, os.Stat, alwaysRoot, nil)
		if !got.OK || got.Action != "open" || got.Kind != "document" {
			t.Fatalf("得到 %+v", got)
		}
	})
	t.Run("白名单内目录直通", func(t *testing.T) {
		got := authorizeOpenPath(OpenPathRequest{Target: insideDir}, approved, os.Stat, alwaysRoot, nil)
		if !got.OK || got.Action != "open" || got.Kind != "dir" {
			t.Fatalf("得到 %+v", got)
		}
	})
	t.Run("可执行且没有确认钩子", func(t *testing.T) {
		got := authorizeOpenPath(OpenPathRequest{Target: insideExe}, approved, os.Stat, alwaysRoot, nil)
		if got.OK || got.Reason != "executable-needs-confirmation" {
			t.Fatalf("没有确认钩子时必须拒绝，得到 %+v", got)
		}
	})
	t.Run("可执行且用户拒绝", func(t *testing.T) {
		got := authorizeOpenPath(OpenPathRequest{Target: insideExe}, approved, os.Stat, alwaysRoot,
			func(ExecutablePrompt) bool { return false })
		if got.OK || got.Reason != "executable-needs-confirmation" {
			t.Fatalf("得到 %+v", got)
		}
	})
	t.Run("可执行且用户确认", func(t *testing.T) {
		got := authorizeOpenPath(OpenPathRequest{Target: insideExe}, approved, os.Stat, alwaysRoot,
			func(prompt ExecutablePrompt) bool {
				if prompt.Ext != "exe" {
					t.Errorf("确认提示里的 ext=%q，期望 exe", prompt.Ext)
				}
				return true
			})
		if !got.OK || got.Action != "open" || got.Kind != "executable" {
			t.Fatalf("得到 %+v", got)
		}
	})
	t.Run("reveal 直通", func(t *testing.T) {
		got := authorizeOpenPath(OpenPathRequest{Target: insideExe, Reveal: true}, approved, os.Stat, alwaysRoot, nil)
		if !got.OK || got.Action != "reveal" {
			t.Fatalf("得到 %+v", got)
		}
	})
	t.Run("符号链接逃逸", func(t *testing.T) {
		link := filepath.Join(root, "escape")
		if err := os.Symlink(outside, link); err != nil {
			t.Skipf("当前环境不允许建符号链接：%v", err)
		}
		got := authorizeOpenPath(OpenPathRequest{Target: link}, approved, os.Stat, alwaysRoot, nil)
		if got.OK {
			t.Fatalf("指向根外的符号链接必须被拒，得到 %+v", got)
		}
	})
}
