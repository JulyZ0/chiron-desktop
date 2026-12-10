package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

// 进程内运行注册表：一次代理运行（一个会话一个）的句柄与交互投递点。
//
// 对应 Python 的 `_ACTIVE_RUNTIMES`（`session_id → (runtime, owner_uid, run_token)`），
// 它是 `/v1/agent/approval`、`/answer`、`/interrupt`、`/steer` 四条的**共同地基**：
// 这四个接口本质上都是"往正在跑的那次运行里塞一个决定/一句话/一个中止信号"。
//
// 设计取舍：
//
//  1. **只管本进程**。跨实例归属由 `engine.RunOwner`（Redis）负责；这里是"我这一侧
//     有没有人在跑"，两者是不同问题，混在一起会让错误信息失真。
//  2. **没有运行就是没有运行**。`Lookup` 返回 false，调用方回
//     "no active agent for this session"——不要伪造一个空句柄。
//  3. **run token 每次运行新生成**。前端拿旧 token 提交审批时，说明它对应的是
//     上一轮运行（可能已经结束、也可能已被新的运行取代），必须拒绝，
//     否则"上一轮的允许"会被当成本轮的允许用掉。
const (
	// ErrNoActiveRun 表示该会话当前没有活动运行。
	ErrNoActiveRun = "no active agent for this session"
	// ErrNotSessionOwner 表示调用者不是该会话运行的发起人。
	ErrNotSessionOwner = "not session owner"
	// ErrStaleRunToken 表示提交的 run token 与当前运行不符。
	ErrStaleRunToken = "stale run token"
	// ErrRunAlreadyActive 表示该会话已有运行在跑。
	ErrRunAlreadyActive = "session already has an active run"
)

// RunHandle 是一次活动运行的句柄。
type RunHandle struct {
	SessionID string
	OwnerUID  string
	RunToken  string
	StartedAt time.Time

	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	pending map[string]*pendingInteraction
	closed  bool
	// interrupted 记录是否被中止（供调用方区分"取消"与"正常结束"）。
	interrupted bool
}

// pendingInteraction 是一个等待外部决定的交互（审批/追问）。
type pendingInteraction struct {
	decisions chan ApprovalDecision
	answers   chan string
	once      sync.Once
}

// RunRegistry 是会话 → 运行句柄的注册表。
type RunRegistry struct {
	mu   sync.RWMutex
	runs map[string]*RunHandle
}

// NewRunRegistry 建一个空注册表。
func NewRunRegistry() *RunRegistry {
	return &RunRegistry{runs: make(map[string]*RunHandle)}
}

// 包级默认注册表：与 Python 的 `_ACTIVE_RUNTIMES` 对应。
var defaultRegistry = NewRunRegistry()

// DefaultRunRegistry 返回包级注册表。
func DefaultRunRegistry() *RunRegistry { return defaultRegistry }

// Register 登记一次运行。
//
// 同一会话已有运行 → `ErrRunAlreadyActive`。**不做抢占**：抢占会把上一次运行
// 静默丢弃，用户看到的"我点了停止但还在跑"就是那么来的。
func (r *RunRegistry) Register(ctx context.Context, sessionID, ownerUID string) (*RunHandle, error) {
	if sessionID == "" {
		return nil, errors.New("session id is required")
	}
	token, err := newRunToken()
	if err != nil {
		return nil, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	handle := &RunHandle{
		SessionID: sessionID,
		OwnerUID:  ownerUID,
		RunToken:  token,
		StartedAt: time.Now(),
		ctx:       runCtx,
		cancel:    cancel,
		pending:   make(map[string]*pendingInteraction),
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.runs[sessionID]; ok && !existing.isClosed() {
		cancel()
		return nil, errors.New(ErrRunAlreadyActive)
	}
	r.runs[sessionID] = handle
	return handle, nil
}

// Lookup 查一次运行。
func (r *RunRegistry) Lookup(sessionID string) (*RunHandle, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	handle, ok := r.runs[sessionID]
	if !ok || handle.isClosed() {
		return nil, false
	}
	return handle, true
}

// Release 结束并移除一次运行。
func (r *RunRegistry) Release(sessionID string) {
	r.mu.Lock()
	handle, ok := r.runs[sessionID]
	if ok {
		delete(r.runs, sessionID)
	}
	r.mu.Unlock()
	if ok {
		handle.close()
	}
}

// ActiveCount 返回活动运行数。
func (r *RunRegistry) ActiveCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	count := 0
	for _, handle := range r.runs {
		if !handle.isClosed() {
			count++
		}
	}
	return count
}

// Context 返回运行上下文（被中止时结束）。
func (h *RunHandle) Context() context.Context { return h.ctx }

// Interrupted 报告是否被中止。
func (h *RunHandle) Interrupted() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.interrupted
}

// Interrupt 中止运行。
func (h *RunHandle) Interrupt() {
	h.mu.Lock()
	h.interrupted = true
	// 所有等待中的交互都要放行，否则 run goroutine 永远卡在等待上。
	for id, interaction := range h.pending {
		interaction.fail()
		delete(h.pending, id)
	}
	h.mu.Unlock()
	h.cancel()
}

// close 结束运行并释放等待者。
func (h *RunHandle) close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	for id, interaction := range h.pending {
		interaction.fail()
		delete(h.pending, id)
	}
	h.mu.Unlock()
	h.cancel()
}

func (h *RunHandle) isClosed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

// Authorize 校验调用者是否有权操作这次运行。
//
// 三条检查按 Python 的顺序：有运行 → 是否本人 → token 是否匹配（token 为空表示
// 老客户端没带，跳过这一条，保持兼容）。
func (h *RunHandle) Authorize(callerUID, runToken string) error {
	if h.OwnerUID != "" && callerUID != "" && h.OwnerUID != callerUID {
		return errors.New(ErrNotSessionOwner)
	}
	if runToken != "" && runToken != h.RunToken {
		return errors.New(ErrStaleRunToken)
	}
	return nil
}

// RegisterApproval 登记一个等待审批的交互。
func (h *RunHandle) RegisterApproval(toolCallID string) (*pendingInteraction, error) {
	return h.register(toolCallID)
}

// ResolveApproval 投递一个审批决定；没有等待者返回 false。
func (h *RunHandle) ResolveApproval(toolCallID string, decision ApprovalDecision) bool {
	h.mu.Lock()
	interaction, ok := h.pending[toolCallID]
	if ok {
		delete(h.pending, toolCallID)
	}
	h.mu.Unlock()
	if !ok {
		return false
	}
	return interaction.resolveDecision(decision)
}

// ResolveAnswer 投递一个追问回答；没有等待者返回 false。
func (h *RunHandle) ResolveAnswer(toolCallID, answer string) bool {
	h.mu.Lock()
	interaction, ok := h.pending[toolCallID]
	if ok {
		delete(h.pending, toolCallID)
	}
	h.mu.Unlock()
	if !ok {
		return false
	}
	return interaction.resolveAnswer(answer)
}

// AwaitApproval 等待一个审批决定（直到 ctx 结束或运行被中止）。
func (h *RunHandle) AwaitApproval(ctx context.Context, toolCallID string) (ApprovalDecision, error) {
	interaction, err := h.RegisterApproval(toolCallID)
	if err != nil {
		return ApprovalDecision{}, err
	}
	defer h.dropPending(toolCallID)
	select {
	case decision, open := <-interaction.decisions:
		// **通道关闭 = 这次交互作废**（运行结束或被中止）。
		// 不判 open 的话会收到零值并当成"审批通过"——那等于给了一个不该给的许可。
		if !open {
			return ApprovalDecision{}, errors.New("run interrupted")
		}
		return decision, nil
	case <-ctx.Done():
		return ApprovalDecision{}, ctx.Err()
	case <-h.ctx.Done():
		return ApprovalDecision{}, errors.New("run interrupted")
	}
}

// AwaitAnswer 等待一个追问回答。
func (h *RunHandle) AwaitAnswer(ctx context.Context, toolCallID string) (string, error) {
	interaction, err := h.RegisterApproval(toolCallID)
	if err != nil {
		return "", err
	}
	defer h.dropPending(toolCallID)
	select {
	case answer, open := <-interaction.answers:
		if !open {
			return "", errors.New("run interrupted")
		}
		return answer, nil
	case <-ctx.Done():
		return "", ctx.Err()
	case <-h.ctx.Done():
		return "", errors.New("run interrupted")
	}
}

func (h *RunHandle) register(toolCallID string) (*pendingInteraction, error) {
	if toolCallID == "" {
		return nil, errors.New("tool call id is required")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, errors.New(ErrNoActiveRun)
	}
	if _, exists := h.pending[toolCallID]; exists {
		return nil, errors.New("duplicate pending interaction")
	}
	interaction := &pendingInteraction{
		decisions: make(chan ApprovalDecision, 1),
		answers:   make(chan string, 1),
	}
	h.pending[toolCallID] = interaction
	return interaction, nil
}

func (h *RunHandle) dropPending(toolCallID string) {
	h.mu.Lock()
	delete(h.pending, toolCallID)
	h.mu.Unlock()
}

// resolveDecision 投递决定（只成功一次）。
func (p *pendingInteraction) resolveDecision(decision ApprovalDecision) bool {
	delivered := false
	p.once.Do(func() {
		p.decisions <- decision
		delivered = true
	})
	return delivered
}

// resolveAnswer 投递回答（只成功一次）。
func (p *pendingInteraction) resolveAnswer(answer string) bool {
	delivered := false
	p.once.Do(func() {
		p.answers <- answer
		delivered = true
	})
	return delivered
}

// fail 通知等待者"这次交互作废了"（运行结束/被中止时调用）。
//
// 两个通道都要关：审批与追问共用同一套登记表，只关一个会让另一半的等待者
// 永远卡住。`once` 保证只关一次（重复关 channel 会 panic）。
func (p *pendingInteraction) fail() {
	p.once.Do(func() {
		close(p.decisions)
		close(p.answers)
	})
}

// newRunToken 生成一次运行的令牌。
func newRunToken() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

// HasPending 报告某个交互是否正在等待外部决定。
//
// 只读探针：供上层诊断（"审批卡住了吗"）与测试同步使用。
// 它**不**消费交互——投递仍然要走 Resolve*。
func (h *RunHandle) HasPending(toolCallID string) bool {
	if toolCallID == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.pending[toolCallID]
	return ok
}
