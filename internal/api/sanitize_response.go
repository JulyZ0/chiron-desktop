package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

var SensitiveFields = []string{
	"password", "secret", "key", "dsn", "credential",
	"access_key", "secret_key", "private_key", "api_key",
}

var sanitizeDeliveryFields = map[string]struct{}{
	"temporary_password": {},
	"initial_password":   {},
}

func isSafeKeyPreview(value string) bool {
	const hexDigits = "0123456789abcdef"
	if len(value) != len(llmKeyPreviewMask)+llmKeyPreviewHashSize || !strings.HasPrefix(value, llmKeyPreviewMask) {
		return false
	}
	for _, ch := range value[len(llmKeyPreviewMask):] {
		if !strings.ContainsRune(hexDigits, ch) {
			return false
		}
	}
	return true
}

var sanitizeSensitivePaths = []string{
	"/v1/admin/", "/admin/",
	"/v1/auth/register",
	"/v1/auth/login",
}

func sanitizePathAllowed(path string) bool {
	for _, prefix := range sanitizeSensitivePaths {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

func SanitizeResponseMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !sanitizePathAllowed(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}

		if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
			next.ServeHTTP(w, r)
			return
		}

		buf := &bytes.Buffer{}
		rw := &responseBufferWriter{
			ResponseWriter: w,
			buffer:         buf,
		}

		next.ServeHTTP(rw, r)

		if rw.status < 300 && buf.Len() > 0 {
			var data interface{}
			if err := json.Unmarshal(buf.Bytes(), &data); err == nil {
				sanitizeMap(data)
				if sanitized, err := json.Marshal(data); err == nil {
					w.Header().Set("Content-Length", strconv.Itoa(len(sanitized)))
					_, _ = w.Write(sanitized)
					return
				}
			}
		}

		_, _ = w.Write(buf.Bytes())
	})
}

type responseBufferWriter struct {
	http.ResponseWriter
	buffer *bytes.Buffer
	status int
}

func (rw *responseBufferWriter) WriteHeader(status int) {
	rw.status = status
	rw.ResponseWriter.WriteHeader(status)
}

func (rw *responseBufferWriter) Write(b []byte) (int, error) {
	return rw.buffer.Write(b)
}

func sanitizeMap(data interface{}) {
	switch v := data.(type) {
	case map[string]interface{}:
		for key, val := range v {
			lower := strings.ToLower(key)
			if _, deliver := sanitizeDeliveryFields[lower]; deliver {
				continue
			}
			if lower == "key_preview" {
				if preview, ok := val.(string); ok && isSafeKeyPreview(preview) {
					continue
				}
				v[key] = "********"
				continue
			}
			if isSensitiveField(key) {
				if str, ok := val.(string); ok && str != "" {
					v[key] = "********"
				}
			} else {
				sanitizeMap(val)
			}
		}
	case []interface{}:
		for _, item := range v {
			sanitizeMap(item)
		}
	}
}

func isSensitiveField(fieldName string) bool {
	lower := strings.ToLower(fieldName)
	for _, sensitive := range SensitiveFields {
		if strings.Contains(lower, sensitive) {
			return true
		}
	}
	return false
}
