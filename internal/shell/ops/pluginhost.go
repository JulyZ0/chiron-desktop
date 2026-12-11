package ops

// pluginhost.go 迁移 plugin-host.cjs（163 行）：插件资产宿主。
//
// 隔离边界（迁到 Go 不许放宽，逐条对应源实现）：
//
//  1. 只服务「清单里登记过的插件」：必须 name 命中、license_status === 'ok'、
//     同时有 path 与 ui 对象（findSurfacePackage）。没登记的插件一律 404。
//  2. 资产只能落在插件的 ui 根目录之内：先按字符串判包含，再 realpath 判一次
//     （防符号链接跳出），最后要求是普通文件且 <= 20MB。
//  3. 每个响应都带同一套安全头：CSP（default-src 'self'、connect-src 'none'、
//     frame-src 'none'、base-uri 'none'）、nosniff、CORP same-origin、no-store。
//  4. 只读：没有写入口，没有目录列举，没有自定义协议注册以外的能力。
//
// ── 与源实现的唯一差别（inventory G9） ──────────────────────────────────────
//
// Electron 用 `protocol.registerSchemesAsPrivileged` + `ses.protocol.handle` 注册
// 特权 scheme `chiron-plugin://`，渲染端直接按该 scheme fetch。Wails v3.1.0 没有
// 「注册特权 scheme」的公开 API（只有 AssetServer + middleware），因此这里把同一套
// 解析与安全头做成一个 http.Handler：由 P4 的 asset 中间件挂在路由前缀下，
// 同时提供 RewriteURL 把写死的 `chiron-plugin://name/path` 改写成路由前缀形式。
// 隔离逻辑一行没减，变的是「怎么到达这个 handler」。

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	// PluginScheme 对应 SCHEME。
	PluginScheme = "chiron-plugin"
	// PluginMaxAssetBytes 对应 MAX_ASSET_BYTES（20MB）。
	PluginMaxAssetBytes = 20 * 1024 * 1024

	// envPluginRoot 对应 CHIRON_ZCODE_PLUGINS_PATH。
	envPluginRoot = "CHIRON_ZCODE_PLUGINS_PATH"
)

// PluginCSP 对应 CSP：与源实现逐条同值同序。
var PluginCSP = strings.Join([]string{
	"default-src 'self'",
	"script-src 'self'",
	"style-src 'self' 'unsafe-inline'",
	"img-src 'self' data:",
	"font-src 'self'",
	"connect-src 'none'",
	"frame-src 'none'",
	"object-src 'none'",
	"base-uri 'none'",
}, "; ")

// PluginMIME 对应 MIME 表。
var PluginMIME = map[string]string{
	".html":  "text/html; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".mjs":   "text/javascript; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".json":  "application/json; charset=utf-8",
	".svg":   "image/svg+xml",
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".gif":   "image/gif",
	".webp":  "image/webp",
	".woff2": "font/woff2",
	".woff":  "font/woff",
	".ttf":   "font/ttf",
	".wasm":  "application/wasm",
}

// PluginSurface 是 ui.surfaces[] 的一项。
type PluginSurface struct {
	Entry       string `json:"entry"`
	ResourceURI string `json:"resourceUri"`
}

// PluginUI 是 ui 块。
type PluginUI struct {
	Entry    string          `json:"entry"`
	Root     string          `json:"root"`
	Surfaces []PluginSurface `json:"surfaces"`
}

// PluginPackage 是清单 plugins[] 的一项（只取隔离判定与入口解析要用的字段）。
type PluginPackage struct {
	Name          string    `json:"name"`
	LicenseStatus string    `json:"license_status"`
	Path          string    `json:"path"`
	UI            *PluginUI `json:"ui"`
}

// PluginManifest 是 manifest.json 的形状。
type PluginManifest struct {
	Plugins []PluginPackage `json:"plugins"`
}

// ResolvedAsset 是 resolveAsset 的产物。
type ResolvedAsset struct {
	File string
	Pkg  PluginPackage
}

// PluginHost 是插件资产宿主。
type PluginHost struct {
	// Root 是插件根目录（含 manifest.json）。
	Root string
	// URLPrefix 是 asset 路由前缀，形如 "/plugin-assets/"（G9 的替代方案）。
	URLPrefix string
	// resourcesPath / bundledRoot 只在 PluginRoot 解析时用。
	resourcesPath string
	bundledRoot   string
}

// NewPluginHost 按源实现的解析顺序确定根目录：
// CHIRON_ZCODE_PLUGINS_PATH > <resourcesPath>/zcode-plugins > <bundledRoot>/zcode-plugins。
func NewPluginHost(resourcesPath, bundledRoot, urlPrefix string) *PluginHost {
	host := &PluginHost{resourcesPath: resourcesPath, bundledRoot: bundledRoot}
	host.Root = PluginRoot(resourcesPath, bundledRoot)
	if urlPrefix == "" {
		urlPrefix = "/plugin-assets/"
	}
	if !strings.HasPrefix(urlPrefix, "/") {
		urlPrefix = "/" + urlPrefix
	}
	if !strings.HasSuffix(urlPrefix, "/") {
		urlPrefix += "/"
	}
	host.URLPrefix = urlPrefix
	return host
}

// PluginRoot 对应 pluginRoot。
//
// 源实现的第三个回退是 `__dirname/../../bundled/zcode-plugins`（相对 electron/ 目录）；
// Go 侧没有 __dirname 语义，因此由调用方给 bundledRoot（生产传 <exe 目录>）。
func PluginRoot(resourcesPath, bundledRoot string) string {
	if override := strings.TrimSpace(os.Getenv(envPluginRoot)); override != "" {
		return override
	}
	if resourcesPath != "" {
		return filepath.Join(resourcesPath, "zcode-plugins")
	}
	return filepath.Join(bundledRoot, "bundled", "zcode-plugins")
}

// ReadManifest 对应 readManifest：读不到或形状不对返回 nil（不是空清单）。
func ReadManifest(root string) *PluginManifest {
	raw, err := os.ReadFile(filepath.Join(root, "manifest.json"))
	if err != nil {
		return nil
	}
	var manifest PluginManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil
	}
	if manifest.Plugins == nil {
		return nil
	}
	return &manifest
}

// FindSurfacePackage 对应 findSurfacePackage。
func FindSurfacePackage(root, pluginName string) *PluginPackage {
	manifest := ReadManifest(root)
	if manifest == nil {
		return nil
	}
	for index := range manifest.Plugins {
		pkg := manifest.Plugins[index]
		if pkg.Name != pluginName {
			continue
		}
		if pkg.LicenseStatus != "ok" {
			continue
		}
		if pkg.Path == "" || pkg.UI == nil {
			continue
		}
		return &manifest.Plugins[index]
	}
	return nil
}

// EntryOf 对应 entryOf：ui.entry > surfaces[0].entry > surfaces[0].resourceUri 的尾段 > index.html。
func EntryOf(pkg *PluginPackage) string {
	if pkg == nil || pkg.UI == nil {
		return "index.html"
	}
	if pkg.UI.Entry != "" {
		return pkg.UI.Entry
	}
	if len(pkg.UI.Surfaces) == 0 {
		return "index.html"
	}
	first := pkg.UI.Surfaces[0]
	if first.Entry != "" {
		return first.Entry
	}
	if first.ResourceURI != "" {
		if index := strings.LastIndex(first.ResourceURI, "/"); index >= 0 {
			if tail := first.ResourceURI[index+1:]; tail != "" {
				return tail
			}
		} else if tail := first.ResourceURI; tail != "" {
			return tail
		}
	}
	return "index.html"
}

// UIRootOf 对应 uiRootOf。
func UIRootOf(root string, pkg *PluginPackage) string {
	rel := "ui"
	if pkg != nil && pkg.UI != nil && pkg.UI.Root != "" {
		rel = pkg.UI.Root
	}
	target := pkg.Path
	return filepath.Join(root, target, rel)
}

// ResolveAsset 对应 resolveAsset：三层判断（字符串包含 → realpath → 普通文件 + 大小）。
//
// 主动加固（与源实现的差异，见交付说明）：先要求插件的 ui 根目录本身落在插件根目录之内。
// 源实现只用清单里的 `path` 拼路径，`"path": "../../.."` 这样的清单能把整个根目录
// 挪到外面去；后续的包含判断是相对 uiRoot 做的，因此拦不住这一层。合法插件不会
// （也不该）把 path 指到插件目录外，所以这条收紧不会影响任何正常清单。
func ResolveAsset(root, pluginName, assetPath string) *ResolvedAsset {
	pkg := FindSurfacePackage(root, pluginName)
	if pkg == nil {
		return nil
	}
	uiRoot := UIRootOf(root, pkg)
	if !isPathInside(root, uiRoot) {
		return nil
	}
	relative := strings.TrimLeft(assetPath, `/\`)
	if relative == "" {
		relative = EntryOf(pkg)
	}
	target := filepath.Join(uiRoot, filepath.FromSlash(relative))
	if target != uiRoot && !strings.HasPrefix(target, uiRoot+string(os.PathSeparator)) {
		return nil
	}
	realRoot, err := filepath.EvalSymlinks(uiRoot)
	if err != nil {
		return nil
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return nil
	}
	if realTarget != realRoot && !strings.HasPrefix(realTarget, realRoot+string(os.PathSeparator)) {
		return nil
	}
	// #nosec G703 —— realTarget 已 EvalSymlinks 且通过前缀校验，确认在 uiRoot 内。
	info, err := os.Stat(realTarget)
	if err != nil || !info.Mode().IsRegular() || info.Size() > PluginMaxAssetBytes {
		return nil
	}
	return &ResolvedAsset{File: realTarget, Pkg: *pkg}
}

// ContentType 对应 contentType。
func ContentType(file string) string {
	ext := strings.ToLower(filepath.Ext(file))
	if contentType, ok := PluginMIME[ext]; ok {
		return contentType
	}
	return "application/octet-stream"
}

// Handler 返回挂到 asset 路由前缀下的 http.Handler。
func (h *PluginHost) Handler() http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		h.serve(writer, request)
	})
}

// ServeScheme 处理「形如 chiron-plugin://name/path」的请求对象。
//
// 供 P4 在 asset 中间件里把改写过的 URL 交回来时使用：只要 URL.Host 是插件名、
// URL.Path 是资产路径，语义与源实现的 protocol.handle 回调完全一致。
func (h *PluginHost) ServeScheme(writer http.ResponseWriter, request *http.Request) {
	pluginName := request.URL.Host
	assetPath, err := safePathUnescape(request.URL.EscapedPath())
	if err != nil {
		http.Error(writer, "Bad Request", http.StatusBadRequest)
		return
	}
	h.writeAsset(writer, pluginName, assetPath)
}

// serve 处理挂在 URLPrefix 下的请求：第一段是插件名。
func (h *PluginHost) serve(writer http.ResponseWriter, request *http.Request) {
	path := request.URL.Path
	if !strings.HasPrefix(path, h.URLPrefix) {
		http.NotFound(writer, request)
		return
	}
	rest := strings.TrimPrefix(path, h.URLPrefix)
	segments := strings.SplitN(rest, "/", 2)
	pluginName := segments[0]
	assetPath := "/"
	if len(segments) > 1 {
		assetPath = "/" + segments[1]
	}
	h.writeAsset(writer, pluginName, assetPath)
}

// writeAsset 是 resolveAsset + 安全头 + 写盘，源实现 handleRequest 的等价物。
func (h *PluginHost) writeAsset(writer http.ResponseWriter, pluginName, assetPath string) {
	resolved := ResolveAsset(h.Root, pluginName, assetPath)
	if resolved == nil {
		http.Error(writer, "Not Found", http.StatusNotFound)
		return
	}
	file, err := os.Open(resolved.File)
	if err != nil {
		http.Error(writer, "Not Found", http.StatusNotFound)
		return
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || info.Size() > PluginMaxAssetBytes {
		http.Error(writer, "Not Found", http.StatusNotFound)
		return
	}
	header := writer.Header()
	header.Set("Content-Type", ContentType(resolved.File))
	header.Set("Content-Security-Policy", PluginCSP)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Cross-Origin-Resource-Policy", "same-origin")
	header.Set("Cache-Control", "no-store")
	writer.WriteHeader(http.StatusOK)
	_, _ = io.Copy(writer, io.LimitReader(file, PluginMaxAssetBytes))
}

// AssetURL 生成 asset 路由形式的插件地址（替代 chiron-plugin:// 写法）。
func (h *PluginHost) AssetURL(pluginName, assetPath string) string {
	trimmed := strings.TrimLeft(assetPath, "/")
	return h.URLPrefix + escapePathSegment(pluginName) + "/" + escapePathSegmentEach(trimmed)
}

// RewriteURL 把 `chiron-plugin://name/path` 改写成 asset 路由地址。
//
// G9 的落点：插件里写死的 scheme URL 不能直接 fetch，P3/P4 用它改写；
// 不认识的 URL 原样返回，绝不把别的 scheme 也改道。
func (h *PluginHost) RewriteURL(raw string) string {
	prefix := PluginScheme + "://"
	if !strings.HasPrefix(raw, prefix) {
		return raw
	}
	rest := strings.TrimPrefix(raw, prefix)
	segments := strings.SplitN(rest, "/", 2)
	name := segments[0]
	path := "/"
	if len(segments) > 1 {
		path = "/" + segments[1]
	}
	return h.AssetURL(name, path)
}

// escapePathSegmentEach 逐段转义路径，保留分隔符。
func escapePathSegmentEach(path string) string {
	segments := strings.Split(path, "/")
	for index, segment := range segments {
		segments[index] = escapePathSegment(segment)
	}
	return strings.Join(segments, "/")
}

// safePathUnescape 对应 decodeURIComponent，失败即 400。
func safePathUnescape(escaped string) (string, error) {
	if escaped == "" {
		return "/", nil
	}
	return url.PathUnescape(escaped)
}
