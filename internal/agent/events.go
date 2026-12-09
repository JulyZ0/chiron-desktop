package agent

import (
	"fmt"
	"sync"
	"time"
	"unicode/utf8"
)

// 子代理的事件类型。对应 EV_*。
const (
	// EventStarted 表示子代理开始运行。
	EventStarted = "subagent.started"
	// EventStatus 表示状态变化。
	EventStatus = "subagent.status"
	// EventReasoning 表示思维过程。
	EventReasoning = "subagent.reasoning"
	// EventText 表示正文输出。
	EventText = "subagent.text"
	// EventNotice 表示提示。
	EventNotice = "subagent.notice"
	// EventApproval 表示需要审批。
	EventApproval = "subagent.approval"
	// EventAsk 表示需要提问。
	EventAsk = "subagent.ask"
	// EventDone 表示结束。
	EventDone = "subagent.done"
	// EventToolCall 表示工具调用。
	EventToolCall = "subagent.tool_call"
	// EventToolResult 表示工具结果。
	EventToolResult = "subagent.tool_result"
)

// PreviewEvents 是可以合并、可以丢弃的事件。
//
// 对应 PREVIEW_EVENTS。这四类都是「流式输出」，丢了只影响观感，
// 不影响正确性——所以可以用预算限制。
var PreviewEvents = stringSet(EventStatus, EventReasoning, EventText, EventNotice)

// TerminalEvents 是起止事件。
//
// 对应 TERMINAL_EVENTS。它们一定重要。
var TerminalEvents = stringSet(EventStarted, EventDone)

// ImportantEvents 是不可丢弃的事件。
//
// 对应 IMPORTANT_EVENTS。它们的共同点：**丢了会让前端状态错乱**。
// 比如丢了 tool_call，前端就会看到一条没有对应调用的 tool_result。
var ImportantEvents = stringSet(
	EventStarted, EventDone, EventApproval, EventAsk, EventToolCall, EventToolResult,
)

// 子代理的运行状态。对应 ST_*。
const (
	// StatusQueued 表示排队中。
	StatusQueued = "queued"
	// StatusRunning 表示运行中。
	StatusRunning = "running"
	// StatusReasoning 表示思考中。
	StatusReasoning = "reasoning"
	// StatusResponding 表示输出中。
	StatusResponding = "responding"
	// StatusTool 表示执行工具。
	StatusTool = "tool"
	// StatusRetrying 表示重试中。
	StatusRetrying = "retrying"
	// StatusCompleted 表示已完成。
	StatusCompleted = "completed"
	// StatusFailed 表示失败。
	StatusFailed = "failed"
	// StatusCancelled 表示已取消。
	StatusCancelled = "cancelled"
)

// 事件队列的默认参数。对应 DEFAULT_*。
const (
	// DefaultQueueMaxSize 是队列深度上限。
	DefaultQueueMaxSize = 256
	// DefaultMergeWindow 是流式文本的合并窗口（秒）。
	//
	// 0.25：250ms 内的增量合并成一条。再短会让前端收到大量
	// 单字符更新，再长会让输出显得卡顿。
	DefaultMergeWindow = 0.25
	// DefaultPerRunBudget 是每秒每运行的预览事件配额。
	//
	// 20 条/秒：人的阅读速度远低于这个。超过就说明是刷屏。
	DefaultPerRunBudget = 20
	// DefaultBufferBytes 是内容缓冲的字节上限。
	DefaultBufferBytes = 8 * 1024
	// DefaultDeliverQueue 是投递队列深度。
	DefaultDeliverQueue = 1024
)

// RedactFunc 脱敏一段文本。
type RedactFunc func(text string) string

// SubagentEvent 是一条子代理事件。对应 SubagentEvent。
type SubagentEvent struct {
	Type          string
	RunID         string
	SessionID     string
	ParentRunID   string
	Depth         int
	Profile       string
	Status        string
	Content       string
	Truncated     bool
	Usage         map[string]any
	Summary       string
	ToolCallID    string
	ToolName      string
	ToolArguments string
	Options       []string
	AllowFreeText bool
	Error         string
	Dropped       map[string]int
	Timestamp     float64
}

// Dict 转成事件负载。
//
// 对应 to_payload。三处关键：
//
//  1. **只输出非空字段**：每条 payload 都是一个 SSE 帧，
//     空字段会显著增加传输量
//  2. **content / tool_arguments / error 要脱敏**：它们可能
//     含用户数据或密钥，而事件会流向日志与前端
//  3. **ask 事件特殊**：question 是 content 的别名，
//     加上 options 与 allow_free_text
func (e SubagentEvent) Dict(redact RedactFunc) map[string]any {
	depth := e.Depth
	if depth == 0 {
		depth = 1
	}

	payload := map[string]any{
		"type":   e.Type,
		"run_id": e.RunID,
		"depth":  depth,
	}

	if e.SessionID != "" {
		payload["session_id"] = e.SessionID
	}
	if e.ParentRunID != "" {
		payload["parent_run_id"] = e.ParentRunID
	}
	if e.Profile != "" {
		payload["profile"] = e.Profile
	}
	if e.Status != "" {
		payload["status"] = e.Status
	}
	if e.Content != "" {
		payload["content"] = applyRedact(redact, e.Content)
	}
	if e.Truncated {
		payload["truncated"] = true
	}
	if len(e.Usage) > 0 {
		payload["usage"] = e.Usage
	}
	if e.Summary != "" {
		payload["summary"] = e.Summary
	}
	if e.ToolCallID != "" {
		payload["tool_call_id"] = e.ToolCallID
	}
	if e.ToolName != "" {
		payload["tool_name"] = e.ToolName
	}
	if e.ToolArguments != "" {
		payload["tool_arguments"] = applyRedact(redact, e.ToolArguments)
	}

	// ask 事件特殊处理
	if e.Type == EventAsk {
		payload["question"] = e.Content
		options := e.Options
		if options == nil {
			options = []string{}
		}
		payload["options"] = options
		payload["allow_free_text"] = e.AllowFreeText
	}

	if e.Error != "" {
		payload["error"] = applyRedact(redact, e.Error)
	}
	if len(e.Dropped) > 0 {
		payload["dropped"] = e.Dropped
	}
	return payload
}

func applyRedact(redact RedactFunc, text string) string {
	if redact == nil || text == "" {
		return text
	}
	return redact(text)
}

// IsImportantEvent 判断事件是否不可丢弃。
func IsImportantEvent(eventType string) bool {
	_, ok := ImportantEvents[eventType]
	return ok
}

// IsPreviewEvent 判断事件是否可合并可丢弃。
func IsPreviewEvent(eventType string) bool {
	_, ok := PreviewEvents[eventType]
	return ok
}

// pendingEntry 是待合并的流式文本。
type pendingEntry struct {
	text        string
	truncated   bool
	parentRunID string
	depth       int
	profile     string
	timestamp   float64
}

// budgetState 是令牌桶状态。
type budgetState struct {
	windowStart float64
	count       int
}

// EventSink 是子代理事件的汇聚点。对应 EventSink。
type EventSink struct {
	mu sync.Mutex

	sessionID   string
	queue       []SubagentEvent
	maxSize     int
	budget      int
	mergeWindow float64
	bufferBytes int

	// pending 是待合并的流式文本，(runID, channel) → 内容。
	pending map[string]map[string]*pendingEntry
	// budgetState 是每个运行的令牌桶。
	budgetState map[string]*budgetState

	dropped int
	// droppedByKind 按类型统计丢弃数。
	droppedByKind map[string]int

	redact RedactFunc
	clock  func() float64

	// deliver 是持久化投递回调。
	deliver func(payload map[string]any)

	// stats 累计统计。
	delivered int
}

// NewEventSink 返回一个事件汇聚器。
func NewEventSink(sessionID string, redact RedactFunc) *EventSink {
	return &EventSink{
		sessionID:     sessionID,
		maxSize:       DefaultQueueMaxSize,
		budget:        DefaultPerRunBudget,
		mergeWindow:   DefaultMergeWindow,
		bufferBytes:   DefaultBufferBytes,
		pending:       map[string]map[string]*pendingEntry{},
		budgetState:   map[string]*budgetState{},
		droppedByKind: map[string]int{},
		redact:        redact,
		clock:         func() float64 { return float64(time.Now().UnixNano()) / 1e9 },
	}
}

// SetClock 注入时钟（测试用）。
func (s *EventSink) SetClock(clock func() float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if clock != nil {
		s.clock = clock
	}
}

// AttachPersistent 挂上持久化投递回调。
//
// 对应 attach_persistent。**投递是尽力而为**：它失败不该
// 影响事件队列本身。
func (s *EventSink) AttachPersistent(deliver func(payload map[string]any)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deliver = deliver
}

// Push 把事件放进队列。
//
// 对应 _push。五步：
//
//  1. 补 session_id
//  2. 判断是否 important（terminal 也算）
//  3. 非 important 要消耗预算，超了就丢
//  4. 队列满时丢一条最老的 preview
//  5. 入队并扇出
//
// **important 事件在队列满时仍可能被丢**（当队列里全是 important）：
// 那种情况说明消费端已经停了，保留哪条都没用。
func (s *EventSink) Push(event SubagentEvent, terminal bool) {
	s.mu.Lock()

	if event.SessionID == "" {
		event.SessionID = s.sessionID
	}
	if event.Timestamp == 0 {
		event.Timestamp = s.clock()
	}

	important := terminal || IsImportantEvent(event.Type)

	if !important {
		if !s.consumeBudgetLocked(event.RunID) {
			s.dropped++
			s.droppedByKind["preview"]++
			s.mu.Unlock()
			return
		}
	}

	if len(s.queue) >= s.maxSize {
		s.dropOldestPreviewLocked()
		if !important {
			s.dropped++
			s.droppedByKind["preview"]++
			s.mu.Unlock()
			return
		}
	}

	s.queue = append(s.queue, event)
	s.delivered++
	deliver := s.deliver
	s.mu.Unlock()

	// 扇出在锁外做：投递回调可能很慢
	if deliver != nil {
		deliver(event.Dict(s.redact))
	}
}

// dropOldestPreviewLocked 丢一条最老的 preview 事件。
//
// 对应 _drop_oldest_preview。**优先丢 preview**：丢 important
// 会让前端状态错乱，丢一条流式文本只是少几个字。
//
// 队列里全是 important 时退化成丢最老的——此时已经没有更好的选择。
// 调用方必须持有锁。
func (s *EventSink) dropOldestPreviewLocked() {
	for i, event := range s.queue {
		if !IsImportantEvent(event.Type) {
			s.queue = append(s.queue[:i], s.queue[i+1:]...)
			s.dropped++
			s.droppedByKind["preview"]++
			return
		}
	}
	if len(s.queue) > 0 {
		s.queue = s.queue[1:]
		s.dropped++
		s.droppedByKind["important"]++
	}
}

// consumeBudgetLocked 消耗一个预算令牌。
//
// 对应 _consume_budget。**每秒重置、按运行独立**：
// 一个子代理刷屏不该影响别的子代理。
//
// 调用方必须持有锁。
func (s *EventSink) consumeBudgetLocked(runID string) bool {
	now := s.clock()
	state, exists := s.budgetState[runID]

	if !exists || now-state.windowStart >= 1.0 {
		s.budgetState[runID] = &budgetState{windowStart: now, count: 1}
		return true
	}
	if state.count >= s.budget {
		return false
	}
	state.count++
	return true
}

// MergeProgress 把流式文本合并进待发缓冲。
//
// 对应 emit_progress 里写 pending 的部分。**按 (run_id, channel) 分桶**：
// reasoning 与 text 是两个独立的流，混在一起会让前端显示错乱。
func (s *EventSink) MergeProgress(runID, channel, text, parentRunID string, depth int, profile string) {
	if runID == "" || channel == "" || text == "" {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	buckets, exists := s.pending[runID]
	if !exists {
		buckets = map[string]*pendingEntry{}
		s.pending[runID] = buckets
	}

	entry, exists := buckets[channel]
	if !exists {
		entry = &pendingEntry{
			parentRunID: parentRunID,
			depth:       depth,
			profile:     profile,
			timestamp:   s.clock(),
		}
		buckets[channel] = entry
	}

	entry.text += text
	// 超出上限时保留**尾部**：流式输出里最新的内容更重要
	if len(entry.text) > s.bufferBytes {
		entry.text = TailBytes(entry.text, s.bufferBytes)
		entry.truncated = true
	}
}

// FlushPending 把到了合并窗口的缓冲发出去。
//
// 对应 _flush_pending。runID 为空时刷全部；force 为 true 时
// 不等窗口立即刷。
func (s *EventSink) FlushPending(runID string, force bool) {
	s.mu.Lock()

	now := s.clock()
	ready := make([]SubagentEvent, 0)

	for rid, buckets := range s.pending {
		if runID != "" && rid != runID {
			continue
		}
		for channel, entry := range buckets {
			if !force && now-entry.timestamp < s.mergeWindow {
				continue
			}
			if entry.text != "" || entry.truncated {
				ready = append(ready, SubagentEvent{
					Type:        channel,
					RunID:       rid,
					ParentRunID: entry.parentRunID,
					Depth:       entry.depth,
					Profile:     entry.profile,
					Content:     entry.text,
					Truncated:   entry.truncated,
				})
			}
			delete(buckets, channel)
		}
		if len(buckets) == 0 {
			delete(s.pending, rid)
		}
	}
	s.mu.Unlock()

	// 在锁外 push：push 自己会加锁
	for _, event := range ready {
		s.Push(event, false)
	}
}

// Drain 取出并清空队列。
//
// 对应 drain。
func (s *EventSink) Drain() []SubagentEvent {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]SubagentEvent, len(s.queue))
	copy(out, s.queue)
	s.queue = nil
	return out
}

// Stats 返回统计。
//
// 对应 stats。
func (s *EventSink) Stats() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return map[string]int{
		"queued":    len(s.queue),
		"delivered": s.delivered,
		"dropped":   s.dropped,
	}
}

// DroppedByKind 返回按类型统计的丢弃数。
func (s *EventSink) DroppedByKind() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make(map[string]int, len(s.droppedByKind))
	for kind, count := range s.droppedByKind {
		out[kind] = count
	}
	return out
}

// PendingCount 返回队列里的待发事件数。
//
// 对应 pending_count。
func (s *EventSink) PendingCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue)
}

// TailBytes 按字节截断保留尾部。
//
// 对应 _tail_bytes。**必须 UTF-8 安全**：从中间切会损坏字符，
// 前端拿到无效字节会整个帧解析失败。
//
// 做法是从切点往后跳过所有 UTF-8 续字节（`10xxxxxx`），
// 等价于 Python 的 `.decode("utf-8", "ignore")`。
func TailBytes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	encoded := []byte(text)
	if len(encoded) <= limit {
		return text
	}

	tail := encoded[len(encoded)-limit:]
	for len(tail) > 0 && tail[0]&0xC0 == 0x80 {
		tail = tail[1:]
	}
	// 起点可能落在一个多字节字符的中间，跳过后续无效字节
	for len(tail) > 0 && !utf8.Valid(tail) {
		tail = tail[1:]
	}
	return string(tail)
}

// HeadBytes 按字节截断保留头部。
//
// 对应 _tail_bytes_head。同样的 UTF-8 安全处理。
func HeadBytes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	encoded := []byte(text)
	if len(encoded) <= limit {
		return text
	}

	head := encoded[:limit]
	// 去掉尾部不完整的字符
	for len(head) > 0 && !utf8.Valid(head) {
		head = head[:len(head)-1]
	}
	return string(head)
}

// DescribeEvent 返回事件的一行摘要，便于日志。
func DescribeEvent(event SubagentEvent) string {
	switch {
	case event.ToolName != "":
		return fmt.Sprintf("%s run=%s tool=%s", event.Type, event.RunID, event.ToolName)
	case event.Status != "":
		return fmt.Sprintf("%s run=%s status=%s", event.Type, event.RunID, event.Status)
	case event.Content != "":
		return fmt.Sprintf("%s run=%s content=%d字符", event.Type, event.RunID, len([]rune(event.Content)))
	default:
		return fmt.Sprintf("%s run=%s", event.Type, event.RunID)
	}
}
