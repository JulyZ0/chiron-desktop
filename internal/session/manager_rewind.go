package session

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

type RewindPlan struct {
	Keep int
	Noop bool
}

var ErrInvalidRewindKeep = errors.New("keep must be greater than 0")

var ErrRewindAnchorNotFound = errors.New("rewind anchor message not found")

func (m *Manager) ResolveRewindKeep(ctx context.Context, sessionID, userID, messageID string) (int, error) {
	if messageID == "" {
		return 0, ErrRewindAnchorNotFound
	}
	if m.pool == nil {
		return 0, errors.New("database unavailable")
	}
	if m.sessionDeleted(ctx, sessionID) {
		return 0, fmt.Errorf("%w: %s (session deleted)", ErrSessionForbidden, sessionID)
	}
	var exists int
	if err := m.pool.QueryRow(ctx,
		`SELECT 1 FROM sessions
		  WHERE id = $1 AND (user_id = NULLIF($2, '') OR user_id IS NULL)`,
		sessionID, userID).Scan(&exists); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
		}
		return 0, fmt.Errorf("lookup source session: %w", err)
	}

	var seq int64
	if err := m.pool.QueryRow(ctx,
		`SELECT seq FROM messages WHERE session_id = $1 AND id = $2`,
		sessionID, messageID).Scan(&seq); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, fmt.Errorf("%w: %s in %s", ErrRewindAnchorNotFound, messageID, sessionID)
		}
		return 0, fmt.Errorf("locate rewind anchor: %w", err)
	}

	var keep int
	if err := m.pool.QueryRow(ctx,
		`SELECT count(*) FROM messages WHERE session_id = $1 AND seq <= $2`,
		sessionID, seq).Scan(&keep); err != nil {
		return 0, fmt.Errorf("count rewind anchor rank: %w", err)
	}
	return keep, nil
}

func planRewind(keep, total int) (RewindPlan, error) {
	if keep <= 0 {
		return RewindPlan{}, ErrInvalidRewindKeep
	}
	if total < 0 {
		return RewindPlan{}, errors.New("total must not be negative")
	}
	if keep >= total {
		return RewindPlan{Keep: total, Noop: true}, nil
	}
	return RewindPlan{Keep: keep}, nil
}

type RewindResult struct {
	SessionID        string
	Kept             int
	Deleted          int
	RemovedTurns     int
	RemovedToolCalls int
	RemovedFolds     int
}

type RewindPreview struct {
	SessionID   string
	Total       int
	Kept        int
	Noop        bool
	Boundary    int64
	DoomedTurns []string
	TailTurn    string
}

type rewindQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func loadRewindScope(ctx context.Context, q rewindQuerier, sessionID, userID string, keep int) (RewindPreview, error) {
	if _, err := planRewind(keep, 0); err != nil {
		return RewindPreview{}, err
	}
	var exists int
	if err := q.QueryRow(ctx,
		`SELECT 1 FROM sessions
		  WHERE id = $1 AND (user_id = NULLIF($2, '') OR user_id IS NULL)`,
		sessionID, userID).Scan(&exists); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RewindPreview{}, fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
		}
		return RewindPreview{}, fmt.Errorf("lookup source session: %w", err)
	}

	var total int
	if err := q.QueryRow(ctx,
		`SELECT count(*) FROM messages WHERE session_id = $1`, sessionID).Scan(&total); err != nil {
		return RewindPreview{}, fmt.Errorf("count messages: %w", err)
	}
	plan, err := planRewind(keep, total)
	if err != nil {
		return RewindPreview{}, err
	}
	out := RewindPreview{SessionID: sessionID, Total: total, Kept: plan.Keep, Noop: plan.Noop}
	if total > 0 {
		if err := q.QueryRow(ctx,
			`SELECT COALESCE(turn_id, '') FROM messages
			  WHERE session_id = $1 ORDER BY seq DESC LIMIT 1`,
			sessionID).Scan(&out.TailTurn); err != nil {
			return RewindPreview{}, fmt.Errorf("locate tail turn: %w", err)
		}
	}
	if plan.Noop {
		return out, nil
	}

	if err := q.QueryRow(ctx,
		`SELECT seq FROM messages WHERE session_id = $1
		  ORDER BY seq ASC OFFSET $2 - 1 LIMIT 1`,
		sessionID, plan.Keep).Scan(&out.Boundary); err != nil {
		return RewindPreview{}, fmt.Errorf("locate rewind boundary: %w", err)
	}

	rows, err := q.Query(ctx,
		`SELECT t.id::text
		   FROM turns t
		   JOIN messages m ON m.turn_id = t.id AND m.seq > $2
		  WHERE t.session_id = $1
		  GROUP BY t.id
		 HAVING NOT EXISTS (SELECT 1 FROM messages m2
		                     WHERE m2.turn_id = t.id AND m2.seq <= $2)
		  ORDER BY min(m.seq)`,
		sessionID, out.Boundary)
	if err != nil {
		return RewindPreview{}, fmt.Errorf("list doomed turns: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return RewindPreview{}, fmt.Errorf("scan doomed turn: %w", err)
		}
		out.DoomedTurns = append(out.DoomedTurns, id)
	}
	if err := rows.Err(); err != nil {
		return RewindPreview{}, fmt.Errorf("iterate doomed turns: %w", err)
	}
	return out, nil
}

func (m *Manager) PreviewRewind(ctx context.Context, sessionID, userID string, keep int) (RewindPreview, error) {
	if m.pool == nil {
		return RewindPreview{}, errors.New("database unavailable")
	}
	if m.sessionDeleted(ctx, sessionID) {
		return RewindPreview{}, fmt.Errorf("%w: %s (session deleted)", ErrSessionForbidden, sessionID)
	}
	return loadRewindScope(ctx, m.pool, sessionID, userID, keep)
}

func (m *Manager) RewindSession(ctx context.Context, sessionID, userID string, keep int) (RewindResult, error) {
	if _, err := planRewind(keep, 0); err != nil {
		return RewindResult{}, err
	}
	if m.pool == nil {
		return RewindResult{}, errors.New("database unavailable")
	}
	if m.sessionDeleted(ctx, sessionID) {
		return RewindResult{}, fmt.Errorf("%w: %s (session deleted)", ErrSessionForbidden, sessionID)
	}

	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return RewindResult{}, fmt.Errorf("begin rewind tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	scope, err := loadRewindScope(ctx, tx, sessionID, userID, keep)
	if err != nil {
		return RewindResult{}, err
	}
	result := RewindResult{SessionID: sessionID, Kept: scope.Kept}
	if scope.Noop {
		return result, nil
	}

	tag, err := tx.Exec(ctx,
		`DELETE FROM messages WHERE session_id = $1 AND seq > $2`, sessionID, scope.Boundary)
	if err != nil {
		return RewindResult{}, fmt.Errorf("delete messages: %w", err)
	}
	result.Deleted = int(tag.RowsAffected())

	if len(scope.DoomedTurns) > 0 {
		tag, err = tx.Exec(ctx,
			`DELETE FROM tool_calls WHERE session_id = $1 AND turn_id = ANY($2::text[])`,
			sessionID, scope.DoomedTurns)
		if err != nil {
			return RewindResult{}, fmt.Errorf("delete tool calls: %w", err)
		}
		result.RemovedToolCalls = int(tag.RowsAffected())

		tag, err = tx.Exec(ctx,
			`DELETE FROM turns WHERE session_id = $1 AND id = ANY($2::text[])`,
			sessionID, scope.DoomedTurns)
		if err != nil {
			return RewindResult{}, fmt.Errorf("delete turns: %w", err)
		}
		result.RemovedTurns = int(tag.RowsAffected())
	}

	if ok, err := tableExistsTx(ctx, tx, "session_folds"); err != nil {
		return RewindResult{}, err
	} else if ok {
		tag, err = tx.Exec(ctx,
			`DELETE FROM session_folds WHERE session_id = $1 AND covered_to > $2`,
			sessionID, scope.Boundary)
		if err != nil {
			return RewindResult{}, fmt.Errorf("delete stale folds: %w", err)
		}
		result.RemovedFolds = int(tag.RowsAffected())
	}

	if _, err := tx.Exec(ctx,
		`UPDATE sessions SET updated_at = NOW() WHERE id = $1`, sessionID); err != nil {
		return RewindResult{}, fmt.Errorf("touch session: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return RewindResult{}, fmt.Errorf("commit rewind tx: %w", err)
	}
	m.evictCache(ctx, sessionID)
	return result, nil
}

func tableExistsTx(ctx context.Context, tx pgx.Tx, name string) (bool, error) {
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, "public."+name).Scan(&ok); err != nil {
		return false, fmt.Errorf("probe table %s: %w", name, err)
	}
	return ok, nil
}
