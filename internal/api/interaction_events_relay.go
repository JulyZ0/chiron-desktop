package api

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/db"
)

func interactionEventsChannel() string { return db.RedisKey("interaction:events") }

func interactionEventFromPayload(payload map[string]interface{}) (broadcast.Event, bool) {
	eventType, _ := payload["type"].(string)
	userID, _ := payload["user_id"].(string)
	if eventType == "" || userID == "" {
		return broadcast.Event{}, false
	}
	sessionID, _ := payload["session_id"].(string)
	return broadcast.Event{
		Type:      eventType,
		SessionID: sessionID,
		UserID:    userID,
		Data:      payload,
	}, true
}

func StartInteractionEventsRelay(ctx context.Context, hub *broadcast.Hub) {
	if db.Redis == nil {
		slog.Warn("interaction events relay disabled: redis unavailable")
		return
	}
	if hub == nil {
		slog.Warn("interaction events relay disabled: event hub unavailable")
		return
	}
	go func() {
		channel := interactionEventsChannel()
		pubsub := db.Redis.Subscribe(ctx, channel)
		defer func() { _ = pubsub.Close() }()
		ch := pubsub.Channel()
		slog.Info("interaction events relay started", "channel", channel)
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					slog.Warn("interaction events relay channel closed")
					return
				}
				runBackgroundCycle("interaction-events-relay", func() {
					var payload map[string]interface{}
					if err := json.Unmarshal([]byte(msg.Payload), &payload); err != nil {
						slog.Warn("interaction event payload not json", "error", err)
						return
					}
					eventType, _ := payload["type"].(string)
					userID, _ := payload["user_id"].(string)
					sessionID, _ := payload["session_id"].(string)
					event, ok := interactionEventFromPayload(payload)
					if !ok {
						slog.Warn("interaction event without type/user_id, dropped",
							"type", eventType, "user_id", userID, "session_id", sessionID)
						return
					}
					hub.RelayEvent(event)
				})
			}
		}
	}()
}
