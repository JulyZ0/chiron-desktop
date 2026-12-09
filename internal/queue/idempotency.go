package queue

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// 幂等键的常量。对应 queue/idempotency.py:15。
const (
	// IdempotencyRetentionEnv 是覆盖保留期的环境变量。
	IdempotencyRetentionEnv = "QUEUE_IDEMPOTENCY_RETENTION_SECONDS"
	// IdempotencyDefaultRetentionSeconds 是默认保留期。
	//
	// **2592000 秒 = 30 天**：幂等记录要足够长，让「同一个任务
	// 在几天后重放」仍能被识别。太短会让重复投递被当成新任务，
	// 而那是幂等机制存在的全部意义。
	IdempotencyDefaultRetentionSeconds = 2592000
	// IdempotencyStateKeyPrefix 是幂等状态键的前缀。
	IdempotencyStateKeyPrefix = "queue:idempotency:"
	// IdempotencyLeaseSeconds 是默认的认领租期。
	IdempotencyLeaseSeconds = 600
)

// 认领结果状态。对应 ClaimStatus。
const (
	// ClaimStatusAcquired 表示本次认领成功。
	ClaimStatusAcquired = "acquired"
	// ClaimStatusBusy 表示别人正在处理。
	ClaimStatusBusy = "busy"
	// ClaimStatusCompleted 表示已经处理完了。
	ClaimStatusCompleted = "completed"
)

// IdempotencyClaimStatuses 是全部认领状态。
var IdempotencyClaimStatuses = map[string]struct{}{
	ClaimStatusAcquired: {}, ClaimStatusBusy: {}, ClaimStatusCompleted: {},
}

// 状态转换的操作类型。
const (
	// TransitionOpNone 表示不写目标流（只删已确认消息）。
	TransitionOpNone = "none"
	// TransitionOpXAdd 表示往目标流追加。
	TransitionOpXAdd = "xadd"
	// TransitionOpZAdd 表示写进有序集合。
	TransitionOpZAdd = "zadd"
)

// 状态转换写入的目标状态。
const (
	// TransitionStatusCompleted 表示任务完成。
	TransitionStatusCompleted = "completed"
	// TransitionStatusFailed 表示任务失败。
	TransitionStatusFailed = "failed"
)

// ResolveIdempotencyRetentionSeconds 解析保留期。
//
// 对应 `max(1, int(os.getenv(...) or "2592000"))`。**两处下限**：
//
//  1. 解析失败用默认值
//  2. **结果至少 1 秒**
//
// 第 2 条防的是把保留期配成 0 或负数：那会让幂等记录立刻消失，
// 于是一分钟内重放的同一个任务被当成两个新任务——**两个都会
// 执行**。宁可配错成 1 秒（至少逻辑还成立）。
func ResolveIdempotencyRetentionSeconds() int64 {
	raw := strings.TrimSpace(os.Getenv(IdempotencyRetentionEnv))
	if raw == "" {
		return IdempotencyDefaultRetentionSeconds
	}
	parsed, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return IdempotencyDefaultRetentionSeconds
	}
	if parsed < 1 {
		return 1
	}
	return parsed
}

// IdempotencyKeyFor 构造幂等键。
//
// 对应 `key_for`。**显式键完全覆盖**：任务自己给了键就用它，
// 否则用 `{task_type}:{task_id}`。
//
// 显式键的意义：有些任务的幂等性不该按 ID 算（比如「每天对
// 同一批文件做一次校验」），它们的键要带业务语义的日期。
func IdempotencyKeyFor(taskType, taskID, explicit string) string {
	if explicit != "" {
		return explicit
	}
	return taskType + ":" + taskID
}

// IdempotencyStateKey 构造 Redis 状态键。
//
// 对应 `state_key`。**键体做 SHA256 摘要**：
//
//	queue:idempotency:{namespace}:{sha256(key)}
//
// 摘要而不是原样嵌入的原因：幂等键可能很长（带业务语义的
// 时间戳、文件清单哈希），而 Redis 的键名有实际上限。摘要
// 让长度恒定在 64 个十六进制字符。
//
// base64 而不是原始字节：Redis 键要能出现在日志与命令行工具里。
func IdempotencyStateKey(namespace, key string) string {
	digest := sha256.Sum256([]byte(key))
	return Rkey(IdempotencyStateKeyPrefix + namespace + ":" + hex.EncodeToString(digest[:]))
}

// IdempotencyAttempt 是一次认领的凭据。
type IdempotencyAttempt struct {
	Namespace string
	// Key 是幂等键（未摘要）。
	Key string
	// StateKey 是 Redis 里的状态键。
	StateKey string
	// Token 是本次认领的令牌。
	Token string
	// Attempt 是第几次尝试（从 1 开始）。
	Attempt int
}

// IdempotencyClaimDecision 是一次认领的结论。
type IdempotencyClaimDecision struct {
	Status string
	// Attempt 只在 Status 为 acquired 时有值。
	Attempt *IdempotencyAttempt
}

// Acquired 判断本次认领是否成功。
func (d IdempotencyClaimDecision) Acquired() bool {
	return d.Status == ClaimStatusAcquired && d.Attempt != nil
}

// NewIdempotencyToken 生成一个认领令牌。
//
// 对应 `uuid.uuid4().hex`。**32 个十六进制字符**：令牌用来
// 证明「改状态的就是认领的那个执行者」，所以要够随机。
func NewIdempotencyToken() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("queue: 生成幂等令牌: %w", err)
	}
	return hex.EncodeToString(buffer), nil
}

// ParseIdempotencyClaimResult 解析 Lua 脚本的返回值。
//
// 对应 `claim` 里对 `result` 的解包。**四支**：
//
//	状态非 acquired → 只回状态，无凭据
//	状态是 acquired → 回状态 + 尝试次数 + 令牌
//
// 尝试次数用 `int(result[1])`：它是第几次尝试，从 1 开始。
//
// **非 acquired 时不读令牌**：`busy` 与 `completed` 的返回值
// 里没有令牌字段（或者有也无意义），读了会拿到空串或垃圾。
func ParseIdempotencyClaimResult(namespace, key string,
	result []any) IdempotencyClaimDecision {

	if len(result) < 2 {
		return IdempotencyClaimDecision{Status: ClaimStatusBusy}
	}

	status := idempotencyText(result[0])
	if _, valid := IdempotencyClaimStatuses[status]; !valid {
		// **未知状态按 busy 处理**：保守，不认领
		return IdempotencyClaimDecision{Status: ClaimStatusBusy}
	}
	if status != ClaimStatusAcquired {
		return IdempotencyClaimDecision{Status: status}
	}

	attempt := 0
	if parsed, ok := idempotencyInt(result[1]); ok {
		attempt = parsed
	}

	token := ""
	if len(result) >= 3 {
		token = idempotencyText(result[2])
	}

	return IdempotencyClaimDecision{
		Status: ClaimStatusAcquired,
		Attempt: &IdempotencyAttempt{
			Namespace: namespace,
			Key:       key,
			StateKey:  IdempotencyStateKey(namespace, key),
			Token:     token,
			Attempt:   attempt,
		},
	}
}

// idempotencyText 把值转成字符串。
func idempotencyText(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case []byte:
		return string(typed)
	default:
		return fmt.Sprint(value)
	}
}

// idempotencyInt 把值转成整数。
func idempotencyInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case []byte:
		parsed, err := strconv.Atoi(string(typed))
		if err != nil {
			return 0, false
		}
		return parsed, true
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// ---------- 字段参数扁平化 ----------

// FlattenIdempotencyFields 把字段映射展平成 Lua 参数列表。
//
// 对应 `_field_args`。**键与值交替**，且**字节要解码**。
//
// 字节解码是关键：Redis 客户端可能返回 `[]byte`，直接
// `fmt.Sprint` 会得到 `[104 101 108 108 111]` 这种数字数组，
// 而 Lua 脚本期望的是真实字符串。
func FlattenIdempotencyFields(fields map[string]any) []string {
	if len(fields) == 0 {
		return nil
	}
	out := make([]string, 0, len(fields)*2)
	for key, value := range fields {
		out = append(out, key, idempotencyText(value))
	}
	return out
}

// ---------- 状态转换 ----------

// IdempotencyTransition 是一次状态转换请求。
type IdempotencyTransition struct {
	// Source 是源流键（消费组所在）。
	Source string
	// Target 是目标流键（可能是死信或延迟队列）。
	Target string
	// Group 是消费组名。
	Group string
	// Consumer 是消费者名。
	Consumer string
	// MessageID 是消息 ID。
	MessageID string
	// Operation 是 none / xadd / zadd。
	Operation string
	// Status 是要写入的目标状态。
	Status string
	// Fields 是要写入的字段。
	Fields map[string]any
	// MaxLen 是流的长度上限（0 表示不限）。
	MaxLen int
	// Score 是有序集合的分数。
	Score float64
	// ResultRef 是结果引用。
	ResultRef string
}

// IsValidIdempotencyTransition 校验一次转换请求。
//
// 三条判据：操作类型合法、状态合法、**zadd 必须有 member**。
//
// 最后一条对应源实现里的 `fields["member"] if fields and "member" in fields else ""`：
// 缺 member 时 zadd 会写入一个空成员，那个成员永远无法被取出
// 也永远无法删除——**一个永久泄漏的僵尸条目**。
func IsValidIdempotencyTransition(transition IdempotencyTransition) (string, bool) {
	switch transition.Operation {
	case TransitionOpNone, TransitionOpXAdd, TransitionOpZAdd:
	default:
		return fmt.Sprintf("unknown transition operation %q", transition.Operation), false
	}

	if transition.Status != TransitionStatusCompleted &&
		transition.Status != TransitionStatusFailed {
		return fmt.Sprintf("unknown transition status %q", transition.Status), false
	}

	if transition.Operation == TransitionOpZAdd {
		if transition.Fields == nil {
			return "zadd transition requires a 'member' field", false
		}
		member, exists := transition.Fields["member"]
		if !exists || idempotencyText(member) == "" {
			return "zadd transition requires a non-empty 'member' field", false
		}
	}

	return "", true
}

// DescribeIdempotencyClaim 返回认领结论的一行描述。
//
// **不含令牌内容**——它会出现在日志里，而令牌等同于执行权。
func DescribeIdempotencyClaim(decision IdempotencyClaimDecision) string {
	if decision.Attempt == nil {
		return "idempotency claim: " + decision.Status
	}
	return fmt.Sprintf("idempotency claim: %s (attempt %d, token %d chars)",
		decision.Status, decision.Attempt.Attempt,
		len([]rune(decision.Attempt.Token)))
}

// DescribeIdempotencyTransition 返回转换请求的一行描述。
func DescribeIdempotencyTransition(transition IdempotencyTransition) string {
	return fmt.Sprintf("idempotency transition: %s %s→%s status=%s",
		transition.Operation, transition.Source, transition.Target, transition.Status)
}

// ---------- 分数字节编码（工具函数） ----------

// EncodeIdempotencyTokenBase64 把令牌编码成 base64url。
//
// 在需要把令牌放进 URL 或 HTTP 头的场景下用它。**去填充**：
// 有些客户端不处理 `=`。
func EncodeIdempotencyTokenBase64(token string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(token))
}
