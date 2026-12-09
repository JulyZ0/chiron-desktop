// Package queue 实现任务队列的心跳与陈旧判定。
//
// 对应 python-engine/app/queue/heartbeat.py。
package queue

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 心跳的常量。对应 queue/heartbeat.py:14-17。
const (
	// HeartbeatIntervalEnv 是心跳间隔的环境变量名。
	HeartbeatIntervalEnv = "QUEUE_JOB_HEARTBEAT_SECS"
	// HeartbeatStaleMultiplierEnv 是陈旧倍数的环境变量名。
	HeartbeatStaleMultiplierEnv = "QUEUE_JOB_STALE_MULTIPLIER"
	// HeartbeatDefaultIntervalSeconds 是心跳间隔的默认值（秒）。
	HeartbeatDefaultIntervalSeconds = 30.0
	// HeartbeatMinIntervalSeconds 是心跳间隔的下限。
	//
	// **0.05 秒**：再小会让每个任务都在疯狂写 Redis，
	// 心跳开销超过任务本身。
	HeartbeatMinIntervalSeconds = 0.05
	// HeartbeatDefaultStaleMultiplier 是陈旧倍数的默认值。
	HeartbeatDefaultStaleMultiplier = 3.0
	// HeartbeatMinStaleMultiplier 是陈旧倍数的下限。
	//
	// **1.0**：倍数小于 1 会让阈值小于心跳间隔本身，
	// 于是每一个刚发过心跳的任务都被判成陈旧。
	HeartbeatMinStaleMultiplier = 1.0
	// HeartbeatKeyPrefix 是心跳键的前缀。
	HeartbeatKeyPrefix = "queue:job:heartbeat:"
	// HeartbeatDefaultScanLimit 是扫描的默认上限。
	HeartbeatDefaultScanLimit = 500
	// HeartbeatLoopMinIntervalSeconds 是循环间隔的下限。
	HeartbeatLoopMinIntervalSeconds = 0.01
	// HeartbeatMinTTLSeconds 是 TTL 的绝对下限（秒）。
	HeartbeatMinTTLSeconds = 60.0
	// HeartbeatOriginsEnv 是键前缀的环境变量（对应 redis_keys 的分环境前缀）。
	HeartbeatOriginsEnv = "REDIS_KEY_PREFIX"
)

// HeartbeatIntervalFromEnv 读取心跳间隔。
func HeartbeatIntervalFromEnv() float64 {
	raw := strings.TrimSpace(os.Getenv(HeartbeatIntervalEnv))
	if raw == "" {
		return HeartbeatDefaultIntervalSeconds
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return HeartbeatDefaultIntervalSeconds
	}
	if value < HeartbeatMinIntervalSeconds {
		return HeartbeatMinIntervalSeconds
	}
	return value
}

// HeartbeatStaleMultiplierFromEnv 读取陈旧倍数。
func HeartbeatStaleMultiplierFromEnv() float64 {
	raw := strings.TrimSpace(os.Getenv(HeartbeatStaleMultiplierEnv))
	if raw == "" {
		return HeartbeatDefaultStaleMultiplier
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return HeartbeatDefaultStaleMultiplier
	}
	if value < HeartbeatMinStaleMultiplier {
		return HeartbeatMinStaleMultiplier
	}
	return value
}

// Rkey 给键加上环境前缀。
//
// 对应 `redis_keys.rkey`。**多环境共用一个 Redis 时靠前缀隔离**：
// 没有前缀的话，测试环境的心跳会被生产环境的清理任务当成
// 陈旧记录扫掉。
func Rkey(key string) string {
	prefix := strings.TrimSpace(os.Getenv(HeartbeatOriginsEnv))
	if prefix == "" {
		return key
	}
	return prefix + key
}

// HeartbeatKey 返回某个任务的心跳键。
func HeartbeatKey(jobID string) string {
	return Rkey(HeartbeatKeyPrefix + jobID)
}

// HeartbeatPattern 返回扫描用的通配模式。
func HeartbeatPattern() string {
	return Rkey(HeartbeatKeyPrefix + "*")
}

// StaleThreshold 计算陈旧阈值（秒）。
//
// 对应 `stale_threshold`。**两个参数都是可选的指针**：
// nil 表示用环境/默认值。
//
// 阈值 = 间隔 × 倍数。这个乘法关系是核心：阈值不写死成
// 90 秒，而是跟着心跳间隔走——把间隔调小之后，陈旧判定的
// 灵敏度会同步提高。
func StaleThreshold(interval, multiplier *float64) float64 {
	step := HeartbeatIntervalFromEnv()
	if interval != nil {
		step = *interval
	}
	factor := HeartbeatStaleMultiplierFromEnv()
	if multiplier != nil {
		factor = *multiplier
	}
	return step * factor
}

// HeartbeatInfo 是一条心跳记录。
type HeartbeatInfo struct {
	JobID       string
	TaskType    string
	HeartbeatAt float64
	StartedAt   float64
	Beats       int
	Consumer    string
	Key         string
}

// Age 返回心跳距今多久（秒）。
func (h HeartbeatInfo) Age(now float64) float64 {
	return now - h.HeartbeatAt
}

// AgeNow 返回心跳距今多久（用当前时间）。
func (h HeartbeatInfo) AgeNow() float64 {
	return h.Age(float64(time.Now().UnixNano()) / 1e9)
}

// IsStale 判断心跳是否陈旧。
//
// **用严格大于**：`age > threshold`。恰好等于阈值不算陈旧——
// 那是一次边界采样，把它判成陈旧会让清理任务在临界点抖动。
func (h HeartbeatInfo) IsStale(now float64, interval, multiplier *float64) bool {
	return h.Age(now) > StaleThreshold(interval, multiplier)
}

// textOf 从原始映射里取一个字符串字段。
//
// 对应 `_text`。**三处兼容**：
//
//  1. 值可能是 `string` 或 `[]byte`（Redis 两种都返回）
//  2. 值是 nil → 空串
//  3. 其他类型 → `fmt.Sprint`
func textOf(raw map[string]any, name string) string {
	value, exists := raw[name]
	if !exists {
		return ""
	}
	if value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case []byte:
		return strings.ToValidUTF8(string(typed), "\uFFFD")
	case []rune:
		return string(typed)
	default:
		return fmt.Sprint(typed)
	}
}

// numberOf 从原始映射里取一个数字字段。
//
// 对应 `_number`。**解析失败用默认值**：
// 一个写坏的心跳字段不该让整条记录消失。
func numberOf(raw map[string]any, name string, fallback float64) float64 {
	text := textOf(raw, name)
	if strings.TrimSpace(text) == "" {
		return fallback
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil {
		return fallback
	}
	return value
}

// ParseHeartbeat 解析一条心跳记录。
//
// 对应 `parse_heartbeat`。**两道判断**：
//
//  1. `raw` 为空 → nil
//  2. **`heartbeat_at` 缺失或为空 → nil**
//
// 第 2 条是关键：没有时间戳的记录无法判断新旧，
// 把它当成一条「很旧的心跳」会让清理任务误杀正在跑的任务。
//
// `job_id` 缺失时**从键的末段兜底**——键是
// `queue:job:heartbeat:<id>`，末段就是任务 id。
func ParseHeartbeat(key string, raw map[string]any) *HeartbeatInfo {
	if len(raw) == 0 {
		return nil
	}
	if strings.TrimSpace(textOf(raw, "heartbeat_at")) == "" {
		return nil
	}

	jobID := textOf(raw, "job_id")
	if jobID == "" {
		if index := strings.LastIndex(key, ":"); index >= 0 {
			jobID = key[index+1:]
		} else {
			jobID = key
		}
	}

	return &HeartbeatInfo{
		JobID:       jobID,
		TaskType:    textOf(raw, "task_type"),
		HeartbeatAt: numberOf(raw, "heartbeat_at", 0),
		StartedAt:   numberOf(raw, "started_at", 0),
		Beats:       int(numberOf(raw, "beats", 0)),
		Consumer:    textOf(raw, "consumer"),
		Key:         key,
	}
}

// ParseHeartbeatBytes 解析 Redis 常见形状（map[string][]byte）。
func ParseHeartbeatBytes(key string, raw map[string][]byte) *HeartbeatInfo {
	if len(raw) == 0 {
		return nil
	}
	converted := make(map[string]any, len(raw))
	for name, value := range raw {
		converted[name] = value
	}
	return ParseHeartbeat(key, converted)
}

// ---------- 读写注入 ----------

// HeartbeatReader 读取一条心跳的原始字段。
type HeartbeatReader func(key string) (map[string]any, error)

// HeartbeatScanner 扫描匹配的键。
type HeartbeatScanner func(pattern string, limit int) []string

// ReadHeartbeat 读取一条心跳。
//
// 对应 `read_heartbeat`。**读取失败返回 nil，而不是「陈旧」**：
//
// 查不到等于「不知道」，不等于「卡住」。把查询失败当成陈旧
// 会让 Redis 抖一下就误杀一批正在跑的任务。
func ReadHeartbeat(reader HeartbeatReader, jobID string) *HeartbeatInfo {
	if jobID == "" || reader == nil {
		return nil
	}
	key := HeartbeatKey(jobID)
	raw, err := reader(key)
	if err != nil {
		return nil
	}
	return ParseHeartbeat(key, raw)
}

// ScanHeartbeats 扫描全部心跳记录。
//
// 对应 `scan_heartbeats`。**三处容错**：
//
//  1. 单条读取失败 → 跳过这条，继续扫
//  2. 达到 limit → 停
//  3. **扫描本身失败 → 返回已找到的**
//
// 第 3 条让部分结果比没有结果好：清理任务至少能看到一批。
func ScanHeartbeats(reader HeartbeatReader, scanner HeartbeatScanner, limit int) []HeartbeatInfo {
	if limit <= 0 {
		limit = HeartbeatDefaultScanLimit
	}

	found := make([]HeartbeatInfo, 0, 16)
	if scanner == nil {
		return found
	}

	for _, key := range scanner(HeartbeatPattern(), limit) {
		if reader == nil {
			break
		}
		raw, err := reader(key)
		if err != nil {
			continue
		}
		info := ParseHeartbeat(key, raw)
		if info != nil {
			found = append(found, *info)
		}
		if len(found) >= limit {
			break
		}
	}
	return found
}

// StaleReporter 接收一条陈旧记录的通知。
type StaleReporter func(info HeartbeatInfo)

// ScanStaleHeartbeats 扫描并返回陈旧的心跳。
func ScanStaleHeartbeats(reader HeartbeatReader, scanner HeartbeatScanner,
	now float64, interval, multiplier *float64, limit int, report StaleReporter) []HeartbeatInfo {

	stale := make([]HeartbeatInfo, 0, 8)
	for _, info := range ScanHeartbeats(reader, scanner, limit) {
		if !info.IsStale(now, interval, multiplier) {
			continue
		}
		stale = append(stale, info)
		if report != nil {
			report(info)
		}
	}
	return stale
}

// ---------- 心跳写入器 ----------

// HeartbeatWriter 写入一条心跳记录并设置过期。
type HeartbeatWriter func(key string, fields map[string]string, ttlMilliseconds int64) error

// HeartbeatClock 返回当前时间（秒）。
type HeartbeatClock func() float64

// JobHeartbeat 周期性写一条任务心跳。
//
// 对应 JobHeartbeat。**Go 侧不做后台协程**：
// 循环由调用方驱动（调 Beat），这个类型只负责组装字段与
// 维护计数——那才是需要精确的部分。
type JobHeartbeat struct {
	mu       sync.Mutex
	jobID    string
	interval float64
	ttlMs    int64
	clock    HeartbeatClock
	consumer string
	writer   HeartbeatWriter

	startedAt float64
	taskType  string
	beats     int
	attached  bool
}

// HeartbeatOptions 是心跳写入器的构造参数。
type HeartbeatOptions struct {
	JobID    string
	Interval *float64
	Consumer string
	// TTLSeconds 是键的存活时间。
	//
	// **默认 = max(间隔 × 倍数 × 4, 60 秒)**：
	// 四个心跳周期的余量能容忍短暂网络抖动，而 60 秒的
	// 绝对值下限保证即使把间隔调到极小也至少留一分钟。
	TTLSeconds *float64
	Clock      HeartbeatClock
	Writer     HeartbeatWriter
}

// NewJobHeartbeat 返回一个心跳写入器。
func NewJobHeartbeat(options HeartbeatOptions) *JobHeartbeat {
	interval := HeartbeatIntervalFromEnv()
	if options.Interval != nil {
		interval = *options.Interval
	}
	if interval < HeartbeatLoopMinIntervalSeconds {
		interval = HeartbeatLoopMinIntervalSeconds
	}

	ttlSeconds := interval * HeartbeatStaleMultiplierFromEnv() * 4
	if ttlSeconds < HeartbeatMinTTLSeconds {
		ttlSeconds = HeartbeatMinTTLSeconds
	}
	if options.TTLSeconds != nil {
		ttlSeconds = *options.TTLSeconds
	}

	clock := options.Clock
	if clock == nil {
		clock = func() float64 { return float64(time.Now().UnixNano()) / 1e9 }
	}

	return &JobHeartbeat{
		jobID:    options.JobID,
		interval: interval,
		ttlMs:    int64(ttlSeconds * 1000),
		clock:    clock,
		consumer: options.Consumer,
		writer:   options.Writer,
	}
}

// JobID 返回任务 id。
func (h *JobHeartbeat) JobID() string { return h.jobID }

// Key 返回心跳键。
func (h *JobHeartbeat) Key() string { return HeartbeatKey(h.jobID) }

// Interval 返回心跳间隔。
func (h *JobHeartbeat) Interval() float64 { return h.interval }

// TTLMilliseconds 返回键的过期毫秒数。
func (h *JobHeartbeat) TTLMilliseconds() int64 { return h.ttlMs }

// Beats 返回已成功写入的次数。
func (h *JobHeartbeat) Beats() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.beats
}

// Attach 标记附加并写入第一拍。
func (h *JobHeartbeat) Attach(taskType string) error {
	h.mu.Lock()
	if h.jobID == "" {
		h.mu.Unlock()
		return nil
	}
	h.taskType = taskType
	h.startedAt = h.clock()
	h.attached = true
	h.mu.Unlock()

	return h.Beat()
}

// Beat 写入一拍。
//
// 对应 `_write`。**写失败不递增计数**：
// 否则记录的 beats 数会是「尝试次数」而不是「写入次数」，
// 那让 beats 失去观测价值。
func (h *JobHeartbeat) Beat() error {
	h.mu.Lock()
	jobID := h.jobID
	if jobID == "" {
		h.mu.Unlock()
		return nil
	}
	fields := map[string]string{
		"job_id":       jobID,
		"task_type":    h.taskType,
		"heartbeat_at": fmt.Sprintf("%.3f", h.clock()),
		"started_at":   fmt.Sprintf("%.3f", h.startedAt),
		"beats":        strconv.Itoa(h.beats + 1),
		"consumer":     h.consumer,
	}
	writer := h.writer
	ttlMs := h.ttlMs
	key := HeartbeatKey(jobID)
	h.mu.Unlock()

	if writer == nil {
		return fmt.Errorf("no heartbeat writer configured")
	}
	if err := writer(key, fields, ttlMs); err != nil {
		return err
	}

	h.mu.Lock()
	h.beats++
	h.mu.Unlock()
	return nil
}

// Detach 停止心跳。
//
// 返回是否已附加过。**只有附加过才需要删键**：
// 没附加就删会删掉别人的记录。
func (h *JobHeartbeat) Detach() (attached bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.attached {
		return false
	}
	h.attached = false
	return true
}

// DescribeHeartbeat 返回一条心跳的一行描述。
func DescribeHeartbeat(info HeartbeatInfo, now float64) string {
	taskType := info.TaskType
	if taskType == "" {
		taskType = "-"
	}
	consumer := info.Consumer
	if consumer == "" {
		consumer = "-"
	}
	return fmt.Sprintf("heartbeat job=%s type=%s consumer=%s age=%.1fs beats=%d",
		info.JobID, taskType, consumer, info.Age(now), info.Beats)
}
