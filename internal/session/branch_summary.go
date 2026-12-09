package session

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

func (m *Manager) AppendBranchSummary(ctx context.Context, sessionID, summary string) (bool, error) {
	if m.pool == nil {
		return false, errors.New("database unavailable")
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return false, errors.New("summary is empty")
	}

	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin branch summary tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	claim, err := tx.Exec(ctx,
		`UPDATE sessions SET branch_state = 'ready'
		  WHERE id::text = $1 AND branch_state = 'pending'`, sessionID)
	if err != nil {
		return false, fmt.Errorf("claim branch summary: %w", err)
	}
	if claim.RowsAffected() == 0 {
		return false, nil
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO messages (id, session_id, role, content, source, created_at)
		 VALUES (gen_random_uuid()::text, $1, 'system', $2, 'branch_summary', NOW())`,
		sessionID, summary); err != nil {
		return false, fmt.Errorf("insert branch summary: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit branch summary: %w", err)
	}
	return true, nil
}

func (m *Manager) MarkBranchState(ctx context.Context, sessionID, state string) (bool, error) {
	switch state {
	case "ready", "failed", "pending":
	default:
		return false, fmt.Errorf("unsupported branch state %q", state)
	}
	if m.pool == nil {
		return false, errors.New("database unavailable")
	}
	tag, err := m.pool.Exec(ctx,
		`UPDATE sessions SET branch_state = $2
		  WHERE id::text = $1 AND branch_state = 'pending'`, sessionID, state)
	if err != nil {
		return false, fmt.Errorf("mark branch state: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func (m *Manager) ResetBranchStateForRetry(ctx context.Context, sessionID string) (bool, error) {
	if m.pool == nil {
		return false, errors.New("database unavailable")
	}
	tag, err := m.pool.Exec(ctx,
		`UPDATE sessions SET branch_state = 'pending'
		  WHERE id::text = $1
		    AND branch_mode = 'condense'
		    AND branch_state IS DISTINCT FROM 'pending'`, sessionID)
	if err != nil {
		return false, fmt.Errorf("reset branch state: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

type BranchInfo struct {
	SessionID       string
	ParentSessionID string
	BranchFromSeq   int
	BranchMode      string
	BranchState     string
	KeepTail        int
	UserID          string
}

func (m *Manager) GetBranchInfo(ctx context.Context, sessionID string) (BranchInfo, error) {
	if m.pool == nil {
		return BranchInfo{}, errors.New("database unavailable")
	}
	var info BranchInfo
	info.SessionID = sessionID
	err := m.pool.QueryRow(ctx,
		`SELECT COALESCE(parent_session_id::text, ''), COALESCE(branch_from_seq, 0),
		        COALESCE(branch_mode, ''), COALESCE(branch_state, ''),
		        COALESCE(branch_keep_tail, 0), COALESCE(user_id::text, '')
		   FROM sessions WHERE id::text = $1`, sessionID).
		Scan(&info.ParentSessionID, &info.BranchFromSeq, &info.BranchMode,
			&info.BranchState, &info.KeepTail, &info.UserID)
	if err == pgx.ErrNoRows {
		return BranchInfo{}, fmt.Errorf("%w: %s", ErrSessionNotFound, sessionID)
	}
	if err != nil {
		return BranchInfo{}, fmt.Errorf("query branch info: %w", err)
	}
	return info, nil
}
