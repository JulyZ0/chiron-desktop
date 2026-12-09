package api


import (
	"archive/zip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

type exportTable struct {
	Name  string
	Query string
}

var exportTables = []exportTable{
	{"users", `SELECT id, email, username, name, nickname, role, status, password_set,
	                  must_change_password, phone, settings, last_login_at, password_changed_at,
	                  created_at, updated_at
	             FROM users WHERE tenant_id = $1`},
	{"sessions", `SELECT s.* FROM sessions s WHERE s.tenant_id = $1`},
	{"messages", `SELECT m.* FROM messages m
	                JOIN sessions s ON s.id = m.session_id
	               WHERE s.tenant_id = $1`},
	{"turns", `SELECT t.* FROM turns t
	             JOIN sessions s ON s.id = t.session_id
	            WHERE s.tenant_id = $1`},
	{"usage_events", `SELECT * FROM usage_events WHERE tenant_id = $1`},
	{"projects", `SELECT * FROM session_map_workspaces WHERE tenant_id = $1`},
	{"project_nodes", `SELECT n.* FROM session_map_nodes n
	                     JOIN session_map_workspaces w ON w.id = n.workspace_id
	                    WHERE w.tenant_id = $1`},
	{"shares", `SELECT sh.* FROM conversation_shares sh
	              JOIN sessions s ON s.id = sh.session_id
	             WHERE s.tenant_id = $1`},
	{"audit_logs", `SELECT * FROM audit_logs WHERE tenant_id = $1`},
	{"knowledge_bases", `SELECT id, tenant_id, user_id, name, description, visibility, provider,
	                            status, index_ref, document_count, total_size_bytes, error_message,
	                            enabled, created_at, updated_at
	                       FROM knowledge_bases WHERE tenant_id = $1`},
	{"knowledge_documents", `SELECT * FROM knowledge_documents WHERE tenant_id = $1`},
	{"media_assets", `SELECT * FROM media_assets WHERE tenant_id = $1`},
	{"memory_summaries", `SELECT id, tenant_id, user_id, session_id, content, topics, entities,
	                             turn_start, turn_end, content_hash, access_count, last_accessed_at,
	                             status, created_at
	                        FROM memory_summaries WHERE tenant_id = $1`},
	{"user_memory_entries", `SELECT id, tenant_id, user_id, slot, item_key, item_value, confidence,
	                                source, access_count, last_accessed_at, status, created_at, updated_at
	                           FROM user_memory_entries WHERE tenant_id = $1`},
	{"user_memory_profile", `SELECT * FROM user_memory_profile WHERE tenant_id = $1`},
	{"notifications", `SELECT * FROM notifications WHERE tenant_id = $1`},
	{"agents", `SELECT * FROM agents WHERE tenant_id = $1`},
	{"personas", `SELECT * FROM personas WHERE tenant_id = $1`},
	{"pending_interactions", `SELECT * FROM pending_interactions WHERE tenant_id = $1`},
	{"unified_sessions", `SELECT * FROM unified_sessions WHERE tenant_id = $1`},
	{"unified_messages", `SELECT m.* FROM unified_messages m
	                        JOIN unified_sessions s ON s.id = m.session_id
	                       WHERE s.tenant_id = $1`},
	{"user_onboarding", `SELECT o.* FROM user_onboarding o
	                       JOIN users u ON u.id = o.user_id
	                      WHERE u.tenant_id = $1`},
	{"market_installations", `SELECT * FROM market_installations WHERE tenant_id = $1`},
}

type exportManifest struct {
	Version     int               `json:"version"`
	GeneratedAt string            `json:"generated_at"`
	TenantID    int16             `json:"tenant_id"`
	Format      string            `json:"format"`
	Tables      []exportTableInfo `json:"tables"`
	Excluded    []string          `json:"excluded"`
	Notes       []string          `json:"notes"`
}

type exportTableInfo struct {
	Name string `json:"name"`
	File string `json:"file"`
	Rows int64  `json:"rows"`
}

func normalizeExportValue(v interface{}) interface{} {
	switch value := v.(type) {
	case nil:
		return nil
	case []byte:
		if utf8.Valid(value) {
			return string(value)
		}
		return map[string]string{"base64": base64.StdEncoding.EncodeToString(value)}
	case time.Time:
		return value.UTC().Format(time.RFC3339Nano)
	default:
		return value
	}
}


var (
	ErrExportTooLarge = errors.New("export exceeds configured limits")
	ErrExportInProgress = errors.New("export already in progress for this tenant")
)

type exportLimits struct {
	MaxRows  int64
	MaxBytes int64
}

func exportLimitsFromEnv() exportLimits {
	limits := exportLimits{
		MaxRows:  500_000,
		MaxBytes: 256 << 20,
	}
	if raw := strings.TrimSpace(os.Getenv("CHIRON_EXPORT_MAX_ROWS")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			limits.MaxRows = v
		}
	}
	if raw := strings.TrimSpace(os.Getenv("CHIRON_EXPORT_MAX_BYTES")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			limits.MaxBytes = v
		}
	}
	return limits
}

type exportBudget struct {
	limits exportLimits
	Rows   int64
	Bytes  int64
}

func (b *exportBudget) addRow(bytes int) error {
	b.Rows++
	b.Bytes += int64(bytes)
	if b.limits.MaxRows > 0 && b.Rows > b.limits.MaxRows {
		return fmt.Errorf("%w: rows > %d", ErrExportTooLarge, b.limits.MaxRows)
	}
	if b.limits.MaxBytes > 0 && b.Bytes > b.limits.MaxBytes {
		return fmt.Errorf("%w: bytes > %d", ErrExportTooLarge, b.limits.MaxBytes)
	}
	return nil
}

var exportLocks sync.Map

func acquireExport(tenantID int16) (func(), error) {
	key := tenantStr(tenantID)
	if _, loaded := exportLocks.LoadOrStore(key, struct{}{}); loaded {
		return nil, ErrExportInProgress
	}
	return func() { exportLocks.Delete(key) }, nil
}

func writeNDJSONTable(
	ctx context.Context, zw *zip.Writer, table exportTable, tenantID int16, budget *exportBudget,
) (int64, error) {
	rows, err := db.GlobalDBManager.Query(ctx, table.Query, tenantID)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", table.Name, err)
	}
	defer rows.Close()

	w, err := zw.Create(table.Name + ".ndjson")
	if err != nil {
		return 0, err
	}
	fields := rows.FieldDescriptions()
	enc := json.NewEncoder(w)
	var count int64
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			return count, fmt.Errorf("%s: read row: %w", table.Name, err)
		}
		obj := make(map[string]interface{}, len(fields))
		for i, fd := range fields {
			if i < len(values) {
				obj[fd.Name] = normalizeExportValue(values[i])
			}
		}
		if err := enc.Encode(obj); err != nil {
			return count, fmt.Errorf("%s: encode row: %w", table.Name, err)
		}
		count++
		if err := budget.addRow(len(obj)); err != nil {
			return count, fmt.Errorf("%s: %w", table.Name, err)
		}
	}
	return count, rows.Err()
}

func (h *AdminHandler) ExportTenantData(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	if db.GlobalDBManager == nil {
		JSONWithCode(w, http.StatusServiceUnavailable, CodeServiceUnavailable, nil, "database unavailable")
		return
	}
	ctx := r.Context()
	tenantID := claims.TenantID
	if tenantID == 0 {
		BadRequest(w, "missing tenant context")
		return
	}

	release, err := acquireExport(tenantID)
	if err != nil {
		JSONWithCode(w, http.StatusTooManyRequests, CodeRateLimited, nil,
			"an export for this tenant is already running")
		return
	}
	defer release()

	limits := exportLimitsFromEnv()
	budget := &exportBudget{limits: limits}

	tmp, err := os.CreateTemp("", "chiron-export-*.zip")
	if err != nil {
		slog.Error("tenant export: temp file failed", "tenant_id", tenantID, "error", err)
		InternalError(w, "export failed")
		return
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}()

	zw := zip.NewWriter(tmp)
	manifest := exportManifest{
		Version:     1,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		TenantID:    tenantID,
		Format:      "zip + ndjson (one table per file)",
		Excluded: []string{
			"password_hash", "api key hashes", "encrypted provider keys",
			"invite token hashes", "system_settings",
		},
		Notes: []string{
			"media/knowledge document binaries are not included; only metadata and storage references are exported",
			"agent runs, subagent runs, tasks and idempotency keys are runtime state and are not exported",
			fmt.Sprintf("export limits: %d rows, %d bytes", limits.MaxRows, limits.MaxBytes),
		},
	}
	for _, table := range exportTables {
		count, err := writeNDJSONTable(ctx, zw, table, tenantID, budget)
		if err != nil {
			_ = zw.Close()
			if errors.Is(err, ErrExportTooLarge) {
				slog.Warn("tenant export refused: over limits",
					"tenant_id", tenantID, "table", table.Name, "rows", budget.Rows, "error", err)
				JSONWithCode(w, http.StatusRequestEntityTooLarge, CodeInvalidRequest, map[string]interface{}{
					"rows": budget.Rows, "bytes": budget.Bytes,
					"max_rows": limits.MaxRows, "max_bytes": limits.MaxBytes,
				}, "export exceeds limits; narrow the scope or raise CHIRON_EXPORT_MAX_ROWS/BYTES")
				return
			}
			slog.Error("tenant export aborted", "tenant_id", tenantID, "table", table.Name, "error", err)
			InternalError(w, "export failed")
			return
		}
		manifest.Tables = append(manifest.Tables, exportTableInfo{
			Name: table.Name, File: table.Name + ".ndjson", Rows: count,
		})
	}
	if mw, err := zw.Create("manifest.json"); err == nil {
		enc := json.NewEncoder(mw)
		enc.SetIndent("", "  ")
		_ = enc.Encode(manifest)
	}
	if err := zw.Close(); err != nil {
		slog.Warn("tenant export close failed", "tenant_id", tenantID, "error", err)
		InternalError(w, "export failed")
		return
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		InternalError(w, "export failed")
		return
	}

	stamp := time.Now().UTC().Format("20060102-150405")
	filename := fmt.Sprintf("chiron-export-tenant-%s-%s.zip", tenantStr(tenantID), stamp)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, tmp); err != nil {
		slog.Warn("tenant export: response write failed", "tenant_id", tenantID, "error", err)
	}
	db.AuditLog(ctx, claims.UserID, tenantID, "tenant_export",
		"/v1/admin/export", "tables="+fmt.Sprint(len(manifest.Tables)), r.RemoteAddr, nil)
}
