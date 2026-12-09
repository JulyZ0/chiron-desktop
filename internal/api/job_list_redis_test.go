package api

import (
	"context"
	"errors"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// fakeJobRedis 是作业列表测试用的 Redis 替身。
//
// **仿 `code_store_test.go` 的 `fakeRedis`**：嵌入 nil 接口，只覆盖用到的
// 方法。这样接口以后再加方法也不用改它。
type fakeJobRedis struct {
	db.RedisClient
	// index 是 session → 作业 id 列表（已是倒序，模拟 ZRevRange 的结果）
	index map[string][]string
	// meta 是 job_id → 元信息
	meta map[string]map[string]string
	// results 是 job_id → 结果 JSON
	results map[string]string
	// failIndex 让 ZRevRange 返回错误
	failIndex error
	// failMeta 让 HGetAll 对某些 job_id 返回错误
	failMeta map[string]bool
	// lastRange 记录最后一次 ZRevRange 的区间，用于验证限幅
	lastRange [2]int64
}

func (f *fakeJobRedis) ZRevRange(
	ctx context.Context, key string, start, stop int64,
) *redis.StringSliceCmd {
	cmd := redis.NewStringSliceCmd(ctx, "zrevrange", key, start, stop)
	f.lastRange = [2]int64{start, stop}
	if f.failIndex != nil {
		cmd.SetErr(f.failIndex)
		return cmd
	}
	// **从 key 反推 session**：`job:index:{sid}`
	sessionID := key
	if len(key) > len("job:index:") {
		sessionID = key[len("job:index:"):]
	}
	ids := f.index[sessionID]
	if len(ids) == 0 {
		cmd.SetVal([]string{})
		return cmd
	}
	// **模拟 Redis 的区间语义**
	from := int(start)
	to := int(stop)
	if from < 0 {
		from = 0
	}
	if to >= len(ids) {
		to = len(ids) - 1
	}
	if from > to || from >= len(ids) {
		cmd.SetVal([]string{})
		return cmd
	}
	cmd.SetVal(ids[from : to+1])
	return cmd
}

func (f *fakeJobRedis) HGetAll(ctx context.Context, key string) *redis.MapStringStringCmd {
	cmd := redis.NewMapStringStringCmd(ctx, "hgetall", key)
	jobID := key
	if len(key) > len(tools.JobMetaKeyPrefix) {
		jobID = key[len(tools.JobMetaKeyPrefix):]
	}
	if f.failMeta[jobID] {
		cmd.SetErr(errors.New("meta read failed"))
		return cmd
	}
	cmd.SetVal(f.meta[jobID])
	return cmd
}

func (f *fakeJobRedis) Get(ctx context.Context, key string) *redis.StringCmd {
	cmd := redis.NewStringCmd(ctx, "get", key)
	jobID := key
	if len(key) > len(tools.JobResultKeyPrefix) {
		jobID = key[len(tools.JobResultKeyPrefix):]
	}
	value, exists := f.results[jobID]
	if !exists {
		// **缺失用 redis.Nil**，与真实行为一致
		cmd.SetErr(redis.Nil)
		return cmd
	}
	cmd.SetVal(value)
	return cmd
}

// ---------- 测试 ----------

// **Redis 为 nil 时返回 errRedisUnavailable**。
func TestLoadJobListNilRedis(t *testing.T) {
	_, err := loadJobListFromRedis(context.Background(), nil, "s1", 20)

	if !errors.Is(err, errRedisUnavailable) {
		t.Fatalf("应返回 errRedisUnavailable：%v", err)
	}
}

// **索引读失败时返回错误**（不是空列表）。
func TestLoadJobListIndexError(t *testing.T) {
	fake := &fakeJobRedis{failIndex: errors.New("boom")}

	entries, err := loadJobListFromRedis(context.Background(), fake, "s1", 20)

	if err == nil {
		t.Fatal("应返回错误")
	}
	if entries != nil {
		t.Fatalf("出错时不该有结果：%v", entries)
	}
}

// **空索引返回空列表**（不是 nil，不是错误）。
func TestLoadJobListEmpty(t *testing.T) {
	fake := &fakeJobRedis{index: map[string][]string{}}

	entries, err := loadJobListFromRedis(context.Background(), fake, "s1", 20)

	if err != nil {
		t.Fatalf("不该出错：%v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("应是空列表：%v", entries)
	}
}

// **正常路径：两个作业，字段齐全**。
func TestLoadJobListHappyPath(t *testing.T) {
	fake := &fakeJobRedis{
		index: map[string][]string{"s1": {"job-b", "job-a"}},
		meta: map[string]map[string]string{
			"job-a": {
				"command":    "echo a",
				"status":     "completed",
				"created_at": "2026-01-01T00:00:00Z",
				"updated_at": "2026-01-01T00:00:01Z",
			},
			"job-b": {
				"command":    "echo b",
				"status":     "running",
				"created_at": "2026-01-01T00:00:02Z",
			},
		},
		results: map[string]string{
			"job-a": `{"status":"completed","output":"done","exit_code":0}`,
		},
	}

	entries, err := loadJobListFromRedis(context.Background(), fake, "s1", 20)

	if err != nil {
		t.Fatalf("不该出错：%v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("应有两个：%d", len(entries))
	}
	// **顺序与索引一致（倒序，最新在前）**
	if entries[0].JobID != "job-b" || entries[1].JobID != "job-a" {
		t.Fatalf("顺序不对：%v %v", entries[0].JobID, entries[1].JobID)
	}

	// **job-a 有结果：status / output / exit_code 都从结果取**
	a := entries[1]
	if a.Status != tools.JobStatusCompleted {
		t.Fatalf("status 应来自结果：%q", a.Status)
	}
	if a.Output != "done" {
		t.Fatalf("output 应来自结果：%q", a.Output)
	}
	if a.ExitCode == nil || *a.ExitCode != 0 {
		t.Fatalf("exit_code 应来自结果：%v", a.ExitCode)
	}
	if a.Command != "echo a" {
		t.Fatalf("command 应来自元信息：%q", a.Command)
	}

	// **job-b 没结果：status 回落元信息**
	b := entries[0]
	if b.Status != tools.JobStatusRunning {
		t.Fatalf("status 应回落元信息：%q", b.Status)
	}
	if b.Output != "" {
		t.Fatalf("没有结果时 output 应为空：%q", b.Output)
	}
	// **updated_at 回落 created_at**
	if b.UpdatedAt != "2026-01-01T00:00:02Z" {
		t.Fatalf("updated_at 应回落 created_at：%q", b.UpdatedAt)
	}
}

// **limit 限幅：传 0 用默认 20，传 500 夹到 100**。
func TestLoadJobListLimitClamp(t *testing.T) {
	cases := []struct {
		limit    int
		wantStop int64
	}{
		{0, int64(tools.JobListDefaultLimit - 1)},
		{5, 4},
		{500, int64(tools.JobListMaxLimit - 1)},
		{-3, 0}, // 负数夹到 1，stop = 0
	}
	for _, c := range cases {
		fake := &fakeJobRedis{index: map[string][]string{}}
		_, _ = loadJobListFromRedis(context.Background(), fake, "s1", c.limit)
		if fake.lastRange[1] != c.wantStop {
			t.Errorf("limit=%d 应得 stop=%d，实际 %d", c.limit, c.wantStop, fake.lastRange[1])
		}
		if fake.lastRange[0] != 0 {
			t.Errorf("start 应恒为 0，实际 %d", fake.lastRange[0])
		}
	}
}

// **单条元信息读失败只跳过那一条**，其余照常返回。
func TestLoadJobListSkipsBadMeta(t *testing.T) {
	fake := &fakeJobRedis{
		index: map[string][]string{"s1": {"job-good", "job-bad"}},
		meta: map[string]map[string]string{
			"job-good": {"command": "ok", "status": "completed"},
		},
		failMeta: map[string]bool{"job-bad": true},
	}

	entries, err := loadJobListFromRedis(context.Background(), fake, "s1", 20)

	if err != nil {
		t.Fatalf("不该出错：%v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("坏记录应被跳过，只剩一条：%d", len(entries))
	}
	if entries[0].JobID != "job-good" {
		t.Fatalf("留下的是：%q", entries[0].JobID)
	}
}

// **空 job_id 被跳过**。
func TestLoadJobListSkipsEmptyID(t *testing.T) {
	fake := &fakeJobRedis{
		index: map[string][]string{"s1": {"", "job-a"}},
		meta:  map[string]map[string]string{"job-a": {"status": "running"}},
	}

	entries, _ := loadJobListFromRedis(context.Background(), fake, "s1", 20)

	if len(entries) != 1 {
		t.Fatalf("空 id 应被跳过：%d", len(entries))
	}
}

// **会话 id 为空时走 JobSessionDefault**（对应 Python 的 `session_id or "default"`）。
func TestLoadJobListDefaultSession(t *testing.T) {
	fake := &fakeJobRedis{
		index: map[string][]string{tools.JobSessionDefault: {"job-a"}},
		meta:  map[string]map[string]string{"job-a": {"status": "running"}},
	}

	entries, err := loadJobListFromRedis(context.Background(), fake, "", 20)

	if err != nil {
		t.Fatalf("不该出错：%v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("空会话应走 default 桶：%d", len(entries))
	}
}
