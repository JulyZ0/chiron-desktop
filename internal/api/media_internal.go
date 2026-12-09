package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/id"
)

type internalMediaCreateRequest struct {
	TenantID      string   `json:"tenant_id"`
	UserID        string   `json:"user_id"`
	Name          string   `json:"name"`
	Type          string   `json:"type"`
	Category      string   `json:"category"`
	MimeType      string   `json:"mime_type"`
	Tags          []string `json:"tags"`
	Content       string   `json:"content"`
	ContentBase64 string   `json:"content_base64"`
}

const (
	maxInternalAssetBody  = 50 << 20
	maxInternalAssetBytes = 32 << 20
)

func decodeBase64Field(raw string) ([]byte, error) {
	compact := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, raw)
	if compact == "" {
		return nil, errors.New("content_base64 is empty")
	}
	if data, err := base64.StdEncoding.DecodeString(compact); err == nil {
		return data, nil
	}
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(compact, "="))
}

func (h *MediaHandler) InternalCreateAsset(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxInternalAssetBody)
	var body internalMediaCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			BadRequest(w, fmt.Sprintf(
				"asset too large: request body exceeds %d MB (use POST /v1/uploads for larger files)",
				maxInternalAssetBody>>20))
			return
		}
		BadRequest(w, ErrInvalidReq)
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" {
		BadRequest(w, "name is required")
		return
	}
	folders, fileName, pathErr := splitAssetPath(body.Name)
	if pathErr != nil {
		BadRequest(w, pathErr.Error())
		return
	}
	body.Name = fileName
	if body.TenantID == "" || body.UserID == "" {
		BadRequest(w, "tenant_id and user_id are required")
		return
	}

	var data []byte
	switch {
	case body.ContentBase64 != "":
		decoded, err := decodeBase64Field(body.ContentBase64)
		if err != nil {
			BadRequest(w, "content_base64 is not valid base64")
			return
		}
		data = decoded
	case body.Content != "":
		data = []byte(body.Content)
	default:
		BadRequest(w, "content or content_base64 is required")
		return
	}
	if len(data) > maxInternalAssetBytes {
		BadRequest(w, fmt.Sprintf(
			"asset too large: %d bytes (max %d MB)", len(data), maxInternalAssetBytes>>20))
		return
	}

	declaredMIME := truncateMIME(body.MimeType)
	detectedMIME := truncateMIME(http.DetectContentType(data))
	mimeType := detectedMIME
	if declaredMIME != "" && declaredMIME == detectedMIME {
		mimeType = declaredMIME
	}
	if isExecutableMIME(mimeType, body.Name) {
		BadRequest(w, "file type not allowed: "+mimeType)
		return
	}

	assetType := body.Type
	if assetType == "" {
		assetType = detectType(mimeType)
	}

	assetID, err := id.UUID()
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "generate id failed")
		return
	}
	objectKey := mediaObjectKey(parseTenantID(body.TenantID), assetID, sanitizeUploadName(body.Name))

	if err := h.store.Write(r.Context(), objectKey, data); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "save file failed")
		return
	}
	fileURL := h.objectURL(objectKey)

	tenantID := parseTenantID(body.TenantID)
	tx, err := db.GlobalDBManager.Begin(r.Context())
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "begin transaction failed")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	parentID, err := ensureFolderChain(r.Context(), tx, tenantID, body.UserID, "", folders)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "create folder chain failed")
		return
	}

	if _, err := tx.Exec(r.Context(),
		`INSERT INTO media_assets (id, tenant_id, user_id, type, name, file_url, file_path, mime_type, category, tags, size, parent_id, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NOW(), NOW())`,
		assetID, tenantID, body.UserID, assetType, body.Name, fileURL, objectKey,
		mimeType, nullableStr(body.Category), strings.Join(body.Tags, ","), len(data), parentID); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "create asset failed")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "commit failed")
		return
	}

	slog.Info("internal media asset created", "asset_id", assetID, "tenant_id", body.TenantID,
		"type", assetType, "size", len(data), "folders", len(folders))
	OK(w, map[string]interface{}{
		"id":        assetID,
		"name":      body.Name,
		"type":      assetType,
		"file_url":  fileURL,
		"size":      len(data),
		"parent_id": parentID,
		"path":      strings.Join(append(append([]string{}, folders...), body.Name), "/"),
	})
}
