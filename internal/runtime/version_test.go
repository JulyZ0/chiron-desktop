package runtime

import (
	"strings"
	"testing"
)

func TestParseConstraint(t *testing.T) {
	cases := []struct {
		raw  string
		op   string
		want string
	}{
		{"3.12", "", "3.12"},
		{"3.12.9", "", "3.12.9"},
		{"^3.12", "^", "3.12"},
		{">=20", ">=", "20"},
		{"<21", "<", "21"},
		{"lts", "lts", ""},
		{"*", "*", ""},
		{"LTS", "lts", ""},
	}
	for _, tc := range cases {
		constraint, err := ParseConstraint(tc.raw)
		if err != nil {
			t.Fatalf("%q 解析失败：%v", tc.raw, err)
		}
		if constraint.op != tc.op {
			t.Fatalf("%q 的 op = %q，期望 %q", tc.raw, constraint.op, tc.op)
		}
		if tc.want != "" && constraint.target != tc.want {
			t.Fatalf("%q 的 target = %q，期望 %q", tc.raw, constraint.target, tc.want)
		}
	}
}

func TestParseConstraintRejectsGarbage(t *testing.T) {
	for _, raw := range []string{"", "  ", "<=20", "3.x", "3..1", "abc"} {
		if _, err := ParseConstraint(raw); err == nil {
			t.Fatalf("%q 应当被拒绝", raw)
		}
	}
}

func TestConstraintMatch(t *testing.T) {
	cases := []struct {
		constraint string
		version    string
		want       bool
	}{
		{"3.12", "3.12.9", true},
		{"3.12", "3.13.0", false},
		{"3.12.9", "3.12.9", true},
		{"3.12.9", "3.12.10", false},
		{"^3.12", "3.12.9", true},
		{"^3.12", "3.99.1", true},
		{"^3.12", "4.0.0", false},
		{"^3.12", "3.11.9", false},
		{">=20", "22.11.0", true},
		{">=20", "20.0.0", true},
		{">=20", "18.0.0", false},
		{"<21", "20.9.0", true},
		{"<21", "21.0.0", false},
		{"*", "0.0.1", true},
	}
	for _, tc := range cases {
		constraint, err := ParseConstraint(tc.constraint)
		if err != nil {
			t.Fatalf("%q 解析失败：%v", tc.constraint, err)
		}
		if got := constraint.Match(tc.version); got != tc.want {
			t.Fatalf("%q 匹配 %q = %v，期望 %v", tc.constraint, tc.version, got, tc.want)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"3.12.9", "3.12.10", -1},
		{"3.12.10", "3.12.9", 1},
		{"3.12", "3.12.0", 0},
		{"22.11.0", "22.9.0", 1},
		{"21.0.5+11", "21.0.5+9", 1},
		{"21.0.5", "21.0.5+1", -1},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Fatalf("Compare(%q,%q) = %d，期望 %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestResolvePicksHighestMatching(t *testing.T) {
	available := []string{"3.11.9", "3.12.9", "3.12.10", "3.13.0"}

	constraint, _ := ParseConstraint("3.12")
	got, err := Resolve(constraint, available, nil)
	if err != nil {
		t.Fatalf("应当解出：%v", err)
	}
	if got != "3.12.10" {
		t.Fatalf("应当取 3.12 里最高的：%q", got)
	}

	constraint, _ = ParseConstraint("^3.12")
	got, _ = Resolve(constraint, available, nil)
	if got != "3.13.0" {
		t.Fatalf("^3.12 应当取到 3.x 最高：%q", got)
	}

	constraint, _ = ParseConstraint("*")
	got, _ = Resolve(constraint, available, nil)
	if got != "3.13.0" {
		t.Fatalf("* 应当取最高：%q", got)
	}
}

func TestResolveLTSRequiresMetadata(t *testing.T) {
	available := []string{"20.11.0", "22.11.0"}
	constraint, _ := ParseConstraint("lts")
	if _, err := Resolve(constraint, available, nil); err == nil {
		t.Fatal("没有 LTS 元数据时应当报错，而不是退化成最高版本")
	}
	got, err := Resolve(constraint, available, []string{"20.11.0"})
	if err != nil {
		t.Fatalf("有元数据时应当解出：%v", err)
	}
	if got != "20.11.0" {
		t.Fatalf("应当解出 LTS 版本：%q", got)
	}
}

func TestResolveNoMatchListsAvailable(t *testing.T) {
	constraint, _ := ParseConstraint(">=30")
	_, err := Resolve(constraint, []string{"22.11.0", "20.11.0"}, nil)
	if err == nil {
		t.Fatal("无解应当报错")
	}
	// 错误里必须回显原始约束与可用版本，否则用户无法判断该装什么
	if !strings.Contains(err.Error(), ">=30") || !strings.Contains(err.Error(), "22.11.0") {
		t.Fatalf("错误信息不够可执行：%v", err)
	}
}
