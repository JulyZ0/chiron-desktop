package capabilities

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

// 用 httptest 顶掉 GitHub API：这里验的是"怎么挑资产"，不是网络。
func withGitHubStub(t *testing.T, payload any, status int) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			// GitHub 真的会因为这个 403；测试里也守住。
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/releases/latest") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if payload != nil {
			_ = json.NewEncoder(w).Encode(payload)
		}
	}))
	t.Cleanup(server.Close)

	previous := githubAPIBase
	githubAPIBase = server.URL
	t.Cleanup(func() { githubAPIBase = previous })
}

func TestResolveReleaseAssetPicksMatchingAsset(t *testing.T) {
	withGitHubStub(t, releasePayload{
		TagName: "v1.2.3",
		Assets: []releaseAsset{
			{Name: "cua-driver-1.2.3-linux-x64.zip", URL: "https://example.invalid/linux"},
			{Name: "cua-driver-1.2.3-windows-amd64.zip", URL: "https://example.invalid/win"},
		},
	}, http.StatusOK)

	url, tag, err := ResolveReleaseAsset(context.Background(), nil, ReleaseSource{
		Repo: "trycua/cua", Asset: "cua-driver-{version}-windows-amd64.zip",
	})
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if url != "https://example.invalid/win" {
		t.Fatalf("选错资产：%s", url)
	}
	if tag != "v1.2.3" {
		t.Fatalf("tag = %q", tag)
	}
}

// 最新版是预发布时必须拒绝：stable 渠道不该被推 rc。
func TestResolveReleaseAssetRejectsPrerelease(t *testing.T) {
	withGitHubStub(t, releasePayload{
		TagName:    "v1.3.0-rc1",
		Prerelease: true,
		Assets:     []releaseAsset{{Name: "x.zip", URL: "https://example.invalid/x"}},
	}, http.StatusOK)

	if _, _, err := ResolveReleaseAsset(context.Background(), nil, ReleaseSource{Repo: "a/b"}); err == nil {
		t.Fatal("预发布版本必须拒绝")
	}
}

// 还没有稳定版时给出可读原因（新仓库/刚建）。
func TestResolveReleaseAssetNotFound(t *testing.T) {
	withGitHubStub(t, nil, http.StatusNotFound)

	_, _, err := ResolveReleaseAsset(context.Background(), nil, ReleaseSource{Repo: "a/b"})
	if err == nil || !strings.Contains(err.Error(), "还没有已发布的稳定版") {
		t.Fatalf("期望可读的 404 原因，实际 %v", err)
	}
}

// 资产名对不上时报出期望的名字，便于排查（改名/平台后缀变化）。
func TestResolveReleaseAssetMissingAssetIsExplainable(t *testing.T) {
	withGitHubStub(t, releasePayload{
		TagName: "v2.0.0",
		Assets:  []releaseAsset{{Name: "other.zip", URL: "https://example.invalid/o"}},
	}, http.StatusOK)

	_, _, err := ResolveReleaseAsset(context.Background(), nil, ReleaseSource{
		Repo: "a/b", Asset: "wanted-{version}.zip",
	})
	if err == nil || !strings.Contains(err.Error(), "wanted-2.0.0.zip") {
		t.Fatalf("错误里应包含期望的资产名，实际 %v", err)
	}
}

// 占位符展开：tag 的 v 前缀要被去掉，os/arch 取当前平台。
func TestExpandAssetPattern(t *testing.T) {
	got := expandAssetPattern("tool-{version}-{os}-{arch}.zip", "V1.4.0")
	want := "tool-1.4.0-" + runtime.GOOS + "-" + runtime.GOARCH + ".zip"
	if got != want {
		t.Fatalf("展开结果 = %q，期望 %q", got, want)
	}
	if expandAssetPattern("", "v1") != "" {
		t.Fatal("空模式应返回空串（表示不限资产名）")
	}
}
