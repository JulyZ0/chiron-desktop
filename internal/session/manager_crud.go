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

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/model"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func (m *Manager) GetSession(ctx context.Context, id string) (*model.Session, error) {
	if id == "" {
		return nil, fmt.Errorf("session id is required")
	}

	if m.rdb != nil {
		data, err := m.rdb.Get(ctx, redisKeyPrefix+id).Bytes()
		if err == nil {
			var entry sessionCacheEntry
			if json.Unmarshal(data, &entry) == nil && entry.D != nil {
				return entry.D, nil
			}
			m.rdb.Del(ctx, redisKeyPrefix+id)
		}
	}

	if m.pool == nil {
		return nil, fmt.Errorf("database not available")
	}

	var s model.Session
	err := m.pool.QueryRow(ctx,
		`SELECT id, COALESCE(user_id::text, ''), COALESCE(title, ''), COALESCE(pinned, false), COALESCE(tag, ''), COALESCE(alias, ''), COALESCE(parent_session_id::text, ''), COALESCE(branch_from_seq, 0), created_at, updated_at
		 FROM sessions WHERE id = $1`, id).
		Scan(&s.ID, &s.UserID, &s.Title, &s.Pinned, &s.Tag, &s.Alias, &s.ParentSessionID, &s.BranchFromSeq, &s.CreatedAt, &s.UpdatedAt)
	if err == pgx.ErrNoRows {
		return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, id)
	} else if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "22P02" {
			return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, id)
		}
		return nil, fmt.Errorf("query session: %w", err)
	}

	m.cacheSession(ctx, &s)
	return &s, nil
}

const DefaultTenantID = db.DefaultTenantID

func (m *Manager) CreateSession(ctx context.Context, id, userID, title string, tenantID int16) (*model.Session, error) {
	if id == "" {
		return nil, fmt.Errorf("session id is required")
	}
	if tenantID == 0 {
		tenantID = DefaultTenantID
	}

	if title == "" {
		title = "New Chat"
	}

	now := time.Now()
	s := &model.Session{
		ID:        id,
		UserID:    userID,
		Title:     title,
		CreatedAt: now,
		UpdatedAt: now,
	}

	var uid *string
	if userID != "" {
		uid = &userID
	}

	if m.pool != nil {
		tag, err := m.pool.Exec(ctx,
			`INSERT INTO sessions (id, tenant_id, user_id, title, created_at, updated_at)
			 VALUES ($1, $2, $3::uuid, $4, $5, $6)
			 ON CONFLICT (id) DO UPDATE SET title = EXCLUDED.title, updated_at = EXCLUDED.updated_at
			  WHERE sessions.user_id IS NOT DISTINCT FROM EXCLUDED.user_id`,
			id, tenantID, uid, title, now, now)
		if err != nil {
			return nil, fmt.Errorf("create session: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil, fmt.Errorf("create session: %w: %s", ErrSessionForbidden, id)
		}
	}

	m.cacheSession(ctx, s)
	return s, nil
}

const (
	sessionListDefaultPerPage = 100
	sessionListMaxPerPage     = 200
	sessionListMaxPage        = 1000
)

func (m *Manager) ListSessions(ctx context.Context, userID string, page, perPage int) ([]model.Session, error) {
	if m.pool == nil {
		return nil, nil
	}
	if page < 1 {
		page = 1
	}
	if page > sessionListMaxPage {
		page = sessionListMaxPage
	}
	if perPage < 1 {
		perPage = sessionListDefaultPerPage
	}
	if perPage > sessionListMaxPerPage {
		perPage = sessionListMaxPerPage
	}
	offset := (page - 1) * perPage

	rows, err := m.pool.Query(ctx,
		`SELECT id, COALESCE(user_id::text, ''), COALESCE(title, ''), COALESCE(pinned, false), COALESCE(tag, ''), COALESCE(alias, ''), COALESCE(parent_session_id::text, ''), COALESCE(branch_from_seq, 0), created_at, updated_at
		 FROM sessions
		 WHERE user_id = $1
		 ORDER BY pinned DESC, updated_at DESC
		 LIMIT $2 OFFSET $3`, userID, perPage, offset)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()

	var sessions []model.Session
	for rows.Next() {
		var s model.Session
		if err := rows.Scan(&s.ID, &s.UserID, &s.Title, &s.Pinned, &s.Tag, &s.Alias, &s.ParentSessionID, &s.BranchFromSeq, &s.CreatedAt, &s.UpdatedAt); err != nil {
			slog.Warn("scan session row", "error", err)
			continue
		}
		sessions = append(sessions, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sessions: %w", err)
	}

	if sessions == nil {
		sessions = []model.Session{}
	}
	return sessions, nil
}

const deletedSessionTTL = 24 * time.Hour

var deletedSessionPrefix = db.RedisKey("session:deleted:")

func (m *Manager) sessionDeleted(ctx context.Context, id string) bool {
	if m.rdb == nil || id == "" {
		return false
	}
	wctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	n, err := m.rdb.Exists(wctx, deletedSessionPrefix+id).Result()
	return err == nil && n > 0
}

func (m *Manager) markSessionDeleted(ctx context.Context, id string) bool {
	if m.rdb == nil || id == "" {
		return false
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := m.rdb.Set(wctx, deletedSessionPrefix+id, "1", deletedSessionTTL).Err(); err != nil {
		slog.Warn("session deletion tombstone not written", "session", id, "error", err)
		return false
	}
	return true
}

func (m *Manager) unmarkSessionDeleted(ctx context.Context, id string) {
	if m.rdb == nil || id == "" {
		return
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = m.rdb.Del(wctx, deletedSessionPrefix+id).Err()
}

func (m *Manager) DeleteSession(ctx context.Context, id string) error {
	if id == "" {
		return fmt.Errorf("session id is required")
	}

	marked := m.markSessionDeleted(ctx, id)
	success := false
	defer func() {
		if marked && !success {
			m.unmarkSessionDeleted(ctx, id)
		}
	}()

	m.evictCache(ctx, id)

	if m.pool == nil {
		success = true
		return nil
	}

	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("delete session: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	extras := m.sessionRuntimeTables(ctx)
	stmts := []string{
		`DELETE FROM turns WHERE session_id = $1`,
		`DELETE FROM messages WHERE session_id = $1`,
		`DELETE FROM tool_calls WHERE session_id = $1`,
	}
	if extras["agent_runs"] {
		stmts = append(stmts, `DELETE FROM agent_runs WHERE session_id = $1`)
	}
	if extras["subagent_runs"] {
		stmts = append(stmts, `DELETE FROM subagent_runs WHERE root_session_id = $1`)
	}
	if extras["pending_interactions"] {
		stmts = append(stmts, `DELETE FROM pending_interactions WHERE session_id = $1`)
	}
	if extras["project_checkpoints"] {
		stmts = append(stmts, `DELETE FROM project_checkpoints WHERE session_id = $1`)
	}
	stmts = append(stmts, `DELETE FROM sessions WHERE id = $1`)
	for _, q := range stmts {
		if _, err := tx.Exec(ctx, q, id); err != nil {
			return fmt.Errorf("delete session: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("delete session: commit: %w", err)
	}
	success = true

	return nil
}

func (m *Manager) sessionRuntimeTables(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	if m.pool == nil {
		return out
	}
	const q = `SELECT to_regclass('public.agent_runs') IS NOT NULL,
	                  to_regclass('public.subagent_runs') IS NOT NULL,
	                  to_regclass('public.pending_interactions') IS NOT NULL,
	                  to_regclass('public.project_checkpoints') IS NOT NULL`
	var agentRuns, subagentRuns, pending, checkpoints bool
	if err := m.pool.QueryRow(ctx, q).Scan(&agentRuns, &subagentRuns, &pending, &checkpoints); err != nil {
		return map[string]bool{
			"agent_runs": true, "subagent_runs": true,
			"pending_interactions": true, "project_checkpoints": true,
		}
	}
	out["agent_runs"] = agentRuns
	out["subagent_runs"] = subagentRuns
	out["pending_interactions"] = pending
	out["project_checkpoints"] = checkpoints
	return out
}

type SessionUpdate struct {
	Title  *string
	Pinned *bool
	Tag    *string
	Alias  *string
}

func (u SessionUpdate) empty() bool {
	return u.Title == nil && u.Pinned == nil && u.Tag == nil && u.Alias == nil
}

func buildSessionUpdate(id string, u SessionUpdate, now time.Time) (string, []interface{}) {
	var sets []string
	var args []interface{}
	if u.Title != nil {
		sets = append(sets, fmt.Sprintf("title = $%d", len(args)+1))
		args = append(args, *u.Title)
		sets = append(sets, fmt.Sprintf("updated_at = $%d", len(args)+1))
		args = append(args, now)
	}
	if u.Pinned != nil {
		sets = append(sets, fmt.Sprintf("pinned = $%d", len(args)+1))
		args = append(args, *u.Pinned)
	}
	if u.Tag != nil {
		sets = append(sets, fmt.Sprintf("tag = NULLIF($%d, '')", len(args)+1))
		args = append(args, *u.Tag)
	}
	if u.Alias != nil {
		sets = append(sets, fmt.Sprintf("alias = NULLIF($%d, '')", len(args)+1))
		args = append(args, *u.Alias)
	}
	args = append(args, id)
	return `UPDATE sessions SET ` + strings.Join(sets, ", ") + ` WHERE id = $` + strconv.Itoa(len(args)), args
}

func (m *Manager) UpdateSession(ctx context.Context, id string, upd SessionUpdate) (*model.Session, error) {
	if id == "" {
		return nil, fmt.Errorf("session id is required")
	}
	if upd.empty() {
		return nil, fmt.Errorf("nothing to update")
	}

	if m.pool != nil {
		query, args := buildSessionUpdate(id, upd, time.Now())
		if _, err := m.pool.Exec(ctx, query, args...); err != nil {
			return nil, fmt.Errorf("update session: %w", err)
		}
	}

	m.evictCache(ctx, id)
	return m.GetSession(ctx, id)
}

func (m *Manager) CompareAndSetTitle(ctx context.Context, id, userID, oldTitle, newTitle string) (bool, error) {
	newTitle = strings.TrimSpace(newTitle)
	if id == "" || newTitle == "" {
		return false, nil
	}
	if m.pool == nil {
		return false, fmt.Errorf("database not available")
	}
	tag, err := m.pool.Exec(ctx,
		`UPDATE sessions SET title = $1, updated_at = NOW()
		  WHERE id = $2 AND user_id = $3 AND COALESCE(title, '') = $4`,
		newTitle, id, userID, oldTitle)
	if err != nil {
		return false, fmt.Errorf("compare-and-set session title: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	m.evictCache(ctx, id)
	return true, nil
}
