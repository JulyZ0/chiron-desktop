package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/JulyZ0/chiron-desktop/internal/shell/bridge"
	"github.com/JulyZ0/chiron-desktop/internal/shell/window"
)

// 1c：前端产物以嵌入资源形式进二进制。
//
// dist 由 `task sync-assets` 从 frontend-vue/dist 同步而来（产物不入库，
// 见 cmd/chiron-desktop/.gitignore）。dev 模式下 Wails 用 FRONTEND_DEVSERVER_URL
// 把请求转给 vite，这份嵌入资源只在生产构建里被读到。
//
//go:embed all:dist
var embeddedDist embed.FS

const (
	// assetDir 是嵌入目录名，同时用于错误信息定位。
	assetDir = "dist"
	// indexHTML 是唯一需要改写的文件。
	indexHTML = "index.html"
	// configPlaceholder 是 1d 约定的占位符。前端产物里没有它时走等价的
	// 「在 </head> 前插入」分支——两条路径注入的脚本逐字节相同。
	configPlaceholder = "__CHIRON_DESKTOP_CONFIG__"

	scriptOpen  = "<script>window.chironDesktop = "
	scriptClose = ";</script>\n"

	headCloseTag = "</head>"
)

// appVersion 由 -ldflags "-X main.appVersion=x.y.z" 覆盖；缺省值让 P1 的构建
// 不依赖版本号来源（前端产物版本在 frontend-vue/package.json）。
var appVersion = "dev"

// desktopConfig 是 1d 注入 window.chironDesktop 的内容。字段名照抄
// frontend-vue/src/api/index.ts:28-36 的 DesktopHost：
// apiUrl / mode / isDesktop / version。api/index.ts:38
// `desktopHost?.apiUrl || import.meta.env.VITE_API_URL || ”` 因此零改动可用。
type desktopConfig struct {
	APIURL    string `json:"apiUrl"`
	Mode      string `json:"mode"`
	IsDesktop bool   `json:"isDesktop"`
	Version   string `json:"version"`
}

// 实时监听地址由 main.go 在预留监听器之后写入（见 setLiveAPIURL）。
//
// 这里**不放任何写死的默认端口**：网关端口是"首选端口 + 顺延"确定的，
// 只有监听器知道真实值。历史上这里写死 http://127.0.0.1:8080，而网关实际在
// 18600 —— 前端 axios 的 baseURL 就取这个值，桥接不可用时所有请求都打到
// 没人监听的端口，表现就是会话/项目列表与健康面板全空。
var (
	liveAPIURLMu sync.RWMutex
	liveAPIURL   string
)

// setLiveAPIURL 记录真实的本地网关地址。必须在窗口加载前调用。
func setLiveAPIURL(url string) {
	liveAPIURLMu.Lock()
	liveAPIURL = strings.TrimSpace(url)
	liveAPIURLMu.Unlock()
}

// currentLiveAPIURL 返回已记录的监听地址；未就绪时返回空串。
func currentLiveAPIURL() string {
	liveAPIURLMu.RLock()
	defer liveAPIURLMu.RUnlock()
	return liveAPIURL
}

// loadDesktopConfig 组装注入配置。
//
// apiUrl 的来源优先级：环境变量 > 实时监听地址 > 空串。
// 空串是**有意**的：前端据此走进程内桥接或相对路径，而不是回落到某个写死的端口。
func loadDesktopConfig() desktopConfig {
	apiURL := strings.TrimSpace(os.Getenv("CHIRON_DESKTOP_API_URL"))
	if apiURL == "" {
		apiURL = currentLiveAPIURL()
	}
	mode := strings.TrimSpace(os.Getenv("CHIRON_DESKTOP_MODE"))
	if mode == "" {
		mode = "local"
	}
	version := strings.TrimSpace(os.Getenv("CHIRON_DESKTOP_VERSION"))
	if version == "" {
		version = appVersion
	}
	return desktopConfig{APIURL: apiURL, Mode: mode, IsDesktop: true, Version: version}
}

// jsonBytes 返回注入用 JSON。字段只有 string/bool，Marshal 不会失败；
// 仍保留兜底，避免一个 nil 切片拼进 <script> 里变成语法错误。
func (c desktopConfig) jsonBytes() []byte {
	data, err := json.Marshal(c)
	if err != nil {
		return []byte(`{"apiUrl":"` + currentLiveAPIURL() + `","mode":"local","isDesktop":true,"version":"dev"}`)
	}
	return data
}

// embeddedSPAFS 返回嵌入的前端产物（与 newAssetHandler 用的是同一份）。
//
// 单独暴露是因为分享页还要走另一条路：网关在 127.0.0.1:<PORT> 上起真 HTTP 口，
// 分享链接 /s/<token> 是该口上的前端路由（见 api.SPAOnFS）。
func embeddedSPAFS() (fs.FS, error) {
	dist, err := fs.Sub(embeddedDist, assetDir)
	if err != nil {
		return nil, distError(err)
	}
	if _, err := fs.Stat(dist, indexHTML); err != nil {
		return nil, distError(err)
	}
	return dist, nil
}

// newAssetHandler 返回带 1d 注入的 assets handler。
//
// dist 不存在或缺 index.html 时直接返回错误（main.go 打进 stderr 并以非 0 退出），
// 不允许起一个必然白屏的窗口。
func newAssetHandler() (http.Handler, error) {
	dist, err := embeddedSPAFS()
	if err != nil {
		return nil, err
	}
	registry, err := bridge.New(nil)
	if err != nil {
		return nil, fmt.Errorf("构建前端桥接注册表失败：%w", err)
	}
	// TitleBar 必须与 MainWindowOptions() 用的解析同源，否则前端按 custom 画自绘
	// 标题栏、窗口却带着系统边框，会出现双标题栏。
	snippet, err := registry.Snippet(bridge.Config{TitleBar: window.EffectiveTitleBarMode()})
	if err != nil {
		return nil, fmt.Errorf("生成前端桥接脚本失败：%w", err)
	}

	return &configInjector{
		base:          application.AssetFileServerFS(dist),
		assets:        dist,
		devMode:       strings.TrimSpace(os.Getenv("FRONTEND_DEVSERVER_URL")) != "",
		config:        loadDesktopConfig(),
		bridgeSnippet: []byte(snippet),
	}, nil
}

// distError 把「嵌入资源不可用」翻译成可执行的指令，而不是让使用者猜。
func distError(err error) error {
	return fmt.Errorf(
		"cmd/chiron-desktop/%s 里没有可用的 %s，拒绝起空窗口。"+
			"先运行 `task sync-assets`（等价 `wails3 task sync-assets`）把 frontend-vue/dist 同步过来；"+
			"前端产物需用桌面模式构建（frontend-vue 里 `npm run build:desktop`，vite base 为 './'）。原始错误：%w",
		assetDir, indexHTML, err)
}

// configInjector 在 Wails 的 asset server 外面包一层，只改写 index.html。
type configInjector struct {
	base http.Handler
	// assets 是嵌入的 dist，用来判断某个路径是不是真实资源。
	assets fs.FS
	// devMode 为真表示 base 是转到 vite dev server 的反向代理：
	// 此时 SPA 回退交给 vite，自己不插手（原因见 servesIndex）。
	devMode bool
	config  desktopConfig
	// bridgeSnippet 是前端桥接脚本（window.chironDesktop 的方法面）。
	// 它必须排在配置脚本之后：配置脚本是整个对象赋值，顺序反了会把方法面抹掉。
	bridgeSnippet []byte
}

func (h *configInjector) ServeHTTP(rw http.ResponseWriter, req *http.Request) {
	if !h.servesIndex(req) {
		h.base.ServeHTTP(rw, req)
		return
	}

	// 深链（/chat/42 之类）先折叠成根请求，让 asset server 去取 index.html；
	// 不折叠的话它会 404（见 servesIndex 的注释）。
	index := req
	if req.URL.Path != "" && req.URL.Path != "/" && req.URL.Path != "/"+indexHTML {
		index = req.Clone(req.Context())
		index.URL.Path = "/"
		index.URL.RawPath = ""
	}

	buffered := &responseBuffer{header: make(http.Header)}
	h.base.ServeHTTP(buffered, index)

	// 未成功或已压缩的响应原样放行：改写 body 会破坏 gzip/br，也会盖掉真实错误页。
	origin := buffered.header.Get("Content-Type")
	if buffered.status != http.StatusOK || buffered.header.Get("Content-Encoding") != "" {
		buffered.flushTo(rw)
		return
	}

	body, ok := h.inject(buffered.body.Bytes())
	if !ok {
		buffered.flushTo(rw)
		return
	}
	// 一行可观测性日志：壳到底把那套配置发给了哪个页面。dev 与 prod 走的是同一个
	// handler（dev 时 base 是转到 vite 的反向代理），排查「前端拿不到 apiUrl」时
	// 先看这行在不在。
	slog.Info("injected desktop config",
		"path", req.URL.Path, "apiUrl", h.config.APIURL, "mode", h.config.Mode)

	for key, values := range buffered.header {
		rw.Header()[key] = values
	}
	if origin == "" {
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	}
	rw.Header().Set("Content-Length", strconv.Itoa(len(body)))
	rw.Header().Del("Content-Encoding")
	rw.Header().Del("Last-Modified")
	rw.Header().Del("ETag")
	rw.Header().Del("Accept-Ranges")
	rw.WriteHeader(http.StatusOK)
	_, _ = rw.Write(body)
}

// servesIndex 判断请求是否要拿 index.html：
// 只有 GET，且路径是根、/index.html，或（仅生产模式）一个不存在且无扩展名的深链。
//
// 深链走 SPA 回退，是因为 frontend-vue/src/router/index.ts:270 在非 file:// 协议下
// 用的是 createWebHistory()——Electron 时代靠 electron 侧的分发兜底，Wails 的
// AssetFileServerFS 不会自动回退。不回退的话 F5 一刷新就是 404。
//
// 两条必须守住的边界：
//  1. 回退前 fs.Stat 一次：dist 里确实存在无扩展名的资源（vendor/pdf/**、
//     assets/LICENSE-*），把它们当成前端路由会直接弄坏 pdf.js。
//  2. dev 模式不做回退：base 是 vite 的反向代理，vite 自己会做 history 回退，
//     而它还有一堆无扩展名的模块路径（/@vite/client、/@id/xxx）。
//     实测把 /@vite/client 当成路由换成 index.html 会让 HMR 客户端收到 HTML，
//     dev 首屏直接废掉。
func (h *configInjector) servesIndex(req *http.Request) bool {
	if req.Method != http.MethodGet {
		return false
	}
	switch req.URL.Path {
	case "", "/", "/" + indexHTML:
		return true
	}
	if h.devMode {
		return false
	}
	last := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
	if last == "" || strings.Contains(last, ".") {
		return false
	}
	_, err := fs.Stat(h.assets, strings.TrimPrefix(req.URL.Path, "/"))
	return err != nil
}

// inject 把配置脚本塞进 index.html：有占位符就替换，没有就插在 </head> 前。
//
// 顺序是硬约束：bridge 片段必须排在配置脚本**之后**。它往 window.chironDesktop 上
// 逐个挂方法，而配置脚本是整个对象赋值 —— 反过来会把方法面全抹掉（bridge 组在
// 03-bridge.md 的「实测」里点明了这条）。
func (h *configInjector) inject(body []byte) ([]byte, bool) {
	if len(body) == 0 {
		return nil, false
	}
	payload := h.config.jsonBytes()

	out := body
	if bytes.Contains(out, []byte(configPlaceholder)) {
		out = bytes.ReplaceAll(out, []byte(configPlaceholder), payload)
	} else {
		snippet := make([]byte, 0, len(scriptOpen)+len(payload)+len(scriptClose))
		snippet = append(snippet, scriptOpen...)
		snippet = append(snippet, payload...)
		snippet = append(snippet, scriptClose...)
		out = insertBeforeHead(out, snippet)
	}
	if len(h.bridgeSnippet) > 0 {
		out = insertBeforeHead(out, h.bridgeSnippet)
	}
	return out, true
}

// insertBeforeHead 在 </head> 前插入；找不到 </head>（极端情况）就前置，
// 保证脚本早于任何模块脚本执行。
func insertBeforeHead(body, snippet []byte) []byte {
	if at := bytes.Index(bytes.ToLower(body), []byte(headCloseTag)); at >= 0 {
		out := make([]byte, 0, len(body)+len(snippet))
		out = append(out, body[:at]...)
		out = append(out, snippet...)
		out = append(out, body[at:]...)
		return out
	}
	out := make([]byte, 0, len(snippet)+len(body))
	out = append(out, snippet...)
	out = append(out, body...)
	return out
}

// responseBuffer 是最小的 http.ResponseWriter 缓冲实现。
//
// 不用 net/http/httptest：那是测试包，把它挂进生产 handler 链会让二进制带上
// 测试依赖，也让 review 的人误以为这是测试代码。
type responseBuffer struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (r *responseBuffer) Header() http.Header { return r.header }

func (r *responseBuffer) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func (r *responseBuffer) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(p)
}

func (r *responseBuffer) flushTo(rw http.ResponseWriter) {
	for key, values := range r.header {
		rw.Header()[key] = values
	}
	status := r.status
	if status == 0 {
		status = http.StatusOK
	}
	rw.WriteHeader(status)
	_, _ = rw.Write(r.body.Bytes())
}
