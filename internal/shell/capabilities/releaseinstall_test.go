package capabilities

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// 端到端：清单只给 release 源 → 安装时解析到最新稳定版附件 → 下载 → 校验 → 落盘。
//
// 这条链路是"CI 把依赖作为 release 附件发布、客户端自动取最新稳定版"的完整路径。
func TestInstallViaReleaseSource(t *testing.T) {
	payload := []byte("chromium-payload-from-release")

	// 资产下载站（release 附件的实际地址）。
	assetServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer assetServer.Close()

	// GitHub API 替身：最新稳定版 + 一个匹配当前平台的资产。
	withGitHubStub(t, releasePayload{
		TagName: "v0.261214.03",
		Assets: []releaseAsset{
			{Name: "chromium-" + runtime.GOOS + "-" + runtime.GOARCH + ".zip", URL: assetServer.URL + "/payload"},
		},
	}, http.StatusOK)

	sum := sha256.Sum256(payload)
	manifest := &Manifest{Capabilities: []Capability{{
		Name:    "chromium",
		Version: "latest",
		SHA256:  hex.EncodeToString(sum[:]),
		Release: &ReleaseSource{
			Repo:  "JulyZ0/chiron-desktop",
			Asset: "chromium-{os}-{arch}.zip",
		},
	}}}

	installer := NewInstaller(t.TempDir())
	state, err := installer.Install(context.Background(), manifest, "chromium", nil)
	if err != nil {
		t.Fatalf("经 release 源安装失败：%v", err)
	}
	if !state.Installed {
		t.Fatal("安装后应为已安装")
	}
	if _, err := os.Stat(filepath.Join(state.Root, installedMarker)); err != nil {
		t.Fatalf("缺少安装标记：%v", err)
	}
}

// release 源解析失败时必须把原因抛给调用方，而不是静默装了个空目录。
func TestInstallViaReleaseSourceFailsReadably(t *testing.T) {
	withGitHubStub(t, nil, http.StatusNotFound)

	manifest := &Manifest{Capabilities: []Capability{{
		Name:    "chromium",
		Version: "latest",
		Release: &ReleaseSource{Repo: "JulyZ0/chiron-desktop"},
	}}}
	installer := NewInstaller(t.TempDir())
	if _, err := installer.Install(context.Background(), manifest, "chromium", nil); err == nil {
		t.Fatal("release 源 404 时必须失败")
	}
	if installer.State(manifest, "chromium").Installed {
		t.Fatal("失败后不该显示已安装")
	}
}
