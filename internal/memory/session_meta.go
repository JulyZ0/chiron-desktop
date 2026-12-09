package memory

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// IdleTTLSeconds 是会话的空闲存活时间（秒）。对应 session_meta.py:13。
//
// 15 分钟：用户喝杯水回来会话还在，去开个会回来就清掉。
const IdleTTLSeconds = 15 * 60

// DefaultCleanupInterval 是周期清理的默认间隔（秒）。
const DefaultCleanupInterval = 60

// SessionMetaStore 是会话元信息的内存存储。对应 SessionMetaStore。
//
// 纯内存而不是持久化：会话元信息本身就是易失的，
// 进程重启后旧会话没有意义。
type SessionMetaStore struct {
	mu       sync.RWMutex
	sessions map[string]*SessionMeta
	// now 可注入，测试用。
	now func() time.Time

	cleanupMu   sync.Mutex
	cleanupStop chan struct{}
	cleanupDone chan struct{}
}

// NewSessionMetaStore 返回会话元信息存储。
func NewSessionMetaStore() *SessionMetaStore {
	return &SessionMetaStore{
		sessions: map[string]*SessionMeta{},
		now:      time.Now,
	}
}

func (s *SessionMetaStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// Create 创建一条会话元信息。
//
// 对应 create。**同 ID 存在时覆盖并警告**：会话 ID 由调用方生成，
// 重复说明上游有 bug。覆盖而不是保留旧的——保留会让新会话莫名继承旧状态。
func (s *SessionMetaStore) Create(sessionID string, tenantID int64, userID, entryChannel, mode string) *SessionMeta {
	if entryChannel == "" {
		entryChannel = ChannelWeb
	}
	if mode == "" {
		mode = "agent"
	}

	now := float64(s.clock().UnixNano()) / 1e9
	meta := &SessionMeta{
		SessionID:    sessionID,
		TenantID:     tenantID,
		UserID:       userID,
		EntryChannel: entryChannel,
		Mode:         mode,
		StartedAt:    now,
		LastActiveAt: now,
	}

	s.mu.Lock()
	_, existed := s.sessions[sessionID]
	s.sessions[sessionID] = meta
	s.mu.Unlock()

	if existed {
		slog.Warn("会话元信息已存在，覆盖", "session_id", sessionID)
	}
	return meta
}

// Get 读取一条会话元信息。
//
// 对应 get。**空闲超时自动删除并返回 nil**：
// 过期的会话元信息即使返回也会带着陈旧状态，不如让调用方当它不存在。
func (s *SessionMetaStore) Get(sessionID string) *SessionMeta {
	s.mu.RLock()
	meta, exists := s.sessions[sessionID]
	s.mu.RUnlock()

	if !exists {
		return nil
	}

	if s.isExpired(meta) {
		slog.Info("会话已过期", "session_id", sessionID, "idle_minutes", IdleTTLSeconds/60)
		s.Delete(sessionID)
		return nil
	}
	return meta
}

// isExpired 判断会话是否空闲超时。
func (s *SessionMetaStore) isExpired(meta *SessionMeta) bool {
	now := float64(s.clock().UnixNano()) / 1e9
	return now-meta.LastActiveAt > float64(IdleTTLSeconds)
}

// Update 修改一条会话元信息。
//
// 对应 update，但用闭包而不是 map[string]any：
// Go 没有 kwargs，用 map 会丢掉类型检查——把字符串塞进 int 字段
// 要到运行时才发现。闭包让编译器帮忙查。
//
// 修改后自动刷新活跃时间。
func (s *SessionMetaStore) Update(sessionID string, mutate func(*SessionMeta)) *SessionMeta {
	s.mu.Lock()
	defer s.mu.Unlock()

	meta, exists := s.sessions[sessionID]
	if !exists {
		slog.Warn("会话不存在，无法更新", "session_id", sessionID)
		return nil
	}

	if mutate != nil {
		mutate(meta)
	}
	meta.LastActiveAt = float64(s.clock().UnixNano()) / 1e9
	return meta
}

// Delete 删除一条会话元信息。
func (s *SessionMetaStore) Delete(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.sessions[sessionID]; !exists {
		return false
	}
	delete(s.sessions, sessionID)
	return true
}

// All 返回全部未过期的会话（先清理过期项）。
//
// 对应 get_all。返回快照而不是内部切片：
// 调用方遍历时不该受并发写入影响。
func (s *SessionMetaStore) All() []SessionMeta {
	s.CleanupExpired()

	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]SessionMeta, 0, len(s.sessions))
	for _, meta := range s.sessions {
		out = append(out, *meta)
	}
	return out
}

// Count 返回未过期的会话数。
func (s *SessionMetaStore) Count() int {
	s.CleanupExpired()

	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.sessions)
}

// ExpiredSessions 返回已过期的会话 ID。
//
// 对应 _expired_sessions。
func (s *SessionMetaStore) ExpiredSessions() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	expired := make([]string, 0)
	for sessionID, meta := range s.sessions {
		if s.isExpired(meta) {
			expired = append(expired, sessionID)
		}
	}
	return expired
}

// CleanupExpired 清理过期会话，返回清理的数量。
//
// 对应 _cleanup_expired。
func (s *SessionMetaStore) CleanupExpired() int {
	expired := s.ExpiredSessions()
	if len(expired) == 0 {
		return 0
	}

	s.mu.Lock()
	for _, sessionID := range expired {
		delete(s.sessions, sessionID)
	}
	s.mu.Unlock()

	slog.Info("已清理过期会话", "count", len(expired))
	return len(expired)
}

// ExpireHook 在会话过期时被调用。
type ExpireHook func(ctx context.Context, sessionID string) error

// StartPeriodicCleanup 启动周期清理。
//
// 对应 start_periodic_cleanup。**重复启动被忽略**：调用方可能在
// 每个请求里都调一次，重复启动会让清理任务堆积。
//
// hook 的作用是让上层在会话消失前做收尾（比如把摘要写盘）。
// **hook 失败不阻断清理**：一个会话的收尾失败不该让整个清理卡住，
// 否则过期会话会一直堆着。
func (s *SessionMetaStore) StartPeriodicCleanup(ctx context.Context, interval time.Duration, hook ExpireHook) {
	if interval <= 0 {
		interval = DefaultCleanupInterval * time.Second
	}

	s.cleanupMu.Lock()
	if s.cleanupStop != nil {
		s.cleanupMu.Unlock()
		slog.Warn("周期清理任务已在运行")
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	s.cleanupStop = stop
	s.cleanupDone = done
	s.cleanupMu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				slog.Info("周期清理任务因上下文取消而停止")
				return
			case <-stop:
				slog.Info("周期清理任务已停止")
				return
			case <-ticker.C:
				s.runCleanupCycle(ctx, hook)
			}
		}
	}()
}

func (s *SessionMetaStore) runCleanupCycle(ctx context.Context, hook ExpireHook) {
	expired := s.ExpiredSessions()
	if len(expired) == 0 {
		return
	}

	// 先让上层收尾，再删——反过来的话 hook 拿不到会话状态
	if hook != nil {
		for _, sessionID := range expired {
			if err := hook(ctx, sessionID); err != nil {
				slog.Warn("会话过期回调失败，继续清理", "session_id", sessionID, "err", err)
			}
		}
	}

	s.mu.Lock()
	for _, sessionID := range expired {
		delete(s.sessions, sessionID)
	}
	s.mu.Unlock()

	slog.Info("已清理过期会话", "count", len(expired))
}

// StopPeriodicCleanup 停止周期清理。
//
// 对应 stop_periodic_cleanup。等待 goroutine 真正退出再返回——
// 否则调用方停完之后可能还有一轮清理在跑。
func (s *SessionMetaStore) StopPeriodicCleanup() {
	s.cleanupMu.Lock()
	stop := s.cleanupStop
	done := s.cleanupDone
	s.cleanupStop = nil
	s.cleanupDone = nil
	s.cleanupMu.Unlock()

	if stop == nil {
		return
	}
	close(stop)
	<-done
}

// Clear 清空全部会话。
func (s *SessionMetaStore) Clear() {
	s.mu.Lock()
	s.sessions = map[string]*SessionMeta{}
	s.mu.Unlock()
	slog.Info("会话元信息已清空")
}
