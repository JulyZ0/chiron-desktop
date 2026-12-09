package db

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/monitor"
	"github.com/redis/go-redis/v9"
)

type AuditEntry struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenant_id"`
	UserID    string    `json:"user_id"`
	Action    string    `json:"action"`
	Resource  string    `json:"resource"`
	Detail    string    `json:"detail"`
	IP        string    `json:"ip"`
	Success   bool      `json:"success"`
	Error     string    `json:"error"`
	Timestamp time.Time `json:"timestamp"`
}

type Auditor struct {
	rdb    RedisClient
	stream string
}

func NewAuditor(rdb RedisClient) *Auditor {
	return &Auditor{
		rdb:    rdb,
		stream: RedisKey("audit:events"),
	}
}

func (a *Auditor) Log(ctx context.Context, entry AuditEntry) {
	if a.rdb == nil {
		slog.Debug("审计日志跳过（Redis 不可用）", "action", entry.Action)
		return
	}

	entry.Timestamp = time.Now()
	data, err := json.Marshal(entry)
	if err != nil {
		slog.Error("审计日志序列化失败", "error", err)
		return
	}

	_, err = a.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: a.stream,
		MaxLen: 100000,
		Approx: true,
		Values: map[string]any{
			"tenant_id": entry.TenantID,
			"user_id":   entry.UserID,
			"action":    entry.Action,
			"resource":  entry.Resource,
			"success":   entry.Success,
			"data":      string(data),
		},
	}).Result()

	if err != nil {
		slog.Error("审计日志写入失败", "error", err, "action", entry.Action)
		return
	}

	slog.Debug("审计日志已记录",
		"action", entry.Action,
		"user", entry.UserID,
		"tenant", entry.TenantID,
		"success", entry.Success,
	)
}

type UserExtractor func(r *http.Request) (string, string)

func LogAuditMiddleware(auditor *Auditor, extractUser UserExtractor) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ww := &auditResponseWriter{ResponseWriter: w, statusCode: 200}

			next.ServeHTTP(ww, r)

			entry := AuditEntry{
				Action:   r.Method + " " + r.URL.Path,
				Resource: r.URL.String(),
				IP:       r.RemoteAddr,
				Success:  ww.statusCode < 400,
			}

			if extractUser != nil {
				entry.UserID, entry.TenantID = extractUser(r)
			}

			auditor.Log(r.Context(), entry)
		})
	}
}

type auditResponseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (w *auditResponseWriter) WriteHeader(code int) {
	w.statusCode = code
	w.ResponseWriter.WriteHeader(code)
}

func AuditLog(ctx context.Context, userID string, tenantID int16, action, resource, detail, ip string, meta map[string]interface{}) {
	if Redis == nil {
		return
	}

	if meta != nil {
		metaJSON, err := json.Marshal(meta)
		if err == nil {
			detail = detail + " | meta: " + string(metaJSON)
		}
	}

	entry := AuditEntry{
		TenantID:  strconv.Itoa(int(tenantID)),
		UserID:    userID,
		Action:    action,
		Resource:  resource,
		Detail:    detail,
		IP:        ip,
		Success:   true,
		Timestamp: time.Now(),
	}

	data, err := json.Marshal(entry)
	if err != nil {
		return
	}

	if err := Redis.XAdd(ctx, &redis.XAddArgs{
		Stream: RedisKey("audit:events"),
		MaxLen: 100000,
		Approx: true,
		Values: map[string]any{
			"tenant_id": strconv.Itoa(int(tenantID)),
			"user_id":   userID,
			"action":    action,
			"resource":  resource,
			"data":      string(data),
		},
	}).Err(); err != nil {
		slog.Warn("audit log: XAdd failed", "error", err)
	}
}

type AuditConsumer struct {
	rdb     RedisClient
	stream  string
	group   string
	handler func(ctx context.Context, entry AuditEntry) error
}

const (
	auditClaimIdle      = 90 * time.Second
	auditClaimEvery     = 60 * time.Second
	auditMaxDeliveries  = 3
	auditClaimBatchSize = 100
)

func runAuditCycle(name string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("audit consumer cycle panicked; continuing",
				"cycle", name, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	fn()
}

func NewAuditConsumer(rdb RedisClient, handler func(ctx context.Context, entry AuditEntry) error) *AuditConsumer {
	return &AuditConsumer{
		rdb:     rdb,
		stream:  RedisKey("audit:events"),
		group:   "audit-processor",
		handler: handler,
	}
}

func (c *AuditConsumer) handleMessage(ctx context.Context, msg redis.XMessage) bool {
	data, ok := msg.Values["data"].(string)
	if !ok {
		slog.Warn("审计日志消息缺少 data 字段，丢弃", "msg_id", msg.ID)
		return true
	}

	var entry AuditEntry
	if err := json.Unmarshal([]byte(data), &entry); err != nil {
		slog.Error("审计日志反序列化失败，丢弃", "error", err, "msg_id", msg.ID)
		return true
	}

	if err := c.handler(ctx, entry); err != nil {
		slog.Error("审计日志处理失败，稍后重试", "error", err, "action", entry.Action, "msg_id", msg.ID)
		return false
	}
	return true
}

func (c *AuditConsumer) claimLoop(ctx context.Context, consumerID string) {
	ticker := time.NewTicker(auditClaimEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		runAuditCycle("audit-claim", func() { c.claimOnce(ctx, consumerID) })
	}
}

func (c *AuditConsumer) claimOnce(ctx context.Context, consumerID string) {
	pend, err := c.rdb.XPendingExt(ctx, &redis.XPendingExtArgs{
		Stream: c.stream,
		Group:  c.group,
		Start:  "-",
		End:    "+",
		Count:  auditClaimBatchSize,
		Idle:   auditClaimIdle,
	}).Result()
	if err != nil {
		slog.Warn("审计认领：读取 PEL 失败，本轮跳过", "error", err, "consumer", consumerID)
		return
	}
	if len(pend) == 0 {
		return
	}

	ids := make([]string, 0, len(pend))
	for _, p := range pend {
		if p.RetryCount >= auditMaxDeliveries {
			slog.Error("审计日志消息超过投递上限，放弃",
				"msg_id", p.ID, "deliveries", p.RetryCount, "consumer", p.Consumer)
			c.ackAndRecord(ctx, p.ID)
			continue
		}
		ids = append(ids, p.ID)
	}
	if len(ids) == 0 {
		return
	}

	claimed, err := c.rdb.XClaim(ctx, &redis.XClaimArgs{
		Stream:   c.stream,
		Group:    c.group,
		Consumer: consumerID,
		MinIdle:  auditClaimIdle,
		Messages: ids,
	}).Result()
	if err != nil {
		slog.Warn("审计认领：XClaim 失败，消息仍留在 PEL 待下轮重试",
			"error", err, "consumer", consumerID, "count", len(ids))
		return
	}
	for _, msg := range claimed {
		msg := msg
		runAuditCycle("audit-claim-msg", func() {
			if c.handleMessage(context.WithoutCancel(ctx), msg) {
				c.ackAndRecord(ctx, msg.ID)
			}
		})
	}
}

func (c *AuditConsumer) ackAndRecord(ctx context.Context, msgID string) {
	if err := c.rdb.XAck(ctx, c.stream, c.group, msgID).Err(); err != nil {
		slog.Debug("审计日志 ACK 失败", "msg_id", msgID, "error", err)
		return
	}
	monitor.RecordXack(c.stream)
}

func (c *AuditConsumer) Start(ctx context.Context) error {
	if c.rdb == nil {
		return nil
	}

	if err := c.rdb.XGroupCreateMkStream(ctx, c.stream, c.group, "0").Err(); err != nil {
		if !strings.Contains(err.Error(), "BUSYGROUP") {
			slog.Warn("audit consumer group create error", "error", err)
		}
	}

	var rb [4]byte
	_, _ = rand.Read(rb[:])
	consumerID := "audit-worker-" + time.Now().Format("20060102150405") + "-" + hex.EncodeToString(rb[:])

	go c.claimLoop(ctx, consumerID)

	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		results, err := c.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    c.group,
			Consumer: consumerID,
			Streams:  []string{c.stream, ">"},
			Count:    10,
			Block:    5 * time.Second,
		}).Result()

		if err != nil {
			if err == redis.Nil {
				continue
			}
			if ctx.Err() != nil {
				return nil
			}
			slog.Error("审计日志消费失败", "error", err)
			time.Sleep(time.Second)
			continue
		}

		for _, result := range results {
			for _, msg := range result.Messages {
				msg := msg
				runAuditCycle("audit-consume-msg", func() {
					if c.handleMessage(ctx, msg) {
						c.ackAndRecord(ctx, msg.ID)
					}
				})
			}
		}
	}
}
