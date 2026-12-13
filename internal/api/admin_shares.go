package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/jackc/pgx/v5"
)

type AdminShareItem struct {
	ShareID      string          `json:"share_id"`
	SessionID    string          `json:"session_id"`
	UserID       string          `json:"user_id"`
	UserEmail    string          `json:"user_email"`
	Title        string          `json:"title"`
	MessageCount int             `json:"message_count"`
	CreatedAt    time.Time       `json:"created_at"`
	ExpiresAt    time.Time       `json:"expires_at"`
	URL          string          `json:"url"`
	URLLocalOnly bool            `json:"url_local_only"`
	URLSource    string          `json:"url_source"`
	Views24h     int64           `json:"views_24h"`
	ViewsTotal   int64           `json:"views_total"`
	LastViewedAt *time.Time      `json:"last_viewed_at"`
	Daily        []AdminShareDay `json:"daily"`
}

type AdminShareDay struct {
	Date  string `json:"date"`
	Count int64  `json:"count"`
}

type shareQueryStore interface {
	Query(ctx context.Context, sql string, args ...interface{}) (pgx.Rows, error)
}

func (h *AdminHandler) sharesDB() shareQueryStore {
	if h.shares != nil {
		return h.shares
	}
	return db.GlobalDBManager
}

const adminShareDailyWindow = 7

func (h *AdminHandler) ListShares(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r)
	if tenantID == 0 {
		Unauthorized(w, "missing tenant context")
		return
	}

	rows, err := h.sharesDB().Query(r.Context(),
		`SELECT s.id, COALESCE(s.session_id, ''), COALESCE(s.user_id, ''),
		        COALESCE(u.email, ''), COALESCE(s.title, ''),
		        COALESCE(array_length(s.message_ids, 1), 0),
		        s.created_at, s.expires_at,
		        COALESCE(v.views_24h, 0), COALESCE(v.views_total, 0), v.last_viewed_at
		 FROM conversation_shares s
		 LEFT JOIN users u ON u.id = s.user_id
		 LEFT JOIN LATERAL (
		     SELECT count(*) AS views_total,
		            count(*) FILTER (WHERE l.at > NOW() - interval '24 hours') AS views_24h,
		            max(l.at) AS last_viewed_at
		     FROM share_access_log l
		     WHERE l.share_id = s.id
		 ) v ON TRUE
		 WHERE s.revoked_at IS NULL AND s.expires_at > NOW()
		   AND (u.tenant_id = $1 OR (u.id IS NULL AND $1 = 1))
		 ORDER BY s.created_at DESC
		 LIMIT 500`, tenantID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "list admin shares failed")
		return
	}
	defer rows.Close()

	items := make([]AdminShareItem, 0, 32)
	ids := make([]string, 0, 32)
	for rows.Next() {
		var it AdminShareItem
		if err := rows.Scan(&it.ShareID, &it.SessionID, &it.UserID, &it.UserEmail,
			&it.Title, &it.MessageCount, &it.CreatedAt, &it.ExpiresAt,
			&it.Views24h, &it.ViewsTotal, &it.LastViewedAt); err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "scan admin share failed")
			return
		}
		link := shareLinkFor(h.cfg, r, it.ShareID)
		it.URL = link.URL
		it.URLLocalOnly = link.LocalOnly
		it.URLSource = link.Source
		items = append(items, it)
		ids = append(ids, it.ShareID)
	}
	if err := rows.Err(); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "iterate admin shares failed")
		return
	}

	if len(ids) > 0 {
		if daily, err := h.shareDailyTrend(r.Context(), ids); err != nil {
			slog.Warn("admin shares daily trend failed", "error", err)
		} else {
			now := time.Now().UTC()
			for i := range items {
				items[i].Daily = shareDailyBuckets(daily[items[i].ShareID], now, adminShareDailyWindow)
			}
		}
	}
	now := time.Now().UTC()
	for i := range items {
		if items[i].Daily == nil {
			items[i].Daily = shareDailyBuckets(nil, now, adminShareDailyWindow)
		}
	}

	OK(w, map[string]interface{}{"items": items})
}

func (h *AdminHandler) shareDailyTrend(ctx context.Context, ids []string) (map[string]map[string]int64, error) {
	rows, err := h.sharesDB().Query(ctx,
		`SELECT share_id, to_char((at AT TIME ZONE 'UTC')::date, 'YYYY-MM-DD'), count(*)
		 FROM share_access_log
		 WHERE share_id = ANY($1::text[])
		   AND at > NOW() - interval '7 days'
		 GROUP BY 1, 2`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]map[string]int64, len(ids))
	for rows.Next() {
		var (
			shareID string
			day     string
			count   int64
		)
		if err := rows.Scan(&shareID, &day, &count); err != nil {
			return nil, err
		}
		if out[shareID] == nil {
			out[shareID] = make(map[string]int64, adminShareDailyWindow)
		}
		out[shareID][day] = count
	}
	return out, rows.Err()
}

func shareDailyBuckets(counts map[string]int64, now time.Time, days int) []AdminShareDay {
	if days <= 0 {
		return []AdminShareDay{}
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	out := make([]AdminShareDay, 0, days)
	for i := days - 1; i >= 0; i-- {
		day := today.AddDate(0, 0, -i).Format("2006-01-02")
		out = append(out, AdminShareDay{Date: day, Count: counts[day]})
	}
	return out
}

func (h *AdminHandler) RevokeShare(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r)
	if tenantID == 0 {
		Unauthorized(w, "missing tenant context")
		return
	}
	shareID := r.PathValue("id")
	if shareID == "" {
		BadRequest(w, "id is required")
		return
	}

	var (
		ownerID   string
		sessionID string
		title     string
	)
	err := db.GlobalDBManager.QueryRow(r.Context(),
		`UPDATE conversation_shares s SET revoked_at = NOW()
		 WHERE s.id = $1 AND s.revoked_at IS NULL
		   AND EXISTS (
		     SELECT 1 FROM users u WHERE u.id = s.user_id AND u.tenant_id = $2
		   )
		 RETURNING COALESCE(s.user_id, ''), COALESCE(s.session_id, ''), COALESCE(s.title, '')`,
		shareID, tenantID).Scan(&ownerID, &sessionID, &title)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			NotFound(w, "share not found or already revoked")
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "revoke admin share failed")
		return
	}

	if ownerID != "" {
		insertNotification(r.Context(), NotificationItem{
			Kind:      NotifShareRevoked,
			SessionID: sessionID,
			Payload: map[string]interface{}{
				"share_id": shareID,
				"title":    title,
			},
		}, tenantID, ownerID, "")
	}
	OK(w, map[string]string{"status": "revoked"})
}

const adminShareBulkMax = 200

type AdminShareBulkResult struct {
	Requested  int      `json:"requested"`
	Revoked    int      `json:"revoked"`
	RevokedIDs []string `json:"revoked_ids"`
	Failed     []struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	} `json:"failed"`
}

func (h *AdminHandler) RevokeShares(w http.ResponseWriter, r *http.Request) {
	tenantID := GetTenantID(r)
	if tenantID == 0 {
		Unauthorized(w, "missing tenant context")
		return
	}
	ids := splitShareIDs(r.URL.Query().Get("ids"))
	if len(ids) == 0 {
		BadRequest(w, "ids is required")
		return
	}
	if len(ids) > adminShareBulkMax {
		BadRequest(w, "ids exceeds maximum of "+strconv.Itoa(adminShareBulkMax))
		return
	}

	rows, err := h.sharesDB().Query(r.Context(),
		`UPDATE conversation_shares s SET revoked_at = NOW()
		 WHERE s.id = ANY($1::text[]) AND s.revoked_at IS NULL
		   AND EXISTS (
		     SELECT 1 FROM users u WHERE u.id = s.user_id AND u.tenant_id = $2
		   )
		 RETURNING s.id, COALESCE(s.user_id, ''), COALESCE(s.session_id, ''), COALESCE(s.title, '')`,
		ids, tenantID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "bulk revoke admin shares failed")
		return
	}
	defer rows.Close()

	type revokedShare struct{ id, ownerID, sessionID, title string }
	revoked := make([]revokedShare, 0, len(ids))
	for rows.Next() {
		var rs revokedShare
		if err := rows.Scan(&rs.id, &rs.ownerID, &rs.sessionID, &rs.title); err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "scan revoked admin share failed")
			return
		}
		revoked = append(revoked, rs)
	}
	if err := rows.Err(); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "iterate revoked admin shares failed")
		return
	}

	for _, rs := range revoked {
		if rs.ownerID == "" {
			continue
		}
		insertNotification(r.Context(), NotificationItem{
			Kind:      NotifShareRevoked,
			SessionID: rs.sessionID,
			Payload: map[string]interface{}{
				"share_id": rs.id,
				"title":    rs.title,
			},
		}, tenantID, rs.ownerID, "")
	}

	result := AdminShareBulkResult{
		Requested:  len(ids),
		Revoked:    len(revoked),
		RevokedIDs: make([]string, 0, len(revoked)),
	}
	done := make(map[string]bool, len(revoked))
	for _, rs := range revoked {
		result.RevokedIDs = append(result.RevokedIDs, rs.id)
		done[rs.id] = true
	}
	result.Failed = make([]struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}, 0, len(ids)-len(revoked))
	for _, id := range ids {
		if done[id] {
			continue
		}
		result.Failed = append(result.Failed, struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
		}{ID: id, Reason: "not_found_or_already_revoked"})
	}

	var auditorID string
	var auditorTenant int16
	if claims := auth.GetClaims(r.Context()); claims != nil {
		auditorID = claims.UserID
		auditorTenant = claims.TenantID
	}
	db.AuditLog(r.Context(), auditorID, auditorTenant, "admin.share.bulk_revoke", "conversation_shares",
		"bulk revoke "+strconv.Itoa(len(revoked))+"/"+strconv.Itoa(len(ids))+" shares", r.RemoteAddr,
		map[string]interface{}{
			"requested": len(ids),
			"revoked":   len(result.RevokedIDs),
			"failed":    len(result.Failed),
		})
	OK(w, result)
}

func splitShareIDs(raw string) []string {
	parts := strings.Split(raw, ",")
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		id := strings.TrimSpace(p)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}
