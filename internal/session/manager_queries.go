package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/model"
)

type MessagePage struct {
	Messages []model.Message
	HasMore  bool
	Cursor   string
}

func (m *Manager) GetMessagesPage(ctx context.Context, sessionID string, limit int, before string) (MessagePage, error) {
	page := MessagePage{}
	if m.pool == nil || limit <= 0 {
		return page, nil
	}
	query := `SELECT id, session_id, role, content, COALESCE(tool_calls::text, ''), COALESCE(turn_id::text, ''),
		          COALESCE(to_jsonb(messages)->>'source', ''), created_at, seq
		   FROM messages
		   WHERE session_id = $1`
	args := []interface{}{sessionID}

	if before != "" {
		parts := strings.SplitN(before, "|", 2)
		if len(parts) == 2 {
			if seq, err := strconv.ParseInt(parts[0], 10, 64); err == nil {
				query += ` AND seq < $2`
				args = append(args, seq)
			} else if t, err := time.Parse(time.RFC3339Nano, parts[0]); err == nil {
				query += ` AND (created_at < $2 OR (created_at = $2 AND id < $3))`
				args = append(args, t, parts[1])
			}
		}
	}

	query += ` ORDER BY seq DESC, created_at DESC, id DESC LIMIT $` + strconv.Itoa(len(args)+1)
	args = append(args, limit+1)

	rows, err := m.pool.Query(ctx, query, args...)
	if err != nil {
		return page, fmt.Errorf("query messages page: %w", err)
	}
	defer rows.Close()

	var msgs []model.Message
	var seqs []int64
	for rows.Next() {
		var msg model.Message
		var seq int64
		if err := rows.Scan(&msg.ID, &msg.SessionID, &msg.Role, &msg.Content, &msg.ToolCalls, &msg.TurnID, &msg.Source, &msg.CreatedAt, &seq); err != nil {
			slog.Warn("scan message row", "error", err)
			continue
		}
		msgs = append(msgs, msg)
		seqs = append(seqs, seq)
	}
	if err := rows.Err(); err != nil {
		return page, fmt.Errorf("iterate messages page: %w", err)
	}

	if len(msgs) > limit {
		page.HasMore = true
		msgs = msgs[:limit]
		seqs = seqs[:limit]
	}
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
		seqs[i], seqs[j] = seqs[j], seqs[i]
	}
	page.Messages = msgs
	if len(msgs) > 0 {
		page.Cursor = strconv.FormatInt(seqs[0], 10) + "|" + msgs[0].ID
	}
	m.attachTurnOrigins(ctx, msgs)
	return page, nil
}

func (m *Manager) attachTurnOrigins(ctx context.Context, msgs []model.Message) {
	turnIDs := make([]string, 0, len(msgs))
	seen := make(map[string]bool, len(msgs))
	for _, msg := range msgs {
		if msg.TurnID == "" || seen[msg.TurnID] {
			continue
		}
		seen[msg.TurnID] = true
		turnIDs = append(turnIDs, msg.TurnID)
	}
	if len(turnIDs) == 0 {
		return
	}

	rows, err := m.pool.Query(ctx,
		`SELECT id::text, COALESCE(origin, '')
		   FROM turns WHERE id::text = ANY($1::text[])`, turnIDs)
	if isMissingColumn(err, "origin") {
		return
	}
	if err != nil {
		slog.Warn("query turn origins", "error", err)
		return
	}
	defer rows.Close()

	origins := make(map[string]string, len(turnIDs))
	for rows.Next() {
		var id, origin string
		if err := rows.Scan(&id, &origin); err != nil {
			slog.Warn("scan turn origin row", "error", err)
			continue
		}
		if origin != "" {
			origins[id] = origin
		}
	}
	if len(origins) == 0 {
		return
	}
	for i := range msgs {
		msgs[i].Origin = origins[msgs[i].TurnID]
	}
}

type ForkPoint struct {
	Index     int       `json:"index"`
	Role      string    `json:"role"`
	Preview   string    `json:"preview"`
	CreatedAt time.Time `json:"created_at"`
}

func (m *Manager) ListForkPoints(ctx context.Context, sessionID string) ([]ForkPoint, error) {
	if m.pool == nil {
		return nil, errors.New("database unavailable")
	}
	rows, err := m.pool.Query(ctx,
		`SELECT rn, role, content, created_at
		   FROM (SELECT role, content, created_at,
		                ROW_NUMBER() OVER (ORDER BY created_at, id) AS rn
		           FROM messages
		          WHERE session_id = $1) g
		  ORDER BY rn`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("query fork points: %w", err)
	}
	defer rows.Close()

	points := make([]ForkPoint, 0, 32)
	for rows.Next() {
		var (
			rn   int64
			role string
			body string
			at   time.Time
		)
		if err := rows.Scan(&rn, &role, &body, &at); err != nil {
			return nil, fmt.Errorf("scan fork point: %w", err)
		}
		points = append(points, ForkPoint{
			Index:     int(rn),
			Role:      role,
			Preview:   previewOf(body),
			CreatedAt: at,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate fork points: %w", err)
	}
	return points, nil
}

const forkPointPreviewRunes = 120

func previewOf(s string) string {
	flat := strings.Join(strings.Fields(s), " ")
	runes := []rune(flat)
	if len(runes) <= forkPointPreviewRunes {
		return flat
	}
	return string(runes[:forkPointPreviewRunes]) + "…"
}

func (m *Manager) GetMessages(ctx context.Context, sessionID string, limit ...int) ([]model.Message, error) {
	if m.pool == nil {
		return nil, nil
	}

	query := `SELECT id, session_id, role, content, COALESCE(tool_calls::text, ''), COALESCE(turn_id::text, ''),
		          COALESCE(to_jsonb(messages)->>'source', ''), created_at
		   FROM messages
		   WHERE session_id = $1
		   ORDER BY created_at ASC`
	args := []interface{}{sessionID}

	if len(limit) > 0 && limit[0] > 0 {
		query = `SELECT id, session_id, role, content, COALESCE(tool_calls::text, ''), COALESCE(turn_id::text, ''),
		          COALESCE(source, ''), created_at FROM (
			   SELECT id, session_id, role, content, tool_calls, turn_id, created_at,
			          to_jsonb(messages)->>'source' AS source
			   FROM messages
			   WHERE session_id = $1
			   ORDER BY created_at DESC
			   LIMIT $2
		   ) sub ORDER BY created_at ASC`
		args = append(args, limit[0])
	}

	rows, err := m.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query messages: %w", err)
	}
	defer rows.Close()

	var msgs []model.Message
	for rows.Next() {
		var msg model.Message
		if err := rows.Scan(&msg.ID, &msg.SessionID, &msg.Role, &msg.Content, &msg.ToolCalls, &msg.TurnID, &msg.Source, &msg.CreatedAt); err != nil {
			slog.Warn("scan message row", "error", err)
			continue
		}
		msgs = append(msgs, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate messages: %w", err)
	}

	if msgs == nil {
		msgs = []model.Message{}
	}
	return msgs, nil
}

func (m *Manager) ParentTitles(ctx context.Context, ids []string) (map[string]string, error) {
	if m.pool == nil || len(ids) == 0 {
		return nil, nil
	}
	uniq := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		uniq = append(uniq, id)
	}
	if len(uniq) == 0 {
		return nil, nil
	}

	rows, err := m.pool.Query(ctx,
		`SELECT id::text, COALESCE(NULLIF(alias, ''), NULLIF(title, ''), '')
		   FROM sessions
		  WHERE id::text = ANY($1::text[])`, uniq)
	if err != nil {
		return nil, fmt.Errorf("query parent titles: %w", err)
	}
	defer rows.Close()

	out := make(map[string]string, len(uniq))
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			slog.Warn("scan parent title row", "error", err)
			continue
		}
		out[id] = name
	}
	return out, nil
}
