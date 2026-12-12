package main

// 1c/1d/1e 的可执行断言：不依赖窗口，直接把 assets handler 与绑定表跑一遍。
//
// 这些断言覆盖 01-skeleton.md 验收 3/4/5 的代码侧（真实窗口见验收 2，需要人手确认）。

import (
	"bytes"
	"context"
	"encoding/json"
	iofs "io/fs"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/JulyZ0/chiron-desktop/internal/shell/api"
)

const probePkgPath = "github.com/JulyZ0/chiron-desktop/internal/shell/api"

func newTestHandler(t *testing.T) *configInjector {
	t.Helper()
	// CI 的 go test job 不构建前端，只在 dist 里放一个占位文件让 embed
	// 能编译。需要真实 index.html 的断言在这种环境下应跳过，而不是
	// 把「产物未同步」当成代码缺陷（生产路径仍会硬失败，不会起空窗口）。
	if _, err := iofs.Stat(embeddedDist, assetDir+"/"+indexHTML); err != nil {
		t.Skipf("前端产物未同步（%v）；先运行 `task sync-assets`", err)
	}
	t.Setenv("CHIRON_DESKTOP_API_URL", "http://127.0.0.1:18080")
	t.Setenv("CHIRON_DESKTOP_MODE", "local")
	t.Setenv("CHIRON_DESKTOP_VERSION", "test-version")

	handler, err := newAssetHandler()
	if err != nil {
		t.Fatalf("newAssetHandler: %v", err)
	}
	injector, ok := handler.(*configInjector)
	if !ok {
		t.Fatalf("newAssetHandler 返回 %T，期望 *configInjector", handler)
	}
	return injector
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.URL.Path = path
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// injectedConfig 从渲染后的 HTML 里抠出 window.chironDesktop 的对象。
func injectedConfig(t *testing.T, body string) map[string]any {
	t.Helper()
	marker := "window.chironDesktop = "
	start := strings.Index(body, marker)
	if start < 0 {
		t.Fatalf("index.html 里没有注入 %q；body 前 200 字节：%q", marker, firstBytes(body, 200))
	}
	rest := body[start+len(marker):]
	end := strings.Index(rest, ";</script>")
	if end < 0 {
		t.Fatalf("注入的 script 没有闭合：%q", firstBytes(rest, 200))
	}
	var cfg map[string]any
	if err := json.Unmarshal([]byte(rest[:end]), &cfg); err != nil {
		t.Fatalf("注入的 JSON 不合法（%v）：%q", err, firstBytes(rest[:end], 200))
	}
	return cfg
}

func firstBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// 验收 4：window.chironDesktop.apiUrl 非空，且注入位置在 </head> 之前。
func TestIndexInjectsDesktopConfig(t *testing.T) {
	injector := newTestHandler(t)
	rec := get(t, injector, "/")

	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d，期望 200", rec.Code)
	}
	body := rec.Body.String()
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q，期望 text/html*", ct)
	}

	cfg := injectedConfig(t, body)
	if url, _ := cfg["apiUrl"].(string); url == "" {
		t.Fatalf("apiUrl 为空：%v", cfg)
	} else if !strings.HasPrefix(url, "http") {
		t.Fatalf("apiUrl = %q，期望 http(s) 绝对地址", url)
	}
	if mode, _ := cfg["mode"].(string); mode != "local" {
		t.Fatalf("mode = %v，期望 local", cfg["mode"])
	}
	if isDesktop, _ := cfg["isDesktop"].(bool); !isDesktop {
		t.Fatalf("isDesktop = %v，期望 true", cfg["isDesktop"])
	}
	if version, _ := cfg["version"].(string); version != "test-version" {
		t.Fatalf("version = %v，期望 test-version", cfg["version"])
	}

	injectAt := strings.Index(body, "window.chironDesktop = ")
	headAt := strings.LastIndex(body, "</head>")
	if headAt < 0 || injectAt > headAt {
		t.Fatalf("注入点 %d 不在 </head> (%d) 之前", injectAt, headAt)
	}
	// 注入不能吃掉原有 <head> 内容（首屏主题脚本在 </head> 之前）。
	if !strings.Contains(body, "<script>") {
		t.Fatal("注入后 <head> 里的原有脚本消失")
	}
	if got := rec.Header().Get("Content-Length"); got == "" {
		t.Fatal("Content-Length 未重算")
	} else if got != strconv.Itoa(len(body)) {
		t.Fatalf("Content-Length = %s，body 长度 %d", got, len(body))
	}
}

// 验收 3：静态资源全部 200。
func TestEveryEmbeddedAssetServes200(t *testing.T) {
	injector := newTestHandler(t)

	dist, err := iofs.Sub(embeddedDist, assetDir)
	if err != nil {
		t.Fatalf("Sub: %v", err)
	}

	checked := 0
	err = iofs.WalkDir(dist, ".", func(path string, entry iofs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rec := get(t, injector, "/"+path)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /%s = %d，期望 200", path, rec.Code)
		}
		checked++
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir: %v", err)
	}
	if checked == 0 {
		t.Fatal("dist 里没有文件，嵌入资源为空")
	}
	t.Logf("已校验 %d 个嵌入文件全部返回 200", checked)
}

// dist 里有无扩展名的真实资源（assets/LICENSE-*、vendor/pdf/**），SPA 回退不能吃掉它们。
func TestExtensionlessAssetIsNotHijacked(t *testing.T) {
	injector := newTestHandler(t)

	dist, err := iofs.Sub(embeddedDist, assetDir)
	if err != nil {
		t.Fatalf("Sub: %v", err)
	}
	var target string
	err = iofs.WalkDir(dist, ".", func(path string, entry iofs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		base := path[strings.LastIndex(path, "/")+1:]
		if !strings.Contains(base, ".") {
			target = path
			return iofs.SkipAll
		}
		return nil
	})
	if err != nil && err != iofs.SkipAll {
		t.Fatalf("WalkDir: %v", err)
	}
	if target == "" {
		t.Skip("dist 里没有无扩展名文件，跳过")
	}

	want, err := iofs.ReadFile(dist, target)
	if err != nil {
		t.Fatalf("读取 %s: %v", target, err)
	}
	rec := get(t, injector, "/"+target)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /%s = %d，期望 200", target, rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), want) {
		t.Fatalf("/%s 被当成前端路由改写（返回 %d 字节，原文件 %d 字节）", target, rec.Body.Len(), len(want))
	}
}

// 深链刷新（createWebHistory）回退到 index.html，且同样注入配置。
func TestSPADeepLinkFallsBackToIndex(t *testing.T) {
	injector := newTestHandler(t)
	rec := get(t, injector, "/chat/session/42")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /chat/session/42 = %d，期望 200", rec.Code)
	}
	if cfg := injectedConfig(t, rec.Body.String()); cfg["apiUrl"] == "" {
		t.Fatalf("深链回退页没有注入配置：%v", cfg)
	}
}

// dev 模式下不能抢 vite 的无扩展名模块路径（/@vite/client 实测被打成 index.html）。
func TestServesIndexRespectsDevMode(t *testing.T) {
	dist, err := iofs.Sub(embeddedDist, assetDir)
	if err != nil {
		t.Fatalf("Sub: %v", err)
	}

	prod := &configInjector{assets: dist}
	dev := &configInjector{assets: dist, devMode: true}

	cases := []struct {
		path string
		prod bool
		dev  bool
	}{
		{"/", true, true},
		{"/index.html", true, true},
		{"/chat/session/42", true, false}, // 生产：SPA 回退；dev：交给 vite
		// /@vite/client 在 dev 里是 HMR 客户端模块，必须原样透传给 vite；
		// 生产产物里没有这种路径，按深链处理无害。
		{"/@vite/client", true, false},
		{"/assets/index-abc.js", false, false},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.URL.Path = c.path
		if got := prod.servesIndex(req); got != c.prod {
			t.Errorf("prod servesIndex(%q) = %v，期望 %v", c.path, got, c.prod)
		}
		if got := dev.servesIndex(req); got != c.dev {
			t.Errorf("dev servesIndex(%q) = %v，期望 %v", c.path, got, c.dev)
		}
	}
}

// 验收 5 的代码侧：Probe 注册进绑定表，且经 Wails 的调用路径返回 pong。
func TestProbeBindingReturnsPong(t *testing.T) {
	// Bindings.Add 内部会走 globalApplication.debug 打日志，未建应用时是 nil
	// 解引用。这里只 New 不 Run：不开窗口，但符合真实启动时的调用前置条件。
	application.New(application.Options{
		Name:     "chiron-desktop-test",
		Services: []application.Service{application.NewService(&api.Probe{})},
	})

	bindings := application.NewBindings(nil, nil)
	if err := bindings.Add(application.NewService(&api.Probe{})); err != nil {
		t.Fatalf("Add(&api.Probe{}): %v", err)
	}

	cases := []struct {
		fqn  string
		want any
	}{
		{fqn: probePkgPath + ".Probe.Ping", want: "pong"},
	}
	for _, c := range cases {
		method := bindings.Get(&application.CallOptions{MethodName: c.fqn})
		if method == nil {
			t.Fatalf("绑定表里没有 %s（服务未注册？）", c.fqn)
		}
		got, err := method.Call(context.Background(), nil)
		if err != nil {
			t.Fatalf("%s 调用失败：%v", c.fqn, err)
		}
		if got != c.want {
			t.Fatalf("%s = %v，期望 %v", c.fqn, got, c.want)
		}
	}

	configMethod := bindings.Get(&application.CallOptions{MethodName: probePkgPath + ".Probe.Config"})
	if configMethod == nil {
		t.Fatalf("绑定表里没有 %s.Probe.Config", probePkgPath)
	}
	got, err := configMethod.Call(context.Background(), nil)
	if err != nil {
		t.Fatalf("Config 调用失败：%v", err)
	}
	cfg, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("Config 返回 %T，期望 map[string]any", got)
	}
	if cfg["mode"] != "local" {
		t.Fatalf("Config.mode = %v，期望 local", cfg["mode"])
	}
}
