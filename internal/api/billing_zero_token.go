package api

import (
	"context"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/db"
)

const (
	zeroTokenFailed          = "failed"
	zeroTokenAborted         = "aborted"
	zeroTokenUpstreamNoUsage = "upstream_no_usage"
	zeroTokenUnknown         = "unknown"
)

const (
	terminalAborted   = "aborted"
	terminalFailed    = "failed"
	terminalCompleted = "completed"
	terminalOther     = "other"
)

type zeroTokenStatusRow struct {
	turnStatus string
	runStatus  string
	events     int
}

func normalizeTerminalStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "cancelled", "canceled", "aborted", "stopped", "interrupted", "abandoned", "lost":
		return terminalAborted
	case "failed", "failure", "error", "errored", "timeout", "timed_out", "deadline_exceeded":
		return terminalFailed
	case "completed", "complete", "succeeded", "success", "done", "finished":
		return terminalCompleted
	default:
		return terminalOther
	}
}

func classifyZeroToken(turnStatus, runStatus string) string {
	turn := normalizeTerminalStatus(turnStatus)
	run := normalizeTerminalStatus(runStatus)

	if turn == terminalAborted || run == terminalAborted {
		return zeroTokenAborted
	}
	if turn == terminalFailed || run == terminalFailed {
		return zeroTokenFailed
	}
	if turn == terminalCompleted || run == terminalCompleted {
		return zeroTokenUpstreamNoUsage
	}
	return zeroTokenUnknown
}

func buildZeroTokenBreakdown(rows []zeroTokenStatusRow) map[string]any {
	counts := map[string]int{
		zeroTokenFailed:          0,
		zeroTokenAborted:         0,
		zeroTokenUpstreamNoUsage: 0,
		zeroTokenUnknown:         0,
	}
	total := 0
	for _, row := range rows {
		if row.events <= 0 {
			continue
		}
		counts[classifyZeroToken(row.turnStatus, row.runStatus)] += row.events
		total += row.events
	}
	return map[string]any{
		"total":             total,
		"failed":            counts[zeroTokenFailed],
		"aborted":           counts[zeroTokenAborted],
		"upstream_no_usage": counts[zeroTokenUpstreamNoUsage],
		"unknown":           counts[zeroTokenUnknown],
		"basis":             "zero_token_rows_by_turn_or_run_terminal_status",
	}
}

func usageZeroTokenBreakdown(ctx context.Context, userID string, days int) (map[string]any, error) {
	rows, err := db.GlobalDBManager.FetchAll(ctx, `
		SELECT COALESCE(t.status, '')              AS turn_status,
		       COALESCE(r.status, '')              AS run_status,
		       count(*)                            AS event_count
		  FROM usage_events ue
		  LEFT JOIN turns t ON t.id = ue.turn_id
		  LEFT JOIN LATERAL (
		      SELECT status
		        FROM agent_runs
		       WHERE turn_id = ue.turn_id
		       ORDER BY updated_at DESC NULLS LAST
		       LIMIT 1
		  ) r ON true
		 WHERE ue.user_id = $1
		   AND ue.input_tokens + ue.output_tokens + ue.cached_tokens = 0
		   AND `+usageWindowOn("ue")+`
		 GROUP BY 1, 2`, userID, days)
	if err != nil {
		return nil, err
	}

	statusRows := make([]zeroTokenStatusRow, 0, len(rows))
	for _, row := range rows {
		statusRows = append(statusRows, zeroTokenStatusRow{
			turnStatus: stringOf(row["turn_status"]),
			runStatus:  stringOf(row["run_status"]),
			events:     intOf(row["event_count"]),
		})
	}
	return buildZeroTokenBreakdown(statusRows), nil
}
