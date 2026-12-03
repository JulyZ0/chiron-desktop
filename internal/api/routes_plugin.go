package api

import (
	"net/http"
)

// routes_plugin.go —— 插件的路由注册。
// 由 gateway_router.go 按业务域拆分而来（纯移动：函数签名、函数体、调用点一字未改）。

// ── Plugins ──

func registerPluginRoutes(mux *http.ServeMux, pluginHandler *PluginHandler, authMW, rlMW routeMiddleware) {
	// Plugins (auth + rate limited)
	mux.Handle("GET /v1/plugins", authMW(rlMW(http.HandlerFunc(pluginHandler.List))))
	// 内置插件清单（含不可用项）：插件页据此展示 xerj 等“随应用分发”的插件与修复提示。
	mux.Handle("GET /v1/plugins/builtin", authMW(rlMW(http.HandlerFunc(pluginHandler.Builtin))))
	// 用户级授权：总开关（authorization）+ 每插件一次性授权（approve）。
	mux.Handle("GET /v1/plugins/authorization", authMW(rlMW(http.HandlerFunc(pluginHandler.GetAuthorization))))
	mux.Handle("PUT /v1/plugins/authorization", authMW(rlMW(http.HandlerFunc(pluginHandler.SetAuthorization))))
	mux.Handle("POST /v1/plugins/{name}/approve", authMW(rlMW(http.HandlerFunc(pluginHandler.Approve))))
	mux.Handle("POST /v1/plugins/{name}/install", authMW(rlMW(http.HandlerFunc(pluginHandler.Install))))
	mux.Handle("PUT /v1/plugins/{name}", authMW(rlMW(http.HandlerFunc(pluginHandler.Update))))
	mux.Handle("POST /v1/plugins/{name}/test", authMW(rlMW(http.HandlerFunc(pluginHandler.Test))))
	mux.Handle("DELETE /v1/plugins/{name}", authMW(rlMW(http.HandlerFunc(pluginHandler.Uninstall))))
}
