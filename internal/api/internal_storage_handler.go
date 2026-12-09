package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/JulyZ0/chiron-desktop/internal/storage"
)

const agentFilePrefix = "agent-files"

const (
	maxListDepth   = 8
	maxListEntries = 5000
)

type InternalStorageHandler struct {
	store *storage.AtomicStore
}

func NewInternalStorageHandler(store *storage.AtomicStore) *InternalStorageHandler {
	return &InternalStorageHandler{store: store}
}

type storageWriteRequest struct {
	TenantID   string `json:"tenant_id"`
	UserID     string `json:"user_id"`
	Path       string `json:"path"`
	Content    string `json:"content"`
	ContentB64 string `json:"content_b64"`
}

type storagePathRequest struct {
	TenantID string `json:"tenant_id"`
	UserID   string `json:"user_id"`
	Path     string `json:"path"`
}

func sanitizeSegment(segment string) string {
	var b strings.Builder
	for _, r := range segment {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		return "unknown"
	}
	return out
}

func (h *InternalStorageHandler) resolveKey(tenantID, userID, rel string) (string, error) {
	normalized := strings.ReplaceAll(rel, "\\", "/")

	for _, segment := range strings.Split(normalized, "/") {
		if segment == ".." {
			return "", fmt.Errorf("path escapes namespace: %q", rel)
		}
	}

	cleaned := path.Clean("/" + normalized)
	trimmed := strings.TrimPrefix(cleaned, "/")
	if trimmed == "" {
		return "", fmt.Errorf("empty path")
	}
	return path.Join(agentFilePrefix, sanitizeSegment(tenantID), sanitizeSegment(userID), trimmed), nil
}

func (h *InternalStorageHandler) baseKey(tenantID, userID string) string {
	return path.Join(agentFilePrefix, sanitizeSegment(tenantID), sanitizeSegment(userID))
}

func (h *InternalStorageHandler) available(w http.ResponseWriter) bool {
	if h == nil || h.store == nil {
		http.Error(w, "storage backend not configured", http.StatusServiceUnavailable)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Warn("internal storage response encode failed", "error", err)
	}
}

func (h *InternalStorageHandler) StorageRead(w http.ResponseWriter, r *http.Request) {
	if !h.available(w) {
		return
	}
	q := r.URL.Query()
	key, err := h.resolveKey(q.Get("tenant_id"), q.Get("user_id"), q.Get("path"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	data, err := h.store.Read(context.WithoutCancel(r.Context()), key)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	if utf8.Valid(data) {
		writeJSON(w, http.StatusOK, map[string]any{
			"path": q.Get("path"), "content": string(data), "encoding": "utf-8", "size": len(data),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": q.Get("path"), "content": base64.StdEncoding.EncodeToString(data), "encoding": "base64", "size": len(data),
	})
}

func (h *InternalStorageHandler) StorageWrite(w http.ResponseWriter, r *http.Request) {
	if !h.available(w) {
		return
	}
	var req storageWriteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json body", http.StatusBadRequest)
		return
	}
	key, err := h.resolveKey(req.TenantID, req.UserID, req.Path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var payload []byte
	if req.ContentB64 != "" {
		decoded, err := base64.StdEncoding.DecodeString(req.ContentB64)
		if err != nil {
			http.Error(w, "invalid content_b64", http.StatusBadRequest)
			return
		}
		payload = decoded
	} else {
		payload = []byte(req.Content)
	}

	if err := h.store.Write(context.WithoutCancel(r.Context()), key, payload); err != nil {
		slog.Warn("internal storage write failed", "key", key, "error", err)
		http.Error(w, "write failed", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": req.Path, "size": len(payload)})
}

func (h *InternalStorageHandler) StorageList(w http.ResponseWriter, r *http.Request) {
	if !h.available(w) {
		return
	}
	q := r.URL.Query()
	base := h.baseKey(q.Get("tenant_id"), q.Get("user_id"))
	prefix := strings.Trim(path.Clean("/"+strings.ReplaceAll(q.Get("prefix"), "\\", "/")), "/")

	var infos []storage.FileInfo
	h.walk(context.WithoutCancel(r.Context()), base, 0, &infos)

	files := make([]map[string]any, 0, len(infos))
	for _, info := range infos {
		normalizedPath := strings.ReplaceAll(info.Path, "\\", "/")
		rel := strings.TrimPrefix(normalizedPath, base+"/")
		if rel == normalizedPath {
			continue
		}
		if prefix != "" && prefix != "." && !strings.HasPrefix(rel, prefix) {
			continue
		}
		files = append(files, map[string]any{
			"path": rel, "size": info.Size, "is_dir": info.IsDir, "modified": info.Modified,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

func (h *InternalStorageHandler) walk(ctx context.Context, key string, depth int, out *[]storage.FileInfo) {
	if depth > maxListDepth || len(*out) >= maxListEntries {
		return
	}
	infos, err := h.store.List(ctx, key)
	if err != nil {
		return
	}
	for _, info := range infos {
		*out = append(*out, info)
		if len(*out) >= maxListEntries {
			return
		}
		if info.IsDir {
			h.walk(ctx, info.Path, depth+1, out)
		}
	}
}

func (h *InternalStorageHandler) StorageDelete(w http.ResponseWriter, r *http.Request) {
	if !h.available(w) {
		return
	}
	var req storagePathRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json body", http.StatusBadRequest)
		return
	}
	key, err := h.resolveKey(req.TenantID, req.UserID, req.Path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := h.store.Delete(context.WithoutCancel(r.Context()), key); err != nil {
		slog.Warn("internal storage delete failed", "key", key, "error", err)
		http.Error(w, "delete failed", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": req.Path, "deleted": true})
}
