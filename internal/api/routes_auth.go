package api

import (
	"net/http"
)



func registerAuthRoutes(mux *http.ServeMux, authHandler *AuthHandler, authMW, rlMW routeMiddleware) {
	mux.Handle("POST /v1/auth/login", rlMW(http.HandlerFunc(authHandler.Login)))
	mux.Handle("POST /v1/auth/register", rlMW(http.HandlerFunc(authHandler.Register)))
	mux.Handle("POST /v1/auth/refresh", rlMW(http.HandlerFunc(authHandler.Refresh)))
	mux.Handle("POST /v1/auth/invite/accept", rlMW(http.HandlerFunc(AcceptInvite)))
	mux.Handle("POST /v1/auth/logout", authMW(rlMW(http.HandlerFunc(authHandler.Logout))))
	mux.Handle("GET /v1/auth/session", rlMW(http.HandlerFunc(authHandler.Session)))
	if authHandler.cfg != nil && authHandler.cfg.LocalBootstrap {
		mux.Handle("POST /v1/auth/session", rlMW(http.HandlerFunc(authHandler.LocalBootstrapSession)))
	}
	mux.Handle("GET /v1/auth/profile", authMW(rlMW(http.HandlerFunc(authHandler.Profile))))
	mux.Handle("PUT /v1/auth/profile", authMW(rlMW(http.HandlerFunc(authHandler.UpdateProfile))))
	mux.Handle("POST /v1/auth/password", authMW(rlMW(http.HandlerFunc(authHandler.ChangePassword))))
}
