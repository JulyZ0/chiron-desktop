package api

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

func jobEventsChannel() string { return db.RedisKey("job:events") }

func decodeJobEvent(raw []byte) (eventType string, sessionID string, data map[string]interface{}, ok bool) {
	var payload map[string]interface{}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", "", nil, false
	}
	eventType, _ = payload["type"].(string)
	sessionID, _ = payload["session_id"].(string)
	if eventType == "" || sessionID == "" {
		return "", "", nil, false
	}
	return eventType, sessionID, payload, true
}

func StartJobEventsRelay(ctx context.Context, hub *broadcast.Hub) {
	if db.Redis == nil {
		slog.Warn("job events relay disabled: redis unavailable")
		return
	}
	if hub == nil {
		slog.Warn("job events relay disabled: event hub unavailable")
		return
	}
	go func() {
		channel := jobEventsChannel()
		pubsub := db.Redis.Subscribe(ctx, channel)
		defer func() { _ = pubsub.Close() }()
		ch := pubsub.Channel()
		slog.Info("job events relay started", "channel", channel)
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					slog.Warn("job events relay channel closed")
					return
				}
				runBackgroundCycle("job-events-relay", func() {
					eventType, sessionID, payload, ok := decodeJobEvent([]byte(msg.Payload))
					if !ok {
						slog.Warn("job event dropped (no session or no type)", "payload_bytes", len(msg.Payload))
						return
					}
					hub.RelayEvent(broadcast.Event{
						Type:      eventType,
						SessionID: sessionID,
						Data:      payload,
					})
				})
			}
		}
	}()
}
