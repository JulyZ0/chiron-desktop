package api

import (
	"log/slog"
	"net/http"
	"net/url"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
)

const (
	audioTranscribePath   = "/v1/audio/transcribe"
	audioAvailabilityPath = "/v1/audio/availability"

	audioMaxBodyBytes = 26 << 20
)

func audioIdentityQuery(claims *auth.Claims) string {
	q := url.Values{}
	q.Set("user_id", claims.UserID)
	q.Set("tenant_id", tenantStr(claims.TenantID))
	return q.Encode()
}

func AudioTranscribeHandler(upstreamClient *engine.UpstreamClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil || claims.UserID == "" || claims.TenantID == 0 {
			Unauthorized(w, "missing tenant context")
			return
		}
		if upstreamClient == nil {
			ServiceUnavailable(w, "python engine not available")
			return
		}
		extendUploadReadDeadline(w)
		if r.ContentLength > audioMaxBodyBytes {
			JSON(w, http.StatusRequestEntityTooLarge, APIResponse{Success: false, Error: "audio too large"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, audioMaxBodyBytes)

		slog.Info("audio transcribe proxy",
			"tenant_id", claims.TenantID,
			"user_id", claims.UserID,
			"content_length", r.ContentLength,
		)

		upstreamClient.ForwardRequest(w, r, audioTranscribePath+"?"+audioIdentityQuery(claims))
	}
}

func AudioAvailabilityHandler(upstreamClient *engine.UpstreamClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil || claims.UserID == "" || claims.TenantID == 0 {
			Unauthorized(w, "missing tenant context")
			return
		}
		if upstreamClient == nil {
			ServiceUnavailable(w, "python engine not available")
			return
		}
		upstreamClient.ForwardRequest(w, r, audioAvailabilityPath+"?"+audioIdentityQuery(claims))
	}
}
