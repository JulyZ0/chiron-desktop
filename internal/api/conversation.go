package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/engine"
	"github.com/JulyZ0/chiron-desktop/internal/id"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

type ConversationHandler struct {
	authenticator *auth.Authenticator
	sessionMgr    *session.Manager
	pythonClient  *engine.PythonClient
}

func NewConversationHandler(a *auth.Authenticator, sm *session.Manager, pythonClient *engine.PythonClient) *ConversationHandler {
	return &ConversationHandler{authenticator: a, sessionMgr: sm, pythonClient: pythonClient}
}

const (
	conversationListDefaultPerPage = 100
	conversationListMaxPerPage     = 200
	conversationListMaxPage        = 1000
)

func clampConversationPaging(page, perPage int) (int, int) {
	if page < 1 {
		page = 1
	}
	if page > conversationListMaxPage {
		page = conversationListMaxPage
	}
	if perPage < 1 {
		perPage = conversationListDefaultPerPage
	}
	if perPage > conversationListMaxPerPage {
		perPage = conversationListMaxPerPage
	}
	return page, perPage
}

type Conversation struct {
	ID               string     `json:"id"`
	Title            string     `json:"title"`
	Pinned           bool       `json:"pinned"`
	Tag              string     `json:"tag,omitempty"`
	Alias            string     `json:"alias,omitempty"`
	ParentSessionID  string     `json:"parent_session_id,omitempty"`
	ParentTitle      string     `json:"parent_title,omitempty"`
	BranchFromSeq    int        `json:"branch_from_seq,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
	Messages         []Message  `json:"messages,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	Cursor           string     `json:"cursor,omitempty"`
	HasMore          bool       `json:"has_more"`
	ToolCursor       string     `json:"tool_cursor,omitempty"`
	ToolHasMore      bool       `json:"tool_has_more"`
	ToolCallsPartial bool       `json:"tool_calls_partial,omitempty"`
	Running          bool       `json:"running,omitempty"`
}

type Message struct {
	ID        string    `json:"id"`
	Role      string    `json:"role"`
	Content   string    `json:"content"`
	ToolCalls string    `json:"tool_calls,omitempty"`
	TurnID    string    `json:"turn_id,omitempty"`
	Source    string    `json:"source,omitempty"`
	Origin    string    `json:"origin,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type ToolCall struct {
	ID              string    `json:"id"`
	ToolName        string    `json:"tool_name"`
	Input           string    `json:"input"`
	Output          string    `json:"output"`
	IsError         bool      `json:"is_error"`
	CreatedAt       time.Time `json:"created_at"`
	OutputBytes     int       `json:"output_bytes,omitempty"`
	OutputTruncated bool      `json:"output_truncated,omitempty"`
}

func (h *ConversationHandler) List(w http.ResponseWriter, r *http.Request) {
	claims := auth.GetClaims(r.Context())

	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	perPage, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	page, perPage = clampConversationPaging(page, perPage)

	sessions, err := h.sessionMgr.ListSessions(r.Context(), claims.UserID, page, perPage)
	if err != nil {
		OK(w, []Conversation{})
		return
	}

	convs := make([]Conversation, 0, len(sessions))
	for _, s := range sessions {
		convs = append(convs, Conversation{
			ID:              s.ID,
			Title:           s.Title,
			Pinned:          s.Pinned,
			Tag:             s.Tag,
			Alias:           s.Alias,
			ParentSessionID: s.ParentSessionID,
			BranchFromSeq:   s.BranchFromSeq,
			CreatedAt:       s.CreatedAt,
			UpdatedAt:       s.UpdatedAt,
		})
	}
	if titles := parentTitlesFor(r.Context(), h.sessionMgr, convs); len(titles) > 0 {
		for i := range convs {
			if convs[i].ParentSessionID != "" {
				convs[i].ParentTitle = titles[convs[i].ParentSessionID]
			}
		}
	}
	OK(w, convs)
}

func parentTitlesFor(ctx context.Context, mgr *session.Manager, convs []Conversation) map[string]string {
	ids := make([]string, 0, len(convs))
	for _, c := range convs {
		if c.ParentSessionID != "" {
			ids = append(ids, c.ParentSessionID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	titles, err := mgr.ParentTitles(ctx, ids)
	if err != nil {
		slog.Warn("query parent titles", "error", err)
		return nil
	}
	return titles
}

func (h *ConversationHandler) ForkPoints(w http.ResponseWriter, r *http.Request) {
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

	points, err := h.sessionMgr.ListForkPoints(r.Context(), id)
	if err != nil {
		slog.Warn("list fork points failed", "session", id, "error", err)
		JSON(w, http.StatusInternalServerError, APIResponse{
			Success: false,
			Error:   "cannot list fork points: " + err.Error(),
		})
		return
	}

	JSON(w, http.StatusOK, APIResponse{
		Success: true,
		Data: map[string]interface{}{
			"points": points,
			"total":  len(points),
		},
	})
}

func (h *ConversationHandler) Get(w http.ResponseWriter, r *http.Request) {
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

	limit := 50
	if l := r.URL.Query().Get("limit"); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	before := r.URL.Query().Get("before")
	toolBefore := r.URL.Query().Get("tool_before")

	type pageResult struct {
		page session.MessagePage
		err  error
	}
	pageCh := make(chan pageResult, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				slog.Error("conversation message fetch panic", "session", id, "panic", r)
				pageCh <- pageResult{err: fmt.Errorf("panic: %v", r)}
			}
		}()
		p, e := h.sessionMgr.GetMessagesPage(r.Context(), id, limit, before)
		pageCh <- pageResult{p, e}
	}()
	tcPage, tcErr := h.sessionMgr.GetToolCallsPage(r.Context(), id, limit, toolBefore)
	toolCallsPartial := false
	if tcErr != nil {
		toolCallsPartial = true
		slog.Warn("tool calls page failed", "session", id, "error", tcErr)
	}

	var pr pageResult
	select {
	case pr = <-pageCh:
	case <-r.Context().Done():
		pr = pageResult{err: r.Context().Err()}
		slog.Warn("conversation fetch context cancelled", "session", id)
	}
	page := pr.page
	err = pr.err
	if err != nil {
		page = session.MessagePage{}
	}

	conv := Conversation{
		ID:               sess.ID,
		Title:            sess.Title,
		Pinned:           sess.Pinned,
		Tag:              sess.Tag,
		Alias:            sess.Alias,
		ParentSessionID:  sess.ParentSessionID,
		BranchFromSeq:    sess.BranchFromSeq,
		CreatedAt:        sess.CreatedAt,
		UpdatedAt:        sess.UpdatedAt,
		Messages:         make([]Message, 0),
		Cursor:           page.Cursor,
		HasMore:          page.HasMore,
		ToolCursor:       tcPage.Cursor,
		ToolHasMore:      tcPage.HasMore,
		ToolCallsPartial: toolCallsPartial,
	}
	if _, running := engine.RunOwner(r.Context(), sess.ID); running {
		conv.Running = true
	}
	if conv.ParentSessionID != "" {
		conv.ParentTitle = parentTitlesFor(r.Context(), h.sessionMgr, []Conversation{conv})[conv.ParentSessionID]
	}
	for _, m := range page.Messages {
		conv.Messages = append(conv.Messages, Message{
			ID:        m.ID,
			Role:      m.Role,
			Content:   m.Content,
			ToolCalls: m.ToolCalls,
			TurnID:    m.TurnID,
			Source:    m.Source,
			Origin:    m.Origin,
			CreatedAt: m.CreatedAt,
		})
	}
	for _, tc := range tcPage.ToolCalls {
		conv.ToolCalls = append(conv.ToolCalls, ToolCall{
			ID:              tc.ID,
			ToolName:        tc.ToolName,
			Input:           tc.Input,
			Output:          tc.Output,
			IsError:         tc.IsError,
			CreatedAt:       tc.CreatedAt,
			OutputBytes:     tc.OutputBytes,
			OutputTruncated: tc.OutputTruncated,
		})
	}
	etag := conversationETag(id, before, toolBefore, limit, sess.UpdatedAt, len(conv.Messages), len(conv.ToolCalls))
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	OK(w, conv)
}

func conversationETag(sessionID, before, toolBefore string, limit int, updatedAt time.Time, msgCount, toolCount int) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d\x00%d\x00%d\x00%d",
		sessionID, before, toolBefore, limit, updatedAt.UnixNano(), msgCount, toolCount)
	return `W/"` + hex.EncodeToString(h.Sum(nil)[:16]) + `"`
}

func etagMatches(ifNoneMatch, etag string) bool {
	ifNoneMatch = strings.TrimSpace(ifNoneMatch)
	if ifNoneMatch == "" {
		return false
	}
	if ifNoneMatch == "*" {
		return true
	}
	want := strings.TrimPrefix(etag, "W/")
	for _, candidate := range strings.Split(ifNoneMatch, ",") {
		if strings.TrimPrefix(strings.TrimSpace(candidate), "W/") == want {
			return true
		}
	}
	return false
}
func (h *ConversationHandler) Create(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title string `json:"title"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	if body.Title == "" {
		body.Title = "新对话"
	}

	claims := auth.GetClaims(r.Context())
	if claims == nil || claims.TenantID == 0 {
		Unauthorized(w, ErrAuthRequired)
		return
	}
	userID := claims.UserID

	sessionID, err := id.UUID()
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "generate id failed")
		return
	}
	sess, err := h.sessionMgr.CreateSession(r.Context(), sessionID, userID, body.Title, claims.TenantID)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "create session failed")
		return
	}

	OK(w, Conversation{
		ID:        sess.ID,
		Title:     sess.Title,
		CreatedAt: sess.CreatedAt,
		UpdatedAt: sess.UpdatedAt,
	})
}

func (h *ConversationHandler) SaveMessages(ctx context.Context, sessionID, userID, userContent, assistantContent string) {
	h.sessionMgr.SaveMessages(ctx, sessionID, userID, userContent, assistantContent)
}

func (h *ConversationHandler) Delete(w http.ResponseWriter, r *http.Request) {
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
	mapWorkspaceIDs := sessionMapWorkspaceIDsForSession(r.Context(), id)

	stopCtx, stopCancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer stopCancel()
	if status, err := cancelSessionRun(stopCtx, h.sessionMgr, id, claims.UserID); err != nil {
		slog.Warn("delete session: cancel run failed", "session_id", id, "error", err)
	} else {
		slog.Info("delete session: run cancelled", "session_id", id, "status", status)
	}
	if err := BroadcastSubagentSessionCancel(stopCtx, id, "session"); err != nil {
		slog.Warn("delete session: subagent cancel broadcast failed", "session_id", id, "error", err)
	}
	if err := h.interruptEngineSession(stopCtx, id, claims.UserID, "session deleted"); err != nil {
		slog.Warn("delete session: engine interrupt failed", "session_id", id, "error", err)
	}

	if err := h.sessionMgr.DeleteSession(r.Context(), id); err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "delete session failed")
		return
	}

	invalidateSessionMapWorkspaces(r.Context(), mapWorkspaceIDs)

	OK(w, map[string]string{"status": "deleted"})
}

func (h *ConversationHandler) interruptEngineSession(ctx context.Context, sessionID, userID, reason string) error {
	if h.pythonClient == nil {
		return nil
	}
	var out map[string]any
	return h.pythonClient.PostJSON(ctx, "/v1/agent/interrupt", map[string]string{
		"session_id": sessionID,
		"user_id":    userID,
		"reason":     reason,
	}, &out)
}

func (h *ConversationHandler) Update(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		BadRequest(w, "id is required")
		return
	}

	var body struct {
		Title  *string `json:"title"`
		Pinned *bool   `json:"pinned"`
		Tag    *string `json:"tag"`
		Alias  *string `json:"alias"`
	}
	if err := DecodeJSON(w, r, &body); err != nil {
		BadRequest(w, "invalid request")
		return
	}
	if body.Title == nil && body.Pinned == nil && body.Tag == nil && body.Alias == nil {
		BadRequest(w, "title, pinned, tag or alias is required")
		return
	}
	if body.Title != nil && strings.TrimSpace(*body.Title) == "" {
		BadRequest(w, "title is required")
		return
	}
	if body.Tag != nil {
		trimmed := strings.TrimSpace(*body.Tag)
		if len([]rune(trimmed)) > 64 {
			BadRequest(w, "tag is too long")
			return
		}
		body.Tag = &trimmed
	}
	if body.Alias != nil {
		trimmed := strings.TrimSpace(*body.Alias)
		if len([]rune(trimmed)) > 64 {
			BadRequest(w, "alias is too long")
			return
		}
		body.Alias = &trimmed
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

	updated, err := h.sessionMgr.UpdateSession(r.Context(), id, session.SessionUpdate{
		Title:  body.Title,
		Pinned: body.Pinned,
		Tag:    body.Tag,
		Alias:  body.Alias,
	})
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "update session failed")
		return
	}

	out := Conversation{
		ID:              updated.ID,
		Title:           updated.Title,
		Pinned:          updated.Pinned,
		Tag:             updated.Tag,
		Alias:           updated.Alias,
		ParentSessionID: updated.ParentSessionID,
		BranchFromSeq:   updated.BranchFromSeq,
		CreatedAt:       updated.CreatedAt,
		UpdatedAt:       updated.UpdatedAt,
	}
	if out.ParentSessionID != "" {
		out.ParentTitle = parentTitlesFor(r.Context(), h.sessionMgr, []Conversation{out})[out.ParentSessionID]
	}
	OK(w, out)
}

func userIDFromClaims(claims *auth.Claims) string {
	if claims == nil {
		return ""
	}
	return claims.UserID
}
