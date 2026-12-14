package endpoints

import "testing"

// 没有覆盖时返回默认基线。
func TestDefaults(t *testing.T) {
	empty := func(string) string { return "" }
	if got := GitHubAPIBase(empty); got != GitHubAPI {
		t.Fatalf("GitHubAPIBase = %q", got)
	}
	if got := ReleaseDownloadBase(empty); got != GitHubReleases {
		t.Fatalf("ReleaseDownloadBase = %q", got)
	}
}

// 环境变量必须能替换基线（内网/镜像/测试）。
func TestEnvOverrides(t *testing.T) {
	env := func(key string) string {
		switch key {
		case EnvGitHubAPI:
			return "https://ghe.internal/api/v3/"
		case EnvReleaseDownload:
			return "https://mirror.internal/releases/"
		}
		return ""
	}
	if got, want := GitHubAPIBase(env), "https://ghe.internal/api/v3"; got != want {
		t.Fatalf("GitHubAPIBase = %q，期望 %q", got, want)
	}
	if got, want := ReleaseDownloadBase(env), "https://mirror.internal/releases"; got != want {
		t.Fatalf("ReleaseDownloadBase = %q，期望 %q", got, want)
	}
}

// 尾部斜杠要剥掉，避免拼出 `//`。
func TestTrimSlash(t *testing.T) {
	if got := trimSlash("https://x/"); got != "https://x" {
		t.Fatalf("trimSlash = %q", got)
	}
	if got := trimSlash("https://x"); got != "https://x" {
		t.Fatalf("trimSlash = %q", got)
	}
}
