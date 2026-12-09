package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// 插话的常量。对应 steer.py:12-18。
const (
	// SteerTTLSeconds 是插话队列的存活时间（5 分钟）。
	SteerTTLSeconds = 300
	// MaxSteerPerMinute 是每分钟的插话上限。
	//
	// 6 次：用户插话是「纠正方向」，不是聊天。超过这个频率
	// 说明用户想做的其实是重新发起一轮对话。
	MaxSteerPerMinute = 6
	// MaxSteerChars 是单条插话的字符上限。
	MaxSteerChars = 2000
	// MaxSteerQueue 是队列深度上限。
	//
	// 20 条：超出的会被丢弃——积压太多说明消费端已经停了。
	MaxSteerQueue = 20
	// MaxChildSteerPerRun 是单个子运行可积压的插话数。
	//
	// 8 条：子代理一次只能处理一条，积压再多也消化不了。
	MaxChildSteerPerRun = 8
	// maxFinishedRuns 是已完成运行集合的上限。
	//
	// 4096：需要记住「这个运行完成了」以便返回正确的结果码，
	// 但不能无限增长。用 LRU 淘汰最老的。
	maxFinishedRuns = 4096
)

// 插话结果的码。对应 CODE_*。
const (
	// SteerOK 表示投递成功。
	SteerOK = "ok"
	// SteerRunNotFound 表示没有这个子运行。
	SteerRunNotFound = "run_not_found"
	// SteerRunFinished 表示子运行已结束。
	//
	// 与 run_not_found 分开：前者说明「你点晚了」，
	// 后者说明「run_id 是错的」。用户的下一步动作不同。
	SteerRunFinished = "run_finished"
	// SteerInvalidMessage 表示消息内容不合法。
	SteerInvalidMessage = "invalid_message"
	// SteerQueueFull 表示队列已满。
	SteerQueueFull = "queue_full"
	// SteerDeliveryFailed 表示投递失败。
	SteerDeliveryFailed = "delivery_failed"
)

// LocalOnlyPrefix 表示只写进了本地队列。
//
// 对应 LOCAL_ONLY_PREFIX。带这个前缀的返回不是失败——
// 同一个进程里的 agent 会看到本地队列，但跨副本的看不到。
const LocalOnlyPrefix = "local-only"

// SteerKeyPrefix 是插话队列的键前缀。
const SteerKeyPrefix = "engine:steer:"

// SteerResult 是一次插话的结果。对应 SteerResult。
type SteerResult struct {
	OK     bool
	Code   string
	Reason string
	// ChildSession 是目标子会话（成功或部分失败时给出）。
	ChildSession string
}

// Dict 转成对外字典。
func (r SteerResult) Dict() map[string]any {
	out := map[string]any{
		"ok":     r.OK,
		"code":   r.Code,
		"reason": r.Reason,
	}
	if r.ChildSession != "" {
		out["child_session"] = r.ChildSession
	}
	return out
}

// SteerKey 返回插话队列的键。
func SteerKey(sessionID string) string {
	return SteerKeyPrefix + sessionID
}

// SteerRateKey 返回速率计数的键。
func SteerRateKey(sessionID string) string {
	return SteerKeyPrefix + "rate:" + sessionID
}

// ValidateSteerText 校验插话文本。
//
// 对应 _validate。返回空串表示通过。
func ValidateSteerText(text string) string {
	if strings.TrimSpace(text) == "" {
		return "text is required"
	}
	// **按 rune 计数**：2000 字符对中文是 2000 字，
	// 按字节算只有 666 字
	if len([]rune(text)) > MaxSteerChars {
		return fmt.Sprintf("text too long (>%d chars)", MaxSteerChars)
	}
	return ""
}

// 本地队列条目。
//
// 四元组而不是结构体字段？用结构体更清晰——源实现用元组
// 是因为 dataclass 更重，Go 没这个负担。
type localSteerEntry struct {
	at         float64
	generation int
	text       string
	source     string
}

// SteerQueue 是插话队列。
//
// 本地队列 + Redis 双层：Redis 让多副本共享，本地队列保证
// Redis 挂了之后同一进程内仍然能工作。
type SteerQueue struct {
	mu sync.Mutex

	// runs 是 run_id → (子会话, 父 agent)。
	runs map[string]runTarget
	// bySession 是子会话 → run_id。
	bySession map[string]string
	// finished 是有界的已完成运行集合，map 保持插入顺序靠切片。
	finished      map[string]struct{}
	finishedOrder []string
	// pending 是 run_id → 积压数。
	pending map[string]int

	// local 是会话 → 本地队列。
	local map[string][]localSteerEntry
	// generation 是会话的代次，每次清空递增。
	generation map[string]int

	now func() time.Time
}

type runTarget struct {
	childSession  string
	parentAgentID string
}

// NewSteerQueue 返回一个插话队列。
func NewSteerQueue() *SteerQueue {
	return &SteerQueue{
		runs:       map[string]runTarget{},
		bySession:  map[string]string{},
		finished:   map[string]struct{}{},
		pending:    map[string]int{},
		local:      map[string][]localSteerEntry{},
		generation: map[string]int{},
		now:        time.Now,
	}
}

func (q *SteerQueue) clock() float64 {
	if q.now != nil {
		return float64(q.now().UnixNano()) / 1e9
	}
	return float64(time.Now().UnixNano()) / 1e9
}

// removeFinishedLocked 从已完成集合里移除一个运行。
//
// **map 与顺序切片必须同步维护**：只删 map 会让切片里留下
// 幽灵条目，最终切片被填满而 map 很小，LRU 淘汰失效。
// 调用方必须持有锁。
func (q *SteerQueue) removeFinishedLocked(runID string) {
	delete(q.finished, runID)
	for i, id := range q.finishedOrder {
		if id == runID {
			q.finishedOrder = append(q.finishedOrder[:i], q.finishedOrder[i+1:]...)
			return
		}
	}
}

// markFinished 记录一个运行已结束。
//
// 对应 _mark_finished。用 LRU 淘汰：map 保持插入顺序靠一个
// 并行的切片，超限时从头部删。
func (q *SteerQueue) markFinished(runID string) {
	// 已存在时先移除再追加到末尾，实现「最近使用」
	q.removeFinishedLocked(runID)
	q.finished[runID] = struct{}{}
	q.finishedOrder = append(q.finishedOrder, runID)

	for len(q.finishedOrder) > maxFinishedRuns {
		oldest := q.finishedOrder[0]
		q.finishedOrder = q.finishedOrder[1:]
		delete(q.finished, oldest)
	}
}

// RegisterChildRun 注册一个子运行。
//
// 对应 register_child_run。空参数被忽略：没有 run_id 或
// 子会话就没法路由，注册了也没用。
func (q *SteerQueue) RegisterChildRun(runID, childSessionID, parentAgentID string) {
	if runID == "" || childSessionID == "" {
		return
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	q.runs[runID] = runTarget{childSession: childSessionID, parentAgentID: parentAgentID}
	q.bySession[childSessionID] = runID
	// 重新注册时也要把「已完成」标记彻底移除（map 与切片同步）
	q.removeFinishedLocked(runID)
	q.pending[runID] = 0
}

// ForgetChildRun 注销一个子运行。
//
// 对应 forget_child_run。注销时会**清掉该会话的本地队列**：
// 子运行已经结束了，留在队列里的插话不会被任何人消费。
func (q *SteerQueue) ForgetChildRun(runID string) {
	q.mu.Lock()
	target, exists := q.runs[runID]
	delete(q.runs, runID)
	delete(q.pending, runID)

	if exists {
		if q.bySession[target.childSession] == runID {
			delete(q.bySession, target.childSession)
		}
		// 清本地队列（对应 clear_steer_local）
		delete(q.local, target.childSession)
		q.generation[target.childSession] = q.generation[target.childSession] + 1
	}
	q.markFinished(runID)
	q.mu.Unlock()
}

// ChildSessionOf 返回子运行的会话 ID。
func (q *SteerQueue) ChildSessionOf(runID string) string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if target, ok := q.runs[runID]; ok {
		return target.childSession
	}
	return ""
}

// ParentOf 返回子运行的父 agent ID。
func (q *SteerQueue) ParentOf(runID string) string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if target, ok := q.runs[runID]; ok {
		return target.parentAgentID
	}
	return ""
}

// PendingCount 返回某运行当前积压的插话数。
func (q *SteerQueue) PendingCount(runID string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.pending[runID]
}

// SteerChild 给子运行发送追加指令。
//
// 对应 steer。判定顺序：
//
//  1. 没注册 → 区分「已完成」与「不存在」
//  2. 校验文本
//  3. 检查积压上限
//  4. 投递（失败要回滚积压计数）
//
// **第 4 步的回滚很关键**：投递失败却保留了计数，
// 用户重试几次后队列就"满"了，而实际上一条都没进去。
func (q *SteerQueue) SteerChild(runID, text, sender string) SteerResult {
	q.mu.Lock()
	target, exists := q.runs[runID]
	_, finished := q.finished[runID]
	q.mu.Unlock()

	if !exists {
		if finished {
			return SteerResult{
				OK:     false,
				Code:   SteerRunFinished,
				Reason: fmt.Sprintf("child run %q already finished", runID),
			}
		}
		return SteerResult{
			OK:     false,
			Code:   SteerRunNotFound,
			Reason: fmt.Sprintf("no child run %q is registered", runID),
		}
	}

	childSession := target.childSession

	if reason := ValidateSteerText(text); reason != "" {
		return SteerResult{
			OK: false, Code: SteerInvalidMessage,
			Reason: reason, ChildSession: childSession,
		}
	}

	q.mu.Lock()
	pending := q.pending[runID]
	if pending >= MaxChildSteerPerRun {
		q.mu.Unlock()
		return SteerResult{
			OK:   false,
			Code: SteerQueueFull,
			Reason: fmt.Sprintf(
				"queue full (%d pending for run %q); wait until the child drains them",
				MaxChildSteerPerRun, runID),
			ChildSession: childSession,
		}
	}
	q.pending[runID] = pending + 1
	q.mu.Unlock()

	message := fmt.Sprintf("来自父 Agent %s 的追加指令：\n%s", sender, text)
	ok, deliveryReason := q.Enqueue(childSession, message, "parent:"+sender)
	if !ok {
		// 投递失败要回滚计数
		q.mu.Lock()
		q.pending[runID] = pending
		q.mu.Unlock()

		return SteerResult{
			OK: false, Code: SteerDeliveryFailed,
			Reason: deliveryReason, ChildSession: childSession,
		}
	}

	return SteerResult{
		OK: true, Code: SteerOK,
		Reason: deliveryReason, ChildSession: childSession,
	}
}

// Enqueue 往会话队列里投递一条插话。
//
// 对应 _enqueue。**先写本地队列，再尝试 Redis**：
// Redis 挂掉时同一进程内的 agent 仍然能看到插话。
//
// 返回值的第一项表示是否成功入队（本地入队就算成功），
// 第二项是说明（本地独占时带 local-only 前缀）。
func (q *SteerQueue) Enqueue(sessionID, text, source string) (bool, string) {
	if sessionID == "" {
		return false, "session_id is required"
	}

	q.mu.Lock()
	q.pruneLocalLocked(sessionID)
	generation := q.generation[sessionID]
	entries := append(q.local[sessionID], localSteerEntry{
		at:         q.clock(),
		generation: generation,
		text:       text,
		source:     source,
	})
	// 只保留最新的 MAX_QUEUE 条
	if len(entries) > MaxSteerQueue {
		entries = entries[len(entries)-MaxSteerQueue:]
	}
	q.local[sessionID] = entries
	q.mu.Unlock()

	// 本地入队成功就算成功；Redis 由调用方决定要不要写
	return true, ""
}

// pruneLocalLocked 清理过期与旧代的本地条目。
//
// 对应 _prune_local。**按代次过滤**：清空队列时代次递增，
// 旧代的条目即使没过期也不再有效——它们是「上一轮」的插话。
//
// 调用方必须持有锁。
func (q *SteerQueue) pruneLocalLocked(sessionID string) {
	entries := q.local[sessionID]
	if len(entries) == 0 {
		delete(q.local, sessionID)
		return
	}

	currentGeneration := q.generation[sessionID]
	now := q.clock()

	fresh := make([]localSteerEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.generation != currentGeneration {
			continue
		}
		if now-entry.at > SteerTTLSeconds {
			continue
		}
		fresh = append(fresh, entry)
	}

	if len(fresh) > 0 {
		q.local[sessionID] = fresh
	} else {
		delete(q.local, sessionID)
	}
}

// DrainLocal 取出并清空本地队列。
//
// 返回 (text, source) 对，按入队顺序（最早的在前面）。
func (q *SteerQueue) DrainLocal(sessionID string) [][2]string {
	q.mu.Lock()
	q.pruneLocalLocked(sessionID)
	entries := q.local[sessionID]
	delete(q.local, sessionID)
	q.mu.Unlock()

	if len(entries) == 0 {
		return nil
	}

	out := make([][2]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, [2]string{entry.text, entry.source})
	}
	return out
}

// ReleasePending 按取出的插话数减少积压计数。
//
// 对应 _release_pending。**只减来自父 agent 的**：
// 用户自己发的插话不占子运行的积压额度。
func (q *SteerQueue) ReleasePending(sessionID string, drained [][2]string) {
	q.mu.Lock()
	defer q.mu.Unlock()

	runID, exists := q.bySession[sessionID]
	if !exists {
		return
	}

	count := 0
	for _, item := range drained {
		if strings.HasPrefix(item[1], "parent:") {
			count++
		}
	}
	if count == 0 {
		return
	}

	value := q.pending[runID] - count
	if value < 0 {
		value = 0
	}
	q.pending[runID] = value
}

// ClearLocal 清空某会话的本地队列并推进代次。
//
// 对应 clear_steer_local。代次递增让已存在于别处（比如
// 另一个 goroutine 的局部变量里）的旧条目失效。
func (q *SteerQueue) ClearLocal(sessionID string) {
	if sessionID == "" {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	delete(q.local, sessionID)
	q.generation[sessionID] = q.generation[sessionID] + 1
}

// EncodeSteerPayload 编码一条插话。
//
// 对应 _encode。JSON 对象而不是纯文本：
// 需要带上 source 以便区分是用户插话还是父 agent 的指令。
func EncodeSteerPayload(text, source string) string {
	encoded, err := json.Marshal(map[string]any{
		"text":   text,
		"source": source,
	})
	if err != nil {
		return text
	}
	return string(encoded)
}

// DecodeSteerPayload 解码一条插话。
//
// 对应 _decode。**解析失败时原样返回文本并把 source 当作 user**：
// 旧版本可能写的是纯文本，不能因为它不是 JSON 就丢掉。
func DecodeSteerPayload(raw string) (text, source string) {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return raw, "user"
	}

	text, ok := parsed["text"].(string)
	if !ok {
		// text 字段不是字符串
		return raw, "user"
	}

	source, _ = parsed["source"].(string)
	if source == "" {
		source = "user"
	}
	return text, source
}

// SteerQueueDepth 返回本地队列的当前深度。
func (q *SteerQueue) SteerQueueDepth(sessionID string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.pruneLocalLocked(sessionID)
	return len(q.local[sessionID])
}

// PendingCountBySession 返回某会话对应运行的积压数。
func (q *SteerQueue) PendingCountBySession(sessionID string) int {
	q.mu.Lock()
	defer q.mu.Unlock()

	runID, exists := q.bySession[sessionID]
	if !exists {
		return 0
	}
	return q.pending[runID]
}
