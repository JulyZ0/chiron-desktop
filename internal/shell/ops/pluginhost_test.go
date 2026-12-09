package ops

// pluginhost_test.go：插件资产宿主的隔离边界。
//
// 隔离的四条边界都要有对应用例，因为迁到 Go 最容易发生的事就是「顺手放宽」：
// 未登记插件 404、路径穿越 404、非普通文件/超限 404、每个响应都带全套安全头。

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newPluginRoot 造一个插件根目录：
//
//	manifest.json           两个插件：demo(ok) / expired(license 非 ok)
//	demo/ui/index.html      入口
//	demo/ui/app.js          普通资产
//	secret.txt              插件根之下的越界目标
func newPluginRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	manifest := `{
	  "plugins": [
	    {"name":"demo","license_status":"ok","path":"demo","ui":{"root":"ui"}},
	    {"name":"expired","license_status":"expired","path":"expired","ui":{"root":"ui"}},
	    {"name":"noui","license_status":"ok","path":"noui"},
	    {"name":"noentry","license_status":"ok","path":"noentry","ui":{"root":"ui","surfaces":[{"resourceUri":"chiron-plugin://noentry/deep/main.html"}]}}
	  ]
	}`
	writeFile(t, root, "manifest.json", manifest)
	writeFile(t, root, filepath.Join("demo", "ui", "index.html"), "<html>demo</html>")
	writeFile(t, root, filepath.Join("demo", "ui", "app.js"), "console.log(1)")
	writeFile(t, root, filepath.Join("demo", "ui", "nested", "deep.css"), "body{}")
	writeFile(t, root, filepath.Join("expired", "ui", "index.html"), "expired")
	writeFile(t, root, filepath.Join("noentry", "ui", "deep", "main.html"), "main")
	writeFile(t, root, "secret.txt", "top-secret")
	return root
}

func TestReadManifest(t *testing.T) {
	root := newPluginRoot(t)
	manifest := ReadManifest(root)
	if manifest == nil || len(manifest.Plugins) != 4 {
		t.Fatalf("清单解析失败：%+v", manifest)
	}
	if ReadManifest(t.TempDir()) != nil {
		t.Fatal("没有 manifest.json 时应返回 nil")
	}
	broken := t.TempDir()
	writeFile(t, broken, "manifest.json", "{not json")
	if ReadManifest(broken) != nil {
		t.Fatal("坏清单应返回 nil")
	}
	noArray := t.TempDir()
	writeFile(t, noArray, "manifest.json", `{"plugins":"nope"}`)
	if ReadManifest(noArray) != nil {
		t.Fatal("plugins 不是数组时应返回 nil")
	}
}

func TestFindSurfacePackage(t *testing.T) {
	root := newPluginRoot(t)
	if pkg := FindSurfacePackage(root, "demo"); pkg == nil || pkg.Name != "demo" {
		t.Fatalf("demo 应被找到：%+v", pkg)
	}
	if pkg := FindSurfacePackage(root, "expired"); pkg != nil {
		t.Fatalf("license_status 不是 ok 的插件不该被服务：%+v", pkg)
	}
	if pkg := FindSurfacePackage(root, "noui"); pkg != nil {
		t.Fatalf("没有 ui 对象的插件不该被服务：%+v", pkg)
	}
	if pkg := FindSurfacePackage(root, "missing"); pkg != nil {
		t.Fatalf("不存在的插件应返回 nil：%+v", pkg)
	}
}

func TestEntryOf(t *testing.T) {
	if got := EntryOf(nil); got != "index.html" {
		t.Fatalf("空包应回落 index.html：%q", got)
	}
	if got := EntryOf(&PluginPackage{UI: &PluginUI{}}); got != "index.html" {
		t.Fatalf("没有入口信息应回落 index.html：%q", got)
	}
	if got := EntryOf(&PluginPackage{UI: &PluginUI{Entry: "main.js"}}); got != "main.js" {
		t.Fatalf("ui.entry 应优先：%q", got)
	}
	if got := EntryOf(&PluginPackage{UI: &PluginUI{Surfaces: []PluginSurface{{Entry: "surf.html"}}}}); got != "surf.html" {
		t.Fatalf("surfaces[0].entry 应次之：%q", got)
	}
	if got := EntryOf(&PluginPackage{UI: &PluginUI{Surfaces: []PluginSurface{{ResourceURI: "chiron-plugin://x/deep/main.html"}}}}); got != "main.html" {
		t.Fatalf("resourceUri 应取尾段：%q", got)
	}
}

func TestResolveAssetBoundaries(t *testing.T) {
	root := newPluginRoot(t)

	ok := ResolveAsset(root, "demo", "/app.js")
	if ok == nil || !strings.HasSuffix(ok.File, "app.js") {
		t.Fatalf("普通资产应解析成功：%+v", ok)
	}
	// 空路径 → 入口。
	if entry := ResolveAsset(root, "demo", ""); entry == nil || !strings.HasSuffix(entry.File, "index.html") {
		t.Fatalf("空路径应回落到入口：%+v", entry)
	}
	// 越界：向上跳。
	if got := ResolveAsset(root, "demo", "/../../secret.txt"); got != nil {
		t.Fatalf("路径穿越必须被拒绝：%+v", got)
	}
	if got := ResolveAsset(root, "demo", `..\..\secret.txt`); got != nil {
		t.Fatalf("反斜杠穿越必须被拒绝：%+v", got)
	}
	// 越界：绝对路径。
	if got := ResolveAsset(root, "demo", "/etc/passwd"); got != nil {
		t.Fatalf("绝对路径必须被拒绝：%+v", got)
	}
	// 目录不是文件。
	if got := ResolveAsset(root, "demo", "/nested"); got != nil {
		t.Fatalf("目录不应当成资产：%+v", got)
	}
	// 不存在的文件。
	if got := ResolveAsset(root, "demo", "/missing.js"); got != nil {
		t.Fatalf("不存在的文件应返回 nil：%+v", got)
	}
	// 未登记 / 未授权插件。
	if got := ResolveAsset(root, "expired", "/index.html"); got != nil {
		t.Fatalf("未授权插件必须 404：%+v", got)
	}
	if got := ResolveAsset(root, "unknown", "/index.html"); got != nil {
		t.Fatalf("未登记插件必须 404：%+v", got)
	}
	// surfaces 里的 resourceUri 只取尾段当入口：`deep/main.html` 因此变成 `main.html`，
	// 按 ui 根目录找会落空（源实现同样如此，见 EntryOf 的注释）。
	if got := ResolveAsset(root, "noentry", "/"); got != nil {
		t.Fatalf("resourceUri 尾段丢掉了目录，按源实现应当落空：%+v", got)
	}
	if got := ResolveAsset(root, "noentry", "/deep/main.html"); got == nil || !strings.HasSuffix(got.File, "main.html") {
		t.Fatalf("带目录的相对路径应能解析：%+v", got)
	}
}

func TestResolveAssetRejectsPackageOutsideRoot(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "manifest.json",
		`{"plugins":[{"name":"escape","license_status":"ok","path":"../outside","ui":{"root":"ui"}}]}`)
	// 在插件根之外真的放一个文件：证明「即使存在也不服务」。
	outside := filepath.Join(filepath.Dir(root), "outside")
	writeFile(t, outside, filepath.Join("ui", "index.html"), "leaked")

	if got := ResolveAsset(root, "escape", "/index.html"); got != nil {
		t.Fatalf("清单里 path 指到插件根之外的插件必须被拒绝：%+v", got)
	}
}

func TestContentType(t *testing.T) {
	cases := map[string]string{
		"a.html":  "text/html; charset=utf-8",
		"a.js":    "text/javascript; charset=utf-8",
		"a.mjs":   "text/javascript; charset=utf-8",
		"a.css":   "text/css; charset=utf-8",
		"a.json":  "application/json; charset=utf-8",
		"a.svg":   "image/svg+xml",
		"a.WOFF2": "font/woff2",
		"a.wasm":  "application/wasm",
		"a.bin":   "application/octet-stream",
	}
	for name, want := range cases {
		if got := ContentType(name); got != want {
			t.Fatalf("ContentType(%q) = %q，期望 %q", name, got, want)
		}
	}
}

func TestPluginHandlerServesWithSecurityHeaders(t *testing.T) {
	root := newPluginRoot(t)
	host := NewPluginHost("", t.TempDir(), "/plugin-assets/")
	host.Root = root // 覆盖成测试目录（PluginRoot 会优先看环境变量）
	t.Setenv(envPluginRoot, "")
	handler := host.Handler()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/plugin-assets/demo/app.js", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("合法资产应 200，得到 %d", response.Code)
	}
	if body := response.Body.String(); body != "console.log(1)" {
		t.Fatalf("内容不对：%q", body)
	}
	headers := response.Result().Header
	if headers.Get("Content-Security-Policy") != PluginCSP {
		t.Fatalf("CSP 头不对：%q", headers.Get("Content-Security-Policy"))
	}
	for key, want := range map[string]string{
		"X-Content-Type-Options":       "nosniff",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Cache-Control":                "no-store",
		"Content-Type":                 "text/javascript; charset=utf-8",
	} {
		if got := headers.Get(key); got != want {
			t.Fatalf("%s 头期望 %q，得到 %q", key, want, got)
		}
	}
	if !strings.Contains(PluginCSP, "connect-src 'none'") || !strings.Contains(PluginCSP, "frame-src 'none'") {
		t.Fatalf("CSP 必须锁死 connect/frame：%s", PluginCSP)
	}
}

func TestPluginHandlerRejects(t *testing.T) {
	root := newPluginRoot(t)
	host := NewPluginHost("", t.TempDir(), "/plugin-assets/")
	host.Root = root
	t.Setenv(envPluginRoot, "")
	handler := host.Handler()

	cases := []struct {
		target string
		want   int
	}{
		{"/plugin-assets/demo/missing.js", http.StatusNotFound},
		{"/plugin-assets/expired/index.html", http.StatusNotFound},
		{"/plugin-assets/unknown/index.html", http.StatusNotFound},
		{"/plugin-assets/demo/../../secret.txt", http.StatusNotFound},
		{"/other/demo/app.js", http.StatusNotFound},
		{"/plugin-assets/", http.StatusNotFound},
	}
	for _, testCase := range cases {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, testCase.target, nil))
		if response.Code != testCase.want {
			t.Fatalf("%s 期望 %d，得到 %d", testCase.target, testCase.want, response.Code)
		}
	}
}

func TestPluginServeScheme(t *testing.T) {
	root := newPluginRoot(t)
	host := NewPluginHost("", t.TempDir(), "/plugin-assets/")
	host.Root = root
	t.Setenv(envPluginRoot, "")

	request := httptest.NewRequest(http.MethodGet, PluginScheme+"://demo/app.js", nil)
	response := httptest.NewRecorder()
	host.ServeScheme(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "console.log(1)" {
		t.Fatalf("scheme 形式应等价：%d %q", response.Code, response.Body.String())
	}
}

func TestPluginAssetURLAndRewrite(t *testing.T) {
	host := NewPluginHost("", t.TempDir(), "/plugin-assets/")
	if got := host.AssetURL("demo", "/app.js"); got != "/plugin-assets/demo/app.js" {
		t.Fatalf("AssetURL 不对：%q", got)
	}
	if got := host.AssetURL("my plugin", "/a b.js"); got != "/plugin-assets/my%20plugin/a%20b.js" {
		t.Fatalf("AssetURL 转义不对：%q", got)
	}
	cases := map[string]string{
		PluginScheme + "://demo/app.js": "/plugin-assets/demo/app.js",
		PluginScheme + "://demo":        "/plugin-assets/demo/",
		"https://github.com/x/y":        "https://github.com/x/y",
		"file:///etc/passwd":            "file:///etc/passwd",
	}
	for raw, want := range cases {
		if got := host.RewriteURL(raw); got != want {
			t.Fatalf("RewriteURL(%q) = %q，期望 %q", raw, got, want)
		}
	}
}

func TestPluginRootResolution(t *testing.T) {
	t.Setenv(envPluginRoot, "")
	if got := PluginRoot(`C:\res`, `C:\app`); got != filepath.Join(`C:\res`, "zcode-plugins") {
		t.Fatalf("有 resourcesPath 时应优先：%q", got)
	}
	if got := PluginRoot("", `C:\app`); got != filepath.Join(`C:\app`, "bundled", "zcode-plugins") {
		t.Fatalf("没有 resourcesPath 时应回落到 bundled：%q", got)
	}
	t.Setenv(envPluginRoot, `D:\plugins`)
	if got := PluginRoot(`C:\res`, `C:\app`); got != `D:\plugins` {
		t.Fatalf("CHIRON_ZCODE_PLUGINS_PATH 应最高优先：%q", got)
	}
}

func TestPluginAssetSizeLimit(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "manifest.json", `{"plugins":[{"name":"big","license_status":"ok","path":"big","ui":{"root":"ui"}}]}`)
	big := filepath.Join(root, "big", "ui", "big.bin")
	if err := os.MkdirAll(filepath.Dir(big), 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	// 稀疏写法：只声明大小，不真的写 20MB。
	handle, err := os.Create(big)
	if err != nil {
		t.Fatalf("建文件失败：%v", err)
	}
	if err := handle.Truncate(PluginMaxAssetBytes + 1); err != nil {
		_ = handle.Close()
		t.Fatalf("设置文件大小失败：%v", err)
	}
	_ = handle.Close()

	if got := ResolveAsset(root, "big", "/big.bin"); got != nil {
		t.Fatalf("超过 %d 字节的资产必须被拒绝：%+v", PluginMaxAssetBytes, got)
	}
}
