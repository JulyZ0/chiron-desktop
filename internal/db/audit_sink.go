package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)


var auditSinkUUIDRe = regexp.MustCompile(
	`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type AuditSink struct {
	mu        sync.Mutex
	buf       []AuditEntry
	writer    func(ctx context.Context, entries []AuditEntry) error
	batchSize int
	window    time.Duration
	stopCh    chan struct{}
	doneCh    chan struct{}

	written  int64
	dropped  int64
	failures int64
	retries int
}

type AuditSinkStats struct {
	Buffered int64 `json:"buffered"`
	Written  int64 `json:"written"`
	Dropped  int64 `json:"dropped"`
	Failures int64 `json:"failures"`
}

const maxBufferFactor = 20

func NewAuditSink(writer func(ctx context.Context, entries []AuditEntry) error,
	batchSize int, window time.Duration) *AuditSink {
	if batchSize <= 0 {
		batchSize = 100
	}
	if window <= 0 {
		window = time.Second
	}
	s := &AuditSink{
		writer:    writer,
		batchSize: batchSize,
		window:    window,
		stopCh:    make(chan struct{}),
		doneCh:    make(chan struct{}),
	}
	go s.loop()
	return s
}

func NewDefaultAuditSink() *AuditSink {
	return NewAuditSink(WriteAuditLogs, 100, time.Second)
}

func (s *AuditSink) Handle(ctx context.Context, entry AuditEntry) error {
	s.mu.Lock()
	s.buf = append(s.buf, entry)
	full := len(s.buf) >= s.batchSize
	s.mu.Unlock()
	if full {
		s.Flush(ctx)
	}
	return nil
}

func (s *AuditSink) loop() {
	defer close(s.doneCh)
	ticker := time.NewTicker(s.window)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.Flush(ctx)
			cancel()
		case <-s.stopCh:
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.Flush(ctx)
			cancel()
			return
		}
	}
}

func (s *AuditSink) Flush(ctx context.Context) {
	s.mu.Lock()
	if len(s.buf) == 0 {
		s.mu.Unlock()
		return
	}
	batch := s.buf
	s.buf = nil
	s.mu.Unlock()

	if s.writer == nil {
		return
	}
	if err := s.writer(ctx, batch); err != nil {
		s.recordFailure(batch, err)
		return
	}

	s.mu.Lock()
	s.written += int64(len(batch))
	s.retries = 0
	s.mu.Unlock()
}

func (s *AuditSink) recordFailure(batch []AuditEntry, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.failures++
	s.retries++
	s.buf = append(batch, s.buf...)

	limit := s.batchSize * maxBufferFactor
	if limit < s.batchSize {
		limit = s.batchSize
	}
	if over := len(s.buf) - limit; over > 0 {
		s.buf = s.buf[over:]
		s.dropped += int64(over)
		slog.Error("audit sink: buffer over limit, dropped oldest entries",
			"dropped", over, "total_dropped", s.dropped, "limit", limit)
	}
	if s.retries == 3 || s.retries%10 == 0 {
		slog.Error("audit sink: batch insert failing, entries requeued",
			"count", len(batch), "consecutive_failures", s.retries,
			"buffered", len(s.buf), "error", err)
	} else {
		slog.Warn("audit sink: batch insert failed, entries requeued",
			"count", len(batch), "error", err)
	}
}

func (s *AuditSink) Stats() AuditSinkStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return AuditSinkStats{
		Buffered: int64(len(s.buf)),
		Written:  s.written,
		Dropped:  s.dropped,
		Failures: s.failures,
	}
}

func (s *AuditSink) Close() {
	close(s.stopCh)
	<-s.doneCh
}


func WriteAuditLogs(ctx context.Context, entries []AuditEntry) error {
	pool := Pool
	if pool == nil {
		return errors.New("audit sink: postgres pool unavailable")
	}
	if len(entries) == 0 {
		return nil
	}

	var sb strings.Builder
	sb.WriteString(`INSERT INTO audit_logs
		(id, tenant_id, user_id, action, resource_type, resource_id, details, ip_address) VALUES `)
	args := make([]any, 0, len(entries)*8)
	idx := 0
	next := func() string { idx++; return fmt.Sprintf("$%d", idx) }

	for i, e := range entries {
		tenantID := DefaultTenantID
		if v, perr := strconv.ParseInt(strings.TrimSpace(e.TenantID), 10, 16); perr == nil && v > 0 {
			tenantID = int16(v)
		}
		var userID any
		if auditSinkUUIDRe.MatchString(e.UserID) {
			userID = e.UserID
		}
		details, err := json.Marshal(struct {
			Detail  string `json:"detail"`
			Success bool   `json:"success"`
			Error   string `json:"error"`
		}{
			Detail:  e.Detail,
			Success: e.Success,
			Error:   e.Error,
		})
		if err != nil {
			slog.Warn("audit sink: marshal details", "error", err)
			details = []byte(`{}`)
		}
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString("(" + next() + ", " + next() + ", " + next() + ", " + next() + ", " +
			next() + ", " + next() + ", " + next() + ", " + next() + ")")
		args = append(args, generateUUID(), tenantID, userID, clipVarchar(e.Action, 64),
			auditResourceType(e.Resource), clipVarchar(e.Resource, 64),
			string(details), nilableIP(e.IP))
	}

	_, err := pool.Exec(ctx, sb.String(), args...)
	return err
}

func auditResourceType(resource string) string {
	switch {
	case resource == "":
		return "general"
	case strings.HasPrefix(resource, "/admin") || strings.HasPrefix(resource, "/v1/admin"):
		return "admin"
	case strings.HasPrefix(resource, "/"):
		return "api"
	default:
		return "general"
	}
}

func clipVarchar(s string, n int) string {
	runes := []rune(s)
	if len(runes) > n {
		return string(runes[:n])
	}
	return s
}

func nilableIP(ip string) any {
	if ip == "" {
		return nil
	}
	return clipVarchar(ip, 45)
}

func generateUUID() string {
	return uuid.New().String()
}
