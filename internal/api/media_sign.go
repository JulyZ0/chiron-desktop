package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
)

const mediaSignTTL = 15 * time.Minute

func mediaSignSecret() string {
	if v := os.Getenv("MEDIA_SIGN_SECRET"); len(v) >= 16 {
		return v
	}
	if app := os.Getenv("APP_SECRET"); len(app) >= 8 {
		sum := sha256.Sum256([]byte("chiron-media-sign:" + app))
		return hex.EncodeToString(sum[:])
	}
	return ""
}

func signMediaURL(
	ctx context.Context,
	assetID, secret string,
	tenantID int16,
	userID string,
	ttl time.Duration,
) (string, error) {
	var filePath string
	if err := db.GlobalDBManager.QueryRow(ctx,
		`SELECT COALESCE(file_path, '') FROM media_assets WHERE id = $1 AND tenant_id = $2 AND user_id = $3`,
		assetID, tenantID, userID).Scan(&filePath); err != nil {
		return "", err
	}

	ext := filepath.Ext(filePath)

	if ttl <= 0 {
		ttl = mediaSignTTL
	}
	exp := time.Now().Add(ttl).Unix()
	sig := mediaHMAC(secret, assetID, tenantStr(tenantID), userID, exp)

	signedURL := "/media/s/" + assetID
	if ext != "" {
		signedURL += ext
	}
	signedURL += "?exp=" + strconv.FormatInt(exp, 10) +
		"&t=" + url.QueryEscape(tenantStr(tenantID)) +
		"&u=" + url.QueryEscape(userID) +
		"&sig=" + sig

	return signedURL, nil
}

func mediaHMAC(secret, assetID, tenantID, userID string, exp int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(assetID + "|" + tenantID + "|" + userID + "|" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

func (h *MediaHandler) SignMedia(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.TenantID == 0 {
		Unauthorized(w, "missing tenant context")
		return
	}
	assetID := r.PathValue("id")
	if assetID == "" {
		BadRequest(w, "id is required")
		return
	}
	secret := mediaSignSecret()
	if secret == "" {
		InternalError(w, "media signing key unavailable")
		return
	}
	signedURL, err := signMediaURL(r.Context(), assetID, secret, claims.TenantID, claims.UserID, mediaSignTTL)
	if err != nil {
		NotFound(w, "media asset not found")
		return
	}
	OK(w, map[string]interface{}{"url": signedURL})
}

func (h *MediaHandler) ServeSignedMedia(w http.ResponseWriter, r *http.Request) {
	rawAssetID := r.PathValue("assetID")
	assetID := strings.TrimSuffix(rawAssetID, filepath.Ext(rawAssetID))

	expStr := r.URL.Query().Get("exp")
	sig := r.URL.Query().Get("sig")
	tenantID := r.URL.Query().Get("t")
	userID := r.URL.Query().Get("u")
	if assetID == "" || expStr == "" || sig == "" || tenantID == "" || userID == "" {
		http.Error(w, "missing signature params", http.StatusBadRequest)
		return
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		http.Error(w, "link expired", http.StatusForbidden)
		return
	}
	secret := mediaSignSecret()
	if secret == "" {
		http.Error(w, "media signing unavailable", http.StatusServiceUnavailable)
		return
	}
	if !hmac.Equal([]byte(sig), []byte(mediaHMAC(secret, assetID, tenantID, userID, exp))) {
		http.Error(w, "invalid signature", http.StatusForbidden)
		return
	}
	var filePath, fileURL, mimeType, assetName string
	if err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT COALESCE(file_path, ''), COALESCE(file_url, ''), COALESCE(mime_type, ''), COALESCE(name, '')
		 FROM media_assets WHERE id = $1 AND tenant_id = $2 AND user_id = $3`,
		assetID, tenantID, userID).Scan(&filePath, &fileURL, &mimeType, &assetName); err != nil {
		slog.Error("ServeSignedMedia: asset not found", "assetID", assetID)
		http.Error(w, "media not found", http.StatusNotFound)
		return
	}

	relKey, keyErr := mediaOwnedObjectKey(parseTenantID(tenantID), assetID, userID, filePath, fileURL, h.store)
	if keyErr != nil {
		slog.Warn("ServeSignedMedia: object key outside tenant scope",
			"assetID", assetID, "tenant", tenantID, "file_path", filePath, "error", keyErr)
		http.Error(w, "media not found", http.StatusForbidden)
		return
	}

	policy := mediaDownloadHeaders(mimeType, assetName)

	if s3 := h.s3Store(); s3 != nil {
		url, perr := s3.PresignedGetURLWithResponse(r.Context(), "media/"+relKey, mediaSignTTL,
			policy.ContentType, policy.Disposition, policy.CacheControl)
		if perr != nil {
			slog.Error("ServeSignedMedia: presign failed", "assetID", assetID, "error", perr)
			http.Error(w, "media unavailable", http.StatusBadGateway)
			return
		}
		http.Redirect(w, r, url, http.StatusFound)
		return
	}

	h.serveMediaFile(w, r, relKey, policy)
}

func (h *MediaHandler) serveMediaFile(w http.ResponseWriter, r *http.Request, relKey string, policy mediaDownloadPolicy) {
	full := filepath.Join(h.mediaRoot(), filepath.FromSlash(relKey))
	root := filepath.Clean(h.mediaRoot())
	clean := filepath.Clean(full)
	if clean != root && !strings.HasPrefix(clean, root+string(os.PathSeparator)) {
		http.Error(w, "invalid path", http.StatusForbidden)
		return
	}

	w.Header().Set("Accept-Ranges", "bytes")
	applyMediaHeaders(w.Header(), policy)

	http.ServeFile(w, r, clean)
}

func (h *MediaHandler) mediaRoot() string {
	return h.root
}

func (h *MediaHandler) s3Store() *storage.S3Store {
	if h.store == nil {
		return nil
	}
	inner := h.store
	if atomic, ok := inner.(*storage.AtomicStore); ok {
		inner = atomic.LoadRaw()
	}
	if s3, ok := inner.(*storage.S3Store); ok {
		return s3
	}
	return nil
}
