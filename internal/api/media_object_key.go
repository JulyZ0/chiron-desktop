package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/storage"
)

var (
	errMediaKeyMalformed  = errors.New("media object key malformed")
	errMediaKeyNotSession = errors.New("media object key does not match upload session")
	errMediaKeyNotTenant  = errors.New("media object key outside tenant scope")
)

func mediaObjectKeyPrefix(tenantID int16) string {
	return "media/" + tenantStr(tenantID) + "/"
}

func cleanObjectKey(key string) (string, error) {
	key = strings.TrimPrefix(strings.TrimSpace(key), "/")
	if key == "" {
		return "", errMediaKeyMalformed
	}
	if strings.Contains(key, "\\") || strings.Contains(key, "\x00") {
		return "", errMediaKeyMalformed
	}
	if path.Clean(key) != key || strings.Contains(key, "..") {
		return "", errMediaKeyMalformed
	}
	return key, nil
}

func deriveSessionObjectKey(tenantID int16, assetID, rawName string) (string, error) {
	if tenantID == 0 || !uuidRe.MatchString(assetID) {
		return "", errMediaKeyMalformed
	}
	name := sanitizeUploadName(rawName)
	if name == "" {
		return "", errMediaKeyMalformed
	}
	return mediaObjectKey(tenantID, assetID, name), nil
}

func localObjectKeyFromURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "//") || strings.Contains(raw, "://") {
		return "", errMediaKeyMalformed
	}
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	if !strings.HasPrefix(raw, "/media/") {
		return "", errMediaKeyMalformed
	}
	return cleanObjectKey(strings.TrimPrefix(raw, "/"))
}

func objectKeyFromFileURL(fileURL string, store storage.FileStore) (string, error) {
	inner := store
	if atomic, ok := store.(*storage.AtomicStore); ok {
		inner = atomic.LoadRaw()
	}
	switch s := inner.(type) {
	case *storage.S3Store:
		return s.ObjectKeyFromURL(fileURL)
	case *storage.LocalStore:
		return localObjectKeyFromURL(fileURL)
	case nil:
		return "", errMediaKeyMalformed
	default:
		return "", errMediaKeyMalformed
	}
}

func resolveSessionObjectKey(tenantID int16, assetID, rawName, fileURL string, store storage.FileStore) (string, error) {
	expected, err := deriveSessionObjectKey(tenantID, assetID, rawName)
	if err != nil {
		return "", err
	}
	provided, err := objectKeyFromFileURL(fileURL, store)
	if err != nil {
		return "", err
	}
	if provided != expected {
		return "", errMediaKeyNotSession
	}
	if err := requireTenantObjectKey(tenantID, expected); err != nil {
		return "", err
	}
	return expected, nil
}

func requireTenantObjectKey(tenantID int16, key string) error {
	if tenantID == 0 {
		return errMediaKeyNotTenant
	}
	clean, err := cleanObjectKey(key)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(clean, mediaObjectKeyPrefix(tenantID)) {
		return errMediaKeyNotTenant
	}
	return nil
}

func mediaOwnedObjectKey(tenantID int16, assetID, userID, filePath, fileURL string, store storage.FileStore) (string, error) {
	candidate := strings.TrimSpace(filePath)
	if candidate == "" {
		derived, err := objectKeyFromFileURL(fileURL, store)
		if err != nil {
			return "", err
		}
		candidate = derived
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(candidate, "/"), "media/")
	rel, err := cleanObjectKey(rel)
	if err != nil {
		return "", err
	}
	tenantSeg := tenantStr(tenantID)
	if strings.HasPrefix(rel, tenantSeg+"/") {
		if !strings.HasPrefix(rel, tenantSeg+"/"+assetID+"/") {
			return "", errMediaKeyNotTenant
		}
		return rel, nil
	}
	if userID != "" && strings.HasPrefix(rel, "u_"+userID+"/") {
		return rel, nil
	}
	return "", errMediaKeyNotTenant
}

// mediaStoreKey 把库里 `file_path` 的两种历史写法归一成 store 的对象键。
//
// 为什么需要它：media_assets.file_path 里同时存在两种格式——
//
//	media/<tenant>/<asset>/<name>   上传/内部创建写的（相对存储根）
//	<tenant>/<asset>/<name>         chunk 上传（uploads.go finalizeMedia）与
//	                                Python 引擎时代的行（相对媒体根）
//
// FileStore 的根是**存储根**（媒体根是它的 `media` 子目录），所以后一种必须
// 补上 `media/` 前缀。少这一步的后果不是报错而是静默失败：复制会 open 一个
// 不存在的路径（留下一条读不到字节的幽灵资产），删除会 os.Remove 失败并把
// 文件永久留在磁盘上。
func mediaStoreKey(filePath, fileURL string, store storage.FileStore) (string, error) {
	key := strings.TrimPrefix(strings.TrimSpace(filePath), "/")
	if key == "" {
		if strings.TrimSpace(fileURL) == "" {
			return "", errMediaKeyMalformed
		}
		derived, err := objectKeyFromFileURL(fileURL, store)
		if err != nil {
			return "", err
		}
		return derived, nil
	}
	if strings.HasPrefix(key, "media/") {
		return cleanObjectKey(key)
	}
	return cleanObjectKey("media/" + key)
}

func sniffStoredObject(ctx context.Context, store storage.FileStore, objectKey string) (string, error) {
	if store == nil {
		return "", errMediaKeyMalformed
	}
	rc, err := store.OpenStream(ctx, objectKey)
	if err != nil {
		return "", err
	}
	defer func() { _ = rc.Close() }()
	head := make([]byte, 512)
	n, err := io.ReadFull(rc, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", err
	}
	return truncateMIME(http.DetectContentType(head[:n])), nil
}

const mediaPrivateCacheControl = "private, no-store"

type mediaDownloadPolicy struct {
	ContentType  string
	Disposition  string
	Attachment   bool
	CacheControl string
}

func baseMime(mimeType string) string {
	m := strings.ToLower(strings.TrimSpace(mimeType))
	if i := strings.Index(m, ";"); i >= 0 {
		m = strings.TrimSpace(m[:i])
	}
	return m
}

func isActiveContentMIME(mimeType string) bool {
	switch baseMime(mimeType) {
	case "text/html", "application/xhtml+xml", "image/svg+xml", "text/xml",
		"application/xml", "application/javascript", "text/javascript",
		"application/x-javascript", "application/ecmascript", "text/ecmascript",
		"application/x-shockwave-flash", "text/css":
		return true
	}
	return false
}

func isInlineMediaType(mimeType string) bool {
	m := baseMime(mimeType)
	switch {
	case strings.HasPrefix(m, "image/"), strings.HasPrefix(m, "audio/"),
		strings.HasPrefix(m, "video/"):
		return m != "image/svg+xml"
	case m == "application/pdf", m == "text/plain", m == "text/markdown":
		return true
	}
	return false
}

func mediaDownloadHeaders(mimeType, fileName string) mediaDownloadPolicy {
	display := sanitizeDispositionFilename(fileName)
	ct := baseMime(mimeType)
	if ct == "" {
		ct = baseMime(mime.TypeByExtension(strings.ToLower(filepath.Ext(fileName))))
	}
	active := isActiveContentMIME(ct) || isExecutableMIME(ct, fileName)
	if active {
		ct = "application/octet-stream"
	}
	inline := !active && isInlineMediaType(ct)
	kind := "attachment"
	if inline {
		kind = "inline"
	}
	if ct == "" {
		ct = "application/octet-stream"
		kind = "attachment"
	}
	return mediaDownloadPolicy{
		ContentType:  ct,
		Disposition:  contentDispositionValue(kind, display),
		Attachment:   kind == "attachment",
		CacheControl: mediaPrivateCacheControl,
	}
}

func sanitizeDispositionFilename(name string) string {
	name = strings.TrimSpace(name)
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	var b strings.Builder
	for _, r := range name {
		switch {
		case r == '"' || r == '\\' || r == '\r' || r == '\n' || r < 0x20 || r == 0x7f:
			continue
		case r == '/':
			continue
		default:
			b.WriteRune(r)
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "." || out == ".." {
		out = ""
	}
	if len(out) > 120 {
		out = out[:120]
	}
	return out
}

func contentDispositionValue(kind, filename string) string {
	if filename == "" {
		filename = "download"
	}
	ascii := true
	for _, r := range filename {
		if r > 0x7f {
			ascii = false
			break
		}
	}
	if ascii {
		return fmt.Sprintf(`%s; filename="%s"`, kind, filename)
	}
	return fmt.Sprintf(`%s; filename="download"; filename*=UTF-8''%s`, kind, url.PathEscape(filename))
}

func applyMediaHeaders(h http.Header, p mediaDownloadPolicy) {
	h.Set("Content-Type", p.ContentType)
	h.Set("Content-Disposition", p.Disposition)
	h.Set("Cache-Control", p.CacheControl)
	h.Set("X-Content-Type-Options", "nosniff")
}
