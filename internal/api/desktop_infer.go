package api

import (
	"log/slog"
	"net/http"
	"net/url"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

const (
	desktopInferPath = "/v1/desktop/infer"

	desktopInferMaxBodyBytes = 16 << 20
)

func DesktopInferHandler(upstreamClient *engine.UpstreamClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil || claims.UserID == "" || claims.TenantID == 0 {
			Unauthorized(w, "missing tenant context")
			return
		}
		if upstreamClient == nil {
			InternalError(w, "python engine not available")
			return
		}
		if r.ContentLength > desktopInferMaxBodyBytes {
			JSON(w, http.StatusRequestEntityTooLarge, APIResponse{Success: false, Error: "request body too large"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, desktopInferMaxBodyBytes)

		q := url.Values{}
		q.Set("user_id", claims.UserID)
		q.Set("tenant_id", tenantStr(claims.TenantID))

		slog.Info("desktop infer proxy",
			"tenant_id", claims.TenantID,
			"user_id", claims.UserID,
			"content_length", r.ContentLength,
		)

		upstreamClient.ForwardRequest(w, r, desktopInferPath+"?"+q.Encode())
	}
}
