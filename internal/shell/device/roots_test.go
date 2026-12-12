package device

// roots_test.go 覆盖 approved-roots.cjs 的两块判定：路径规范化与白名单存储。
// 验收第 3 条要求「越界访问必须拒绝」，这里把每条拒绝路径都钉成断言。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 规范化：verbatim 前缀、分隔符、尾斜杠、大小写。
func TestCompareKeyNormalizes(t *testing.T) {
	cases := []struct {
		left, right string
		same        bool
	}{
		{`C:\proj\a`, `C:/PROJ/A/`, true},
		{`\\?\C:\proj`, `C:\proj`, true},
		{`\\?\UNC\srv\share`, `\\srv\share`, true},
		{`C:\proj`, `C:\proj2`, false},
		{``, `C:\proj`, false},
	}
	for _, c := range cases {
		got := compareKey(c.left)
		want := compareKey(c.right)
		if (got == want) != c.same {
			t.Errorf("compareKey(%q)=%q vs compareKey(%q)=%q，期望 same=%v",
				c.left, got, c.right, want, c.same)
		}
	}
}

func TestStripWindowsVerbatim(t *testing.T) {
	cases := [][2]string{
		{`\\?\C:\x`, `C:\x`},
		{`\\.\C:\x`, `C:\x`},
		{`\\?\UNC\srv\share`, `\\srv\share`},
		{`C:\x`, `C:\x`},
	}
	for _, c := range cases {
		if got := stripWindowsVerbatim(c[0]); got != c[1] {
			t.Errorf("stripWindowsVerbatim(%q)=%q，期望 %q", c[0], got, c[1])
		}
	}
}

// isWithin：根本身算在内，前缀陷阱（proj vs proj2）必须分开。
func TestIsWithin(t *testing.T) {
	cases := []struct {
		root, target string
		want         bool
	}{
		{`C:\proj`, `C:\proj`, true},
		{`C:\proj`, `C:\proj\a\b.txt`, true},
		{`C:\proj`, `C:\proj2\a`, false},
		{`C:\proj`, `C:\other`, false},
		{``, `C:\proj`, false},
		{`C:\proj`, ``, false},
	}
	for _, c := range cases {
		if got := isWithin(c.root, c.target); got != c.want {
			t.Errorf("isWithin(%q,%q)=%v，期望 %v", c.root, c.target, got, c.want)
		}
	}
}

// canonicalizeDir：大小写与 8.3 短名在 Windows 上必须折叠成同一个真实路径。
func TestCanonicalizeDir(t *testing.T) {
	dir := t.TempDir()
	if got := canonicalizeDir("  " + dir + "  "); compareKey(got) != compareKey(canonicalizeDir(dir)) {
		t.Fatalf("canonicalizeDir 去空白失败：%q vs %q", got, dir)
	}
	// 不存在的路径退回 Abs（与 path.resolve 等价），但仍然是绝对路径。
	missing := filepath.Join(dir, "nope", "deeper")
	got := canonicalizeDir(missing)
	if !filepath.IsAbs(got) {
		t.Fatalf("不存在的路径应退回绝对路径，得到 %q", got)
	}
	if canonicalizeDir("") != "" {
		t.Fatal("空输入必须返回空串")
	}

	if !hostWindows {
		return
	}
	// 大小写：Windows 上必须折叠到磁盘上的真实大小写。
	upper := strings.ToUpper(dir)
	if resolved := realpathStrict(upper); resolved != "" {
		if compareKey(canonicalizeDir(upper)) != compareKey(canonicalizeDir(dir)) {
			t.Fatalf("大小写未折叠：%q vs %q", canonicalizeDir(upper), dir)
		}
	}
	// 8.3 短名：C:\PROGRA~1 必须解析成 C:\Program Files。
	if _, err := os.Stat(`C:\PROGRA~1`); err == nil {
		got := canonicalizeDir(`C:\PROGRA~1`)
		if strings.Contains(strings.ToLower(got), "~1") {
			t.Fatalf("8.3 短名没有被展开：%q", got)
		}
	}
}

// screenRootCandidate 的每一条拒绝理由。
func TestScreenRootCandidateRejects(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		input  string
		reason string
	}{
		{"空", "   ", "empty-root"},
		{"UNC", `\\server\share`, "unc-root"},
		{"正斜杠 UNC", `//server/share`, "unc-root"},
		{"相对路径", "relative/dir", "root-not-absolute"},
		{"不存在", filepath.Join(dir, "nope"), "root-missing"},
		{"不是目录", file, "root-not-dir"},
	}
	if hostWindows {
		cases = append(cases, struct {
			name   string
			input  string
			reason string
		}{"盘根", `C:\`, "root-too-broad"})
	}
	for _, c := range cases {
		got := screenRootCandidate(c.input)
		if got.OK {
			t.Errorf("%s：应当被拒，实际通过（root=%q）", c.name, got.Root)
			continue
		}
		if got.Reason != c.reason {
			t.Errorf("%s：reason=%q，期望 %q", c.name, got.Reason, c.reason)
		}
		if got.Message == "" {
			t.Errorf("%s：拒绝必须带可展示的 message", c.name)
		}
	}

	ok := screenRootCandidate(dir)
	if !ok.OK || compareKey(ok.Root) != compareKey(canonicalizeDir(dir)) {
		t.Fatalf("合法目录应当通过：%+v", ok)
	}
}

// 存储：grant/list/revoke 往返 + 落盘格式 + 去重。
func TestRootStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store := newRootStore(dir, nil)

	if got := store.list(); len(got) != 0 {
		t.Fatalf("初始列表应为空，实际 %v", got)
	}
	root := t.TempDir()
	granted, err := store.grant(root)
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	if compareKey(granted) != compareKey(canonicalizeDir(root)) {
		t.Fatalf("grant 返回 %q，期望 %q", granted, root)
	}
	// 重复授权不新增条目。
	if _, err := store.grant(root); err != nil {
		t.Fatalf("重复 grant: %v", err)
	}
	if list := store.list(); len(list) != 1 {
		t.Fatalf("重复授权后条目数=%d，期望 1（%v）", len(list), list)
	}

	raw, err := os.ReadFile(filepath.Join(dir, approvedRootsFileName))
	if err != nil {
		t.Fatalf("读落盘文件: %v", err)
	}
	var payload approvedRootsPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("落盘 JSON 解析失败: %v", err)
	}
	if payload.Version != 1 || len(payload.Roots) != 1 {
		t.Fatalf("落盘形状不对：version=%d roots=%d", payload.Version, len(payload.Roots))
	}
	if payload.Roots[0].AddedAt == 0 {
		t.Fatal("addedAt 必须落盘")
	}

	// 重新加载（模拟重启）：授权仍在。
	reopened := newRootStore(dir, nil)
	if list := reopened.list(); len(list) != 1 {
		t.Fatalf("重启后列表=%v，期望 1 条", list)
	}

	if !store.revoke(root) {
		t.Fatal("revoke 命中时应当返回 true")
	}
	if store.revoke(root) {
		t.Fatal("revoke 未命中时应当返回 false")
	}
	if list := store.list(); len(list) != 0 {
		t.Fatalf("撤销后列表应为空，实际 %v", list)
	}
}

// 白名单：covers / rootFor 的命中与不命中，以及前缀陷阱。
func TestRootStoreCovers(t *testing.T) {
	dir := t.TempDir()
	store := newRootStore(dir, nil)
	root := t.TempDir()
	if _, err := store.grant(root); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "sub", "file.txt")
	if !store.covers(root) {
		t.Fatal("根本身必须算命中")
	}
	if !store.covers(inside) {
		t.Fatalf("根内部的路径必须命中：%s", inside)
	}
	sibling := root + "2"
	if store.covers(sibling) {
		t.Fatalf("前缀相同的兄弟路径不能命中：%s", sibling)
	}
	if store.rootFor(inside) == "" {
		t.Fatal("rootFor 应当返回命中的根")
	}
	if store.rootFor(filepath.Join(t.TempDir(), "x")) != "" {
		t.Fatal("未登记的路径 rootFor 必须返回空")
	}
	if store.covers("") {
		t.Fatal("空目标必须拒绝")
	}
}

// load 阶段的复核：手工写进文件的盘根与相对路径不能被当成白名单（源实现没有这一道）。
func TestRootStoreRejectsHandEditedEntries(t *testing.T) {
	dir := t.TempDir()
	root := t.TempDir()
	payload := approvedRootsPayload{Version: 1, Roots: []approvedRootEntry{
		{Root: root, AddedAt: 1},
		{Root: "relative/path", AddedAt: 2},
		{Root: `\\server\share`, AddedAt: 3},
	}}
	if hostWindows {
		payload.Roots = append(payload.Roots, approvedRootEntry{Root: `C:\`, AddedAt: 4})
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, approvedRootsFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	store := newRootStore(dir, nil)
	list := store.list()
	if len(list) != 1 || compareKey(list[0]) != compareKey(canonicalizeDir(root)) {
		t.Fatalf("只应保留合法条目，实际 %v", list)
	}
	if hostWindows && store.covers(`C:\Windows\System32`) {
		t.Fatal("手工写入的盘根不能被当成白名单")
	}
}

// 条目上限与落盘失败都必须报错，而不是「内存里记上就算成功」（源实现的缺陷）。
func TestRootStoreLimitsAndPersistFailure(t *testing.T) {
	dir := t.TempDir()
	store := newRootStore(dir, nil)
	for i := 0; i < maxApprovedRoots; i++ {
		child := filepath.Join(t.TempDir(), "r")
		if err := os.MkdirAll(child, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := store.grant(child); err != nil {
			t.Fatalf("第 %d 条授权失败: %v", i, err)
		}
	}
	extra := t.TempDir()
	if _, err := store.grant(extra); err == nil {
		t.Fatal("超过上限后必须报错")
	} else if screenErr, ok := err.(*rootScreenError); !ok || screenErr.Reason != "too-many-roots" {
		t.Fatalf("超限的 reason 应当是 too-many-roots，实际 %v", err)
	}

	// 落盘失败：把 store 目录指向一个普通文件下面，MkdirAll 必然失败。
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := newRootStore(filepath.Join(file, "child"), nil)
	if _, err := broken.grant(t.TempDir()); err == nil {
		t.Fatal("落盘失败时 grant 必须返回错误")
	} else if screenErr, ok := err.(*rootScreenError); !ok || screenErr.Reason != "persist-failed" {
		t.Fatalf("落盘失败的 reason 应当是 persist-failed，实际 %v", err)
	}
	if len(broken.list()) != 0 {
		t.Fatal("落盘失败必须回滚内存，不能留下假授权")
	}
}

// **不存在的路径也要解析已存在的前缀**。
//
// 一个不存在的 `base/link/newdir` 里 `link` 是指向根外的
// 符号链接时，纯字符串的 Abs 会让 isWithin 判为「在根内」，
// 而后续按这个路径创建目录会落到根外。
func TestCanonicalizeDirResolvesExistingPrefix(t *testing.T) {
	parent := t.TempDir()
	inside := filepath.Join(parent, "inside")
	outside := filepath.Join(parent, "outside")
	for _, dir := range []string{inside, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	link := filepath.Join(inside, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip("此平台不支持符号链接")
	}

	// **终点不存在**，但它的祖先 `escape` 是符号链接
	target := filepath.Join(link, "newdir")
	if _, err := os.Stat(target); err == nil {
		t.Fatal("应是不存在的路径")
	}

	got := canonicalizeDir(target)

	// **应解析成根外的路径**
	want := filepath.Join(outside, "newdir")
	if !strings.EqualFold(filepath.Clean(got), filepath.Clean(canonicalizeDir(want))) {
		t.Fatalf("应解析到根外：%q，期望 %q", got, want)
	}

	// **对照：它不在 inside 内**
	if isWithin(canonicalizeDir(inside), got) {
		t.Fatal("不应判为在 inside 内")
	}
}
