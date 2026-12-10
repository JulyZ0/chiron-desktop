package runtime

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSanitizeComponent(t *testing.T) {
	cases := map[string]string{
		"abc-123_x.y":   "abc-123_x.y",
		"":              "",
		"  spaced  ":    "spaced",
		"a b/c\\d":      "a_b_c_d",
		"工作区":           "___",
		"21.0.5+11":     "21.0.5_11",
		"trailing.dot.": "trailing.dot.",
	}
	for input, want := range cases {
		if got := SanitizeComponent(input); got != want {
			t.Fatalf("%q → %q，期望 %q", input, got, want)
		}
	}
}

func TestSanitizeComponentTruncatesWithDigest(t *testing.T) {
	long := strings.Repeat("a", MaxComponentChars+40)
	got := SanitizeComponent(long)
	if len(got) > MaxComponentChars {
		t.Fatalf("超长应当被截断：%d 位", len(got))
	}
	// 两个"前缀相同但尾部不同"的长串必须得到不同结果（否则撞目录）
	other := strings.Repeat("a", MaxComponentChars+40) + "b"
	if got == SanitizeComponent(other) {
		t.Fatal("截断后应当用摘要区分")
	}
}

func TestProfileKeyIsStableAndCaseInsensitive(t *testing.T) {
	first := ProfileKey(`C:\Projects\Demo`)
	second := ProfileKey(`c:\projects\demo`)
	if first != second {
		t.Fatalf("Windows 路径应当大小写不敏感：%q ≠ %q", first, second)
	}
	if first == ProfileKey(`C:\Projects\Other`) {
		t.Fatal("不同路径应当得到不同键")
	}
	if len(ProfileKey("")) != len(DefaultProfileKey) {
		t.Fatal("空作用域应当回落到默认键")
	}
}

func TestEnvDirLayout(t *testing.T) {
	layout := NewLayout(filepath.Join("C:", "userdata", "local"))
	got := layout.EnvDir(KindPython, "ws-1", "abc123")
	want := filepath.Join("C:", "userdata", "local", "envs", "python", "ws-1", "abc123")
	if got != want {
		t.Fatalf("env 目录不对：%q ≠ %q", got, want)
	}
	// 空值回落
	fallback := layout.EnvDir(KindNode, "", "")
	if !strings.HasSuffix(fallback, filepath.Join("envs", "node", GlobalScopeID, DefaultProfileKey)) {
		t.Fatalf("空作用域应当回落到全局默认：%q", fallback)
	}
}

func TestDisjointEnforcesL1(t *testing.T) {
	base := t.TempDir()
	runtimes := filepath.Join(base, "local", "runtimes")
	shadow := filepath.Join(base, "shadow", "ws")
	if !Disjoint(runtimes, shadow) {
		t.Fatal("兄弟目录应当算不相交")
	}
	// 祖先/后代 → 相交
	nested := filepath.Join(runtimes, "python", "3.12.9")
	if Disjoint(runtimes, nested) {
		t.Fatal("子目录与父目录必须判为相交")
	}
	if Disjoint(nested, runtimes) {
		t.Fatal("父目录与子目录必须判为相交")
	}
	// 路径相同 → 相交
	if Disjoint(runtimes, runtimes) {
		t.Fatal("相同路径必须判为相交")
	}
	// 名字前缀相同但不同目录（经典陷阱）
	sibling := runtimes + "-copy"
	if !Disjoint(runtimes, sibling) {
		t.Fatal("`runtimes-copy` 不应被当成 runtimes 的子目录")
	}
}

func TestIsWithin(t *testing.T) {
	root := filepath.Join("C:", "rt")
	if !IsWithin(root, filepath.Join(root, "python", "python.exe")) {
		t.Fatal("子路径应当在内部")
	}
	if IsWithin(root, filepath.Join("C:", "rt-copy", "x")) {
		t.Fatal("兄弟目录不该判为内部")
	}
	if IsWithin(root, `C:\Windows\System32\cmd.exe`) {
		t.Fatal("外部路径必须拒绝")
	}
	if !IsWithin(root, root) {
		t.Fatal("自身算作在内部（用于 R1 校验根目录本身）")
	}
}
