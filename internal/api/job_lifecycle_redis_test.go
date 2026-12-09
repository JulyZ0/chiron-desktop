package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/JulyZ0/chiron-desktop/internal/tools"
)

// lifecycleRedis 是 Get / Kill 测试用的 Redis 替身。
//
// 与 `fakeJobRedis` 分开是因为要模拟的东西不同：那个关心「列表的区间语义」，
// 这个关心「存在性 + kill 标志的写入」。
type lifecycleRedis struct {
	db.RedisClient
	meta    map[string]map[string]string
	results map[string]string
	// existsErr 让 Exists 返回错误（测「查不通存在性」路径）
	existsErr error
	// setErr 让 Set 返回错误（测「写标志失败」路径）
	setErr error
	// written 记录最后一次 Set 的键与 TTL
	written    string
	writtenTTL time.Duration
}

// db.RedisClient 只是一个命名占位——真实实现里这里应该是
// `db.RedisClient`。用类型别名让它可嵌入。

func (f *lifecycleRedis) Get(ctx context.Context, key string) *redis.StringCmd {
	cmd := redis.NewStringCmd(ctx, "get", key)
	jobID := key
	if len(key) > len(tools.JobResultKeyPrefix) {
		jobID = key[len(tools.JobResultKeyPrefix):]
	}
	value, exists := f.results[jobID]
	if !exists {
		cmd.SetErr(redis.Nil)
		return cmd
	}
	cmd.SetVal(value)
	return cmd
}

func (f *lifecycleRedis) HGetAll(ctx context.Context, key string) *redis.MapStringStringCmd {
	cmd := redis.NewMapStringStringCmd(ctx, "hgetall", key)
	jobID := key
	if len(key) > len(tools.JobMetaKeyPrefix) {
		jobID = key[len(tools.JobMetaKeyPrefix):]
	}
	cmd.SetVal(f.meta[jobID])
	return cmd
}

func (f *lifecycleRedis) Exists(ctx context.Context, keys ...string) *redis.IntCmd {
	cmd := redis.NewIntCmd(ctx, "exists")
	if f.existsErr != nil {
		cmd.SetErr(f.existsErr)
		return cmd
	}
	count := 0
	for _, key := range keys {
		if len(key) > len(tools.JobMetaKeyPrefix) && key[:len(tools.JobMetaKeyPrefix)] == tools.JobMetaKeyPrefix {
			if _, ok := f.meta[key[len(tools.JobMetaKeyPrefix):]]; ok {
				count++
			}
			continue
		}
		if len(key) > len(tools.JobResultKeyPrefix) && key[:len(tools.JobResultKeyPrefix)] == tools.JobResultKeyPrefix {
			if _, ok := f.results[key[len(tools.JobResultKeyPrefix):]]; ok {
				count++
			}
		}
	}
	cmd.SetVal(int64(count))
	return cmd
}

func (f *lifecycleRedis) Set(
	ctx context.Context, key string, value interface{}, expiration time.Duration,
) *redis.StatusCmd {
	cmd := redis.NewStatusCmd(ctx, "set", key, value)
	if f.setErr != nil {
		cmd.SetErr(f.setErr)
		return cmd
	}
	f.written = key
	f.writtenTTL = expiration
	cmd.SetVal("OK")
	return cmd
}

// ---------- loadJobOutput ----------

// **有结果记录：status / output / exit_code 都从结果取**。
func TestLoadJobOutputFromResult(t *testing.T) {
	fake := &lifecycleRedis{
		results: map[string]string{
			"j1": `{"status":"completed","output":"hello","exit_code":0}`,
		},
	}

	view := loadJobOutput(context.Background(), fake, "j1")

	if view.Error != "" {
		t.Fatalf("不该出错：%q", view.Error)
	}
	if view.Status != "completed" || view.Output != "hello" {
		t.Fatalf("字段不对：%+v", view)
	}
	if view.JobID != "j1" {
		t.Fatalf("job_id 不对：%q", view.JobID)
	}
}

// **结果缺 status 时默认 completed**（能读到结果就说明结束了）。
func TestLoadJobOutputResultDefaults(t *testing.T) {
	fake := &lifecycleRedis{results: map[string]string{"j1": `{"output":"x"}`}}

	view := loadJobOutput(context.Background(), fake, "j1")

	if view.Status != "completed" {
		t.Fatalf("status 应默认 completed：%q", view.Status)
	}
}

// **没有结果但元信息说 running**。
func TestLoadJobOutputRunning(t *testing.T) {
	fake := &lifecycleRedis{meta: map[string]map[string]string{"j1": {"status": "running"}}}

	view := loadJobOutput(context.Background(), fake, "j1")

	if view.Status != tools.JobStatusRunning {
		t.Fatalf("应是 running：%q", view.Status)
	}
}

// **既没结果也没元信息 → 未知作业**。
func TestLoadJobOutputUnknown(t *testing.T) {
	fake := &lifecycleRedis{}

	view := loadJobOutput(context.Background(), fake, "j1")

	if view.Error == "" {
		t.Fatal("应报未知作业")
	}
}

// **nil Redis 报 redis unavailable**。
func TestLoadJobOutputNilRedis(t *testing.T) {
	view := loadJobOutput(context.Background(), nil, "j1")

	if view.Error == "" {
		t.Fatal("应报错")
	}
}

// ---------- requestJobKill ----------

// **正常路径：写 kill 标志，带 TTL**。
func TestRequestJobKillHappyPath(t *testing.T) {
	fake := &lifecycleRedis{meta: map[string]map[string]string{"j1": {"status": "running"}}}

	outcome := requestJobKill(context.Background(), fake, "j1")

	if outcome.Error != "" {
		t.Fatalf("不该出错：%q", outcome.Error)
	}
	if outcome.Status != tools.JobStatusCancelled {
		t.Fatalf("应是 cancelled：%q", outcome.Status)
	}
	// **写的是 kill 键**
	if fake.written != tools.JobKillKey("j1") {
		t.Fatalf("写的键不对：%q", fake.written)
	}
	// **TTL 对应 JobKillTTL 秒**
	if fake.writtenTTL != time.Duration(tools.JobKillTTL)*time.Second {
		t.Fatalf("TTL 不对：%v", fake.writtenTTL)
	}
}

// **元信息不存在 → unknown job，且不写标志**。
func TestRequestJobKillUnknown(t *testing.T) {
	fake := &lifecycleRedis{}

	outcome := requestJobKill(context.Background(), fake, "j1")

	if outcome.Error == "" || outcome.Error[:11] != "unknown job" {
		t.Fatalf("应报未知作业：%q", outcome.Error)
	}
	if fake.written != "" {
		t.Fatalf("不该写标志：%q", fake.written)
	}
}

// **结果已存在 → already finished，且不写标志**。
func TestRequestJobKillAlreadyFinished(t *testing.T) {
	fake := &lifecycleRedis{
		meta:    map[string]map[string]string{"j1": {"status": "running"}},
		results: map[string]string{"j1": `{"status":"completed"}`},
	}

	outcome := requestJobKill(context.Background(), fake, "j1")

	if outcome.Error == "" {
		t.Fatal("应报已完成")
	}
	if fake.written != "" {
		t.Fatalf("不该写标志：%q", fake.written)
	}
}

// **元信息是终态 → already finished**。
func TestRequestJobKillTerminalStatus(t *testing.T) {
	for _, status := range []string{"completed", "failed", "cancelled", "blocked", "discarded"} {
		fake := &lifecycleRedis{meta: map[string]map[string]string{"j1": {"status": status}}}

		outcome := requestJobKill(context.Background(), fake, "j1")

		if outcome.Error == "" {
			t.Errorf("状态 %q 应报已完成", status)
		}
		if fake.written != "" {
			t.Errorf("状态 %q 不该写标志", status)
		}
	}
}

// **存在性查询失败 → kill failed（不是 unknown job）**。
//
// 这是最容易被写错的一条：把异常归到「未知」会让用户以为作业不存在，
// 而它可能还在跑。
func TestRequestJobKillProbeFailed(t *testing.T) {
	fake := &lifecycleRedis{existsErr: errors.New("redis down")}

	outcome := requestJobKill(context.Background(), fake, "j1")

	if outcome.Error == "" {
		t.Fatal("应报错")
	}
	// **不能是 unknown job**
	if len(outcome.Error) >= 11 && outcome.Error[:11] == "unknown job" {
		t.Fatalf("查询失败不该报未知作业：%q", outcome.Error)
	}
	if len(outcome.Error) < 4 || outcome.Error[:4] != "kill" {
		t.Fatalf("应报 kill failed：%q", outcome.Error)
	}
}

// **写标志失败 → 不假装成功**。
func TestRequestJobKillSetFailed(t *testing.T) {
	fake := &lifecycleRedis{
		meta:   map[string]map[string]string{"j1": {"status": "running"}},
		setErr: errors.New("write failed"),
	}

	outcome := requestJobKill(context.Background(), fake, "j1")

	if outcome.Error == "" {
		t.Fatal("写失败应报错")
	}
	if outcome.Status == tools.JobStatusCancelled {
		t.Fatal("写失败不该报 cancelled")
	}
}

// **nil Redis 报 kill failed**。
func TestRequestJobKillNilRedis(t *testing.T) {
	outcome := requestJobKill(context.Background(), nil, "j1")

	if outcome.Error == "" {
		t.Fatal("应报错")
	}
}

// ---------- loadJobSessionID ----------

// **归属非空时返回它**。
func TestLoadJobSessionID(t *testing.T) {
	fake := &lifecycleRedis{meta: map[string]map[string]string{"j1": {"session_id": "s-abc"}}}

	if got := loadJobSessionID(context.Background(), fake, "j1"); got != "s-abc" {
		t.Fatalf("归属不对：%q", got)
	}
}

// **没有归属时返回空串**（不是 "default"）。
func TestLoadJobSessionIDEmpty(t *testing.T) {
	fake := &lifecycleRedis{meta: map[string]map[string]string{"j1": {}}}

	if got := loadJobSessionID(context.Background(), fake, "j1"); got != "" {
		t.Fatalf("应是空串：%q", got)
	}
}

// **nil Redis 返回空串**。
func TestLoadJobSessionIDNilRedis(t *testing.T) {
	if got := loadJobSessionID(context.Background(), nil, "j1"); got != "" {
		t.Fatalf("应是空串：%q", got)
	}
}
