package capabilities

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func sha256Hex(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func testManifest(payload []byte, sha string) *Manifest {
	return &Manifest{Capabilities: []Capability{{
		Name:    "demo",
		Version: "1.0.0",
		SHA256:  sha,
		URLs:    []string{"http://example.invalid/demo"},
	}}}
}

// 内嵌清单必须能加载并通过校验：它是 #4/#8/#9 的唯一真源。
func TestEmbeddedManifestIsValid(t *testing.T) {
	manifest, err := LoadManifest()
	if err != nil {
		t.Fatalf("内嵌清单不合法：%v", err)
	}
	for _, name := range []string{"ripgrep", "chromium", "pageindex-service", "cua-driver"} {
		if _, ok := manifest.Find(name); !ok {
			t.Fatalf("内嵌清单缺少 %s", name)
		}
	}
	// 内置能力不该要求下载源；未定下载地址的按需能力应如实暴露为"暂不可安装"，
	// 而不是让整份清单加载失败（那样用户连别的能力也用不了）。
	for _, capability := range manifest.Capabilities {
		if capability.Bundled && len(capability.URLs) > 0 {
			t.Fatalf("%s 已内置却又给了下载源", capability.Name)
		}
		if !capability.Bundled && len(capability.URLs) == 0 && capability.Hint == "" {
			t.Fatalf("%s 既无法安装又没有提示，用户无从下手", capability.Name)
		}
	}
}

// 正常安装：下载 → 校验 → 落盘 → 标记。
func TestInstallPlainFile(t *testing.T) {
	payload := []byte("capability-payload")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	manifest := testManifest(payload, sha256Hex(payload))
	manifest.Capabilities[0].URLs = []string{server.URL + "/demo"}

	installer := NewInstaller(t.TempDir())
	state, err := installer.Install(context.Background(), manifest, "demo", nil)
	if err != nil {
		t.Fatalf("安装失败：%v", err)
	}
	if !state.Installed {
		t.Fatal("安装后状态应为已安装")
	}
	if _, err := os.Stat(filepath.Join(state.Root, installedMarker)); err != nil {
		t.Fatalf("缺少安装标记：%v", err)
	}
	if _, err := os.Stat(filepath.Join(state.Root, "payload.bin")); err != nil {
		t.Fatalf("负载未落盘：%v", err)
	}
	// 装完之后 State 也要一致。
	if !installer.State(manifest, "demo").Installed {
		t.Fatal("State 与安装结果不一致")
	}
}

// 校验失败必须留下"未安装"，不能出现半成品被当成已安装。
func TestInstallRejectsBadChecksum(t *testing.T) {
	payload := []byte("capability-payload")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	manifest := testManifest(payload, sha256Hex([]byte("something-else")))
	manifest.Capabilities[0].URLs = []string{server.URL + "/demo"}

	root := t.TempDir()
	installer := NewInstaller(root)
	if _, err := installer.Install(context.Background(), manifest, "demo", nil); err == nil {
		t.Fatal("摘要不匹配时必须失败")
	}
	if installer.State(manifest, "demo").Installed {
		t.Fatal("校验失败后不该显示已安装")
	}
	// 安装目录里不该留下任何 demo 版本目录。
	entries, _ := os.ReadDir(filepath.Join(root, "demo"))
	if len(entries) != 0 {
		t.Fatalf("失败后仍留下目录：%v", entries)
	}
}

// 内置能力不接受"安装"请求，并给出可读原因。
func TestInstallRejectsBundled(t *testing.T) {
	manifest := &Manifest{Capabilities: []Capability{{
		Name: "ripgrep", Version: "14.1.1", Bundled: true,
	}}}
	installer := NewInstaller(t.TempDir())
	if _, err := installer.Install(context.Background(), manifest, "ripgrep", nil); err == nil {
		t.Fatal("内置能力不该走安装流程")
	}
}

// 缺少前置依赖时明确拒绝，而不是装一半。
func TestInstallRequiresPrerequisite(t *testing.T) {
	manifest := &Manifest{Capabilities: []Capability{
		{Name: "base", Version: "1.0.0", URLs: []string{"http://example.invalid/base"}},
		{Name: "leaf", Version: "1.0.0", URLs: []string{"http://example.invalid/leaf"}, Requires: []string{"base"}},
	}}
	installer := NewInstaller(t.TempDir())
	if _, err := installer.Install(context.Background(), manifest, "leaf", nil); err == nil {
		t.Fatal("缺少前置依赖时必须失败")
	}
}

// 根目录不存在时必须能自建：首次安装正是这个功能的存在意义。
func TestInstallCreatesRootWhenMissing(t *testing.T) {
	payload := []byte("capability-payload")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	manifest := testManifest(payload, sha256Hex(payload))
	manifest.Capabilities[0].URLs = []string{server.URL + "/demo"}

	root := filepath.Join(t.TempDir(), "not", "created", "yet")
	installer := NewInstaller(root)
	state, err := installer.Install(context.Background(), manifest, "demo", nil)
	if err != nil {
		t.Fatalf("根目录不存在时安装应自建目录，实际失败：%v", err)
	}
	if !state.Installed {
		t.Fatal("安装后状态应为已安装")
	}
}

// 未知能力给出明确错误。
func TestInstallUnknownCapability(t *testing.T) {
	installer := NewInstaller(t.TempDir())
	if _, err := installer.Install(context.Background(), &Manifest{}, "nope", nil); err == nil {
		t.Fatal("未知能力必须失败")
	}
}
