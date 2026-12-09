package device

// fs_test.go 覆盖 device-fs.cjs 的核心安全函数（路径解析）与 11 个 op 的行为。
// 验收第 3 条的四项里，「路径逃逸拒绝」与「WS 替代方法的行为」主要落在这个文件。

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 越界访问矩阵：`..`、符号链接、UNC、盘符切换、相对路径、非目录根。
func TestResolveInsideRoot(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	insideFile := filepath.Join(root, "a", "b.txt")
	if err := os.MkdirAll(filepath.Dir(insideFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(insideFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := resolveInsideRoot(root, insideFile); got == "" {
		t.Fatal("根内部的文件必须放行")
	}
	if got := resolveInsideRoot(root, root); got == "" {
		t.Fatal("根本身必须放行（源实现同样如此）")
	}
	// 尚不存在的文件也放行，否则 write/mkdir 没法用。
	created := filepath.Join(root, "new", "file.txt")
	if got := resolveInsideRoot(root, created); got == "" {
		t.Fatal("根内部尚不存在的路径必须放行")
	}

	rejected := []struct {
		name   string
		root   string
		target string
	}{
		{"点跳出根", root, filepath.Join(root, "..", filepath.Base(outside), "secret.txt")},
		{"完全在根外", root, filepath.Join(outside, "secret.txt")},
		{"相对路径", root, "a/b.txt"},
		{"空目标", root, ""},
		{"目标是 UNC", root, `\\server\share\file.txt`},
		{"根是 UNC", `\\server\share`, insideFile},
		{"根为空", "", insideFile},
	}
	if hostWindows {
		rejected = append(rejected, struct {
			name   string
			root   string
			target string
		}{"盘符切换", `C:\proj`, `D:\proj\file.txt`})
	}
	for _, c := range rejected {
		if got := resolveInsideRoot(c.root, c.target); got != "" {
			t.Errorf("%s：应当拒绝，实际放行到 %q", c.name, got)
		}
	}

	// 符号链接逃逸：链接在根内、指向根外。
	link := filepath.Join(root, "escape.txt")
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), link); err == nil {
		if got := resolveInsideRoot(root, link); got != "" {
			t.Fatalf("符号链接逃逸必须拒绝，实际 %q", got)
		}
	} else {
		t.Logf("跳过符号链接用例：%v", err)
	}

	// 根是文件而不是目录：一律拒绝。
	fileRoot := filepath.Join(outside, "secret.txt")
	if got := resolveInsideRoot(fileRoot, fileRoot); got != "" {
		t.Fatalf("根是文件时必须拒绝，实际 %q", got)
	}
}

func TestCanonicalRootKey(t *testing.T) {
	dir := t.TempDir()
	first := canonicalRootKey(dir)
	second := canonicalRootKey(strings.ToUpper(dir))
	if first == "" {
		t.Fatal("根键不能为空")
	}
	if first != second {
		t.Fatalf("大小写变体的根键应当相同：%q vs %q", first, second)
	}
	if strings.Contains(first, `\`) {
		t.Fatalf("根键必须统一成 /：%q", first)
	}
	if canonicalRootKey("") != "" {
		t.Fatal("空输入必须返回空串")
	}
	// UNC 的前导双斜杠不能被 normalize 吃掉。
	if got := canonicalRootKey(`\\server\share`); !strings.HasPrefix(got, "//") {
		t.Fatalf("UNC 根键必须保留双斜杠：%q", got)
	}
}

// 11 个 op 的正常与失败路径。
func TestHandleDeviceOpOps(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "readme.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("未知 op", func(t *testing.T) {
		if _, err := handleDeviceOp(Op{Op: "format"}, opDeps{}); err == nil {
			t.Fatal("未知 op 必须报错")
		}
	})

	t.Run("canonicalize", func(t *testing.T) {
		got, err := handleDeviceOp(Op{Op: "canonicalize", Path: root}, opDeps{})
		if err != nil {
			t.Fatalf("canonicalize: %v", err)
		}
		if !got.Exists || !got.IsDir || got.RootKey == "" || got.CleanPath == "" {
			t.Fatalf("得到 %+v", got)
		}
		if _, err := handleDeviceOp(Op{Op: "canonicalize", Path: "relative"}, opDeps{}); err == nil {
			t.Fatal("相对路径必须报错")
		}
		if _, err := handleDeviceOp(Op{Op: "canonicalize", Path: `\\srv\share`}, opDeps{}); err == nil {
			t.Fatal("UNC 必须报错")
		}
		if got, err := handleDeviceOp(Op{Op: "canonicalize", Path: filepath.Join(root, "nope")}, opDeps{}); err != nil || got.Exists {
			t.Fatalf("不存在的路径应当 exists=false：%+v err=%v", got, err)
		}
	})

	t.Run("stat", func(t *testing.T) {
		got, err := handleDeviceOp(Op{Op: "stat", Root: root, Path: filepath.Join(root, "readme.txt")}, opDeps{})
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if got.Stat == nil || got.Stat.Size != 5 || got.Stat.Mode != "regular" || got.IsDir {
			t.Fatalf("得到 %+v / %+v", got, got.Stat)
		}
		if _, err := handleDeviceOp(Op{Op: "stat", Root: root, Path: root}, opDeps{}); err != nil {
			t.Fatalf("目录 stat 不该失败: %v", err)
		}
	})

	t.Run("list", func(t *testing.T) {
		got, err := handleDeviceOp(Op{Op: "list", Root: root, Path: root}, opDeps{})
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(got.Entries) != 2 {
			t.Fatalf("条目数=%d，期望 2：%+v", len(got.Entries), got.Entries)
		}
		for _, entry := range got.Entries {
			if entry.Size != 0 {
				t.Fatalf("list 的 size 恒为 0（与源实现一致）：%+v", entry)
			}
		}
		if got.Truncated {
			t.Fatal("两条不该被截断")
		}
	})

	t.Run("read", func(t *testing.T) {
		got, err := handleDeviceOp(Op{Op: "read", Root: root, Path: filepath.Join(root, "readme.txt")}, opDeps{})
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		decoded, err := base64.StdEncoding.DecodeString(got.DataB64)
		if err != nil || string(decoded) != "hello" {
			t.Fatalf("读到 %q err=%v", decoded, err)
		}
		if got.Truncated {
			t.Fatal("默认上限内不该截断")
		}
		// 上限 1 字节：必须截断且只回 1 字节。
		got, err = handleDeviceOp(Op{Op: "read", Root: root, Path: filepath.Join(root, "readme.txt"), MaxBytes: 1}, opDeps{})
		if err != nil {
			t.Fatalf("read(max=1): %v", err)
		}
		decoded, _ = base64.StdEncoding.DecodeString(got.DataB64)
		if len(decoded) != 1 || !got.Truncated {
			t.Fatalf("得到 %q truncated=%v", decoded, got.Truncated)
		}
		// offset 越过 EOF：回空。
		got, err = handleDeviceOp(Op{Op: "read", Root: root, Path: filepath.Join(root, "readme.txt"), Offset: 100}, opDeps{})
		if err != nil || got.DataB64 != "" {
			t.Fatalf("越过 EOF 应回空：%+v err=%v", got, err)
		}
	})

	t.Run("mkdir 幂等", func(t *testing.T) {
		target := filepath.Join(root, "made", "deep")
		if _, err := handleDeviceOp(Op{Op: "mkdir", Root: root, Path: target}, opDeps{}); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if _, err := handleDeviceOp(Op{Op: "mkdir", Root: root, Path: target}, opDeps{}); err != nil {
			t.Fatalf("重复 mkdir 必须幂等: %v", err)
		}
		if info, err := os.Stat(target); err != nil || !info.IsDir() {
			t.Fatalf("目录没建出来：%v", err)
		}
	})

	t.Run("write 与 hash 与冲突", func(t *testing.T) {
		target := filepath.Join(root, "out", "data.bin")
		payload := base64.StdEncoding.EncodeToString([]byte("payload"))
		got, err := handleDeviceOp(Op{Op: "write", Root: root, Path: target, DataB64: payload}, opDeps{})
		if err != nil {
			t.Fatalf("write: %v", err)
		}
		if got.Hash == "" {
			t.Fatal("write 必须回 hash")
		}
		// expected_hash 命中：允许覆盖。
		if _, err := handleDeviceOp(Op{Op: "write", Root: root, Path: target, DataB64: payload, ExpectedHash: got.Hash}, opDeps{}); err != nil {
			t.Fatalf("hash 命中时应当允许覆盖: %v", err)
		}
		// expected_hash 不匹配：冲突。
		if _, err := handleDeviceOp(Op{Op: "write", Root: root, Path: target, DataB64: payload, ExpectedHash: "deadbeef"}, opDeps{}); err == nil || err.Error() != "conflict" {
			t.Fatalf("hash 不匹配必须冲突，实际 %v", err)
		}
		// 目标不存在但给了 expected_hash：同样冲突（源实现的语义）。
		if _, err := handleDeviceOp(Op{Op: "write", Root: root, Path: filepath.Join(root, "fresh.bin"), DataB64: payload, ExpectedHash: "deadbeef"}, opDeps{}); err == nil || err.Error() != "conflict" {
			t.Fatalf("新文件带 expected_hash 必须冲突，实际 %v", err)
		}
		hash, err := handleDeviceOp(Op{Op: "hash", Root: root, Path: target}, opDeps{})
		if err != nil || hash.Hash != got.Hash {
			t.Fatalf("hash 不一致：%v / %q vs %q", err, hash.Hash, got.Hash)
		}
	})

	t.Run("rename", func(t *testing.T) {
		from := filepath.Join(root, "out", "data.bin")
		to := filepath.Join(root, "out", "moved.bin")
		if _, err := handleDeviceOp(Op{Op: "rename", Root: root, Path: from, To: to}, opDeps{}); err != nil {
			t.Fatalf("rename: %v", err)
		}
		if _, err := os.Stat(to); err != nil {
			t.Fatalf("目标不存在：%v", err)
		}
		outside := filepath.Join(t.TempDir(), "stolen.bin")
		if _, err := handleDeviceOp(Op{Op: "rename", Root: root, Path: to, To: outside}, opDeps{}); err == nil {
			t.Fatal("rename 越界必须拒绝")
		}
	})

	t.Run("remove 与冲突", func(t *testing.T) {
		target := filepath.Join(root, "out", "moved.bin")
		hash, err := handleDeviceOp(Op{Op: "hash", Root: root, Path: target}, opDeps{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := handleDeviceOp(Op{Op: "remove", Root: root, Path: target, ExpectedHash: "deadbeef"}, opDeps{}); err == nil || err.Error() != "conflict" {
			t.Fatalf("hash 不匹配必须冲突，实际 %v", err)
		}
		if _, err := handleDeviceOp(Op{Op: "remove", Root: root, Path: target, ExpectedHash: hash.Hash}, opDeps{}); err != nil {
			t.Fatalf("remove: %v", err)
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatal("文件应当已被删除")
		}
		// 不存在也算成功（源实现吞掉 ENOENT）。
		if _, err := handleDeviceOp(Op{Op: "remove", Root: root, Path: target}, opDeps{}); err != nil {
			t.Fatalf("删除不存在的文件应当成功: %v", err)
		}
	})

	t.Run("walk 跳过秘密与噪声目录", func(t *testing.T) {
		mirror := t.TempDir()
		files := map[string]string{
			"keep.md":              "x",
			"node_modules/skip.js": "x",
			".git/config":          "x",
			".ssh/id_rsa":          "x",
			".env":                 "x",
			"certs/server.pem":     "x",
			"id_ed25519":           "x",
			"nested/keep.txt":      "x",
		}
		for name, body := range files {
			full := filepath.Join(mirror, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		// 与源实现一致：walk 也要带 path（先过 ensureInside，再按 root 遍历）。
		got, err := handleDeviceOp(Op{Op: "walk", Root: mirror, Path: mirror}, opDeps{})
		if err != nil {
			t.Fatalf("walk: %v", err)
		}
		names := map[string]bool{}
		for _, entry := range got.Entries {
			names[entry.Name] = true
		}
		for _, want := range []string{"keep.md", "nested/keep.txt"} {
			if !names[want] {
				t.Errorf("缺少正常文件 %q：%v", want, got.Entries)
			}
		}
		for _, forbidden := range []string{"node_modules/skip.js", ".git/config", ".ssh/id_rsa", ".env", "certs/server.pem", "id_ed25519"} {
			if names[forbidden] {
				t.Errorf("不该外传 %q：%v", forbidden, got.Entries)
			}
		}
	})
}

func TestEnsureRootApproved(t *testing.T) {
	root := t.TempDir()
	granted := map[string]bool{}

	deny := opDeps{isRootGranted: func(string) bool { return false }}
	if _, err := handleDeviceOp(Op{Op: "stat", Root: root, Path: root}, deny); err == nil {
		t.Fatal("未授权的根必须拒绝")
	}

	approveOnce := opDeps{
		isRootGranted: func(candidate string) bool { return granted[compareKey(candidate)] },
		requestRootApproval: func(candidate, op, path string) bool {
			granted[compareKey(candidate)] = true
			return true
		},
	}
	if _, err := handleDeviceOp(Op{Op: "stat", Root: root, Path: root}, approveOnce); err != nil {
		t.Fatalf("批准后应当放行: %v", err)
	}

	// 批准了但白名单里仍然没有它：必须拒绝（源实现的第二个 check）。
	liar := opDeps{
		isRootGranted:       func(string) bool { return false },
		requestRootApproval: func(string, string, string) bool { return true },
	}
	if _, err := handleDeviceOp(Op{Op: "stat", Root: root, Path: root}, liar); err == nil {
		t.Fatal("批准后仍未授权必须拒绝")
	}

	// 没有钩子也不能放行。
	if _, err := handleDeviceOp(Op{Op: "stat", Root: root, Path: root}, opDeps{isRootGranted: deny.isRootGranted}); err == nil {
		t.Fatal("没有批准钩子时必须拒绝")
	}
}

func TestValidateDeviceGitArgs(t *testing.T) {
	allowed := [][]string{
		{"rev-parse", "--show-toplevel"},
		{"status", "--porcelain=v1", "-z"},
		{"symbolic-ref", "--short", "-q", "HEAD"},
		{"init", "-q"},
	}
	for _, args := range allowed {
		if _, err := validateDeviceGitArgs(args); err != nil {
			t.Errorf("应当放行 %v：%v", args, err)
		}
	}
	// 网关可能带前缀；带了也容忍，但前缀本身不执行。
	prefixed := append(append([]string{}, gitServerPrefix...), "status", "--porcelain=v1", "-z")
	if _, err := validateDeviceGitArgs(prefixed); err != nil {
		t.Errorf("带服务端前缀应当放行：%v", err)
	}

	rejected := [][]string{
		{},
		{"status"},
		{"status", "--short"},
		{"rev-parse", "--git-dir"},
		{"-c", "core.sshCommand=calc"},
		{"config", "credential.helper"},
		{"status", "--porcelain=v1", "-z", "with\x00nul"},
		{strings.Repeat("x", 2049)},
	}
	for _, args := range rejected {
		if _, err := validateDeviceGitArgs(args); err == nil {
			t.Errorf("应当拒绝 %v", args)
		}
	}
}

func TestDeviceGitConfigOverrides(t *testing.T) {
	listing := "filter.evil.clean\nsh\x00filter.evil.smudge\ncat\x00diff.x.textconv\nbat\x00alias.st\nstatus\x00pager.log\nless\x00"
	overrides, err := deviceGitConfigOverrides(listing)
	if err != nil {
		t.Fatalf("overrides: %v", err)
	}
	joined := strings.Join(overrides, " ")
	for _, want := range []string{
		"filter.evil.clean=", "filter.evil.smudge=", "filter.evil.process=",
		"filter.evil.required=false", "diff.x.textconv=", "diff.x.command=",
		"alias.st=", "pager.log=cat",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("缺少覆盖项 %q：%s", want, joined)
		}
	}
	if _, err := deviceGitConfigOverrides("novalue"); err == nil {
		t.Fatal("畸形条目必须报错")
	}
}

// runDeviceGit：探配置 → 覆盖 → 执行；探查失败则整条失败。
func TestRunDeviceGit(t *testing.T) {
	var recorded [][]string
	runner := func(_ string, args []string, _ time.Duration) gitResult {
		recorded = append(recorded, append([]string{}, args...))
		if len(recorded) == 1 {
			return gitResult{Code: 0, Stdout: "alias.st\nstatus\x00"}
		}
		return gitResult{Code: 0, Stdout: "ok"}
	}
	got := runDeviceGit(t.TempDir(), []string{"status", "--porcelain=v1", "-z"}, time.Second, runner)
	if got.Code != 0 || got.Stdout != "ok" {
		t.Fatalf("得到 %+v", got)
	}
	if len(recorded) != 2 {
		t.Fatalf("调用次数=%d，期望 2", len(recorded))
	}
	final := strings.Join(recorded[1], " ")
	for _, want := range []string{"--no-pager", "core.hooksPath=NUL", "alias.st=", "status --porcelain=v1 -z"} {
		if !strings.Contains(final, want) {
			t.Errorf("最终命令缺少 %q：%s", want, final)
		}
	}

	failing := func(string, []string, time.Duration) gitResult {
		return gitResult{Code: 1, Stderr: "boom"}
	}
	if got := runDeviceGit(t.TempDir(), []string{"status", "--porcelain=v1", "-z"}, time.Second, failing); got.Code != -1 ||
		!strings.Contains(got.Stderr, "git repository configuration probe failed: boom") {
		t.Fatalf("探查失败必须整条失败，得到 %+v", got)
	}
}

// 环境构造：只放行系统必需变量，git 的凭据/hook/协议全部关掉。
func TestDeviceGitEnvironment(t *testing.T) {
	t.Setenv("CHIRON_SECRET_TOKEN", "should-not-leak")
	env := strings.Join(deviceGitEnvironment(t.TempDir()), "\x00")
	if !strings.Contains(env, "GIT_CONFIG_NOSYSTEM=1") || !strings.Contains(env, "GIT_TERMINAL_PROMPT=0") ||
		!strings.Contains(env, "GIT_ALLOW_PROTOCOL=") || !strings.Contains(env, "GIT_CEILING_DIRECTORIES=") {
		t.Fatalf("环境不完整：%s", env)
	}
	if strings.Contains(env, "CHIRON_SECRET_TOKEN") {
		t.Fatal("无关环境变量不得进 git 子进程")
	}
}
