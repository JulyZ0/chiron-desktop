package queue

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func floatPtr(value float64) *float64 { return &value }

func TestHeartbeatConstants(t *testing.T) {
	if HeartbeatDefaultIntervalSeconds != 30.0 {
		t.Fatalf("默认间隔不对：%v", HeartbeatDefaultIntervalSeconds)
	}
	if HeartbeatMinIntervalSeconds != 0.05 {
		t.Fatalf("间隔下限不对：%v", HeartbeatMinIntervalSeconds)
	}
	if HeartbeatDefaultStaleMultiplier != 3.0 {
		t.Fatalf("默认倍数不对：%v", HeartbeatDefaultStaleMultiplier)
	}
	if HeartbeatMinStaleMultiplier != 1.0 {
		t.Fatalf("倍数下限不对：%v", HeartbeatMinStaleMultiplier)
	}
	if HeartbeatKeyPrefix != "queue:job:heartbeat:" {
		t.Fatalf("键前缀不对：%q", HeartbeatKeyPrefix)
	}
	if HeartbeatDefaultScanLimit != 500 {
		t.Fatalf("扫描上限不对：%d", HeartbeatDefaultScanLimit)
	}
	if HeartbeatMinTTLSeconds != 60.0 {
		t.Fatalf("TTL 下限不对：%v", HeartbeatMinTTLSeconds)
	}
}

// ---------- 环境与键 ----------

func TestHeartbeatIntervalFromEnv(t *testing.T) {
	t.Setenv(HeartbeatIntervalEnv, "")
	if got := HeartbeatIntervalFromEnv(); got != HeartbeatDefaultIntervalSeconds {
		t.Fatalf("空应用默认：%v", got)
	}

	t.Setenv(HeartbeatIntervalEnv, "15")
	if got := HeartbeatIntervalFromEnv(); got != 15 {
		t.Fatalf("应读环境：%v", got)
	}

	// **下限 0.05**
	t.Setenv(HeartbeatIntervalEnv, "0.001")
	if got := HeartbeatIntervalFromEnv(); got != HeartbeatMinIntervalSeconds {
		t.Fatalf("应夹到下限：%v", got)
	}

	// 非法值用默认
	t.Setenv(HeartbeatIntervalEnv, "abc")
	if got := HeartbeatIntervalFromEnv(); got != HeartbeatDefaultIntervalSeconds {
		t.Fatalf("非法应用默认：%v", got)
	}
}

// **倍数下限 1.0**（小于 1 会永远 stale）。
func TestHeartbeatStaleMultiplierFromEnv(t *testing.T) {
	t.Setenv(HeartbeatStaleMultiplierEnv, "")
	if got := HeartbeatStaleMultiplierFromEnv(); got != HeartbeatDefaultStaleMultiplier {
		t.Fatalf("空应用默认：%v", got)
	}

	t.Setenv(HeartbeatStaleMultiplierEnv, "0.1")
	if got := HeartbeatStaleMultiplierFromEnv(); got != HeartbeatMinStaleMultiplier {
		t.Fatalf("应夹到 1.0：%v", got)
	}

	t.Setenv(HeartbeatStaleMultiplierEnv, "5")
	if got := HeartbeatStaleMultiplierFromEnv(); got != 5 {
		t.Fatalf("应读环境：%v", got)
	}
}

func TestHeartbeatKey(t *testing.T) {
	t.Setenv(HeartbeatOriginsEnv, "")

	if got := HeartbeatKey("job-1"); got != "queue:job:heartbeat:job-1" {
		t.Fatalf("键不对：%q", got)
	}
	if got := HeartbeatPattern(); got != "queue:job:heartbeat:*" {
		t.Fatalf("模式不对：%q", got)
	}

	// **环境前缀**
	t.Setenv(HeartbeatOriginsEnv, "staging:")
	if got := HeartbeatKey("job-1"); got != "staging:queue:job:heartbeat:job-1" {
		t.Fatalf("应加前缀：%q", got)
	}
	if got := HeartbeatPattern(); got != "staging:queue:job:heartbeat:*" {
		t.Fatalf("模式应加前缀：%q", got)
	}
}

// ---------- 阈值 ----------

// **阈值 = 间隔 × 倍数**。
func TestStaleThreshold(t *testing.T) {
	t.Setenv(HeartbeatIntervalEnv, "")
	t.Setenv(HeartbeatStaleMultiplierEnv, "")

	// 默认 30 × 3 = 90
	if got := StaleThreshold(nil, nil); got != 90 {
		t.Fatalf("默认应是 90：%v", got)
	}

	// 显式值
	if got := StaleThreshold(floatPtr(10), floatPtr(2)); got != 20 {
		t.Fatalf("应是 20：%v", got)
	}

	// 只覆盖一个
	if got := StaleThreshold(floatPtr(10), nil); got != 30 {
		t.Fatalf("应是 10×3=30：%v", got)
	}
	if got := StaleThreshold(nil, floatPtr(5)); got != 150 {
		t.Fatalf("应是 30×5=150：%v", got)
	}
}

// **阈值跟着环境走**。
func TestStaleThresholdFromEnv(t *testing.T) {
	t.Setenv(HeartbeatIntervalEnv, "10")
	t.Setenv(HeartbeatStaleMultiplierEnv, "6")

	if got := StaleThreshold(nil, nil); got != 60 {
		t.Fatalf("应是 10×6=60：%v", got)
	}
}

// ---------- 陈旧判定 ----------

// **严格大于**。
func TestHeartbeatInfoIsStale(t *testing.T) {
	t.Setenv(HeartbeatIntervalEnv, "10")
	t.Setenv(HeartbeatStaleMultiplierEnv, "3")

	// 阈值 30
	info := HeartbeatInfo{HeartbeatAt: 1000}

	// 年龄 20 → 不陈旧
	if info.IsStale(1020, nil, nil) {
		t.Fatal("20 秒不该陈旧")
	}
	// 年龄 31 → 陈旧
	if !info.IsStale(1031, nil, nil) {
		t.Fatal("31 秒应陈旧")
	}
	// **恰好 30 → 不陈旧（严格大于）**
	if info.IsStale(1030, nil, nil) {
		t.Fatal("恰好等于阈值不该陈旧")
	}

	// 显式阈值覆盖
	if !info.IsStale(1015, floatPtr(10), floatPtr(1)) {
		t.Fatal("15 秒超过 10 秒阈值应陈旧")
	}
}

func TestHeartbeatInfoAge(t *testing.T) {
	info := HeartbeatInfo{HeartbeatAt: 1000}

	if got := info.Age(1030); got != 30 {
		t.Fatalf("年龄应是 30：%v", got)
	}
	// 未来时间 → 负值
	if got := info.Age(990); got != -10 {
		t.Fatalf("应是 -10：%v", got)
	}
}

// ---------- 解析 ----------

// **缺 heartbeat_at → nil**。
func TestParseHeartbeatMissingTimestamp(t *testing.T) {
	if got := ParseHeartbeat("k", nil); got != nil {
		t.Fatal("空应 nil")
	}
	if got := ParseHeartbeat("k", map[string]any{}); got != nil {
		t.Fatal("空应 nil")
	}
	if got := ParseHeartbeat("k", map[string]any{"job_id": "x"}); got != nil {
		t.Fatal("缺时间戳应 nil")
	}
	if got := ParseHeartbeat("k", map[string]any{"heartbeat_at": "  "}); got != nil {
		t.Fatal("空白时间戳应 nil")
	}
}

func TestParseHeartbeat(t *testing.T) {
	raw := map[string]any{
		"job_id":       "job-1",
		"task_type":    "subagent",
		"heartbeat_at": "1000.500",
		"started_at":   "900.250",
		"beats":        "7",
		"consumer":     "worker-3",
	}

	info := ParseHeartbeat("queue:job:heartbeat:job-1", raw)

	if info == nil {
		t.Fatal("应解析成功")
	}
	if info.JobID != "job-1" {
		t.Fatalf("job_id 不对：%q", info.JobID)
	}
	if info.TaskType != "subagent" {
		t.Fatalf("task_type 不对：%q", info.TaskType)
	}
	if info.HeartbeatAt != 1000.5 {
		t.Fatalf("heartbeat_at 不对：%v", info.HeartbeatAt)
	}
	if info.StartedAt != 900.25 {
		t.Fatalf("started_at 不对：%v", info.StartedAt)
	}
	if info.Beats != 7 {
		t.Fatalf("beats 不对：%d", info.Beats)
	}
	if info.Consumer != "worker-3" {
		t.Fatalf("consumer 不对：%q", info.Consumer)
	}
	if info.Key == "" {
		t.Fatal("应保留键")
	}
}

// **job_id 从键末段兜底**。
func TestParseHeartbeatJobIDFallback(t *testing.T) {
	info := ParseHeartbeat("queue:job:heartbeat:abc123",
		map[string]any{"heartbeat_at": "1000"})

	if info == nil {
		t.Fatal("应解析")
	}
	if info.JobID != "abc123" {
		t.Fatalf("应从键末段取：%q", info.JobID)
	}
}

// **字节值也支持**（Redis 两种都返回）。
func TestParseHeartbeatBytes(t *testing.T) {
	info := ParseHeartbeatBytes("queue:job:heartbeat:j1", map[string][]byte{
		"job_id":       []byte("j1"),
		"heartbeat_at": []byte("1000"),
		"beats":        []byte("3"),
	})

	if info == nil {
		t.Fatal("应解析")
	}
	if info.JobID != "j1" || info.HeartbeatAt != 1000 || info.Beats != 3 {
		t.Fatalf("字节解析不对：%+v", info)
	}

	// 空
	if got := ParseHeartbeatBytes("k", nil); got != nil {
		t.Fatal("空应 nil")
	}
}

// **坏数字字段用默认值，不让记录消失**。
func TestParseHeartbeatBadNumbers(t *testing.T) {
	info := ParseHeartbeat("k", map[string]any{
		"heartbeat_at": "1000",
		"beats":        "not-a-number",
		"started_at":   "",
	})

	if info == nil {
		t.Fatal("应解析")
	}
	if info.Beats != 0 {
		t.Fatalf("坏 beats 应是 0：%d", info.Beats)
	}
	if info.StartedAt != 0 {
		t.Fatalf("空 started_at 应是 0：%v", info.StartedAt)
	}
}

// 数字类型的值也能转。
func TestParseHeartbeatNumericValues(t *testing.T) {
	info := ParseHeartbeat("k", map[string]any{
		"heartbeat_at": 1000.5,
		"beats":        7,
	})

	if info == nil {
		t.Fatal("应解析")
	}
	if info.HeartbeatAt != 1000.5 {
		t.Fatalf("float 值不对：%v", info.HeartbeatAt)
	}
	if info.Beats != 7 {
		t.Fatalf("int 值不对：%d", info.Beats)
	}
}

// ---------- 读取 ----------

// **读取失败返回 nil（"不知道"≠"卡住"）**。
func TestReadHeartbeat(t *testing.T) {
	// 正常
	got := ReadHeartbeat(func(key string) (map[string]any, error) {
		return map[string]any{"heartbeat_at": "1000", "job_id": "j1"}, nil
	}, "j1")
	if got == nil || got.JobID != "j1" {
		t.Fatalf("应读到：%+v", got)
	}

	// **读取失败 → nil**
	got = ReadHeartbeat(func(string) (map[string]any, error) {
		return nil, errors.New("redis down")
	}, "j1")
	if got != nil {
		t.Fatal("读取失败应 nil")
	}

	// 空 job_id
	if got := ReadHeartbeat(func(string) (map[string]any, error) {
		return map[string]any{"heartbeat_at": "1000"}, nil
	}, ""); got != nil {
		t.Fatal("空 id 应 nil")
	}

	// nil reader
	if got := ReadHeartbeat(nil, "j1"); got != nil {
		t.Fatal("nil reader 应 nil")
	}
}

// **单条失败跳过，扫描失败返回已找到的**。
func TestScanHeartbeats(t *testing.T) {
	keys := []string{"k1", "k2", "k3"}

	reader := func(key string) (map[string]any, error) {
		if key == "k2" {
			return nil, errors.New("boom")
		}
		return map[string]any{"heartbeat_at": "1000", "job_id": key}, nil
	}

	found := ScanHeartbeats(reader, func(string, int) []string { return keys }, 100)

	// **跳过了 k2**
	if len(found) != 2 {
		t.Fatalf("应有 2 条：%+v", found)
	}
	if found[0].JobID != "k1" || found[1].JobID != "k3" {
		t.Fatalf("顺序/内容不对：%+v", found)
	}
}

// **达到上限就停**。
func TestScanHeartbeatsLimit(t *testing.T) {
	keys := make([]string, 20)
	for i := range keys {
		keys[i] = "k" + string(rune('a'+i))
	}

	reader := func(key string) (map[string]any, error) {
		return map[string]any{"heartbeat_at": "1000", "job_id": key}, nil
	}

	found := ScanHeartbeats(reader, func(string, int) []string { return keys }, 5)

	if len(found) != 5 {
		t.Fatalf("应截到 5：%d", len(found))
	}
}

// 扫描器为 nil 或返回空。
func TestScanHeartbeatsEmpty(t *testing.T) {
	reader := func(string) (map[string]any, error) { return nil, nil }

	if got := ScanHeartbeats(reader, nil, 100); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
	if got := ScanHeartbeats(reader, func(string, int) []string { return nil }, 0); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// ---------- 陈旧扫描 ----------

func TestScanStaleHeartbeats(t *testing.T) {
	t.Setenv(HeartbeatIntervalEnv, "10")
	t.Setenv(HeartbeatStaleMultiplierEnv, "3")

	// 阈值 30
	keys := map[string]map[string]any{
		"fresh": {"heartbeat_at": "990", "job_id": "fresh", "task_type": "a"},
		"stale": {"heartbeat_at": "900", "job_id": "stale", "task_type": "b"},
	}

	reader := func(key string) (map[string]any, error) {
		name := key[strings.LastIndex(key, ":")+1:]
		if raw, exists := keys[name]; exists {
			return raw, nil
		}
		return nil, errors.New("missing")
	}

	var reported []string
	stale := ScanStaleHeartbeats(reader,
		func(string, int) []string { return []string{"x:fresh", "x:stale"} },
		1000, nil, nil, 100, func(info HeartbeatInfo) {
			reported = append(reported, info.JobID)
		})

	if len(stale) != 1 {
		t.Fatalf("应有 1 条陈旧：%+v", stale)
	}
	if stale[0].JobID != "stale" {
		t.Fatalf("应是 stale：%q", stale[0].JobID)
	}
	// **回调被调用**
	if len(reported) != 1 || reported[0] != "stale" {
		t.Fatalf("回调不对：%v", reported)
	}
}

// ---------- 心跳写入器 ----------

// recordingHeartbeatWriter 记录写入。
type recordingHeartbeatWriter struct {
	writes []map[string]string
	ttls   []int64
	keys   []string
	fail   bool
}

func (w *recordingHeartbeatWriter) Write(key string, fields map[string]string,
	ttl int64) error {
	if w.fail {
		return errors.New("write failed")
	}
	w.writes = append(w.writes, fields)
	w.ttls = append(w.ttls, ttl)
	w.keys = append(w.keys, key)
	return nil
}

func TestJobHeartbeat(t *testing.T) {
	t.Setenv(HeartbeatIntervalEnv, "10")
	t.Setenv(HeartbeatStaleMultiplierEnv, "3")
	t.Setenv(HeartbeatOriginsEnv, "")

	writer := &recordingHeartbeatWriter{}
	clock := func() float64 { return 1000.0 }

	heartbeat := NewJobHeartbeat(HeartbeatOptions{
		JobID:    "job-1",
		Consumer: "worker-1",
		Clock:    clock,
		Writer:   writer.Write,
	})

	if heartbeat.JobID() != "job-1" {
		t.Fatalf("job id 不对：%q", heartbeat.JobID())
	}
	if heartbeat.Key() != "queue:job:heartbeat:job-1" {
		t.Fatalf("键不对：%q", heartbeat.Key())
	}
	// **TTL = max(10×3×4, 60) = 120 秒 → 120000 毫秒**
	if heartbeat.TTLMilliseconds() != 120000 {
		t.Fatalf("TTL 不对：%d", heartbeat.TTLMilliseconds())
	}

	// 附加
	if err := heartbeat.Attach("subagent"); err != nil {
		t.Fatalf("附加失败：%v", err)
	}
	if len(writer.writes) != 1 {
		t.Fatalf("应写一次：%d", len(writer.writes))
	}
	fields := writer.writes[0]
	if fields["job_id"] != "job-1" {
		t.Fatalf("字段不对：%v", fields)
	}
	if fields["task_type"] != "subagent" {
		t.Fatalf("任务类型不对：%v", fields)
	}
	if fields["heartbeat_at"] != "1000.000" {
		t.Fatalf("时间戳格式不对：%q", fields["heartbeat_at"])
	}
	if fields["beat"+"s"] != "1" {
		t.Fatalf("beats 不对：%q", fields["beats"])
	}
	if fields["consumer"] != "worker-1" {
		t.Fatalf("consumer 不对：%v", fields)
	}
	if heartbeat.Beats() != 1 {
		t.Fatalf("计数不对：%d", heartbeat.Beats())
	}

	// 再拍一次
	if err := heartbeat.Beat(); err != nil {
		t.Fatalf("再拍失败：%v", err)
	}
	if writer.writes[1]["beats"] != "2" {
		t.Fatalf("第二拍 beats 应是 2：%q", writer.writes[1]["beats"])
	}
	if heartbeat.Beats() != 2 {
		t.Fatalf("计数不对：%d", heartbeat.Beats())
	}
}

// **TTL 有 60 秒下限**。
func TestJobHeartbeatTTLFloor(t *testing.T) {
	t.Setenv(HeartbeatStaleMultiplierEnv, "1")

	// 间隔 0.02 → 0.02×1×4 = 0.08 < 60 → 夹到 60
	heartbeat := NewJobHeartbeat(HeartbeatOptions{
		JobID:    "j",
		Interval: floatPtr(0.02),
		Clock:    func() float64 { return 0 },
		Writer:   func(string, map[string]string, int64) error { return nil },
	})

	if heartbeat.TTLMilliseconds() != 60000 {
		t.Fatalf("应夹到 60 秒：%d", heartbeat.TTLMilliseconds())
	}
}

// **显式 TTL 覆盖默认**。
func TestJobHeartbeatExplicitTTL(t *testing.T) {
	heartbeat := NewJobHeartbeat(HeartbeatOptions{
		JobID:      "j",
		TTLSeconds: floatPtr(5),
		Clock:      func() float64 { return 0 },
		Writer:     func(string, map[string]string, int64) error { return nil },
	})

	if heartbeat.TTLMilliseconds() != 5000 {
		t.Fatalf("应用显式 TTL：%d", heartbeat.TTLMilliseconds())
	}
}

// **写失败不递增计数**。
func TestJobHeartbeatWriteFailure(t *testing.T) {
	writer := &recordingHeartbeatWriter{fail: true}

	heartbeat := NewJobHeartbeat(HeartbeatOptions{
		JobID:  "j",
		Clock:  func() float64 { return 1000 },
		Writer: writer.Write,
	})

	if err := heartbeat.Attach("t"); err == nil {
		t.Fatal("应报错")
	}
	// **计数不变**
	if heartbeat.Beats() != 0 {
		t.Fatalf("失败不该计数：%d", heartbeat.Beats())
	}
}

// **空 job_id 不写**。
func TestJobHeartbeatEmptyJobID(t *testing.T) {
	writer := &recordingHeartbeatWriter{}

	heartbeat := NewJobHeartbeat(HeartbeatOptions{
		JobID:  "",
		Clock:  func() float64 { return 0 },
		Writer: writer.Write,
	})

	if err := heartbeat.Attach("t"); err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(writer.writes) != 0 {
		t.Fatalf("不该写：%d", len(writer.writes))
	}
	if err := heartbeat.Beat(); err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if len(writer.writes) != 0 {
		t.Fatal("不该写")
	}
}

// **未附加时 detach 返回 false**（避免删别人的键）。
func TestJobHeartbeatDetach(t *testing.T) {
	heartbeat := NewJobHeartbeat(HeartbeatOptions{
		JobID:  "j",
		Clock:  func() float64 { return 0 },
		Writer: func(string, map[string]string, int64) error { return nil },
	})

	// 未附加
	if heartbeat.Detach() {
		t.Fatal("未附加应返回 false")
	}

	// 附加后
	_ = heartbeat.Attach("t")
	if !heartbeat.Detach() {
		t.Fatal("已附加应返回 true")
	}
	// **重复 detach 返回 false**
	if heartbeat.Detach() {
		t.Fatal("重复应返回 false")
	}
}

// 间隔下限 0.01。
func TestJobHeartbeatIntervalFloor(t *testing.T) {
	heartbeat := NewJobHeartbeat(HeartbeatOptions{
		JobID:    "j",
		Interval: floatPtr(0.0001),
		Clock:    func() float64 { return 0 },
		Writer:   func(string, map[string]string, int64) error { return nil },
	})

	if heartbeat.Interval() != HeartbeatLoopMinIntervalSeconds {
		t.Fatalf("应夹到 0.01：%v", heartbeat.Interval())
	}
}

// ---------- 描述 ----------

func TestDescribeHeartbeat(t *testing.T) {
	info := HeartbeatInfo{
		JobID:       "job-1",
		TaskType:    "subagent",
		Consumer:    "w1",
		HeartbeatAt: 1000,
		Beats:       5,
	}

	desc := DescribeHeartbeat(info, 1030)

	if !strings.Contains(desc, "job-1") {
		t.Fatalf("应含任务 id：%q", desc)
	}
	if !strings.Contains(desc, "age=30.0s") {
		t.Fatalf("应含年龄：%q", desc)
	}
	if !strings.Contains(desc, "beats=5") {
		t.Fatalf("应含拍数：%q", desc)
	}

	// **空值给占位**
	desc = DescribeHeartbeat(HeartbeatInfo{JobID: "j", HeartbeatAt: 0}, 10)
	if !strings.Contains(desc, "type=-") {
		t.Fatalf("空类型应占位：%q", desc)
	}
	if !strings.Contains(desc, "consumer=-") {
		t.Fatalf("空消费者应占位：%q", desc)
	}
}

// ---------- 端到端 ----------

// 写入 → 解析 → 陈旧判定的完整链路。
func TestHeartbeatEndToEnd(t *testing.T) {
	t.Setenv(HeartbeatIntervalEnv, "10")
	t.Setenv(HeartbeatStaleMultiplierEnv, "3")
	t.Setenv(HeartbeatOriginsEnv, "")

	var stored map[string]string
	var storedTTL int64

	heartbeat := NewJobHeartbeat(HeartbeatOptions{
		JobID:    "job-e2e",
		Consumer: "worker-e2e",
		Clock:    func() float64 { return 1000.0 },
		Writer: func(key string, fields map[string]string, ttl int64) error {
			stored = fields
			storedTTL = ttl
			return nil
		},
	})

	if err := heartbeat.Attach("batch"); err != nil {
		t.Fatalf("附加失败：%v", err)
	}

	// 1. 写入了完整字段
	if stored["heartbeat_at"] != "1000.000" {
		t.Fatalf("时间戳不对：%q", stored["heartbeat_at"])
	}
	if storedTTL != 120000 {
		t.Fatalf("TTL 不对：%d", storedTTL)
	}

	// 2. 解析回来
	asAny := map[string]any{}
	for key, value := range stored {
		asAny[key] = value
	}
	info := ParseHeartbeat(HeartbeatKey("job-e2e"), asAny)

	if info == nil {
		t.Fatal("应能解析回去")
	}
	if info.JobID != "job-e2e" || info.TaskType != "batch" {
		t.Fatalf("往返不对：%+v", info)
	}

	// 3. 刚写的心跳不陈旧
	if info.IsStale(1000, nil, nil) {
		t.Fatal("刚写的不该陈旧")
	}
	// 4. 超过阈值（30 秒）→ 陈旧
	if !info.IsStale(1031, nil, nil) {
		t.Fatal("31 秒应陈旧")
	}
}

// 多点扫描 + 陈旧的完整链路。
func TestScanStaleEndToEnd(t *testing.T) {
	t.Setenv(HeartbeatIntervalEnv, "10")
	t.Setenv(HeartbeatStaleMultiplierEnv, "3")

	store := map[string]map[string]any{
		"a": {"heartbeat_at": "995", "job_id": "a", "task_type": "x", "beats": "10"},
		"b": {"heartbeat_at": "900", "job_id": "b", "task_type": "y", "beats": "2"},
		"c": {"heartbeat_at": "980", "job_id": "c", "task_type": "x", "beats": "5"},
	}

	reader := func(key string) (map[string]any, error) {
		name := key[strings.LastIndex(key, ":")+1:]
		return store[name], nil
	}

	// 当前 1000，阈值 30：b（100 秒）陈旧，a（5 秒）与 c（20 秒）不陈旧
	stale := ScanStaleHeartbeats(reader,
		func(string, int) []string {
			return []string{"q:a", "q:b", "q:c"}
		},
		1000, nil, nil, 100, nil)

	if len(stale) != 1 {
		t.Fatalf("应只 1 条陈旧：%+v", stale)
	}
	if stale[0].JobID != "b" {
		t.Fatalf("应是 b：%q", stale[0].JobID)
	}
	if stale[0].TaskType != "y" {
		t.Fatalf("任务类型不对：%q", stale[0].TaskType)
	}
}

// 环境变量在整个链路里生效。
func TestHeartbeatEnvDrivenEndToEnd(t *testing.T) {
	// 紧凑配置：间隔 5 秒，倍数 2 → 阈值 10 秒
	t.Setenv(HeartbeatIntervalEnv, "5")
	t.Setenv(HeartbeatStaleMultiplierEnv, "2")

	if got := StaleThreshold(nil, nil); got != 10 {
		t.Fatalf("阈值应是 10：%v", got)
	}

	info := HeartbeatInfo{HeartbeatAt: 1000}

	// 11 秒前的心跳在默认配置（90 秒）下不算陈旧，但在这套配置下算
	if !info.IsStale(1011, nil, nil) {
		t.Fatal("11 秒应陈旧（阈值 10）")
	}
	// 9 秒不陈旧
	if info.IsStale(1009, nil, nil) {
		t.Fatal("9 秒不该陈旧")
	}

	_ = os.Getenv(HeartbeatIntervalEnv)
}
