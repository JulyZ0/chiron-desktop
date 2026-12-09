package gateway

import (
	"sync"
	"time"
)

// CircuitState 是熔断器状态。
type CircuitState string

const (
	// CircuitClosed 正常放行。
	CircuitClosed CircuitState = "closed"
	// CircuitOpen 熔断中，全部拒绝。
	CircuitOpen CircuitState = "open"
	// CircuitHalfOpen 半开，只放一个探针。
	CircuitHalfOpen CircuitState = "half_open"
)

// StateChangeHook 在状态变化时被调用，用于指标上报。
//
// Python 侧直接调 LLM_CIRCUIT_STATE.labels(...).set(...)；Go 侧用回调注入，
// 避免 gateway 包依赖 monitor 包。
type StateChangeHook func(provider, kind string, state CircuitState)

// CircuitBreaker 是按 provider 维度的熔断器。
//
// 对应 circuit_breaker.py:28。三态语义：
//   - CLOSED：连续失败到阈值 → OPEN
//   - OPEN：超过 RecoveryTimeout → HALF_OPEN，放一个探针
//   - HALF_OPEN：探针成功 → CLOSED；失败 → 继续按失败计数
type CircuitBreaker struct {
	FailureThreshold int
	RecoveryTimeout  time.Duration
	Provider         string
	Kind             string

	// OnChange 在状态变化时回调。可为 nil。
	OnChange StateChangeHook

	mu             sync.Mutex
	failureCount   int
	state          CircuitState
	lastFailureAt  time.Time
	probeInFlight  bool
	probeStartedAt time.Time
}

// NewCircuitBreaker 返回 CLOSED 状态的熔断器。
//
// 默认值与源实现一致：5 次失败、30 秒恢复。
func NewCircuitBreaker(provider, kind string, onChange StateChangeHook) *CircuitBreaker {
	if kind == "" {
		kind = "chat"
	}
	breaker := &CircuitBreaker{
		FailureThreshold: 5,
		RecoveryTimeout:  30 * time.Second,
		Provider:         provider,
		Kind:             kind,
		OnChange:         onChange,
		state:            CircuitClosed,
	}
	breaker.publish()
	return breaker
}

// State 返回当前状态。
func (c *CircuitBreaker) State() CircuitState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// FailureCount 返回当前连续失败计数。
func (c *CircuitBreaker) FailureCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failureCount
}

func (c *CircuitBreaker) publish() {
	if c.OnChange == nil || c.Provider == "" {
		return
	}
	// 在锁外回调：钩子可能做 IO，持锁调用会拖住所有请求。
	state := c.state
	provider, kind := c.Provider, c.Kind
	hook := c.OnChange
	go func() { hook(provider, kind, state) }()
}

// Allow 判断这次请求能否放行。
//
// 对应 circuit_breaker.py:71。三个分支：
//   - CLOSED → 放行
//   - OPEN 且未到恢复时间 → 拒绝
//   - OPEN 且已到恢复时间 → 转 HALF_OPEN，放一个探针
//
// HALF_OPEN 之后的放行由 claimProbe 决定：同一时刻只允许一个探针在飞。
func (c *CircuitBreaker) Allow() bool {
	c.mu.Lock()

	now := time.Now()
	if c.state == CircuitClosed {
		c.mu.Unlock()
		return true
	}

	if c.state == CircuitOpen {
		if now.Sub(c.lastFailureAt) <= c.RecoveryTimeout {
			c.mu.Unlock()
			return false
		}
		c.state = CircuitHalfOpen
		c.probeInFlight = false
		c.mu.Unlock()
		c.publish()
		c.mu.Lock()
	}

	allowed := c.claimProbeLocked(now)
	c.mu.Unlock()
	return allowed
}

// claimProbeLocked 声明一次探针。调用方必须持锁。
//
// 对应 _claim_probe。探针丢了（超过 RecoveryTimeout 还没回报）才允许重发——
// 否则一次挂死的探针会让熔断器永远卡在 HALF_OPEN，永远不放行也永远不熔断。
func (c *CircuitBreaker) claimProbeLocked(now time.Time) bool {
	if c.probeInFlight {
		if now.Sub(c.probeStartedAt) <= c.RecoveryTimeout {
			return false
		}
		// 探针超时未回收：重新发一个。
	}
	c.probeInFlight = true
	c.probeStartedAt = now
	return true
}

// RecordSuccess 记录一次成功。
//
// 对应 record_success。HALF_OPEN 下成功即恢复成 CLOSED。
func (c *CircuitBreaker) RecordSuccess() {
	c.mu.Lock()
	wasHalfOpen := c.state == CircuitHalfOpen
	if wasHalfOpen {
		c.state = CircuitClosed
	}
	c.failureCount = 0
	c.probeInFlight = false
	c.mu.Unlock()

	if wasHalfOpen {
		c.publish()
	}
}

// RecordFailure 记录一次失败。
//
// 对应 record_failure。累计到阈值转 OPEN。
func (c *CircuitBreaker) RecordFailure() {
	c.mu.Lock()
	c.failureCount++
	c.lastFailureAt = time.Now()
	c.probeInFlight = false
	tripped := c.failureCount >= c.FailureThreshold && c.state != CircuitOpen
	if tripped {
		c.state = CircuitOpen
	}
	c.mu.Unlock()

	if tripped {
		c.publish()
	}
}

// Reset 强制恢复成 CLOSED。对应 reset，供运维手动干预。
func (c *CircuitBreaker) Reset() {
	c.mu.Lock()
	was := c.state
	c.failureCount = 0
	c.state = CircuitClosed
	c.probeInFlight = false
	c.mu.Unlock()

	if was != CircuitClosed {
		c.publish()
	}
}
