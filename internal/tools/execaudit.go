package tools

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
)

// 执行审计的常量。对应 exec_audit.py:17-28。
const (
	// CommandMaxChars 是审计日志里命令的最大字符数。
	//
	// 500：足够看出做了什么，又不会让日志膨胀。
	// 完整的命令可能几万字符（内联脚本），审计不需要那个。
	CommandMaxChars = 500
	// ExecAuditFileName 是审计日志的文件名。
	ExecAuditFileName = "exec_audit.jsonl"
)

// 执行结果的分类。对应 OUTCOME_*。
const (
	// ExecOutcomeOK 表示执行成功。
	ExecOutcomeOK = "ok"
	// ExecOutcomeBlocked 表示被策略拦截。
	ExecOutcomeBlocked = "blocked"
	// ExecOutcomeTimeout 表示超时。
	ExecOutcomeTimeout = "timeout"
	// ExecOutcomeError 表示执行出错。
	ExecOutcomeError = "error"
	// ExecOutcomeCancelled 表示被取消。
	ExecOutcomeCancelled = "cancelled"
)

// 发货的常量。对应 SHIP_*。
const (
	// ShipURLEnv 是发货地址的环境变量名。
	ShipURLEnv = "EXEC_AUDIT_SHIP_URL"
	// ShipBatchMax 是每批发货的记录数。
	//
	// 100：够大以摊薄网络开销，够小以免单次失败丢太多。
	ShipBatchMax = 100
	// ShipQueueMax 是待发货队列的深度。
	//
	// 1000：约为 10 批。再多说明下游长时间不可用，
	// 继续堆积只会吃内存。
	ShipQueueMax = 1000
	// ShipMaxAttempts 是一批最多重试几次。
	//
	// 3 次：审计是旁路，不能无限重试阻塞别的发货。
	ShipMaxAttempts = 3
	// ShipTimeoutSeconds 是单次发货的超时。
	ShipTimeoutSeconds = 5.0
	// ShipBackoffBase 是重试的基础退避（秒）。
	//
	// 0.5 × 第几次尝试：0.5s、1.0s、1.5s。线性而不是指数——
	// 重试次数少（3 次），指数退避的优势体现不出来。
	ShipBackoffBase = 0.5
)

// AuditRedactFunc 脱敏一段文本。
//
// tools 包不能导入 agent（agent 已经导入了 tools），
// 所以这里定义自己的脱敏签名，由调用方注入。
type AuditRedactFunc func(text string) string

// SummarizeCommand 生成审计用的命令摘要。
//
// 对应 _summarize_command。两件事：
//   - **脱敏**：命令里常含密钥（`curl -H "Authorization: Bearer xxx"`）
//   - **截断到 500 字符**并标注省略量
//
// 脱敏必须在这里做，不能留给下游：审计日志写到磁盘后就扩散了。
func SummarizeCommand(command string, redact AuditRedactFunc) string {
	redacted := command
	if redact != nil {
		redacted = redact(command)
	}

	runes := []rune(redacted)
	if len(runes) <= CommandMaxChars {
		return redacted
	}

	dropped := len(runes) - CommandMaxChars
	return string(runes[:CommandMaxChars]) +
		fmt.Sprintf("...(truncated %d chars)", dropped)
}

// AuditEntry 是一条执行审计记录。对应 record_execution 里的 entry。
type AuditEntry struct {
	Timestamp  string
	Tool       string
	Tenant     string
	User       string
	Session    string
	Command    string
	Outcome    string
	ExitCode   *int
	Reason     string
	DurationMS *int
}

// Dict 转成对外字典。
//
// **exit_code 与 duration_ms 是可选的**：被拦截的命令没有退出码，
// 秒级就能完成的命令也不必记时长。null 会让下游多一层判断。
func (e AuditEntry) Dict() map[string]any {
	out := map[string]any{
		"ts":        e.Timestamp,
		"tool":      e.Tool,
		"tenant":    e.Tenant,
		"user":      e.User,
		"session":   e.Session,
		"command":   e.Command,
		"outcome":   e.Outcome,
		"exit_code": nil,
	}
	if e.ExitCode != nil {
		out["exit_code"] = *e.ExitCode
	}
	if e.Reason != "" {
		out["reason"] = e.Reason
	}
	if e.DurationMS != nil {
		out["duration_ms"] = *e.DurationMS
	}
	return out
}

// NewAuditEntry 构造一条审计记录。
func NewAuditEntry(tool, command, outcome, tenant, user, session string, redact AuditRedactFunc) AuditEntry {
	return AuditEntry{
		Timestamp: utcTimestamp(),
		Tool:      tool,
		Tenant:    tenant,
		User:      user,
		Session:   session,
		Command:   SummarizeCommand(command, redact),
		Outcome:   outcome,
	}
}

// utcTimestamp 返回 ISO 8601 的 UTC 时间戳。
func utcTimestamp() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000000") + "Z"
}

// ShipPayload 转换成发货格式。
//
// 对应 _ship_payload。**字段名与本地日志不同**：这是给远端
// 采集服务看的，字段名要跟它的 schema 对。
//
// `instance` 是本机主机名：多实例部署时区分来源。
func (e AuditEntry) ShipPayload(hostname string) map[string]any {
	exitCode := any(nil)
	if e.ExitCode != nil {
		exitCode = *e.ExitCode
	}

	duration := 0
	if e.DurationMS != nil {
		duration = *e.DurationMS
	}

	if hostname == "" {
		name, err := os.Hostname()
		if err == nil {
			hostname = name
		}
	}

	return map[string]any{
		"tenant_id":   e.Tenant,
		"user_id":     e.User,
		"session_id":  e.Session,
		"tool":        e.Tool,
		"command":     e.Command,
		"outcome":     e.Outcome,
		"exit_code":   exitCode,
		"reason":      e.Reason,
		"duration_ms": duration,
		"ts":          e.Timestamp,
		"instance":    hostname,
	}
}

// ShipStats 是发货统计。对应 SHIP_STATS。
type ShipStats struct {
	Enqueued      int
	Sent          int
	Dropped       int
	FailedBatches int
}

// Dict 转成对外字典。
func (s ShipStats) Dict() map[string]any {
	return map[string]any{
		"enqueued":       s.Enqueued,
		"sent":           s.Sent,
		"dropped":        s.Dropped,
		"failed_batches": s.FailedBatches,
	}
}

// ShipPostFunc 发送一批记录，返回是否成功。
type ShipPostFunc func(batch []map[string]any) bool

// ExecAuditShipper 是审计发货器。
//
// 对应 _enqueue_for_shipping / _ship_loop / flush_ship_queue。
//
// 设计要点：**所有失败都不影响执行**。审计是旁路，
// 它挂了不该让工具调用失败。
type ExecAuditShipper struct {
	mu sync.Mutex

	queue   []map[string]any
	maxSize int
	stats   ShipStats
	post    ShipPostFunc
	// shipURL 为空时不发货（只落盘）
	shipURL string
	// nowFn 与 sleepFn 可注入，测试用
	sleepFn  func(time.Duration)
	hostname string
}

// NewExecAuditShipper 返回一个发货器。
func NewExecAuditShipper(shipURL string, post ShipPostFunc) *ExecAuditShipper {
	return &ExecAuditShipper{
		maxSize: ShipQueueMax,
		post:    post,
		shipURL: shipURL,
		sleepFn: time.Sleep,
	}
}

// Enabled 判断是否启用发货。
//
// 对应 ship_enabled。**没有地址就不发货**：只落盘。
func (s *ExecAuditShipper) Enabled() bool {
	return s.shipURL != ""
}

// Enqueue 把一条记录放进发货队列。
//
// 对应 _enqueue_for_shipping。**队列满时丢弃最老的并计数**：
// 阻塞主流程去等发货是不可接受的。
func (s *ExecAuditShipper) Enqueue(payload map[string]any) {
	if !s.Enabled() {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.queue) >= s.maxSize {
		// 丢掉最老的
		s.queue = s.queue[1:]
		s.stats.Dropped++
	}
	s.queue = append(s.queue, payload)
	s.stats.Enqueued++
}

// Drain 取出一批记录。
//
// 对应 _drain。
func (s *ExecAuditShipper) Drain(limit int) []map[string]any {
	if limit <= 0 {
		limit = ShipBatchMax
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	count := limit
	if count > len(s.queue) {
		count = len(s.queue)
	}
	if count == 0 {
		return nil
	}

	batch := make([]map[string]any, count)
	copy(batch, s.queue[:count])
	s.queue = s.queue[count:]
	return batch
}

// Pending 返回队列深度。
func (s *ExecAuditShipper) Pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue)
}

// Stats 返回统计快照。
func (s *ExecAuditShipper) Stats() ShipStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// ShipLoop 把队列发完为止。
//
// 对应 _ship_loop。**每批最多试 3 次，失败就丢弃并计数**：
// 审计记录的价值随着时间衰减，卡住一批会让后面的全部堵住。
func (s *ExecAuditShipper) ShipLoop() {
	for {
		batch := s.Drain(ShipBatchMax)
		if len(batch) == 0 {
			return
		}

		delivered := false
		for attempt := 1; attempt <= ShipMaxAttempts; attempt++ {
			if s.post != nil && s.post(batch) {
				s.mu.Lock()
				s.stats.Sent += len(batch)
				s.mu.Unlock()
				delivered = true
				break
			}
			if attempt < ShipMaxAttempts && s.sleepFn != nil {
				// 线性退避：0.5s、1.0s
				s.sleepFn(time.Duration(float64(attempt) * ShipBackoffBase * float64(time.Second)))
			}
		}

		if delivered {
			continue
		}

		s.mu.Lock()
		s.stats.FailedBatches++
		s.stats.Dropped += len(batch)
		s.mu.Unlock()

		slog.Warn("执行审计发货失败，已丢弃",
			"count", len(batch), "attempts", ShipMaxAttempts)
	}
}

// Flush 立即发完队列，返回发出的条数。
//
// 对应 flush_ship_queue。**不重试**：它是"进程退出前尽力发一次"，
// 重试会拖慢退出。
func (s *ExecAuditShipper) Flush() int {
	sent := 0

	for {
		batch := s.Drain(ShipBatchMax)
		if len(batch) == 0 {
			return sent
		}

		if s.post != nil && s.post(batch) {
			sent += len(batch)
			s.mu.Lock()
			s.stats.Sent += len(batch)
			s.mu.Unlock()
			continue
		}

		s.mu.Lock()
		s.stats.FailedBatches++
		s.stats.Dropped += len(batch)
		s.mu.Unlock()
	}
}

// AuditWriter 把审计记录写到 JSONL 文件。
//
// 对应 record_execution 里写文件的部分。
type AuditWriter struct {
	mu       sync.Mutex
	dir      string
	fileName string
	// enabled 为 false 时什么都不做。
	enabled bool
}

// NewAuditWriter 返回一个写入器。
func NewAuditWriter(dir, fileName string, enabled bool) *AuditWriter {
	if fileName == "" {
		fileName = ExecAuditFileName
	}
	return &AuditWriter{dir: dir, fileName: fileName, enabled: enabled}
}

// Write 追加一条记录。
//
// **失败只打日志**：审计失败不影响执行结果。这是整个模块
// 最重要的设计约束。
func (w *AuditWriter) Write(entry AuditEntry) {
	if !w.enabled || w.dir == "" {
		return
	}

	encoded, err := json.Marshal(entry.Dict())
	if err != nil {
		slog.Warn("执行审计记录序列化失败", "err", err)
		return
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if err := os.MkdirAll(w.dir, 0o755); err != nil {
		slog.Warn("执行审计目录创建失败", "dir", w.dir, "err", err)
		return
	}

	path := w.dir + string(os.PathSeparator) + w.fileName
	handle, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		slog.Warn("执行审计文件打开失败", "path", path, "err", err)
		return
	}
	defer func() { _ = handle.Close() }()

	if _, err := handle.Write(append(encoded, '\n')); err != nil {
		slog.Warn("执行审计写入失败", "path", path, "err", err)
	}
}

// Path 返回审计文件的路径。
func (w *AuditWriter) Path() string {
	if w.dir == "" {
		return w.fileName
	}
	return w.dir + string(os.PathSeparator) + w.fileName
}

// IsEnabled 返回是否启用。
func (w *AuditWriter) IsEnabled() bool {
	return w.enabled
}
