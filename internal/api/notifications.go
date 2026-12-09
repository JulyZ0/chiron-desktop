package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	NotifSubagentFailed = "subagent_failed"
	NotifShareRevoked   = "share_revoked"
)

var notificationKinds = map[string]bool{
	NotifSubagentFailed: true,
	NotifShareRevoked:   true,
}

type NotificationItem struct {
	ID        string                 `json:"id"`
	Kind      string                 `json:"kind"`
	Payload   map[string]interface{} `json:"payload"`
	SessionID string                 `json:"session_id,omitempty"`
	Read      bool                   `json:"read"`
	ReadAt    *time.Time             `json:"read_at,omitempty"`
	CreatedAt time.Time              `json:"created_at"`
}

func insertNotification(ctx context.Context, n NotificationItem, tenantID int16, userID, dedupeKey string) {
	if db.GlobalDBManager == nil || userID == "" || tenantID == 0 || n.Kind == "" {
		return
	}
	payloadJSON, err := json.Marshal(n.Payload)
	if err != nil {
		slog.Warn("notification payload marshal failed", "kind", n.Kind, "error", err)
		return
	}
	if n.ID == "" {
		n.ID = newUUID()
	}
	_, err = db.GlobalDBManager.Exec(ctx,
		`INSERT INTO notifications (id, tenant_id, user_id, kind, payload, session_id, dedupe_key)
		 VALUES ($1, $2, $3, $4, $5::jsonb, NULLIF($6, ''), NULLIF($7, ''))
		 ON CONFLICT (dedupe_key) WHERE dedupe_key IS NOT NULL DO NOTHING`,
		n.ID, tenantID, userID, n.Kind, string(payloadJSON), n.SessionID, dedupeKey)
	if err != nil {
		slog.Warn("notification insert failed", "kind", n.Kind, "user", userID, "error", err)
	}
}

func notificationIdentity(w http.ResponseWriter, r *http.Request) (string, int16, bool) {
	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.UserID == "" {
		Unauthorized(w, ErrAuthRequired)
		return "", 0, false
	}
	if claims.TenantID == 0 {
		Unauthorized(w, "missing tenant context")
		return "", 0, false
	}
	return claims.UserID, claims.TenantID, true
}

func notificationLimit(r *http.Request) int {
	const def, max = 50, 200
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

func (h *NotificationHandler) List(w http.ResponseWriter, r *http.Request) {
	userID, tenantID, ok := notificationIdentity(w, r)
	if !ok {
		return
	}
	if db.GlobalDBManager == nil {
		InternalError(w, ErrDBUnavailable)
		return
	}

	unreadOnly := r.URL.Query().Get("unread") == "1" || r.URL.Query().Get("unread") == "true"
	limit := notificationLimit(r)

	query := `SELECT id, kind, payload, COALESCE(session_id, ''), read_at, created_at
		 FROM notifications
		 WHERE user_id = $1 AND tenant_id = $2`
	if unreadOnly {
		query += ` AND read_at IS NULL`
	}
	query += ` ORDER BY created_at DESC LIMIT $3`

	rows, err := db.GlobalDBManager.Query(r.Context(), query, userID, tenantID, limit)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "list notifications failed")
		return
	}
	defer rows.Close()

	items := make([]NotificationItem, 0, 16)
	for rows.Next() {
		var (
			it        NotificationItem
			rawJSON   []byte
			readAt    *time.Time
			createdAt time.Time
		)
		if err := rows.Scan(&it.ID, &it.Kind, &rawJSON, &it.SessionID, &readAt, &createdAt); err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "scan notification failed")
			return
		}
		it.ReadAt = readAt
		it.Read = readAt != nil
		it.CreatedAt = createdAt
		if len(rawJSON) > 0 {
			_ = json.Unmarshal(rawJSON, &it.Payload)
		}
		if it.Payload == nil {
			it.Payload = map[string]interface{}{}
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "iterate notifications failed")
		return
	}

	count, err := unreadCount(r.Context(), userID, tenantID)
	if err != nil {
		slog.Warn("notification unread count failed", "user", userID, "error", err)
		count = 0
	}
	OK(w, map[string]interface{}{
		"items":        items,
		"unread_count": count,
	})
}

func (h *NotificationHandler) UnreadCount(w http.ResponseWriter, r *http.Request) {
	userID, tenantID, ok := notificationIdentity(w, r)
	if !ok {
		return
	}
	if db.GlobalDBManager == nil {
		InternalError(w, ErrDBUnavailable)
		return
	}
	count, err := unreadCount(r.Context(), userID, tenantID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "count unread notifications failed")
		return
	}
	OK(w, map[string]interface{}{"unread_count": count})
}

func unreadCount(ctx context.Context, userID string, tenantID int16) (int, error) {
	var count int
	err := db.GlobalDBManager.QueryRow(ctx,
		`SELECT COUNT(*) FROM notifications
		 WHERE user_id = $1 AND tenant_id = $2 AND read_at IS NULL`,
		userID, tenantID).Scan(&count)
	return count, err
}

func (h *NotificationHandler) MarkRead(w http.ResponseWriter, r *http.Request) {
	userID, tenantID, ok := notificationIdentity(w, r)
	if !ok {
		return
	}
	if db.GlobalDBManager == nil {
		InternalError(w, ErrDBUnavailable)
		return
	}

	var body struct {
		IDs []string `json:"ids"`
		All bool     `json:"all"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	if !body.All && len(body.IDs) == 0 {
		BadRequest(w, "ids or all is required")
		return
	}
	if len(body.IDs) > 500 {
		body.IDs = body.IDs[:500]
	}

	var (
		tag pgconn.CommandTag
		err error
	)
	if body.All {
		tag, err = db.GlobalDBManager.Exec(r.Context(),
			`UPDATE notifications SET read_at = NOW()
			 WHERE user_id = $1 AND tenant_id = $2 AND read_at IS NULL`,
			userID, tenantID)
	} else {
		tag, err = db.GlobalDBManager.Exec(r.Context(),
			`UPDATE notifications SET read_at = NOW()
			 WHERE user_id = $1 AND tenant_id = $2 AND read_at IS NULL
			   AND id = ANY($3::text[])`,
			userID, tenantID, body.IDs)
	}
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "mark notifications read failed")
		return
	}
	OK(w, map[string]interface{}{"updated": tag.RowsAffected()})
}

func (h *NotificationHandler) Delete(w http.ResponseWriter, r *http.Request) {
	userID, tenantID, ok := notificationIdentity(w, r)
	if !ok {
		return
	}
	if db.GlobalDBManager == nil {
		InternalError(w, ErrDBUnavailable)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		BadRequest(w, "id is required")
		return
	}
	tag, err := db.GlobalDBManager.Exec(r.Context(),
		`DELETE FROM notifications WHERE id = $1 AND user_id = $2 AND tenant_id = $3`,
		id, userID, tenantID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "delete notification failed")
		return
	}
	OK(w, map[string]interface{}{"deleted": tag.RowsAffected()})
}

func (h *NotificationHandler) Clear(w http.ResponseWriter, r *http.Request) {
	userID, tenantID, ok := notificationIdentity(w, r)
	if !ok {
		return
	}
	if db.GlobalDBManager == nil {
		InternalError(w, ErrDBUnavailable)
		return
	}
	scope := stringsToLowerTrim(r.URL.Query().Get("read"))
	query := `DELETE FROM notifications WHERE user_id = $1 AND tenant_id = $2`
	switch scope {
	case "", "1", "read", "true":
		query += ` AND read_at IS NOT NULL`
	case "0", "unread", "false":
		query += ` AND read_at IS NULL`
	case "all":
	default:
		BadRequest(w, "read must be one of: 1, 0, all")
		return
	}
	tag, err := db.GlobalDBManager.Exec(r.Context(), query, userID, tenantID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "clear notifications failed")
		return
	}
	OK(w, map[string]interface{}{"deleted": tag.RowsAffected()})
}

func stringsToLowerTrim(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

type NotificationHandler struct{}

func NewNotificationHandler() *NotificationHandler { return &NotificationHandler{} }

func (h *NotificationHandler) RegisterRoutes(mux *http.ServeMux, authMW, rlMW routeMiddleware) {
	mux.Handle("GET /v1/notifications", authMW(rlMW(http.HandlerFunc(h.List))))
	mux.Handle("GET /v1/notifications/unread", authMW(rlMW(http.HandlerFunc(h.UnreadCount))))
	mux.Handle("POST /v1/notifications/read", authMW(rlMW(http.HandlerFunc(h.MarkRead))))
	mux.Handle("DELETE /v1/notifications/{id}", authMW(rlMW(http.HandlerFunc(h.Delete))))
	mux.Handle("DELETE /v1/notifications", authMW(rlMW(http.HandlerFunc(h.Clear))))
}
