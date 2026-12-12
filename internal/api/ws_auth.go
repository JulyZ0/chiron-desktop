package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/gorilla/websocket"
)

const (
	wsAuthCheckTimeout          = 3 * time.Second
	wsAuthCloseWriteTimeout     = time.Second
	wsAuthDefaultRevalidateWait = 15 * time.Second
)

var wsAuthRevalidateInterval = wsAuthDefaultRevalidateWait

const wsAuthEpochEventType = "epoch_revoked"

type wsAuthEpochEvent struct {
	Type   string `json:"type"`
	UserID string `json:"user_id"`
	Epoch  int64  `json:"epoch"`
}

type wsAuthConnection struct {
	jti          string
	userID       string
	issuedAtUnix int64
	conn         *websocket.Conn
}

var (
	wsAuthConnections sync.Map
	wsAuthPubSubOnce  sync.Once
)

func closeWebSocketForAuth(conn *websocket.Conn) {
	_ = conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "authentication revoked"),
		time.Now().Add(wsAuthCloseWriteTimeout))
	_ = conn.Close()
}

func startWebSocketBlacklistWatcher() {
	if db.Redis == nil {
		return
	}
	wsAuthPubSubOnce.Do(func() {
		go func() {
			rdb := db.Redis
			pubsub := rdb.Subscribe(context.Background(), authRevocationChannel())
			defer func() { _ = pubsub.Close() }()
			for {
				msg, err := pubsub.ReceiveMessage(context.Background())
				if err != nil {
					slog.Warn("websocket revocation subscription stopped", "error", err)
					return
				}
				handleWebSocketBlacklistEvent(msg.Payload)
			}
		}()
	})
}

func handleWebSocketBlacklistEvent(payload string) {
	var event wsAuthEpochEvent
	if err := json.Unmarshal([]byte(payload), &event); err == nil && event.Type != "" {
		if event.Type == wsAuthEpochEventType {
			handleWebSocketEpochEvent(event.UserID, event.Epoch)
		}
		return
	}
	handleWebSocketJTIEvent(payload)
}

func handleWebSocketJTIEvent(jti string) {
	if jti == "" {
		return
	}
	markJWTBlacklisted(jti)
	wsAuthConnections.Range(func(key, _ any) bool {
		entry := key.(*wsAuthConnection)
		if entry.jti == jti {
			closeWebSocketForAuth(entry.conn)
		}
		return true
	})
}

func handleWebSocketEpochEvent(userID string, epoch int64) {
	if userID == "" || epoch <= 0 {
		return
	}
	wsAuthConnections.Range(func(key, _ any) bool {
		entry := key.(*wsAuthConnection)
		if entry.userID == userID && entry.issuedAtUnix <= epoch {
			closeWebSocketForAuth(entry.conn)
		}
		return true
	})
}
