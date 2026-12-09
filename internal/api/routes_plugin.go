package api

import (
	"net/http"
)



func registerPluginRoutes(mux *http.ServeMux, pluginHandler *PluginHandler, authMW, rlMW routeMiddleware) {
	mux.Handle("GET /v1/plugins", authMW(rlMW(http.HandlerFunc(pluginHandler.List))))
	mux.Handle("GET /v1/plugins/builtin", authMW(rlMW(http.HandlerFunc(pluginHandler.Builtin))))
	mux.Handle("GET /v1/plugins/authorization", authMW(rlMW(http.HandlerFunc(pluginHandler.GetAuthorization))))
	mux.Handle("PUT /v1/plugins/authorization", authMW(rlMW(http.HandlerFunc(pluginHandler.SetAuthorization))))
	mux.Handle("POST /v1/plugins/{name}/approve", authMW(rlMW(http.HandlerFunc(pluginHandler.Approve))))
	mux.Handle("POST /v1/plugins/{name}/install", authMW(rlMW(http.HandlerFunc(pluginHandler.Install))))
	mux.Handle("PUT /v1/plugins/{name}", authMW(rlMW(http.HandlerFunc(pluginHandler.Update))))
	mux.Handle("POST /v1/plugins/{name}/test", authMW(rlMW(http.HandlerFunc(pluginHandler.Test))))
	mux.Handle("DELETE /v1/plugins/{name}", authMW(rlMW(http.HandlerFunc(pluginHandler.Uninstall))))

	mux.Handle("POST /v1/plugins/{name}/oauth/begin", authMW(rlMW(http.HandlerFunc(pluginHandler.BeginOAuth))))
	mux.Handle("GET /v1/plugins/{name}/oauth/status", authMW(rlMW(http.HandlerFunc(pluginHandler.OAuthStatus))))
	mux.Handle("DELETE /v1/plugins/{name}/oauth", authMW(rlMW(http.HandlerFunc(pluginHandler.RevokeOAuth))))
	mux.Handle("GET /v1/plugins/oauth/callback", rlMW(http.HandlerFunc(pluginHandler.OAuthCallback)))
}
