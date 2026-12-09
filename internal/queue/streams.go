package queue

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// 队列规格的默认值。对应 queue/streams.py:15-41。
const (
	// QueueDefaultMaxLen 是主流的长度上限。
	//
	// **100000**：流式队列靠 `MAXLEN` 裁剪防止无限增长。十万条
	// 在正常吞吐下能撑很久，而它的内存占用仍是可控的。
	QueueDefaultMaxLen = 100000
	// QueueDefaultDLQMaxLen 是死信流的长度上限。
	//
	// **10000**：死信是异常路径，量级远小于主流。留太多了反而
	// 掩盖问题——真正的死信风暴该被看见。
	QueueDefaultDLQMaxLen = 10000
)

// QueueSpec 描述一个队列的键与限制。
type QueueSpec struct {
	// Key 是队列的短名（`engine` / `kb`）。
	Key string
	// Stream 是主流键。
	Stream string
	// Group 是消费组名。
	Group string
	// DLQ 是死信流键。
	DLQ string
	// Delayed 是延迟流的键。
	Delayed string
	// MaxLen 是主流的长度上限。
	MaxLen int
	// DLQMaxLen 是死信流的长度上限。
	DLQMaxLen int
}

// EngineQueue 是引擎任务队列。
func EngineQueue() QueueSpec {
	return QueueSpec{
		Key:       "engine",
		Stream:    Rkey("engine:tasks"),
		Group:     "engine-workers",
		DLQ:       Rkey("engine:tasks:dlq"),
		Delayed:   Rkey("engine:tasks:delayed"),
		MaxLen:    QueueDefaultMaxLen,
		DLQMaxLen: QueueDefaultDLQMaxLen,
	}
}

// KBQueue 是知识库索引队列。
//
// **独立的键前缀与消费组**：索引任务是长跑且重资源的，与普通
// 引擎任务混在一个流里会让消费者互相拖累——一个慢索引会把
// 整个引擎队列的延迟拉高。
func KBQueue() QueueSpec {
	return QueueSpec{
		Key:       "kb",
		Stream:    Rkey("engine:tasks:kb"),
		Group:     "kb-workers",
		DLQ:       Rkey("engine:tasks:kb:dlq"),
		Delayed:   Rkey("engine:tasks:kb:delayed"),
		MaxLen:    QueueDefaultMaxLen,
		DLQMaxLen: QueueDefaultDLQMaxLen,
	}
}

// TaskQueueMap 是任务类型到队列的映射。
//
// **只有 `kb_index` 有专属队列**，其余都走引擎队列。新增专属
// 队列时才需要在这里加一条。
func TaskQueueMap() map[string]QueueSpec {
	return map[string]QueueSpec{"kb_index": KBQueue()}
}

// AllQueues 返回全部队列。
func AllQueues() []QueueSpec {
	return []QueueSpec{EngineQueue(), KBQueue()}
}

// QueueForTask 返回一个任务类型该用的队列。
//
// 对应 `queue_for_task`。**未知类型走引擎队列**：这是兜底，
// 让新任务类型在没登记专属队列时仍能跑起来。
func QueueForTask(taskType string) QueueSpec {
	if spec, exists := TaskQueueMap()[taskType]; exists {
		return spec
	}
	return EngineQueue()
}

// IsForeignQueue 判断一个任务类型是否属于别的队列。
//
// 对应 `is_foreign`。**按 Key 比较而不是按 Stream**：Key 是
// 队列的稳定标识，而 Stream 可能因环境前缀变化。
//
// 用途：消费者从自己的流里取到一条任务，先确认它是给自己的。
// 不是的话说明路由错了——继续处理会用错的并发配额与重试策略。
func IsForeignQueue(taskType string, current QueueSpec) bool {
	return QueueForTask(taskType).Key != current.Key
}

// ---------- 追加结果 ----------

// QueueAppendSpan 是一次追加的结果。
type QueueAppendSpan struct {
	// MessageID 是消息 ID。
	MessageID string
	// Trimmed 表示流因超长被裁剪过。
	Trimmed bool
	// Degraded 表示追加走了降级路径。
	Degraded bool
}

// ParseQueuePendingCount 解析 XPENDING 的返回值。
//
// 对应 `_pending_count`。**五支，第一支是 Python 特有的陷阱**：
//
//	bull               → 无值（布尔不是计数）
//	int / str          → 直接转
//	dict               → 取 `pending` 字段，缺省 0
//	list / tuple 非空  → 取第一个元素
//	其他               → 无值
//
// **为什么布尔要单独判**：Python 里 `isinstance(True, int)` 为真，
// 不先判 bool 的话 `True` 会变成待处理数 **1**——一个凭空的
// 「有 1 条待处理」的假象。Go 里 bool 与整数无子类型关系，但
// 外部输入是 `any`，同样要显式拒绝。
//
// 各分支的解析失败都返回「无值」而不是 0：**0 是「没有待处理」
// 而「无值」是「不知道」**，前者可以用来决定裁剪，后者不能。
func ParseQueuePendingCount(summary any) (int, bool) {
	switch typed := summary.(type) {
	case nil:
		return 0, false
	case bool:
		// **布尔不是计数**
		return 0, false
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0, false
		}
		parsed, err := strconv.Atoi(trimmed)
		if err != nil {
			return 0, false
		}
		return parsed, true
	case map[string]any:
		raw, exists := typed["pending"]
		if !exists || raw == nil {
			return 0, true
		}
		return ParseQueuePendingCount(raw)
	case []any:
		if len(typed) == 0 {
			return 0, false
		}
		if typed[0] == nil {
			return 0, true
		}
		return ParseQueuePendingCount(typed[0])
	default:
		return 0, false
	}
}

// ---------- 作业事件 ----------

// 作业事件名。对应 queue/job_events.py:12-13。
const (
	// JobEventStarted 表示作业开始。
	JobEventStarted = "job.started"
	// JobEventSettled 表示作业落定（终态）。
	JobEventSettled = "job.settled"
)

// 作业状态。对应 ST_*。
const (
	JobStRunning   = "running"
	JobStCompleted = "completed"
	JobStFailed    = "failed"
	JobStDeferred  = "deferred"
	JobStDiscarded = "discarded"
)

// 作业事件的常量。
const (
	// JobEventsChannelName 是事件通道名。
	JobEventsChannelName = "job:events"
	// MaxJobEventErrorChars 是错误字段的字符上限。
	//
	// **500**：错误消息要能贴进一条事件而不把通道撑爆。500 字符
	// 足够容纳一条带堆栈摘要的错误。
	MaxJobEventErrorChars = 500
)

// JobEventsChannel 返回事件通道的键。
func JobEventsChannel() string { return Rkey(JobEventsChannelName) }

// ResolveJobIdentity 从任务载荷里解析作业身份。
//
// 对应 `resolve_job_identity`。**四支，失败都回退到任务 ID**：
//
//	JSON 解析失败 → (taskID, "")
//	非对象         → (taskID, "")
//	job_id         → `payload.job_id or task_id or ""`（三级回退）
//	session_id     → `payload.session_id or ""`
//
// 载荷坏了不该让事件发不出去——用任务 ID 至少能定位到具体任务。
// 返回 `(jobID, sessionID)`。
func ResolveJobIdentity(payloadRaw, taskID string) (string, string) {
	raw := payloadRaw
	if raw == "" {
		raw = "{}"
	}

	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return taskID, ""
	}
	payload, ok := decoded.(map[string]any)
	if !ok {
		return taskID, ""
	}

	jobID := taskID
	if declared, exists := payload["job_id"]; exists && jobEventTruthy(declared) {
		jobID = fmt.Sprint(declared)
	}
	sessionID := ""
	if declared, exists := payload["session_id"]; exists && jobEventTruthy(declared) {
		sessionID = fmt.Sprint(declared)
	}
	return jobID, sessionID
}

// jobEventTruthy 按 Python 的真值规则判断。
//
// `or` 的语义：空串、0、空容器都算假。用它实现三级回退。
func jobEventTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true
	}
}

// JobEventInput 是一条作业事件的输入。
type JobEventInput struct {
	Event     string
	JobID     string
	TaskType  string
	Status    string
	SessionID string
	TenantID  int64
	Error     string
	// Timestamp 为 nil 时用当前时刻。
	Timestamp *float64
}

// JobEventRedactor 把文本里的秘密摘掉（可为 nil）。
type JobEventRedactor func(text string) string

// BuildJobEventPayload 构造一条作业事件的载荷。
//
// 对应 `job_event_payload`。**八个键，两处细节**：
//
//  1. **`error` 先脱敏再截断 500 字符**——顺序反了会把秘密切成
//     两半，之后脱敏匹配不上，而那半截秘密已经进了事件通道。
//     空错误保持空串（不是 `"(truncated)"`）。
//  2. `ts` 缺省当前时刻，`tenant_id` 归一成整数。
//
// `tenant_id` 的 `int(tenant_id or 0)`：nil 与 0 都变 0。
func BuildJobEventPayload(input JobEventInput,
	redact JobEventRedactor) map[string]any {

	errorText := ""
	if input.Error != "" {
		errorText = input.Error
		if redact != nil {
			errorText = redact(errorText)
		}
		runes := []rune(errorText)
		if len(runes) > MaxJobEventErrorChars {
			errorText = string(runes[:MaxJobEventErrorChars])
		}
	}

	timestamp := float64(time.Now().Unix())
	if input.Timestamp != nil {
		timestamp = *input.Timestamp
	}

	return map[string]any{
		"type":       input.Event,
		"job_id":     input.JobID,
		"task_type":  input.TaskType,
		"status":     input.Status,
		"session_id": input.SessionID,
		"error":      errorText,
		"ts":         timestamp,
		"tenant_id":  input.TenantID,
	}
}

// IsValidJobEventStatus 判断状态是否合法。
//
// **五个状态**：running 是唯一非终态，其余四个都是终态。
// 未知状态不该发事件——订阅方会拿到无法理解的值。
func IsValidJobEventStatus(status string) bool {
	switch status {
	case JobStRunning, JobStCompleted, JobStFailed, JobStDeferred, JobStDiscarded:
		return true
	}
	return false
}

// IsTerminalJobStatus 判断状态是否终态。
func IsTerminalJobStatus(status string) bool {
	switch status {
	case JobStCompleted, JobStFailed, JobStDeferred, JobStDiscarded:
		return true
	}
	return false
}

// ---------- 描述 ----------

// DescribeQueueSpec 返回队列规格的一行描述。
func DescribeQueueSpec(spec QueueSpec) string {
	return fmt.Sprintf("queue %q: group=%s maxlen=%d dlq_maxlen=%d",
		spec.Key, spec.Group, spec.MaxLen, spec.DLQMaxLen)
}

// DescribeJobEventPayload 返回事件载荷的一行描述。
//
// **不含错误内容**：错误消息可能带命令或凭据残片，只报长度。
func DescribeJobEventPayload(payload map[string]any) string {
	errorText, _ := payload["error"].(string)
	status, _ := payload["status"].(string)
	jobID, _ := payload["job_id"].(string)
	return fmt.Sprintf("job event: %s %s (%d error chars)",
		jobID, status, len([]rune(errorText)))
}
