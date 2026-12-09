package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func (m *Manager) SaveMessage(ctx context.Context, sessionID, role, content string) error {
	if m.pool == nil {
		return nil
	}

	_, err := m.pool.Exec(ctx,
		`INSERT INTO sessions (id, tenant_id, user_id, title, created_at, updated_at)
		 VALUES ($1, $2, NULL::uuid, '', NOW(), NOW())
		 ON CONFLICT (id) DO UPDATE SET updated_at = NOW()`,
		sessionID, tenantIDFromContext(ctx))
	if err != nil {
		return fmt.Errorf("ensure session: %w", err)
	}

	msgID, err := genID()
	if err != nil {
		return fmt.Errorf("generate message id: %w", err)
	}
	_, err = m.pool.Exec(ctx,
		`INSERT INTO messages (id, session_id, role, content, created_at) VALUES ($1, $2, $3, $4, NOW())`,
		msgID, sessionID, role, content)
	if err != nil {
		return fmt.Errorf("save message: %w", err)
	}

	m.evictCache(ctx, sessionID)
	return nil
}

func isMissingColumn(err error, column string) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "42703"
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "column") && strings.Contains(msg, strings.ToLower(column))
}

func (m *Manager) ensureSessionOwned(ctx context.Context, sessionID, userID string) error {
	return m.ensureSessionOwnedWithTitle(ctx, sessionID, userID, "")
}

func (m *Manager) ensureSessionOwnedWithTitle(ctx context.Context, sessionID, userID, title string) error {
	if m.pool == nil {
		return nil
	}
	if sessionID == "" {
		return errors.New("session id is required")
	}
	if m.sessionDeleted(ctx, sessionID) {
		return fmt.Errorf("%w: %s (session deleted)", ErrSessionForbidden, sessionID)
	}
	var ensured string
	err := m.pool.QueryRow(ctx,
		`INSERT INTO sessions (id, tenant_id, user_id, title, created_at, updated_at)
		 VALUES ($1, $2, NULLIF($3, '')::uuid, LEFT($4, 255), NOW(), NOW())
		 ON CONFLICT (id) DO UPDATE SET
		     updated_at = NOW(),
		     title = CASE
		         -- 默认标题（前端建会话时写入）不能挡住首条消息标题：
		         -- 旧实现只认 '' / NULL，于是所有 UI 创建的会话永远停在“新对话”。
		         WHEN sessions.title IS NULL OR sessions.title = ''
		              OR sessions.title IN ('新对话', 'New Chat', 'New conversation', 'New chat')
		             THEN LEFT($4, 255)
		         ELSE sessions.title
		     END
		  WHERE sessions.user_id = EXCLUDED.user_id
		 RETURNING id`,
		sessionID, tenantIDFromContext(ctx), userID, title).Scan(&ensured)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: %s", ErrSessionForbidden, sessionID)
	}
	return err
}

func (m *Manager) SaveUserMessage(ctx context.Context, sessionID, userID, userContent, turnID, source string) {
	if m.pool == nil || userContent == "" {
		return
	}
	if err := m.ensureSessionOwnedWithTitle(ctx, sessionID, userID, truncateTitle(userContent)); err != nil {
		slog.Warn("save user message refused", "session", sessionID, "error", err)
		return
	}
	msgID, err := genID()
	if err != nil {
		slog.Warn("generate message id", "error", err)
		return
	}
	_, err = m.pool.Exec(ctx,
		`INSERT INTO messages (id, session_id, role, content, turn_id, source, created_at)
		 VALUES ($1, $2, 'user', $3, NULLIF($4, ''), $5, NOW())`,
		msgID, sessionID, userContent, turnID, source)
	if isMissingColumn(err, "source") {
		_, err = m.pool.Exec(ctx,
			`INSERT INTO messages (id, session_id, role, content, turn_id, created_at)
			 VALUES ($1, $2, 'user', $3, NULLIF($4, ''), NOW())`,
			msgID, sessionID, userContent, turnID)
	}
	if err != nil {
		slog.Error("save user message", "session", sessionID, "turn", turnID, "error", err)
	}
	m.evictCache(ctx, sessionID)
}

func (m *Manager) SaveAssistantMessage(ctx context.Context, sessionID, assistantContent, toolCallsJSON, turnID string) {
	if m.pool == nil {
		return
	}
	msgID, err := genID()
	if err != nil {
		slog.Warn("generate message id", "error", err)
		return
	}
	m.UpsertAssistantMessage(ctx, sessionID, msgID, assistantContent, toolCallsJSON, turnID)
}

func (m *Manager) UpsertAssistantMessage(ctx context.Context, sessionID, messageID, assistantContent, toolCallsJSON, turnID string) {
	if m.pool == nil || messageID == "" {
		return
	}
	if toolCallsJSON == "" {
		toolCallsJSON = "[]"
	}
	if assistantContent == "" && toolCallsJSON == "[]" {
		return
	}
	_, err := m.pool.Exec(ctx,
		`INSERT INTO messages (id, session_id, role, content, tool_calls, turn_id, created_at)
		 VALUES ($1, $2, 'assistant', $3, $4::jsonb, NULLIF($5, ''), NOW())
		 ON CONFLICT (id) DO UPDATE SET content = EXCLUDED.content,
		   tool_calls = EXCLUDED.tool_calls,
		   turn_id = COALESCE(EXCLUDED.turn_id, messages.turn_id)`,
		messageID, sessionID, assistantContent, toolCallsJSON, turnID)
	if err != nil {
		slog.Error("upsert assistant message", "session", sessionID, "message", messageID, "turn", turnID, "error", err)
	}
	m.evictCache(ctx, sessionID)
}

func pgUUIDOrNil(v string) *string {
	if len(v) != 36 {
		return nil
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return nil
			}
			continue
		}
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return nil
		}
	}
	return &v
}

func (m *Manager) CreateTurn(ctx context.Context, turnID, sessionID, userID, origin string) {
	if m.pool == nil || turnID == "" || sessionID == "" {
		return
	}
	if ensureErr := m.ensureSessionOwned(ctx, sessionID, userID); ensureErr != nil {
		slog.Error("ensure session for turn", "session", sessionID, "error", ensureErr)
	}
	_, err := m.pool.Exec(ctx,
		`INSERT INTO turns (id, session_id, user_id, status, started_at, created_at, origin)
		 VALUES ($1, $2, $3, 'running', NOW(), NOW(), $4)
		 ON CONFLICT (id) DO UPDATE SET status = 'running', started_at = NOW()`,
		turnID, pgUUIDOrNil(sessionID), pgUUIDOrNil(userID), origin)
	if isMissingColumn(err, "origin") {
		_, err = m.pool.Exec(ctx,
			`INSERT INTO turns (id, session_id, user_id, status, started_at, created_at)
			 VALUES ($1, $2, $3, 'running', NOW(), NOW())
			 ON CONFLICT (id) DO UPDATE SET status = 'running', started_at = NOW()`,
			turnID, pgUUIDOrNil(sessionID), pgUUIDOrNil(userID))
	}
	if err != nil {
		slog.Error("create turn", "turn", turnID, "session", sessionID, "error", err)
	}
}

const finishTurnSQL = `
UPDATE turns
   SET status = $2, error = NULLIF($3, ''), input_tokens = $4, output_tokens = $5,
       model = NULLIF($6, ''), cached_tokens = $7::bigint, cache_hit = ($7::bigint > 0),
       finished_at = NOW()
 WHERE id = $1`

func (m *Manager) FinishTurn(ctx context.Context, turnID, status, errMsg, model string, inputTokens, outputTokens, cachedTokens int) {
	if m.pool == nil || turnID == "" {
		return
	}
	switch status {
	case "completed", "failed", "cancelled":
	default:
		status = "completed"
	}
	_, err := m.pool.Exec(ctx, finishTurnSQL,
		turnID, status, errMsg, inputTokens, outputTokens, model, cachedTokens)
	if err != nil {
		slog.Error("finish turn", "turn", turnID, "status", status, "error", err)
	}
}

func (m *Manager) SaveToolCall(ctx context.Context, sessionID, toolCallID, toolName, inputJSON, turnID string) {
	if m.pool == nil || toolCallID == "" {
		return
	}
	_, err := m.pool.Exec(ctx,
		`INSERT INTO tool_calls (id, session_id, tool_name, input, output, is_error, turn_id, created_at)
		 VALUES ($1, $2, $3, $4::jsonb, '', false, NULLIF($5, ''), NOW())
		 ON CONFLICT (id) DO UPDATE SET tool_name = EXCLUDED.tool_name, input = EXCLUDED.input,
		   is_error = COALESCE(tool_calls.is_error, EXCLUDED.is_error),
		   turn_id = COALESCE(EXCLUDED.turn_id, tool_calls.turn_id)`,
		toolCallID, sessionID, toolName, normalizeToolInput(inputJSON), turnID)
	if err != nil {
		slog.Error("save tool call", "session", sessionID, "turn", turnID, "error", err)
	}
}

func normalizeToolInput(inputJSON string) string {
	trimmed := strings.TrimSpace(inputJSON)
	if trimmed == "" {
		return "{}"
	}
	if json.Valid([]byte(trimmed)) {
		return trimmed
	}
	if b, err := json.Marshal(map[string]string{"raw": trimmed}); err == nil {
		return string(b)
	}
	return "{}"
}

func (m *Manager) UpdateToolCall(ctx context.Context, toolCallID, output string, isError bool, turnID string) {
	if m.pool == nil || toolCallID == "" {
		return
	}
	_, err := m.pool.Exec(ctx,
		`UPDATE tool_calls
		 SET output = $2, is_error = $3, turn_id = COALESCE(NULLIF($4, ''), turn_id)
		 WHERE id = $1`,
		toolCallID, output, isError, turnID)
	if err != nil {
		slog.Error("update tool call", "call", toolCallID, "error", err)
	}
}

const outputPreviewBytes = 4096

type ToolCallPage struct {
	ToolCalls []model.ToolCall
	HasMore   bool
	Cursor    string
}

func (m *Manager) GetToolCallsPage(ctx context.Context, sessionID string, limit int, before string) (ToolCallPage, error) {
	page := ToolCallPage{}
	if m.pool == nil || limit <= 0 {
		return page, nil
	}
	query := `SELECT id,
		          COALESCE(session_id, ''),
		          COALESCE(tool_name, ''),
		          COALESCE(input, '{}'::json),
		          left(output, ` + strconv.Itoa(outputPreviewBytes) + `),
		          COALESCE(output_bytes, octet_length(output)),
		          (COALESCE(output_bytes, octet_length(output))
		             > octet_length(left(output, ` + strconv.Itoa(outputPreviewBytes) + `))),
		          COALESCE(is_error, false),
		          COALESCE(created_at, TIMESTAMP 'epoch')
		 FROM tool_calls WHERE session_id = $1`
	args := []interface{}{sessionID}
	if before != "" {
		parts := strings.SplitN(before, "|", 2)
		if len(parts) == 2 {
			if t, err := time.Parse(time.RFC3339Nano, parts[0]); err == nil {
				query += ` AND (created_at, id) < ($2, $3)`
				args = append(args, t, parts[1])
			}
		}
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT $` + strconv.Itoa(len(args)+1)
	args = append(args, limit+1)

	rows, err := m.pool.Query(ctx, query, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	var out []model.ToolCall
	for rows.Next() {
		var tc model.ToolCall
		var inputJSON []byte
		var created time.Time
		if err := rows.Scan(&tc.ID, &tc.SessionID, &tc.ToolName, &inputJSON, &tc.Output, &tc.OutputBytes, &tc.OutputTruncated, &tc.IsError, &created); err != nil {
			return page, err
		}
		tc.Input = string(inputJSON)
		tc.CreatedAt = created
		out = append(out, tc)
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if len(out) > limit {
		page.HasMore = true
		out = out[:limit]
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	page.ToolCalls = out
	if len(out) > 0 {
		first := out[0]
		page.Cursor = first.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + first.ID
	}
	return page, nil
}

func (m *Manager) GetToolCalls(ctx context.Context, sessionID string) ([]model.ToolCall, error) {
	if m.pool == nil {
		return nil, nil
	}
	rows, err := m.pool.Query(ctx,
		`SELECT id, COALESCE(session_id, ''), COALESCE(tool_name, ''),
		        COALESCE(input, '{}'::json), output, COALESCE(is_error, false),
		        COALESCE(created_at, TIMESTAMP 'epoch')
		 FROM tool_calls WHERE session_id = $1 ORDER BY created_at ASC, id ASC`,
		sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.ToolCall
	for rows.Next() {
		var tc model.ToolCall
		var inputJSON []byte
		var created time.Time
		if err := rows.Scan(&tc.ID, &tc.SessionID, &tc.ToolName, &inputJSON, &tc.Output, &tc.IsError, &created); err != nil {
			return nil, err
		}
		tc.Input = string(inputJSON)
		tc.CreatedAt = created
		out = append(out, tc)
	}
	return out, rows.Err()
}

const toolOutputMaxChunk = 64 * 1024

func ClampToolOutputLimit(limit int) int {
	if limit <= 0 {
		return outputPreviewBytes
	}
	if limit > toolOutputMaxChunk {
		return toolOutputMaxChunk
	}
	return limit
}

type ToolOutputSlice struct {
	Content    string
	TotalBytes int
	TotalChars int
	NextOffset int
	Found      bool
}

func NextToolOutputOffset(offset int, chunk string, totalChars int) int {
	next := offset + len([]rune(chunk))
	if next > totalChars {
		next = totalChars
	}
	if next < offset {
		next = offset
	}
	return next
}

func (m *Manager) GetToolCallOutput(ctx context.Context, sessionID, toolCallID string, offset, limit int) (ToolOutputSlice, error) {
	if m.pool == nil || sessionID == "" || toolCallID == "" {
		return ToolOutputSlice{}, nil
	}
	if offset < 0 {
		offset = 0
	}
	limit = ClampToolOutputLimit(limit)

	var out ToolOutputSlice
	err := m.pool.QueryRow(ctx,
		`SELECT substring(output from $3 for $4), octet_length(output), char_length(output)
		 FROM tool_calls WHERE id = $1 AND session_id = $2`,
		toolCallID, sessionID, offset+1, limit).
		Scan(&out.Content, &out.TotalBytes, &out.TotalChars)
	if errors.Is(err, pgx.ErrNoRows) {
		return ToolOutputSlice{}, nil
	}
	if err != nil {
		return ToolOutputSlice{}, err
	}

	out.NextOffset = NextToolOutputOffset(offset, out.Content, out.TotalChars)
	out.Found = true
	return out, nil
}

func (m *Manager) SaveMessages(ctx context.Context, sessionID, userID, userContent, assistantContent string) {
	if m.pool == nil {
		return
	}

	if err := m.ensureSessionOwned(ctx, sessionID, userID); err != nil {
		slog.Warn("save messages refused", "session", sessionID, "error", err)
		return
	}

	tx, err := m.pool.Begin(ctx)
	if err != nil {
		slog.Warn("save messages: begin tx failed", "session", sessionID, "error", err)
		return
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()

	if userContent != "" {
		msgID, err := genID()
		if err != nil {
			slog.Warn("generate message id", "error", err)
			return
		}
		if _, err = tx.Exec(ctx,
			`INSERT INTO messages (id, session_id, role, content, created_at) VALUES ($1, $2, 'user', $3, NOW())`,
			msgID, sessionID, userContent); err != nil {
			slog.Warn("save user message (rolled back)", "error", err)
			return
		}
	}
	if assistantContent != "" {
		msgID, err := genID()
		if err != nil {
			slog.Warn("generate message id", "error", err)
			return
		}
		if _, err = tx.Exec(ctx,
			`INSERT INTO messages (id, session_id, role, content, created_at) VALUES ($1, $2, 'assistant', $3, NOW())`,
			msgID, sessionID, assistantContent); err != nil {
			slog.Warn("save assistant message (rolled back)", "error", err)
			return
		}
	}

	if userContent != "" {
		if _, err := tx.Exec(ctx,
			`UPDATE sessions SET title = LEFT($1, 255), updated_at = NOW()
			 WHERE id = $2 AND (title = '' OR title IS NULL)`,
			truncateTitle(userContent), sessionID); err != nil {
			slog.Warn("update session title (rolled back)", "error", err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Warn("save messages: commit failed", "session", sessionID, "error", err)
		return
	}
	committed = true
	m.evictCache(ctx, sessionID)
}
