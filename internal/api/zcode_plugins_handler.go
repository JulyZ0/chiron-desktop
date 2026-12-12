package api

import (
	"net/http"

	"github.com/JulyZ0/chiron-desktop/internal/plugins"
)

// ZcodePluginsHandler 列出 zcode 插件包与命令。
//
// **两个方法全部 Go 原生**，不需要引擎：数据源是
// `bundled/zcode-plugins` 下的文件，不是引擎进程状态。
type ZcodePluginsHandler struct{}

func NewZcodePluginsHandler() *ZcodePluginsHandler {
	return &ZcodePluginsHandler{}
}

func (h *ZcodePluginsHandler) RegisterRoutes(
	mux *http.ServeMux,
	authMW, rlMW routeMiddleware,
) {
	mux.Handle("GET /v1/zcode-plugins", authMW(rlMW(http.HandlerFunc(h.List))))
	mux.Handle("GET /v1/commands", authMW(rlMW(http.HandlerFunc(h.ListCommands))))
}

func (h *ZcodePluginsHandler) List(w http.ResponseWriter, r *http.Request) {
	// **Go 原生**——不再走 `upstreamClient.GetJSON("/v1/plugins/zcode")`。
	//
	// 与 Python 的 `package_descriptors()` 完全对应：
	//
	//	def package_descriptors(root=None):
	//	    return [pkg.descriptor() for pkg in load_packages(root)]
	//
	// `load_packages(None)` 走 `bundled_plugins_root()`，对应本仓的
	// `plugins.ResolveZcodeRoot()`（环境变量 → 可执行文件同级 → 工作目录）。
	//
	// **不需要 Python**：这个端点的数据源是 `bundled/zcode-plugins` 下的
	// 文件，不是引擎进程状态。Python 挂掉时这个列表仍能返回。
	//
	// `LoadZcodePackages` 内部按 `manifest.json` 的 mtime 缓存，所以每次
	// 请求不会重复解析同一份清单。
	root := plugins.ResolveZcodeRoot()
	packages := plugins.LoadZcodePackages(root, plugins.ZcodeVerifyOptions{Verify: true})
	items := make([]map[string]any, 0, len(packages))
	for _, pkg := range packages {
		items = append(items, pkg.Descriptor())
	}
	OK(w, map[string]any{"packages": items})
}

func (h *ZcodePluginsHandler) ListCommands(w http.ResponseWriter, r *http.Request) {
	// **Go 原生**——不再走 `upstreamClient.GetJSON("/v1/commands")`。
	//
	// 与 Python 的 `command_descriptors()` 完全对应：
	//
	//	def command_descriptors(root=None):
	//	    return [command.descriptor() for command in load_commands(root)]
	//
	// 而 `LoadZcodeCommands` 与 Python 的 `load_commands` 逐段一致：
	// 同一个 `LoadZcodePackages` 遍历、同样的 `Loadable()` 过滤、同样的
	// `seen` 去重（先出现者赢）、同样的坏文件跳过。
	//
	// `ZcodeCommand.Descriptor()` 的 8 个字段与 Python 的
	// `command.descriptor()` 一一对应：name / plugin / version /
	// description / argument_hint / skills / template / source。
	root := plugins.ResolveZcodeRoot()
	items := plugins.ZcodeCommandDescriptors(root)
	items = append(items, builtinCommandDescriptors()...)
	OK(w, map[string]any{"commands": items})
}
