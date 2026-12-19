package api

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
)

func (h *MediaHandler) Download(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.TenantID == 0 {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		BadRequest(w, "id is required")
		return
	}

	var filePath, fileURL, mimeType, name string
	if err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT COALESCE(file_path,''), COALESCE(file_url,''), COALESCE(mime_type,''), COALESCE(name,'')
		 FROM media_assets WHERE id=$1 AND tenant_id=$2 AND user_id=$3`,
		id, claims.TenantID, claims.UserID).Scan(&filePath, &fileURL, &mimeType, &name); err != nil {
		NotFound(w, "media asset not found")
		return
	}
	relKey, keyErr := mediaOwnedObjectKey(claims.TenantID, id, claims.UserID, filePath, fileURL, h.store)
	if keyErr != nil {
		slog.Warn("media download rejected: object key outside tenant scope",
			"asset_id", id, "tenant_id", claims.TenantID, "file_path", filePath, "error", keyErr)
		NotFound(w, "asset has no stored file")
		return
	}

	policy := mediaDownloadHeaders(mimeType, name)
	if s3 := h.s3Store(); s3 != nil {
		url, err := s3.PresignedGetURLWithResponse(r.Context(), "media/"+relKey, mediaSignTTL,
			policy.ContentType, policy.Disposition, policy.CacheControl)
		if err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "generate download url failed")
			return
		}
		http.Redirect(w, r, url, http.StatusFound)
		return
	}
	h.serveMediaFile(w, r, relKey, policy)
}

func (h *MediaHandler) Share(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.TenantID == 0 {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		BadRequest(w, "id is required")
		return
	}

	var body struct {
		ExpiresInSeconds int `json:"expires_in_seconds"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if body.ExpiresInSeconds <= 0 {
		body.ExpiresInSeconds = 900
	}
	if body.ExpiresInSeconds > 7*24*3600 {
		BadRequest(w, "expires_in_seconds must be <= 604800")
		return
	}

	var filePath, fileURL, fileName, mimeType string
	if err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT COALESCE(file_path,''), COALESCE(file_url,''), COALESCE(name,''), COALESCE(mime_type,'')
		 FROM media_assets WHERE id=$1 AND tenant_id=$2 AND user_id=$3`,
		id, claims.TenantID, claims.UserID).Scan(&filePath, &fileURL, &fileName, &mimeType); err != nil {
		NotFound(w, "media asset not found")
		return
	}
	relKey, keyErr := mediaOwnedObjectKey(claims.TenantID, id, claims.UserID, filePath, fileURL, h.store)
	if keyErr != nil {
		slog.Warn("media share rejected: object key outside tenant scope",
			"asset_id", id, "tenant_id", claims.TenantID, "file_path", filePath, "error", keyErr)
		NotFound(w, "asset has no stored file")
		return
	}

	ttl := time.Duration(body.ExpiresInSeconds) * time.Second

	inner := h.store
	if atomic, ok := h.store.(*storage.AtomicStore); ok {
		inner = atomic.LoadRaw()
	}
	s3store, ok := inner.(*storage.S3Store)
	if !ok {
		// 本地存储没有对象存储的 presigned GET，但同样能出「一段时间内可用、
		// 不要求登录态」的链接：/media/s/<id> 用的是同一套 HMAC 签名，
		// 过期时间由调用方指定。以前这里直接 400 "share links require S3"，
		// 等于本地模式下分享功能整块不可用。
		secret := mediaSignSecret()
		if secret == "" {
			InternalError(w, "media signing key unavailable")
			return
		}
		signedURL, signErr := signMediaURL(r.Context(), id, secret, claims.TenantID, claims.UserID, ttl)
		if signErr != nil {
			NotFound(w, "media asset not found")
			return
		}
		OK(w, map[string]interface{}{
			"url":        signedURL,
			"expires_at": time.Now().Add(ttl).Format(time.RFC3339),
			"expires_in": body.ExpiresInSeconds,
			"backend":    "local",
		})
		return
	}

	policy := mediaDownloadHeaders(mimeType, fileName)
	url, err := s3store.PresignedGetURLWithResponse(r.Context(), "media/"+relKey, ttl,
		policy.ContentType, policy.Disposition, policy.CacheControl)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "generate share link failed")
		return
	}
	OK(w, map[string]interface{}{
		"url":        url,
		"expires_at": time.Now().Add(ttl).Format(time.RFC3339),
		"expires_in": body.ExpiresInSeconds,
		"backend":    "s3",
	})
}
