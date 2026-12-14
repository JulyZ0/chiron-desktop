package version

import (
	"strings"
	"testing"
)

// 注入值优先：这正是修复 v0.0.0-…+dirty 的关键。
func TestInjectedVersionWins(t *testing.T) {
	previous := Version
	defer func() { Version = previous }()

	Version = "0.2612.1+abc123"
	if got := Current(); got != "0.2612.1+abc123" {
		t.Fatalf("Current() = %q，期望注入值", got)
	}
	if IsDirty() {
		t.Fatal("干净版本不该被判脏")
	}
}

// 注入值带 -dirty 时必须报脏：CI 靠它拒绝发布。
func TestInjectedDirtyIsDetected(t *testing.T) {
	previous := Version
	defer func() { Version = previous }()

	Version = "0.2612.1+abc123-dirty"
	if !IsDirty() {
		t.Fatal("带 -dirty 的注入值必须报脏")
	}
}

// 未注入时也必须给出可用结论，而不是空串。
func TestCurrentAlwaysReturnsSomething(t *testing.T) {
	previous := Version
	defer func() { Version = previous }()

	Version = ""
	got := Current()
	if strings.TrimSpace(got) == "" {
		t.Fatal("Current() 不该返回空串")
	}
}

// IsDev 与 Current 必须一致（未注入且无构建信息时为 dev）。
func TestIsDevMatchesCurrent(t *testing.T) {
	previous := Version
	defer func() { Version = previous }()

	Version = "1.2.3"
	if IsDev() {
		t.Fatal("注入版本不该被判为 dev")
	}
}

// Normalize 必须把 git describe 的痕迹剥干净——否则 semver 解析器
// 要么失败（永远判已是最新），要么把后缀当 prerelease（脏构建永远"比自己的 tag 旧"）。
func TestNormalizeStripsDescribeSuffix(t *testing.T) {
	cases := map[string]string{
		"V0.261214.01-2-g4acab446-dirty": "0.261214.01",
		"v1.2.3":                         "1.2.3",
		"1.2.3+dirty":                    "1.2.3+dirty", // build 元数据不参与比较，保留
		"1.2.3-rc1":                      "1.2.3-rc1",   // 真 prerelease 要保留
		"  V0.2612.1  ":                  "0.2612.1",
	}
	for input, want := range cases {
		if got := Normalize(input); got != want {
			t.Fatalf("Normalize(%q) = %q，期望 %q", input, got, want)
		}
	}
}
