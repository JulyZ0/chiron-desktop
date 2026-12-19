package api

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/config"
	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/session"
	"github.com/jackc/pgx/v5"
)

type ShareHandler struct {
	authenticator *auth.Authenticator
	sessionMgr    *session.Manager
	cfg           *config.Config
	store         shareQuerier
	access        shareAccessWriter
	passwordGuard sharePasswordGuard
}

type shareQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...interface{}) pgx.Row
	Query(ctx context.Context, sql string, args ...interface{}) (pgx.Rows, error)
}

func NewShareHandler(a *auth.Authenticator, sm *session.Manager, cfg *config.Config) *ShareHandler {
	return &ShareHandler{
		authenticator: a,
		sessionMgr:    sm,
		cfg:           cfg,
		store:         db.GlobalDBManager,
		access:        dbShareAccessWriter,
		passwordGuard: redisSharePasswordGuard{},
	}
}

func shareToken() (string, error) {
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("share: crypto/rand unavailable: %w", err)
	}
	return strings.ToLower(base32.HexEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:])), nil
}

var userInputTagRe = regexp.MustCompile(`(?s)^\s*<user_input>\s*(.*?)\s*</user_input>\s*$`)

func stripUserInputTag(content string) string {
	if m := userInputTagRe.FindStringSubmatch(content); m != nil {
		return strings.TrimSpace(m[1])
	}
	return strings.TrimSpace(content)
}

func (h *ShareHandler) Create(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		BadRequest(w, "id is required")
		return
	}

	claims := auth.GetClaims(r.Context())

	sess, err := h.sessionMgr.GetSession(r.Context(), id)
	if err != nil {
		NotFound(w, "conversation not found")
		return
	}
	if sess.UserID != claims.UserID {
		Forbidden(w, "access denied")
		return
	}

	var body struct {
		MessageIDs    []string `json:"message_ids"`
		Password      string   `json:"password"`
		MaxViews      *int     `json:"max_views"`
		ExpiresInDays *int     `json:"expires_in_days"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, ErrInvalidReq)
		return
	}
	messageIDs := dedupe(body.MessageIDs)
	if len(messageIDs) == 0 {
		BadRequest(w, "message_ids is required")
		return
	}
	if len(messageIDs) > 500 {
		BadRequest(w, "message_ids exceeds maximum of 500")
		return
	}

	password := strings.TrimSpace(body.Password)
	if password != "" && (len(password) < sharePasswordMinLen || len(password) > sharePasswordMaxLen) {
		BadRequest(w, "password must be 4-72 bytes")
		return
	}
	if body.MaxViews != nil && (*body.MaxViews < 1 || *body.MaxViews > 1_000_000) {
		BadRequest(w, "max_views must be between 1 and 1000000")
		return
	}
	ttl := shareTTL
	if body.ExpiresInDays != nil {
		if *body.ExpiresInDays < 1 || *body.ExpiresInDays > 365 {
			BadRequest(w, "expires_in_days must be between 1 and 365")
			return
		}
		ttl = time.Duration(*body.ExpiresInDays) * 24 * time.Hour
	}

	rows, err := db.GlobalDBManager.Query(r.Context(),
		`SELECT id FROM messages WHERE session_id = $1 AND id = ANY($2::text[])`, id, messageIDs)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "validate messages failed")
		return
	}
	owned := make(map[string]bool)
	for rows.Next() {
		var mid string
		if rows.Scan(&mid) == nil {
			owned[mid] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "validate messages failed")
		return
	}
	valid := make([]string, 0, len(messageIDs))
	for _, mid := range messageIDs {
		if owned[mid] {
			valid = append(valid, mid)
		}
	}
	if len(valid) == 0 {
		BadRequest(w, "message_ids does not match any message in this conversation")
		return
	}

	existing, err := h.activeShare(r, id)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "query share failed")
		return
	}
	if existing != nil {
		OK(w, h.shareInfoPayload(r, existing))
		return
	}

	token, err := shareToken()
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "create share failed")
		return
	}
	var passwordHash string
	if password != "" {
		passwordHash, err = hashSharePassword(password)
		if err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "hash share password failed")
			return
		}
	}
	var maxViews interface{}
	if body.MaxViews != nil {
		maxViews = *body.MaxViews
	}
	_, err = db.GlobalDBManager.Exec(r.Context(),
		`INSERT INTO conversation_shares
		   (id, session_id, user_id, title, message_ids, created_at, expires_at, password_hash, max_views)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		token, id, claims.UserID, sess.Title, valid, time.Now(), time.Now().Add(ttl),
		nullIfEmpty(passwordHash), maxViews)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "create share failed")
		return
	}

	created := &activeShareInfo{ID: token, CreatedAt: time.Now(), HasPassword: passwordHash != "", MaxViews: body.MaxViews}
	OK(w, h.shareInfoPayload(r, created))
}

// shareInfoPayload 是「某条分享的元信息」响应的唯一出处。
//
// 链接字段一律由 shareLinkFor 解析，并额外带 url_local_only / url_source / url_note：
// 桌面版本机没有公网域名，链接只对本机有效，前端必须能据 url_local_only 明确
// 告诉用户「这条链接只能在跑服务的这台机器上打开」，而不是让用户把一个
// 127.0.0.1 的地址发给别人。
func (h *ShareHandler) shareInfoPayload(r *http.Request, info *activeShareInfo) map[string]interface{} {
	payload := map[string]interface{}{
		"share_id":     info.ID,
		"created_at":   info.CreatedAt,
		"has_password": info.HasPassword,
		"max_views":    info.MaxViews,
	}
	for key, value := range shareLinkFor(h.cfg, r, info.ID).fieldMap() {
		payload[key] = value
	}
	return payload
}

func (h *ShareHandler) GetActive(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		BadRequest(w, "id is required")
		return
	}

	claims := auth.GetClaims(r.Context())

	sess, err := h.sessionMgr.GetSession(r.Context(), id)
	if err != nil {
		NotFound(w, "conversation not found")
		return
	}
	if sess.UserID != claims.UserID {
		Forbidden(w, "access denied")
		return
	}

	share, err := h.activeShare(r, id)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "query share failed")
		return
	}
	if share == nil {
		NotFound(w, "no active share")
		return
	}
	OK(w, h.shareInfoPayload(r, share))
}

func (h *ShareHandler) Revoke(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		BadRequest(w, "id is required")
		return
	}

	claims := auth.GetClaims(r.Context())

	sess, err := h.sessionMgr.GetSession(r.Context(), id)
	if err != nil {
		NotFound(w, "conversation not found")
		return
	}
	if sess.UserID != claims.UserID {
		Forbidden(w, "access denied")
		return
	}

	if _, err := db.GlobalDBManager.Exec(r.Context(),
		`UPDATE conversation_shares SET revoked_at = NOW() WHERE session_id = $1 AND revoked_at IS NULL`, id); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "revoke share failed")
		return
	}
	OK(w, map[string]string{"status": "revoked"})
}

func (h *ShareHandler) List(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())
	if claims == nil {
		Unauthorized(w, "not authenticated")
		return
	}

	rows, err := db.GlobalDBManager.Query(r.Context(),
		`SELECT id, session_id, COALESCE(title, ''), COALESCE(array_length(message_ids, 1), 0), created_at
		 FROM conversation_shares
		 WHERE user_id = $1 AND revoked_at IS NULL
		   AND expires_at > NOW()
		 ORDER BY created_at DESC
		 LIMIT 200`, claims.UserID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "list shares failed")
		return
	}
	defer rows.Close()

	items := make([]map[string]interface{}, 0, 16)
	for rows.Next() {
		var (
			shareID   string
			sessionID string
			title     string
			msgCount  int
			createdAt time.Time
		)
		if err := rows.Scan(&shareID, &sessionID, &title, &msgCount, &createdAt); err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "scan share failed")
			return
		}
		item := map[string]interface{}{
			"share_id":      shareID,
			"session_id":    sessionID,
			"title":         title,
			"message_count": msgCount,
			"created_at":    createdAt,
		}
		for key, value := range shareLinkFor(h.cfg, r, shareID).fieldMap() {
			item[key] = value
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "iterate shares failed")
		return
	}
	OK(w, map[string]interface{}{"items": items})
}

func (h *ShareHandler) PublicGet(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("id")
	if token == "" {
		NotFound(w, "share not found")
		return
	}

	var shareID, sessionID, title string
	var messageIDs []string
	var createdAt time.Time
	var revokedAt *time.Time
	var expiresAt *time.Time
	var passwordHash string
	var maxViews *int
	var views int64
	err := h.store.QueryRow(r.Context(),
		`SELECT s.id, s.session_id, s.title, s.message_ids, s.created_at, s.revoked_at, s.expires_at,
		        COALESCE(s.password_hash, ''), s.max_views,
		        (SELECT count(*) FROM share_access_log l WHERE l.share_id = s.id)
		 FROM conversation_shares s WHERE s.id = $1`, token).
		Scan(&shareID, &sessionID, &title, &messageIDs, &createdAt, &revokedAt, &expiresAt,
			&passwordHash, &maxViews, &views)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			NotFound(w, "share not found")
			return
		}
		logAndRespond(w, err, http.StatusServiceUnavailable, ErrDBUnavailable)
		return
	}
	if revokedAt != nil {
		JSONWithCode(w, http.StatusGone, CodeShareRevoked, nil, "share revoked")
		return
	}
	if expiresAt == nil || time.Now().After(*expiresAt) {
		JSONWithCode(w, http.StatusGone, CodeShareExpired, nil, "share expired")
		return
	}
	if passwordHash != "" {
		ipHash := ""
		if h.passwordGuard != nil {
			ipHash = hashShareIP(remoteIP(r))
		}
		if ipHash != "" {
			if retry, locked := h.passwordGuard.locked(r.Context(), shareID, ipHash); locked {
				rejectSharePasswordLocked(w, retry)
				return
			}
		}
		provided := r.Header.Get(sharePasswordHeader)
		if !sharePasswordMatches(passwordHash, provided) {
			if ipHash != "" && strings.TrimSpace(provided) != "" {
				if retry, locked := h.passwordGuard.recordFailure(r.Context(), shareID, ipHash); locked {
					rejectSharePasswordLocked(w, retry)
					return
				}
			}
			JSONWithCode(w, http.StatusUnauthorized, CodeSharePasswordRequired,
				map[string]interface{}{"password_required": true}, "share password required")
			return
		}
		if ipHash != "" {
			h.passwordGuard.clearFailures(r.Context(), shareID, ipHash)
		}
	}
	if maxViews != nil && views >= int64(*maxViews) {
		JSONWithCode(w, http.StatusGone, CodeShareViewLimit,
			map[string]interface{}{"max_views": *maxViews}, "share view limit reached")
		return
	}

	rows, err := h.store.Query(r.Context(),
		`SELECT role, content, created_at FROM messages
		 WHERE session_id = $1 AND id = ANY($2::text[]) AND role IN ('user', 'assistant')
		 ORDER BY created_at ASC, id ASC`, sessionID, messageIDs)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "query messages failed")
		return
	}
	defer rows.Close()

	type sharedMessage struct {
		Role      string    `json:"role"`
		Content   string    `json:"content"`
		CreatedAt time.Time `json:"created_at"`
	}
	messages := make([]sharedMessage, 0, 16)
	for rows.Next() {
		var m sharedMessage
		if err := rows.Scan(&m.Role, &m.Content, &m.CreatedAt); err != nil {
			continue
		}
		m.Content = stripUserInputTag(m.Content)
		messages = append(messages, m)
	}
	if err := rows.Err(); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "iterate messages failed")
		return
	}

	OK(w, map[string]interface{}{
		"id":         shareID,
		"title":      title,
		"created_at": createdAt,
		"messages":   messages,
	})

	h.recordAccessAsync(r, shareID)
}

const shareTTL = 30 * 24 * time.Hour

type activeShareInfo struct {
	ID          string
	CreatedAt   time.Time
	HasPassword bool
	MaxViews    *int
}

func (h *ShareHandler) activeShare(r *http.Request, sessionID string) (*activeShareInfo, error) {
	info := &activeShareInfo{}
	err := db.GlobalDBManager.QueryRow(r.Context(),
		`SELECT id, created_at, COALESCE(password_hash, '') <> '', max_views
		 FROM conversation_shares
		 WHERE session_id = $1 AND revoked_at IS NULL
		   AND expires_at > NOW()
		 LIMIT 1`, sessionID).
		Scan(&info.ID, &info.CreatedAt, &info.HasPassword, &info.MaxViews)
	if err != nil {
		return nil, nil
	}
	return info, nil
}

func dedupe(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}
