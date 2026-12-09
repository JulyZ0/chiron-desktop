package broadcast

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash/fnv"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	sseEventsMaxLen   = 200
	sseEventsTTL      = time.Hour
	sseRedisOpTimeout = 200 * time.Millisecond

	ssePublishShards    = 4
	ssePublishQueueSize = 1024
)

var slowSubSem = make(chan struct{}, 512)

type Event struct {
	ID        string      `json:"id,omitempty"`
	Type      string      `json:"type"`
	Data      interface{} `json:"data"`
	SessionID string      `json:"session_id,omitempty"`
	UserID    string      `json:"user_id,omitempty"`
}

type Hub struct {
	mu         sync.RWMutex
	subs       map[string]chan Event
	closed     bool
	pubsub     *redis.PubSub
	rdb        db.RedisClient
	channel    string
	localOnly  bool
	instanceID string

	draining chan struct{}
	drainOne sync.Once

	queues []chan Event
	rr     uint64
	wg     sync.WaitGroup

	statEnqueued  int64
	statFallback  int64
	statDelivered int64
}

type envelope struct {
	Origin string `json:"origin"`
	Event  Event  `json:"event"`
}

type HubStats struct {
	Enqueued  int64
	Delivered int64
	Fallback  int64
	Queued    int
}

func NewHub(rdb db.RedisClient) *Hub {
	h := &Hub{
		subs:       make(map[string]chan Event),
		rdb:        rdb,
		channel:    db.RedisKey("chiron:events"),
		localOnly:  rdb == nil,
		instanceID: uuid.New().String(),
		draining:   make(chan struct{}),
	}
	h.queues = make([]chan Event, ssePublishShards)
	for i := range h.queues {
		h.queues[i] = make(chan Event, ssePublishQueueSize)
		h.wg.Add(1)
		go h.publishWorker(h.queues[i])
	}

	if !h.localOnly {
		h.pubsub = rdb.Subscribe(context.Background(), h.channel)
		go h.redisListener()
	}

	return h
}

func (h *Hub) Subscribe(id string) chan Event {
	h.mu.Lock()
	defer h.mu.Unlock()

	if oldCh, ok := h.subs[id]; ok {
		close(oldCh)
	}
	ch := make(chan Event, 256)
	h.subs[id] = ch
	return ch
}

func (h *Hub) Unsubscribe(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if ch, ok := h.subs[id]; ok {
		close(ch)
		delete(h.subs, id)
	}
}

func (h *Hub) Draining() <-chan struct{} {
	return h.draining
}

func (h *Hub) BeginDrain() {
	h.drainOne.Do(func() {
		if h.draining != nil {
			close(h.draining)
		}
	})
}

func (h *Hub) Publish(event Event) {
	h.mu.RLock()
	if h.closed {
		h.mu.RUnlock()
		return
	}
	ch := h.queueFor(event)
	select {
	case ch <- event:
		atomic.AddInt64(&h.statEnqueued, 1)
		h.mu.RUnlock()
		return
	default:
		h.mu.RUnlock()
		atomic.AddInt64(&h.statFallback, 1)
		slog.Warn("sse publish queue full, publishing synchronously",
			"session", event.SessionID, "type", event.Type, "queue_size", ssePublishQueueSize)
		h.deliver(event)
	}
}

func (h *Hub) queueFor(event Event) chan Event {
	if len(h.queues) == 1 {
		return h.queues[0]
	}
	var key uint32
	if event.SessionID != "" {
		f := fnv.New32a()
		_, _ = f.Write([]byte(event.SessionID))
		key = f.Sum32()
	} else {
		key = uint32(atomic.AddUint64(&h.rr, 1))
	}
	return h.queues[int(key)%len(h.queues)]
}

func (h *Hub) publishWorker(ch chan Event) {
	defer h.wg.Done()
	for event := range ch {
		h.deliver(event)
	}
}

func (h *Hub) deliver(event Event) {
	if !h.localOnly && event.SessionID != "" {
		event.ID = h.appendSessionEvent(context.Background(), event)
	}

	h.fanoutLocal(event)

	if !h.localOnly {
		h.publishCrossInstance(event)
	}
	atomic.AddInt64(&h.statDelivered, 1)
}

func (h *Hub) fanoutLocal(event Event) {
	defer func() {
		if r := recover(); r != nil {
			slog.Debug("fanout to closed subscriber channel skipped")
		}
	}()

	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed {
		return
	}
	for _, ch := range h.subs {
		select {
		case ch <- event:
		default:
			select {
			case slowSubSem <- struct{}{}:
				go func(c chan Event) {
					defer func() {
						if r := recover(); r != nil {
						}
						<-slowSubSem
					}()
					timer := time.NewTimer(3 * time.Second)
					defer timer.Stop()
					select {
					case c <- event:
					case <-timer.C:
						slog.Warn("subscriber too slow, dropping event after 3s timeout")
					}
				}(ch)
			default:
				slog.Warn("too many slow subscribers, dropping event")
			}
		}
	}
}

func (h *Hub) RelayEvent(event Event) {
	h.mu.RLock()
	closed := h.closed
	h.mu.RUnlock()
	if closed {
		return
	}
	if !h.localOnly && event.SessionID != "" {
		event.ID = h.appendSessionEvent(context.Background(), event)
	}
	h.fanoutLocal(event)
	atomic.AddInt64(&h.statDelivered, 1)
}

func logicalEventID(ev Event) string {
	if m, ok := ev.Data.(map[string]any); ok {
		if id, _ := m["event_id"].(string); id != "" {
			return ev.Type + "|" + id
		}
	}
	raw, err := json.Marshal(ev.Data)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(append([]byte(ev.Type+"|"), raw...))
	return ev.Type + "|" + hex.EncodeToString(sum[:16])
}

func (h *Hub) publishCrossInstance(event Event) {
	env := envelope{Origin: h.instanceID, Event: event}
	data, err := json.Marshal(env)
	if err != nil {
		slog.Error("publish: failed to marshal envelope", "error", err)
		return
	}
	pctx, cancel := context.WithTimeout(context.Background(), sseRedisOpTimeout)
	defer cancel()
	if err := h.rdb.Publish(pctx, h.channel, data).Err(); err != nil {
		slog.Error("redis publish failed", "error", err)
	}
}

func (h *Hub) Stats() HubStats {
	queued := 0
	for _, ch := range h.queues {
		queued += len(ch)
	}
	return HubStats{
		Enqueued:  atomic.LoadInt64(&h.statEnqueued),
		Delivered: atomic.LoadInt64(&h.statDelivered),
		Fallback:  atomic.LoadInt64(&h.statFallback),
		Queued:    queued,
	}
}

func sessionEventsKey(sessionID string) string {
	return db.RedisKey("sse:events:") + sessionID
}

func (h *Hub) appendSessionEvent(ctx context.Context, ev Event) string {
	payload, err := json.Marshal(ev)
	if err != nil {
		slog.Error("sse buffer: marshal event failed", "error", err)
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, sseRedisOpTimeout)
	defer cancel()
	key := sessionEventsKey(ev.SessionID)
	id, err := h.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: key,
		MaxLen: sseEventsMaxLen,
		Approx: true,
		Values: map[string]interface{}{"e": string(payload)},
	}).Result()
	if err != nil {
		slog.Warn("sse buffer: xadd failed", "session", ev.SessionID, "error", err)
		return ""
	}
	if err := h.rdb.Expire(ctx, key, sseEventsTTL).Err(); err != nil {
		slog.Debug("sse buffer: expire failed", "session", ev.SessionID, "error", err)
	}
	return id
}

func (h *Hub) ReplayAfter(ctx context.Context, sessionID, after string) ([]Event, error) {
	if h.localOnly || sessionID == "" || after == "" {
		return nil, nil
	}
	msgs, err := h.rdb.XRange(ctx, sessionEventsKey(sessionID), "("+after, "+", sseEventsMaxLen).Result()
	if err != nil {
		return nil, err
	}
	return decodeReplay(msgs, sessionID), nil
}

func decodeReplay(msgs []redis.XMessage, sessionID string) []Event {
	events := make([]Event, 0, len(msgs))
	seen := make(map[string]struct{}, len(msgs))
	for _, m := range msgs {
		raw, ok := m.Values["e"].(string)
		if !ok {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			slog.Warn("sse buffer: unmarshal entry failed", "session", sessionID, "id", m.ID)
			continue
		}
		ev.ID = m.ID
		if key := logicalEventID(ev); key != "" {
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
		}
		events = append(events, ev)
	}
	return events
}

func replayIsComplete(after string, fetched int, hasStream bool, oldestID string) bool {
	if after == "" {
		return true
	}
	if fetched > sseEventsMaxLen {
		return false
	}
	if !hasStream {
		return false
	}
	return !IsNewerStreamID(oldestID, after)
}

func (h *Hub) ReplayAfterWithGap(ctx context.Context, sessionID, after string) ([]Event, bool, error) {
	if sessionID == "" || after == "" {
		return nil, true, nil
	}
	if h.localOnly {
		return nil, false, nil
	}
	msgs, err := h.rdb.XRange(
		ctx, sessionEventsKey(sessionID), "("+after, "+", sseEventsMaxLen+1,
	).Result()
	if err != nil {
		return nil, false, err
	}
	fetched := len(msgs)
	if fetched > sseEventsMaxLen {
		msgs = msgs[:sseEventsMaxLen]
	}
	events := decodeReplay(msgs, sessionID)
	if fetched > sseEventsMaxLen {
		return events, replayIsComplete(after, fetched, true, ""), nil
	}
	oldest, err := h.rdb.XRange(ctx, sessionEventsKey(sessionID), "-", "+", 1).Result()
	if err != nil {
		return events, false, err
	}
	oldestID := ""
	if len(oldest) > 0 {
		oldestID = oldest[0].ID
	}
	return events, replayIsComplete(after, fetched, len(oldest) > 0, oldestID), nil
}

func (h *Hub) redisListener() {
	ch := h.pubsub.Channel()
	for msg := range ch {
		var env envelope
		if err := json.Unmarshal([]byte(msg.Payload), &env); err != nil {
			continue
		}

		if env.Origin == h.instanceID {
			continue
		}

		h.mu.RLock()
		closed := h.closed
		h.mu.RUnlock()
		if closed {
			return
		}
		h.fanoutLocal(env.Event)
	}
}

func (h *Hub) Close() {
	h.BeginDrain()
	if h.pubsub != nil {
		h.pubsub.Close()
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	for _, ch := range h.queues {
		close(ch)
	}
	for id, ch := range h.subs {
		close(ch)
		delete(h.subs, id)
	}
	h.mu.Unlock()

	h.wg.Wait()
}

func FormatSSE(event Event) string {
	data, err := json.Marshal(event)
	if err != nil {
		slog.Error("format SSE: failed to marshal event", "error", err)
		return "data: {\"error\":\"marshal failed\"}\n\n"
	}
	if event.ID != "" {
		return "id: " + event.ID + "\ndata: " + string(data) + "\n\n"
	}
	return "data: " + string(data) + "\n\n"
}
