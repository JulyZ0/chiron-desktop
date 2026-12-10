package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseKind(t *testing.T) {
	for _, value := range []string{"python", "Python", " NODE ", "jdk", "uv"} {
		if _, err := ParseKind(value); err != nil {
			t.Fatalf("%q 应当合法：%v", value, err)
		}
	}
	if _, err := ParseKind("ruby"); err == nil {
		t.Fatal("未知种类应当报错")
	}
}

func TestSpecValidate(t *testing.T) {
	good := Spec{
		Kind: KindPython, Version: "3.12.9", Platform: "windows-x86_64",
		URL:    "https://example.test/py.zip",
		SHA256: "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
		Root:   "cpython-3.12.9-windows-x86_64-none", Entry: "python.exe",
		PathDirs: []string{"."},
	}
	if err := good.Validate(); err != nil {
		t.Fatalf("合法 spec 不该报错：%v", err)
	}

	cases := map[string]func(Spec) Spec{
		"空版本":         func(s Spec) Spec { s.Version = " "; return s },
		"空 URL":       func(s Spec) Spec { s.URL = ""; return s },
		"非 http":      func(s Spec) Spec { s.URL = "ftp://x/y.zip"; return s },
		"sha 长度错":     func(s Spec) Spec { s.SHA256 = "abc"; return s },
		"entry 空":     func(s Spec) Spec { s.Entry = ""; return s },
		"entry 绝对路径":  func(s Spec) Spec { s.Entry = "C:/Windows/system32/cmd.exe"; return s },
		"entry 上跳":    func(s Spec) Spec { s.Entry = "../../evil.exe"; return s },
		"root 上跳":     func(s Spec) Spec { s.Root = "../x"; return s },
		"pathDirs 上跳": func(s Spec) Spec { s.PathDirs = []string{"../bin"}; return s },
	}
	for name, mutate := range cases {
		if err := mutate(good).Validate(); err == nil {
			t.Fatalf("%s：应当报错", name)
		}
	}
}

func TestSpecEntryPath(t *testing.T) {
	// 新语义：Root + Entry
	if got := (Spec{Root: "cpython-3.12", Entry: "python.exe"}).EntryPath(); got != filepath.FromSlash("cpython-3.12/python.exe") {
		t.Fatalf("Root+Entry 拼接不对：%q", got)
	}
	// Root 为空：Entry 就是相对路径
	if got := (Spec{Entry: "bin/java.exe"}).EntryPath(); got != filepath.FromSlash("bin/java.exe") {
		t.Fatalf("仅 Entry 不对：%q", got)
	}
	// 两侧带斜杠也要归一化
	if got := (Spec{Root: "/root/", Entry: "/python.exe"}).EntryPath(); got != filepath.FromSlash("root/python.exe") {
		t.Fatalf("斜杠归一化不对：%q", got)
	}
}

func TestSpecPathDirsFromRoot(t *testing.T) {
	target := filepath.Join("C:", "runtimes", "jdk", "21.0.5_11")
	spec := Spec{Root: "jdk-21", PathDirs: []string{"bin", ".", "lib"}}
	dirs := spec.PathDirsFromRoot(target)
	want := []string{
		filepath.Join(target, "jdk-21", "bin"),
		filepath.Join(target, "jdk-21"),
		filepath.Join(target, "jdk-21", "lib"),
	}
	if len(dirs) != len(want) {
		t.Fatalf("数量不对：%v", dirs)
	}
	for index := range want {
		if dirs[index] != want[index] {
			t.Fatalf("第 %d 项：%q ≠ %q", index, dirs[index], want[index])
		}
	}
	// PathDirs 为空 → 至少给出运行时根
	if got := (Spec{Root: "x"}).PathDirsFromRoot(target); len(got) != 1 {
		t.Fatalf("默认应当给出根目录：%v", got)
	}
}

func TestSplitLegacyEntry(t *testing.T) {
	cases := []struct{ entry, root, name string }{
		{"cpython-3.14.4-windows-x86_64-none/python.exe", "cpython-3.14.4-windows-x86_64-none", "python.exe"},
		{"bin/java.exe", "bin", "java.exe"},
		{"python.exe", "", "python.exe"},
		{"/x/python.exe", "x", "python.exe"},
	}
	for _, tc := range cases {
		root, name := SplitLegacyEntry(tc.entry)
		if root != tc.root || name != tc.name {
			t.Fatalf("%q → (%q, %q)，期望 (%q, %q)", tc.entry, root, name, tc.root, tc.name)
		}
	}
}

func TestParseManifest(t *testing.T) {
	raw := []byte(`{
      "schema": 1,
      "generated_at": "2026-12-10T00:00:00Z",
      "base_url": "https://example.test/runtimes",
      "runtimes": [
        {"kind":"python","version":"3.12.9","platform":"windows-x86_64",
         "url":"https://example.test/python.zip",
         "sha256":"abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
         "root":"cpython-3.12.9","entry":"python.exe","path_dirs":["."]},
        {"kind":"node","version":"22.11.0","platform":"windows-x86_64",
         "url":"https://example.test/node.zip",
         "sha256":"abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
         "entry":"node.exe"}
      ]}`)
	manifest, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("不该失败：%v", err)
	}
	if len(manifest.Runtimes) != 2 {
		t.Fatalf("应当解析出 2 项：%d", len(manifest.Runtimes))
	}
	if spec, ok := manifest.Lookup(KindPython, "3.12.9", "windows-x86_64"); !ok || spec.Root == "" {
		t.Fatalf("应当能查到 python：%+v %v", spec, ok)
	}
	if _, ok := manifest.Lookup(KindJDK, "21", ""); ok {
		t.Fatal("不存在的 kind 不该查到")
	}
	if got := manifest.Versions(KindNode); len(got) != 1 || got[0] != "22.11.0" {
		t.Fatalf("版本列表不对：%v", got)
	}
}

func TestParseManifestRejectsBadSchema(t *testing.T) {
	if _, err := ParseManifest([]byte(`{"schema":9,"runtimes":[]}`)); err == nil {
		t.Fatal("schema 不符应当报错")
	}
	if _, err := ParseManifest([]byte(`{"schema":1,"runtimes":[]}`)); err == nil {
		t.Fatal("空 runtimes 应当报错")
	}
	if _, err := ParseManifest([]byte(`not json`)); err == nil {
		t.Fatal("非法 JSON 应当报错")
	}
	// 单项校验失败要指出是第几项
	raw := []byte(`{"schema":1,"runtimes":[{"kind":"python","version":"","url":"https://x","sha256":"short","entry":""}]}`)
	if _, err := ParseManifest(raw); err == nil {
		t.Fatal("单项校验失败应当报错")
	}
}

func TestSanitizeVersionForPath(t *testing.T) {
	// JDK 的版本里有 `+`，不能直接当目录名
	if got := SanitizeComponent("21.0.5+11"); got != "21.0.5_11" {
		t.Fatalf("+ 应当转成 _：%q", got)
	}
	if got := SanitizeComponent("3.12.9"); got != "3.12.9" {
		t.Fatalf("普通版本不该变：%q", got)
	}
	layout := NewLayout(filepath.Join("C:", "data"))
	if got := layout.Dir(KindJDK, "21.0.5+11"); got != filepath.Join("C:", "data", "runtimes", "jdk", "21.0.5_11") {
		t.Fatalf("目录不对：%q", got)
	}
}

func TestThrottledProgress(t *testing.T) {
	var lines []string
	report := ThrottledProgress(func(line string) { lines = append(lines, line) })
	for received := int64(0); received <= 1000; received += 10 {
		report(received, 1000)
	}
	// 10% 一档 → 1..10 共 10 行（0% 不报）
	if len(lines) != 10 {
		t.Fatalf("应当 10 行，实际 %d：%v", len(lines), lines)
	}
	// total 未知时不刷屏
	empty := ThrottledProgress(func(string) { t.Fatal("total<=0 不该回调") })
	empty(100, 0)
}

func TestExtractZipRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "evil.zip")
	writeZip(t, archive, map[string]string{
		"../outside.txt": "boom",
	})
	if err := ExtractZip(archive, filepath.Join(dir, "out")); err == nil {
		t.Fatal("上跳路径应当被拒绝")
	}

	abs := filepath.Join(dir, "abs.zip")
	writeZip(t, abs, map[string]string{
		"C:/Windows/Temp/evil.txt": "boom",
	})
	if err := ExtractZip(abs, filepath.Join(dir, "out2")); err == nil {
		t.Fatal("绝对路径应当被拒绝")
	}
}

func TestExtractZipRejectsSiblingPrefixEscape(t *testing.T) {
	// 这条专门钉住"用 strings.HasPrefix 判断"的经典漏洞：
	// 目标是 out，条目想写 out-copy/... —— 字符串前缀会认为"在里面"。
	dir := t.TempDir()
	archive := filepath.Join(dir, "sibling.zip")
	writeZip(t, archive, map[string]string{
		"../out-copy/evil.txt": "boom",
	})
	if err := ExtractZip(archive, filepath.Join(dir, "out")); err == nil {
		t.Fatal("兄弟目录逃逸应当被拒绝")
	}
}

func TestExtractZipHappyPath(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "ok.zip")
	writeZip(t, archive, map[string]string{
		"root/python.exe":      "MZ",
		"root/Lib/os.py":       "print(1)",
		"root/Scripts/pip.exe": "MZ",
	})
	out := filepath.Join(dir, "out")
	if err := ExtractZip(archive, out); err != nil {
		t.Fatalf("解包失败：%v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "root", "python.exe")); err != nil {
		t.Fatalf("入口没解出来：%v", err)
	}
}
