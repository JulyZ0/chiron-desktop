package api

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

func subagentEventsChannel() string { return db.RedisKey("subagent:events") }

func StartSubagentEventsRelay(ctx context.Context, hub *broadcast.Hub) {
	if db.Redis == nil {
		slog.Warn("subagent events relay disabled: redis unavailable")
		return
	}
	if hub == nil {
		slog.Warn("subagent events relay disabled: event hub unavailable")
		return
	}
	go func() {
		channel := subagentEventsChannel()
		pubsub := db.Redis.Subscribe(ctx, channel)
		defer func() { _ = pubsub.Close() }()
		ch := pubsub.Channel()
		slog.Info("subagent events relay started", "channel", channel)
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					slog.Warn("subagent events relay channel closed")
					return
				}
				runBackgroundCycle("subagent-events-relay", func() {
					processSubagentEvent(ctx, hub, msg.Payload)
				})
			}
		}
	}()
}

func maybeNotifySubagentFailed(ctx context.Context, payload map[string]interface{}) {
	status, _ := payload["status"].(string)
	if status != "failed" && status != "lost" {
		return
	}
	runID, _ := payload["run_id"].(string)
	if runID == "" || db.GlobalDBManager == nil {
		return
	}

	var (
		tenantID  int16
		userID    string
		errorCode string
	)
	err := db.GlobalDBManager.QueryRow(ctx,
		`SELECT tenant_id, COALESCE(user_id, ''), COALESCE(error_code, '')
		 FROM subagent_runs WHERE id = $1`,
		runID).Scan(&tenantID, &userID, &errorCode)
	if err != nil || userID == "" {
		return
	}

	sessionID, _ := payload["session_id"].(string)
	profile, _ := payload["profile"].(string)

	insertNotification(ctx,
		NotificationItem{
			Kind:      NotifSubagentFailed,
			SessionID: sessionID,
			Payload: map[string]interface{}{
				"run_id":     runID,
				"status":     status,
				"profile":    profile,
				"error_code": errorCode,
			},
		},
		tenantID, userID, "subagent_failed:"+runID)
}

func processSubagentEvent(ctx context.Context, hub *broadcast.Hub, rawPayload string) {
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(rawPayload), &payload); err != nil {
		slog.Warn("subagent event payload not json", "error", err)
		return
	}
	eventType, _ := payload["type"].(string)
	sessionID, _ := payload["session_id"].(string)
	if eventType == "" {
		return
	}
	if sessionID == "" {
		slog.Warn("subagent event without session_id, dropped", "type", eventType)
		return
	}
	hub.RelayEvent(broadcast.Event{
		Type:      eventType,
		SessionID: sessionID,
		Data:      payload,
	})

	if eventType == "subagent.done" {
		maybeNotifySubagentFailed(ctx, payload)
	}
}
