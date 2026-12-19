package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/JulyZ0/chiron-desktop/internal/storage"
)

type UploadHandler struct {
	authenticator *auth.Authenticator
	storageRoot   string
	store         *storage.AtomicStore
}

func NewUploadHandler(a *auth.Authenticator, storageRoot string, store *storage.AtomicStore) *UploadHandler {
	return &UploadHandler{authenticator: a, storageRoot: storageRoot, store: store}
}

const defaultChunkSize = 2 << 20

const maxKBDocSize int64 = 64 << 20

var validUploadNameRe = regexp.MustCompile(`^[^\x00-\x1f/\\]+$`)

var uuidRe = regexp.MustCompile(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$`)

func sanitizeUploadName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 255 {
		return ""
	}
	if !validUploadNameRe.MatchString(name) {
		return ""
	}
	if name == "." || name == ".." {
		return ""
	}
	name = filepath.Base(filepath.Clean(name))
	if name == "." || name == ".." {
		return ""
	}
	return name
}

func chunkObjectKey(uploadID string, idx int) (string, error) {
	if !uuidRe.MatchString(uploadID) {
		return "", fmt.Errorf("invalid upload ID: %q", uploadID)
	}
	return fmt.Sprintf("uploads/%s/chunk_%d", uploadID, idx), nil
}

func (h *UploadHandler) claimsOf(r *http.Request) (*auth.Claims, bool) {
	c := auth.GetClaims(r.Context())
	if c == nil || c.TenantID == 0 {
		return nil, false
	}
	return c, true
}

func (h *UploadHandler) Init(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claimsOf(r)
	if !ok {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	var body struct {
		Name      string `json:"name"`
		Size      int64  `json:"size"`
		MimeType  string `json:"mime_type"`
		Purpose   string `json:"purpose"`
		ParentID  string `json:"parent_id"`
		Category  string `json:"category"`
		ChunkSize int    `json:"chunk_size"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" || body.Size <= 0 {
		BadRequest(w, "name and size are required")
		return
	}
	body.Name = sanitizeUploadName(body.Name)
	if body.Name == "" {
		BadRequest(w, "invalid file name")
		return
	}
	if isExecutableMIME(body.MimeType, body.Name) {
		BadRequest(w, "file type not allowed")
		return
	}
	if ext := strings.ToLower(filepath.Ext(body.Name)); ext == ".html" || ext == ".htm" ||
		ext == ".xml" || ext == ".xhtml" || ext == ".swf" ||
		ext == ".svg" || ext == ".svgz" || ext == ".xsl" || ext == ".xslt" || ext == ".mht" {
		BadRequest(w, "file type not allowed: "+ext)
		return
	}
	if body.Purpose == "" {
		body.Purpose = "generic"
	}
	if body.Purpose != "media" && body.Purpose != "kb_doc" && body.Purpose != "generic" {
		BadRequest(w, "purpose must be media / kb_doc / generic")
		return
	}
	if body.Purpose == "kb_doc" && body.Size > maxKBDocSize {
		BadRequest(w, "kb_doc upload too large (max 64MB)")
		return
	}
	if body.Purpose == "kb_doc" {
		if body.ParentID == "" {
			BadRequest(w, "kb_doc upload requires parent_id (kb_id)")
			return
		}
		provider, ok := kbProviderOfRequest(r, body.ParentID, tenantStr(claims.TenantID))
		if !ok {
			BadRequest(w, "knowledge base not found")
			return
		}
		if !kbSuffixAllowed(provider, body.Name) {
			BadRequest(w, kbTypeRejection(provider, body.Name))
			return
		}
	}
	chunkSize := body.ChunkSize
	if chunkSize <= 0 {
		chunkSize = defaultChunkSize
	}
	if chunkSize > 64<<20 {
		chunkSize = 64 << 20
	}
	chunkCount := int((body.Size + int64(chunkSize) - 1) / int64(chunkSize))
	if chunkCount <= 0 {
		chunkCount = 1
	}

	if allowed, reason := CheckUploadAllowed(r.Context(), tenantStr(claims.TenantID), body.Size); !allowed {
		JSON(w, http.StatusRequestEntityTooLarge, APIResponse{Success: false, Error: reason})
		return
	}

	uploadID, err := id.UUID()
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "generate id failed")
		return
	}
	now := time.Now()
	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO uploads (id, tenant_id, user_id, name, size, mime_type, purpose, parent_id, category, chunk_size, chunk_count, status, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 'uploading', $12, $12)`,
		uploadID, claims.TenantID, claims.UserID, body.Name, body.Size, truncateMIME(body.MimeType), body.Purpose,
		body.ParentID, body.Category, chunkSize, chunkCount, now); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "init upload failed")
		return
	}

	OK(w, map[string]interface{}{
		"upload_id":   uploadID,
		"chunk_size":  chunkSize,
		"chunk_count": chunkCount,
	})
}

func (h *UploadHandler) PutChunk(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claimsOf(r)
	if !ok {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	extendUploadReadDeadline(w)
	uploadID := r.PathValue("id")
	idxStr := r.PathValue("index")
	idx, err := strconv.Atoi(idxStr)
	if err != nil || idx < 0 {
		BadRequest(w, "invalid chunk index")
		return
	}

	var owner string
	if err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT user_id FROM uploads WHERE id = $1 AND tenant_id = $2`, uploadID, claims.TenantID).Scan(&owner); err != nil || owner != claims.UserID {
		NotFound(w, "upload not found")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
	key, err := chunkObjectKey(uploadID, idx)
	if err != nil {
		BadRequest(w, "invalid upload id")
		return
	}
	if err := h.store.WriteStream(r.Context(), key, r.Body, -1, 0o600); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "write chunk failed")
		return
	}

	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`UPDATE uploads SET chunks_received = (
			SELECT jsonb_agg(elem)::text
			FROM (
				SELECT elem FROM jsonb_array_elements_text(
					COALESCE(NULLIF(chunks_received, '')::jsonb, '[]'::jsonb)
				) AS elem
				UNION
				SELECT $1::text AS elem
			) sub
		), updated_at = NOW()
		 WHERE id = $2 AND tenant_id = $3`, idxStr, uploadID, claims.TenantID); err != nil {
		slog.Warn("failed to record upload", "error", err)
	}
	OK(w, map[string]interface{}{"upload_id": uploadID, "index": idx, "received": true})
}

func (h *UploadHandler) GetProgress(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claimsOf(r)
	if !ok {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	uploadID := r.PathValue("id")
	var received []string
	var status string
	err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT chunks_received, status FROM uploads WHERE id = $1 AND tenant_id = $2 AND user_id = $3`, uploadID, claims.TenantID, claims.UserID).
		Scan(&received, &status)
	if err != nil {
		NotFound(w, "upload not found")
		return
	}
	chunks := make([]int, 0, len(received))
	for _, s := range received {
		if n, err := strconv.Atoi(s); err == nil {
			chunks = append(chunks, n)
		}
	}
	sort.Ints(chunks)
	OK(w, map[string]interface{}{
		"upload_id":       uploadID,
		"received_chunks": chunks,
		"status":          status,
	})
}

func (h *UploadHandler) Complete(w http.ResponseWriter, r *http.Request) {
	claims, ok := h.claimsOf(r)
	if !ok {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	uploadID := r.PathValue("id")

	var up struct {
		ID        string
		UserID    string
		Name      string
		Size      int64
		MimeType  string
		Purpose   string
		ParentID  string
		Category  string
		ChunkSize int
		ChunkCnt  int
		Received  []string
	}
	var receivedJSON string
	err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT id, user_id, name, size, mime_type, purpose, parent_id, category, chunk_size, chunk_count, chunks_received
		 FROM uploads WHERE id = $1 AND tenant_id = $2 AND user_id = $3`, uploadID, claims.TenantID, claims.UserID).
		Scan(&up.ID, &up.UserID, &up.Name, &up.Size, &up.MimeType, &up.Purpose,
			&up.ParentID, &up.Category, &up.ChunkSize, &up.ChunkCnt, &receivedJSON)
	if err != nil {
		slog.Error("query upload failed", "upload_id", uploadID, "error", err)
		NotFound(w, "upload not found")
		return
	}
	if receivedJSON != "" && receivedJSON != "[]" {
		if parseErr := json.Unmarshal([]byte(receivedJSON), &up.Received); parseErr != nil {
			slog.Warn("parse chunks_received failed", "upload_id", uploadID, "error", parseErr, "raw", receivedJSON)
			up.Received = []string{}
		}
	}
	slog.Info("upload complete check", "upload_id", uploadID, "received_count", len(up.Received), "chunk_count", up.ChunkCnt, "received_json", receivedJSON)
	if len(up.Received) != up.ChunkCnt {
		BadRequest(w, fmt.Sprintf("incomplete upload: %d/%d chunks received", len(up.Received), up.ChunkCnt))
		return
	}

	totalSize, err := h.chunkTotalSize(r.Context(), uploadID, up.ChunkCnt)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "verify chunks failed")
		return
	}
	if totalSize != up.Size {
		BadRequest(w, fmt.Sprintf("size mismatch: got %d want %d", totalSize, up.Size))
		return
	}

	stream, err := h.chunkStream(r.Context(), uploadID, up.ChunkCnt)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "merge chunks failed")
		return
	}
	defer func() { _ = stream.Close() }()

	var fileURL string
	var assetID string
	duplicateDoc := false
	switch up.Purpose {
	case "media":
		assetID, fileURL, err = h.finalizeMedia(r, tenantStr(claims.TenantID), up, stream)
	case "kb_doc":
		fileURL, duplicateDoc, err = h.finalizeKBDoc(r, tenantStr(claims.TenantID), up, stream)
	default:
		fileURL, err = h.finalizeGeneric(up, stream)
	}
	if err != nil {
		var typeErr kbUnsupportedTypeError
		if errors.As(err, &typeErr) {
			BadRequest(w, typeErr.Error())
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "finalize upload failed")
		return
	}

	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`UPDATE uploads SET status = 'completed', updated_at = NOW() WHERE id = $1 AND tenant_id = $2`, uploadID, claims.TenantID); err != nil {
		slog.Warn("failed to record upload", "error", err)
	}
	// 合并流必须先关掉再删分片：Windows 上「还有句柄打开」的文件删不掉，
	// 而这里的 defer 要等 Complete 返回才执行——于是每次分片上传都会在
	// <storage>/uploads/<id>/ 下留一堆 chunk（实测删除报 sharing violation）。
	_ = stream.Close()
	for i := 0; i < up.ChunkCnt; i++ {
		if key, kerr := chunkObjectKey(uploadID, i); kerr == nil {
			if delErr := h.store.Delete(r.Context(), key); delErr != nil {
				slog.Warn("failed to clean up uploaded chunk", "key", key, "error", delErr)
			}
		}
	}

	OK(w, map[string]interface{}{
		"upload_id": uploadID, "file_url": fileURL, "asset_id": assetID,
		"purpose": up.Purpose, "name": up.Name, "size": up.Size,
		"duplicate": duplicateDoc,
	})
}

func (h *UploadHandler) chunkStream(ctx context.Context, uploadID string, count int) (io.ReadCloser, error) {
	readers := make([]io.Reader, 0, count)
	closers := make([]io.Closer, 0, count)
	closeAll := func() {
		for _, c := range closers {
			_ = c.Close()
		}
	}
	for i := 0; i < count; i++ {
		key, err := chunkObjectKey(uploadID, i)
		if err != nil {
			closeAll()
			return nil, err
		}
		part, err := h.store.OpenStream(ctx, key)
		if err != nil {
			closeAll()
			return nil, fmt.Errorf("open chunk %d: %w", i, err)
		}
		readers = append(readers, part)
		closers = append(closers, part)
	}
	return &multiReadCloser{reader: io.MultiReader(readers...), closers: closers}, nil
}

type multiReadCloser struct {
	reader  io.Reader
	closers []io.Closer
}

func (m *multiReadCloser) Read(p []byte) (int, error) { return m.reader.Read(p) }

func (m *multiReadCloser) Close() error {
	var firstErr error
	for _, c := range m.closers {
		if err := c.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (h *UploadHandler) chunkTotalSize(ctx context.Context, uploadID string, count int) (int64, error) {
	infos, err := h.store.List(ctx, "uploads/"+uploadID+"/")
	if err != nil {
		return 0, err
	}
	sizes := make(map[string]int64, len(infos))
	for _, fi := range infos {
		sizes[filepath.Base(fi.Path)] = fi.Size
	}
	var total int64
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("chunk_%d", i)
		size, ok := sizes[name]
		if !ok {
			return 0, fmt.Errorf("chunk %d missing", i)
		}
		total += size
	}
	return total, nil
}

func (h *UploadHandler) finalizeMedia(r *http.Request, tenantID string, up struct {
	ID        string
	UserID    string
	Name      string
	Size      int64
	MimeType  string
	Purpose   string
	ParentID  string
	Category  string
	ChunkSize int
	ChunkCnt  int
	Received  []string
}, stream io.Reader) (string, string, error) {
	name := sanitizeUploadName(up.Name)
	if name == "" {
		return "", "", fmt.Errorf("invalid upload name")
	}
	assetID, err := id.UUID()
	if err != nil {
		return "", "", err
	}
	objectKey := mediaObjectKey(parseTenantID(tenantID), assetID, name)
	if err := h.store.WriteStream(r.Context(), objectKey, stream, up.Size, 0o644); err != nil {
		return "", "", err
	}

	assetType := detectType(up.MimeType)
	relPath := strings.TrimPrefix(objectKey, "media/")
	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO media_assets (id, tenant_id, user_id, type, name, file_url, file_path, mime_type, category, size, parent_id, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, NOW(), NOW())`,
		assetID, tenantID, up.UserID, assetType, up.Name, "/"+objectKey, relPath,
		truncateMIME(up.MimeType), nullableStr(up.Category), up.Size, up.ParentID); err != nil {
		return "", "", err
	}
	return assetID, "/" + objectKey, nil
}

const kbBlobPrefix = "knowledge/"

var kbUnsafeNameRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func kbStorageKey(tenantID int16, kbID, docID, name string) string {
	safe := strings.Trim(kbUnsafeNameRe.ReplaceAllString(name, "_"), "._")
	if safe == "" {
		safe = "file"
	}
	if len(safe) > 180 {
		safe = safe[:180]
	}
	return fmt.Sprintf("%d/%s/%s/%s", tenantID, kbID, docID, safe)
}

func (h *UploadHandler) finalizeKBDoc(r *http.Request, tenantID string, up struct {
	ID        string
	UserID    string
	Name      string
	Size      int64
	MimeType  string
	Purpose   string
	ParentID  string
	Category  string
	ChunkSize int
	ChunkCnt  int
	Received  []string
}, stream io.Reader) (string, bool, error) {
	if up.ParentID == "" {
		return "", false, fmt.Errorf("kb_doc upload requires parent_id (kb_id)")
	}
	var owner, provider string
	if err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT user_id, provider FROM knowledge_bases WHERE id = $1 AND tenant_id = $2`, up.ParentID, tenantID).Scan(&owner, &provider); err != nil || owner != up.UserID {
		return "", false, fmt.Errorf("knowledge base not found or not owned")
	}
	if !kbSuffixAllowed(provider, up.Name) {
		return "", false, kbUnsupportedTypeError{msg: kbTypeRejection(provider, up.Name)}
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(up.Name)), ".")
	docID, err := id.UUID()
	if err != nil {
		return "", false, err
	}
	tenant := parseTenantID(tenantID)
	storageKey := kbStorageKey(tenant, up.ParentID, docID, up.Name)
	objectPath := kbBlobPrefix + storageKey
	hasher := sha256.New()
	if err := h.store.WriteStream(r.Context(), objectPath, io.TeeReader(stream, hasher), up.Size, 0o644); err != nil {
		return "", false, fmt.Errorf("store knowledge blob: %w", err)
	}
	contentSHA := hex.EncodeToString(hasher.Sum(nil))

	var existingDocID string
	if err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT id FROM knowledge_documents
		  WHERE tenant_id = $1 AND knowledge_base_id = $2 AND content_sha256 = $3
		  LIMIT 1`, tenantID, up.ParentID, contentSHA).Scan(&existingDocID); err == nil && existingDocID != "" {
		_ = h.store.Delete(r.Context(), objectPath)
		return fmt.Sprintf("/kb/%s/documents/%s", up.ParentID, existingDocID), true, nil
	}

	_, err = db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO knowledge_documents (id, tenant_id, knowledge_base_id, user_id, name, file_type, file_size_bytes, storage_key, content_sha256, status, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'pending', NOW(), NOW())`,
		docID, tenantID, up.ParentID, up.UserID, up.Name, ext, up.Size, storageKey, contentSHA)
	if err != nil {
		_ = h.store.Delete(r.Context(), objectPath)
		return "", false, err
	}
	_, _ = db.GlobalDBManager.Exec(r.Context(),
		`UPDATE knowledge_bases
		 SET document_count = (SELECT COUNT(*) FROM knowledge_documents WHERE knowledge_base_id = $1 AND tenant_id = $2),
		     total_size_bytes = COALESCE((SELECT SUM(file_size_bytes) FROM knowledge_documents WHERE knowledge_base_id = $1 AND tenant_id = $2)::bigint, 0),
		     updated_at = NOW() WHERE id = $1 AND tenant_id = $2`, up.ParentID, tenantID)
	return fmt.Sprintf("/kb/%s/documents/%s", up.ParentID, docID), false, nil
}

func (h *UploadHandler) finalizeGeneric(up struct {
	ID        string
	UserID    string
	Name      string
	Size      int64
	MimeType  string
	Purpose   string
	ParentID  string
	Category  string
	ChunkSize int
	ChunkCnt  int
	Received  []string
}, stream io.Reader) (string, error) {
	name := sanitizeUploadName(up.Name)
	if name == "" {
		return "", fmt.Errorf("invalid upload name")
	}
	objectKey := fmt.Sprintf("uploads/final/%s/%s", up.ID, name)
	if err := h.store.WriteStream(context.Background(), objectKey, stream, up.Size, 0o644); err != nil {
		return "", err
	}
	return "/" + objectKey, nil
}

func (h *UploadHandler) RegisterRoutes(mux *http.ServeMux, authMW func(http.Handler) http.Handler, rlMW func(http.Handler) http.Handler) {
	mux.Handle("POST /v1/uploads", authMW(rlMW(http.HandlerFunc(h.Init))))
	mux.Handle("PUT /v1/uploads/{id}/chunks/{index}", authMW(http.HandlerFunc(h.PutChunk)))
	mux.Handle("GET /v1/uploads/{id}", authMW(rlMW(http.HandlerFunc(h.GetProgress))))
	mux.Handle("POST /v1/uploads/{id}/complete", authMW(rlMW(http.HandlerFunc(h.Complete))))
}
