package api

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
	"github.com/JulyZ0/chiron-desktop/internal/textlimit"
)

func (h *MediaHandler) Upload(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.TenantID == 0 {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	tenantID := claims.TenantID
	extendUploadReadDeadline(w)

	const maxInlineUpload = 50 << 20
	r.Body = http.MaxBytesReader(w, r.Body, maxInlineUpload)
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		slog.Warn("parse multipart form failed", "error", err, "content_type", r.Header.Get("Content-Type"), "content_length", r.ContentLength)
		BadRequest(w, "file too large or invalid form")
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		slog.Warn("get form file failed", "error", err, "form_keys", r.MultipartForm.File)
		BadRequest(w, "file is required")
		return
	}
	defer file.Close()

	fileSize := header.Size
	head := make([]byte, 512)
	n, err := io.ReadFull(file, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		logAndRespond(w, err, http.StatusInternalServerError, "read file failed")
		return
	}
	head = head[:n]

	declaredMIME := truncateMIME(header.Header.Get("Content-Type"))
	detectedMIME := truncateMIME(http.DetectContentType(head))
	mimeType := detectedMIME
	if declaredMIME != "" && declaredMIME == detectedMIME {
		mimeType = declaredMIME
	}
	if isExecutableMIME(mimeType, header.Filename) {
		BadRequest(w, "file type not allowed: "+mimeType)
		return
	}
	assetType := detectType(mimeType)
	category := r.FormValue("category")
	parentID := r.FormValue("parent_id")

	name := r.FormValue("name")
	if name == "" {
		name = header.Filename
	}

	if allowed, reason := CheckUploadAllowed(r.Context(), tenantStr(tenantID), fileSize); !allowed {
		JSON(w, http.StatusRequestEntityTooLarge, APIResponse{Success: false, Error: reason})
		return
	}

	assetID, err := id.UUID()
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "generate id failed")
		return
	}
	_, err = db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO media_assets (id, tenant_id, user_id, type, name, file_url, mime_type, category, size, parent_id, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, '', $6, $7, $8, $9, NOW(), NOW())`,
		assetID, tenantID, claims.UserID, assetType, name, mimeType, nullableStr(category), fileSize, parentID,
	)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "create asset failed")
		return
	}

	objectKey := mediaObjectKey(tenantID, assetID, sanitizeUploadName(name))
	stream := io.MultiReader(bytes.NewReader(head), file)
	if err := h.store.WriteStream(r.Context(), objectKey, stream, fileSize, 0o644); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "save file failed")
		return
	}
	fileURL := h.objectURL(objectKey)

	_, err = db.GlobalDBManager.Exec(r.Context(),
		`UPDATE media_assets SET file_url = $1, file_path = $2 WHERE id = $3 AND tenant_id = $4`,
		fileURL, objectKey, assetID, tenantID)
	if err != nil {
		slog.Warn("update file_url/file_path", "error", err)
	}

	OK(w, map[string]string{
		"id": assetID, "name": name, "type": assetType,
		"file_url": fileURL, "size": fmt.Sprintf("%d", fileSize),
	})
}

func (h *MediaHandler) PresignUpload(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name     string `json:"name"`
		Type     string `json:"type"`
		Category string `json:"category"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if body.Name == "" {
		BadRequest(w, "name is required")
		return
	}
	if sanitizeUploadName(body.Name) == "" {
		BadRequest(w, "invalid name")
		return
	}
	if body.Type == "" {
		body.Type = "file"
	}
	if body.Category == "" {
		body.Category = "upload"
	}

	inner := h.store
	if atomic, ok := h.store.(*storage.AtomicStore); ok {
		inner = atomic.LoadRaw()
	}
	s3store, ok := inner.(*storage.S3Store)
	if !ok {
		InternalError(w, "presigned upload requires S3 storage backend")
		return
	}

	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.TenantID == 0 {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	assetID, err := id.UUID()
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "generate id failed")
		return
	}
	objectKey := mediaObjectKey(claims.TenantID, assetID, sanitizeUploadName(body.Name))
	fileURL := s3store.ObjectURL(objectKey)

	presignedURL, err := s3store.PresignedPutURL(r.Context(), objectKey, 15*time.Minute)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "generate presigned url failed")
		return
	}

	OK(w, map[string]string{
		"id":            assetID,
		"name":          body.Name,
		"type":          body.Type,
		"category":      body.Category,
		"file_url":      fileURL,
		"presigned_url": presignedURL,
		"expires_in":    "900",
	})
}

func (h *MediaHandler) CompleteUpload(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.TenantID == 0 {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	tenantID := claims.TenantID

	var body struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Type     string `json:"type"`
		FileURL  string `json:"file_url"`
		Category string `json:"category"`
		Size     int64  `json:"size"`
		MimeType string `json:"mime_type"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if !uuidRe.MatchString(body.ID) {
		BadRequest(w, "id (upload session) is required and must be a UUID")
		return
	}
	if body.Type == "" {
		body.Type = "file"
	}

	objectKey, keyErr := resolveSessionObjectKey(tenantID, body.ID, body.Name, body.FileURL, h.store)
	if keyErr != nil {
		slog.Warn("complete upload rejected: object key does not match upload session",
			"tenant_id", tenantID, "asset_id", body.ID, "file_url", body.FileURL, "error", keyErr)
		BadRequest(w, "file_url does not match the upload session object key")
		return
	}

	mimeType := truncateMIME(baseMime(body.MimeType))
	sniffed, sniffErr := sniffStoredObject(r.Context(), h.store, objectKey)
	if sniffErr != nil {
		slog.Warn("complete upload rejected: uploaded object not readable",
			"tenant_id", tenantID, "asset_id", body.ID, "object_key", objectKey, "error", sniffErr)
		BadRequest(w, "uploaded object not found; upload the file before completing")
		return
	}
	if isExecutableMIME(sniffed, body.Name) || isActiveContentMIME(sniffed) {
		BadRequest(w, "file type not allowed: "+sniffed)
		return
	}
	mimeType = sniffed

	assetID := body.ID
	fileURL := h.objectURL(objectKey)
	_, err := db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO media_assets (id, tenant_id, user_id, type, name, file_url, file_path, mime_type, category, size, parent_id, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, '', NOW(), NOW())`,
		assetID, tenantID, claims.UserID, body.Type, body.Name, fileURL, objectKey, mimeType, nullableStr(body.Category), body.Size)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "create asset failed")
		return
	}

	OK(w, map[string]string{"id": assetID, "name": body.Name, "file_url": fileURL})
}

func detectType(mime string) string {
	if strings.HasPrefix(mime, "image/") {
		return "image"
	}
	if strings.HasPrefix(mime, "video/") {
		return "video"
	}
	if strings.HasPrefix(mime, "audio/") {
		return "audio"
	}
	if strings.Contains(mime, "pdf") || strings.Contains(mime, "document") {
		return "document"
	}
	return "file"
}

func truncateMIME(mime string) string {
	return textlimit.Bytes(mime, 64)
}

func isExecutableMIME(mime string, fileName string) bool {
	m := strings.ToLower(strings.TrimSpace(mime))
	if i := strings.Index(m, ";"); i >= 0 {
		m = strings.TrimSpace(m[:i])
	}
	switch m {
	case "application/x-msdownload",
		"application/x-msdos-program",
		"application/x-msi",
		"application/x-sh",
		"application/x-shar",
		"application/x-csh",
		"application/x-bat",
		"application/x-batch",
		"application/vnd.microsoft.portable-executable",
		"application/x-elf",
		"application/x-executable",
		"application/x-mach-o-executable",
		"application/x-mach-binary":
		return true
	}
	if m == "application/octet-stream" || m == "" || m == "text/plain" || m == "text/html" {
		ext := strings.ToLower(filepath.Ext(fileName))
		switch ext {
		case ".exe", ".dll", ".msi", ".sh", ".bat", ".cmd", ".com", ".scr",
			".so", ".dylib", ".app", ".jar", ".class", ".py", ".rb", ".pl",
			".ps1", ".vbs", ".wsf", ".htm", ".html",
			".svg", ".svgz", ".xhtml", ".xht", ".xml", ".xsl", ".xslt",
			".mhtml", ".mht", ".swf":
			return true
		}
	}
	return false
}
