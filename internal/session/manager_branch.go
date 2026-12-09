package session

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

const (
	defaultBranchKeepTail = 4
	minCondenseMessages   = 3
)

type BranchPlan struct {
	Mode      string
	Offset    int
	Limit     int
	State     string
	Condensed bool
}

func planBranch(mode string, fromIndex int, keepTail *int) (BranchPlan, error) {
	if fromIndex <= 0 {
		return BranchPlan{}, errors.New("from_index must be greater than 0")
	}
	switch mode {
	case "", "condense":
		keep := defaultBranchKeepTail
		if keepTail != nil {
			if *keepTail < 0 {
				return BranchPlan{}, errors.New("keep_tail must not be negative")
			}
			keep = *keepTail
		}
		if keep > fromIndex {
			keep = fromIndex
		}
		compressible := fromIndex - keep
		if compressible < minCondenseMessages {
			return BranchPlan{Mode: "condense", Offset: 0, Limit: fromIndex, State: "ready"}, nil
		}
		return BranchPlan{
			Mode:      "condense",
			Offset:    compressible,
			Limit:     keep,
			State:     "pending",
			Condensed: true,
		}, nil
	case "truncate":
		return BranchPlan{Mode: "truncate", Offset: 0, Limit: fromIndex}, nil
	default:
		return BranchPlan{}, fmt.Errorf("unsupported branch mode %q", mode)
	}
}

type BranchOptions struct {
	Title     string
	FromIndex int
	KeepTail  *int
	Mode      string
}

type BranchResult struct {
	SessionID       string
	ParentSessionID string
	BranchFromSeq   int
	BranchMode      string
	BranchState     string
	Copied          int
	Condensed       bool
	KeepTail        int
}

func (m *Manager) BranchSession(ctx context.Context, srcSessionID, userID string, opts BranchOptions) (BranchResult, error) {
	plan, err := planBranch(opts.Mode, opts.FromIndex, opts.KeepTail)
	if err != nil {
		return BranchResult{}, err
	}
	if m.pool == nil {
		return BranchResult{}, errors.New("database unavailable")
	}
	newID, err := genID()
	if err != nil {
		return BranchResult{}, err
	}
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return BranchResult{}, fmt.Errorf("begin branch tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var srcTitle string
	if err := tx.QueryRow(ctx,
		`SELECT COALESCE(title, '') FROM sessions
		  WHERE id = $1 AND (user_id = NULLIF($2, '') OR user_id IS NULL)`,
		srcSessionID, userID).Scan(&srcTitle); err != nil {
		return BranchResult{}, fmt.Errorf("source session not found: %w", err)
	}
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = strings.TrimSpace(srcTitle) + " · 分支"
	}

	var keepTailArg interface{}
	if plan.Mode == "condense" {
		keepTailArg = plan.Limit
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO sessions (id, tenant_id, user_id, agent_id, title, status, created_at, updated_at,
		                       parent_session_id, branch_from_seq, branch_mode, branch_state, branch_keep_tail)
		 SELECT $1, tenant_id, user_id, agent_id, $2, 'active', NOW(), NOW(), id, $3::int, $4::text, NULLIF($5::text, ''), $6::int
		   FROM sessions WHERE id = $7`,
		newID, title, opts.FromIndex, plan.Mode, plan.State, keepTailArg, srcSessionID); err != nil {
		return BranchResult{}, fmt.Errorf("insert branched session: %w", err)
	}

	tag, err := tx.Exec(ctx,
		`INSERT INTO messages (id, session_id, role, content, tool_calls, turn_id, source, created_at)
		 SELECT gen_random_uuid()::text, $1, g.role, g.content, g.tool_calls, g.turn_id, g.source,
		        NOW() - (($2::int - g.rn) * INTERVAL '1 millisecond')
		   FROM (SELECT role, content, tool_calls, turn_id, source,
		                ROW_NUMBER() OVER (ORDER BY created_at, id) AS rn
		           FROM messages
		          WHERE session_id = $3
		          ORDER BY created_at, id
		          OFFSET $4::int LIMIT $5::int) g`,
		newID, opts.FromIndex, srcSessionID, plan.Offset, plan.Limit)
	if err != nil {
		return BranchResult{}, fmt.Errorf("copy messages for branch: %w", err)
	}
	copied := int(tag.RowsAffected())
	if err := tx.Commit(ctx); err != nil {
		return BranchResult{}, fmt.Errorf("commit branch tx: %w", err)
	}
	return BranchResult{
		SessionID:       newID,
		ParentSessionID: srcSessionID,
		BranchFromSeq:   opts.FromIndex,
		BranchMode:      plan.Mode,
		BranchState:     plan.State,
		Copied:          copied,
		Condensed:       plan.Condensed,
		KeepTail:        plan.Limit,
	}, nil
}

func (m *Manager) ForkSession(ctx context.Context, srcSessionID, userID, title string, fromIndex int) (string, int, error) {
	res, err := m.BranchSession(ctx, srcSessionID, userID, BranchOptions{
		Title:     title,
		FromIndex: fromIndex,
		Mode:      "truncate",
	})
	if err != nil {
		return "", 0, err
	}
	return res.SessionID, res.Copied, nil
}
