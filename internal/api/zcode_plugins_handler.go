package api

import (
	"errors"
	"net/http"

	"github.com/JulyZ0/chiron-desktop/internal/plugins"
)

// ZcodePluginsHandler 列出 zcode 插件包与命令，并接受 git/本地目录安装。
//
// **数据源是内置根 + 用户安装根**：`plugins.ZcodeRoots()` 先用户后内置，
// 同名包用户版本优先。安装写入 `PluginDataDir()/zcode-plugins`，升级应用
// 不会覆盖。
type ZcodePluginsHandler struct{}

func NewZcodePluginsHandler() *ZcodePluginsHandler {
	return &ZcodePluginsHandler{}
}

func (h *ZcodePluginsHandler) RegisterRoutes(
	mux *http.ServeMux,
	authMW, rlMW routeMiddleware,
) {
	mux.Handle("GET /v1/zcode-plugins", authMW(rlMW(http.HandlerFunc(h.List))))
	mux.Handle("POST /v1/zcode-plugins/install", authMW(rlMW(http.HandlerFunc(h.Install))))
	mux.Handle("GET /v1/commands", authMW(rlMW(http.HandlerFunc(h.ListCommands))))
}

func (h *ZcodePluginsHandler) List(w http.ResponseWriter, r *http.Request) {
	packages := plugins.LoadAllZcodePackages(plugins.ZcodeVerifyOptions{Verify: true})
	items := make([]map[string]any, 0, len(packages))
	for _, pkg := range packages {
		items = append(items, pkg.Descriptor())
	}
	OK(w, map[string]any{"packages": items})
}

func (h *ZcodePluginsHandler) ListCommands(w http.ResponseWriter, r *http.Request) {
	items := plugins.AllZcodeCommandDescriptors()
	items = append(items, builtinCommandDescriptors()...)
	OK(w, map[string]any{"commands": items})
}

type zcodeInstallRequest struct {
	Source string `json:"source"`
	Name   string `json:"name"`
}

// Install 从 git URL 或本地目录安装一个插件包。
//
// 安装器做路径/符号链接/大小校验并维护 root/manifest.json 单清单；
// 这里只负责把可区分的错误映射成合适的 HTTP 状态。
func (h *ZcodePluginsHandler) Install(w http.ResponseWriter, r *http.Request) {
	var body zcodeInstallRequest
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}

	result, err := plugins.InstallPlugin(r.Context(), plugins.InstallRequest{
		Source: body.Source,
		Name:   body.Name,
	})
	if err != nil {
		switch {
		case errors.Is(err, plugins.ErrPluginExists):
			JSONWithCode(w, http.StatusConflict, "conflict", nil, err.Error())
		case errors.Is(err, plugins.ErrGitMissing):
			JSONWithCode(w, http.StatusServiceUnavailable, CodeServiceUnavailable, nil, err.Error())
		case errors.Is(err, plugins.ErrInvalidPluginSource):
			BadRequest(w, err.Error())
		default:
			JSONWithCode(w, http.StatusInternalServerError, "internal_error", nil, err.Error())
		}
		return
	}

	OK(w, map[string]any{
		"plugin": result.Package.Descriptor(),
		"path":   result.Path,
		"sha256": result.SHA256,
	})
}
