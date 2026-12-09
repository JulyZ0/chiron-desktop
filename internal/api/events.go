package api

import (
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net/http"
	"os"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/broadcast"
	"github.com/JulyZ0/chiron-desktop/internal/session"
)

const sseWriteTimeout = 30 * time.Second

func handleSSE(w http.ResponseWriter, r *http.Request, hub *broadcast.Hub, subID string, sessionID string, userID string) {
	if _, ok := w.(http.Flusher); !ok {
		InternalError(w, "streaming not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil {
		slog.Warn("sse: cannot exempt write timeout (long streams will be cut)", "error", err)
	}

	writeFrame := func(frame string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
		if _, err := w.Write([]byte(frame)); err != nil {
			slog.Debug("sse write failed, closing stream",
				"session", sessionID, "user", userID, "error", err)
			return false
		}
		if err := rc.Flush(); err != nil {
			slog.Debug("sse flush failed, closing stream",
				"session", sessionID, "user", userID, "error", err)
			return false
		}
		return true
	}

	ch := hub.Subscribe(subID)
	defer hub.Unsubscribe(subID)

	lastEventID := r.Header.Get("Last-Event-ID")
	if lastEventID == "" {
		lastEventID = r.URL.Query().Get("last_event_id")
	}
	lastSentID := ""
	if lastEventID != "" {
		if _, _, ok := broadcast.ParseStreamID(lastEventID); ok {
			lastSentID = lastEventID
		} else {
			slog.Warn("ignoring malformed Last-Event-ID",
				"session", sessionID, "last_event_id", lastEventID)
		}
	}
	if sessionID != "" && lastSentID != "" {
		replayed, complete, err := hub.ReplayAfterWithGap(r.Context(), sessionID, lastSentID)
		if err != nil {
			slog.Warn("sse replay failed, falling back to live-only", "session", sessionID, "error", err)
		}
		for _, ev := range replayed {
			if !writeFrame(broadcast.FormatSSE(ev)) {
				return
			}
			lastSentID = ev.ID
		}
		if !complete {
			gap := broadcast.Event{
				Type: "stream_gap",
				Data: map[string]string{
					"reason": "replay_incomplete",
					"note":   "断线期间的推送无法完整补发；请以消息列表为准重拉该会话。",
				},
				SessionID: sessionID,
			}
			if !writeFrame(broadcast.FormatSSE(gap)) {
				return
			}
		}
	}

	if !writeFrame(broadcast.FormatSSE(broadcast.Event{Type: "connected", Data: map[string]string{"id": subID}})) {
		return
	}

	pingTimer := time.NewTimer(15 * time.Second)
	defer pingTimer.Stop()

	var draining <-chan struct{}
	if hub != nil {
		draining = hub.Draining()
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case <-draining:
			writeFrame("event: server_shutdown\ndata: {\"reason\":\"server restarting\"}\n\n")
			return
		case event, ok := <-ch:
			if !ok {
				return
			}
			if !sseEventMatches(event, sessionID, userID) {
				continue
			}
			if event.ID != "" && !broadcast.IsNewerStreamID(event.ID, lastSentID) {
				continue
			}
			if !writeFrame(broadcast.FormatSSE(event)) {
				return
			}
			if event.ID != "" {
				lastSentID = event.ID
			}
			if !pingTimer.Stop() {
				select {
				case <-pingTimer.C:
				default:
				}
			}
			pingTimer.Reset(15 * time.Second)
		case <-pingTimer.C:
			if !writeFrame(": ping\n\n") {
				return
			}
			pingTimer.Reset(15 * time.Second)
		}
	}
}

func SSEHandler(hub *broadcast.Hub, sessionMgr *session.Manager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		subID := r.URL.Query().Get("client_id")
		if subID == "" {
			subID = fmt.Sprintf("anon-%x-%d", rand.Uint64(), os.Getpid())
		}
		sessionID := r.URL.Query().Get("session_id")
		if sessionID == "" {
			BadRequest(w, "session_id is required")
			return
		}
		claims := auth.GetClaims(r.Context())
		if claims == nil {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		subID = claims.UserID + ":" + subID
		if sessionMgr != nil {
			s, err := sessionMgr.GetSession(r.Context(), sessionID)
			if err != nil {
				if !errors.Is(err, session.ErrSessionNotFound) {
					InternalError(w, "session check failed")
					return
				}
			} else if s == nil || s.UserID != claims.UserID {
				Forbidden(w, "session does not belong to the current user")
				return
			}
		}
		handleSSE(w, r, hub, subID, sessionID, "")
	}
}

func sseEventMatches(event broadcast.Event, sessionID, userID string) bool {
	if sessionID != "" {
		return event.SessionID == "" || event.SessionID == sessionID
	}
	if userID != "" {
		return event.UserID == userID
	}
	return false
}

func UserSSEHandler(hub *broadcast.Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims := auth.GetClaims(r.Context())
		if claims == nil || claims.UserID == "" {
			Unauthorized(w, ErrAuthRequired)
			return
		}
		clientID := r.URL.Query().Get("client_id")
		if clientID == "" {
			clientID = fmt.Sprintf("anon-%x-%d", rand.Uint64(), os.Getpid())
		}
		subID := claims.UserID + ":user:" + clientID
		handleSSE(w, r, hub, subID, "", claims.UserID)
	}
}
