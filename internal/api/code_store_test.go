package api

import (
	"context"
	"testing"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/redis/go-redis/v9"
)

// fakeRedis 只实现 redisCodeStore 用到的六个方法。
//
// **嵌入 `db.RedisClient` 接口**（值为 nil）是 Go 里满足大接口的标准
// 技巧：未覆盖的方法在调用时会 panic，从而暴露「测试依赖了不该依赖的
// 方法」。`db.RedisClient` 有 27 个方法，逐个实现会让测试文件比被测代码
// 长十倍。
type fakeRedis struct {
	db.RedisClient
	values map[string]string
	ttls   map[string]time.Duration
	expire int
}

func newFakeRedis() *fakeRedis {
	return &fakeRedis{
		values: map[string]string{},
		ttls:   map[string]time.Duration{},
	}
}

func (f *fakeRedis) Set(_ context.Context, key string, value any,
	expiration time.Duration) *redis.StatusCmd {

	text, ok := value.(string)
	if !ok {
		return redis.NewStatusResult("", errFake("value not a string"))
	}
	f.values[key] = text
	if expiration > 0 {
		f.ttls[key] = expiration
	}
	return redis.NewStatusResult("OK", nil)
}

func (f *fakeRedis) Get(_ context.Context, key string) *redis.StringCmd {
	value, exists := f.values[key]
	if !exists {
		return redis.NewStringResult("", redis.Nil)
	}
	return redis.NewStringResult(value, nil)
}

func (f *fakeRedis) Del(_ context.Context, keys ...string) *redis.IntCmd {
	removed := int64(0)
	for _, key := range keys {
		if _, exists := f.values[key]; exists {
			delete(f.values, key)
			removed++
		}
	}
	return redis.NewIntResult(removed, nil)
}

func (f *fakeRedis) Incr(_ context.Context, key string) *redis.IntCmd {
	current := int64(0)
	if text, exists := f.values[key]; exists {
		// **简化**：只处理非负整数
		for _, digit := range text {
			current = current*10 + int64(digit-'0')
		}
	}
	current++
	f.values[key] = itoaForTest(current)
	return redis.NewIntResult(current, nil)
}

func (f *fakeRedis) Expire(_ context.Context, key string,
	expiration time.Duration) *redis.BoolCmd {

	f.expire++
	f.ttls[key] = expiration
	return redis.NewBoolResult(true, nil)
}

func (f *fakeRedis) Exists(_ context.Context, keys ...string) *redis.IntCmd {
	found := int64(0)
	for _, key := range keys {
		if _, exists := f.values[key]; exists {
			found++
		}
	}
	return redis.NewIntResult(found, nil)
}

// errFake 是一个简单的错误类型。
type errFake string

func (e errFake) Error() string { return string(e) }

// itoaForTest 十进制转换。
func itoaForTest(value int64) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 20)
	for value > 0 {
		digits = append(digits, byte('0'+value%10))
		value /= 10
	}
	for left, right := 0, len(digits)-1; left < right; left, right = left+1, right-1 {
		digits[left], digits[right] = digits[right], digits[left]
	}
	return string(digits)
}

// ---------- 构造 ----------

// **前缀都经过 db.RedisKey**。
func TestNewRedisCodeStore(t *testing.T) {
	store := newRedisCodeStore(newFakeRedis(), "login:")

	if store.codePrefix != db.RedisKey("login:code:") {
		t.Fatalf("code 前缀不对：%q", store.codePrefix)
	}
	if store.triesPrefix != db.RedisKey("login:tries:") {
		t.Fatalf("tries 前缀不对：%q", store.triesPrefix)
	}
	if store.coolPrefix != db.RedisKey("login:cool:") {
		t.Fatalf("cool 前缀不对：%q", store.coolPrefix)
	}
	if store.dailyPrefix != db.RedisKey("login:day:") {
		t.Fatalf("daily 前缀不对：%q", store.dailyPrefix)
	}
}

// ---------- 验证码存取 ----------

// **Set / Get 往返**。
func TestCodeStoreSetGet(t *testing.T) {
	store := newRedisCodeStore(newFakeRedis(), "ns:")
	ctx := context.Background()

	if err := store.SetCode(ctx, "user-1", "123456", 5*time.Minute); err != nil {
		t.Fatalf("写入失败：%v", err)
	}

	code, err := store.GetCode(ctx, "user-1")
	if err != nil {
		t.Fatalf("读取失败：%v", err)
	}
	if code != "123456" {
		t.Fatalf("码不对：%q", code)
	}
}

// **GetCode 把任何 Redis 错误吞成空串**。
//
// 这是一个**值得锁住的行为特征**：源码里
//
//	v, err := s.rdb.Get(...).Result()
//	if err != nil {
//	    return "", nil        // ← 错误变成「没有码」
//	}
//
// 所以一个 Redis 故障会表现为「验证码不存在」而不是「服务不可用」。
// 调用方看到空串会走「码错误」分支，用户得到的是「验证码错了」而不是
// 「系统故障，请稍后重试」。
//
// **这是源实现的行为，保留并锁住**：改成返回错误会让上游的错误处理
// 分支变化，那不是我该顺手改的。
func TestCodeStoreGetSwallowsError(t *testing.T) {
	fake := newFakeRedis()
	store := newRedisCodeStore(fake, "ns:")
	ctx := context.Background()

	// **不存在的键**
	code, err := store.GetCode(ctx, "missing")

	if err != nil {
		t.Fatalf("不该返回错误：%v", err)
	}
	if code != "" {
		t.Fatalf("应是空串：%q", code)
	}
}

// **Del 清除**。
func TestCodeStoreDel(t *testing.T) {
	store := newRedisCodeStore(newFakeRedis(), "ns:")
	ctx := context.Background()

	_ = store.SetCode(ctx, "u", "111111", time.Minute)
	if err := store.DelCode(ctx, "u"); err != nil {
		t.Fatalf("删除失败：%v", err)
	}

	code, _ := store.GetCode(ctx, "u")
	if code != "" {
		t.Fatalf("应已删除：%q", code)
	}
}

// ---------- 尝试次数 ----------

// **首次递增设 TTL**。
func TestCodeStoreIncrTriesFirstSetsTTL(t *testing.T) {
	fake := newFakeRedis()
	store := newRedisCodeStore(fake, "ns:")
	ctx := context.Background()

	count, err := store.IncrTries(ctx, "u")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if count != 1 {
		t.Fatalf("首次应是 1：%d", count)
	}
	// **TTL 被设置**
	if fake.expire != 1 {
		t.Fatalf("首次应设 TTL：expire=%d", fake.expire)
	}
	if fake.ttls[store.triesPrefix+"u"] != codeTriesTTL {
		t.Fatalf("TTL 应是 %v：%v", codeTriesTTL, fake.ttls[store.triesPrefix+"u"])
	}
}

// **后续递增不重设 TTL**。
func TestCodeStoreIncrTriesLaterKeepsTTL(t *testing.T) {
	fake := newFakeRedis()
	store := newRedisCodeStore(fake, "ns:")
	ctx := context.Background()

	_, _ = store.IncrTries(ctx, "u") // 第一次设 TTL
	before := fake.expire

	count, _ := store.IncrTries(ctx, "u")

	if count != 2 {
		t.Fatalf("第二次应是 2：%d", count)
	}
	// **没有再次 Expire**
	if fake.expire != before {
		t.Fatalf("不该重设 TTL：%d -> %d", before, fake.expire)
	}
}

// **ResetTries 清零**。
func TestCodeStoreResetTries(t *testing.T) {
	fake := newFakeRedis()
	store := newRedisCodeStore(fake, "ns:")
	ctx := context.Background()

	_, _ = store.IncrTries(ctx, "u")
	_, _ = store.IncrTries(ctx, "u")

	if err := store.ResetTries(ctx, "u"); err != nil {
		t.Fatalf("重置失败：%v", err)
	}

	count, _ := store.IncrTries(ctx, "u")
	if count != 1 {
		t.Fatalf("重置后应从 1 开始：%d", count)
	}
}

// ---------- 冷却 ----------

// **MarkCooldown / InCooldown**。
func TestCodeStoreCooldown(t *testing.T) {
	store := newRedisCodeStore(newFakeRedis(), "ns:")
	ctx := context.Background()

	// **初始不在冷却**
	in, err := store.InCooldown(ctx, "u")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if in {
		t.Fatal("初始不该在冷却")
	}

	// **标记后进入冷却**
	if err := store.MarkCooldown(ctx, "u", time.Minute); err != nil {
		t.Fatalf("标记失败：%v", err)
	}
	in, _ = store.InCooldown(ctx, "u")
	if !in {
		t.Fatal("应已进入冷却")
	}
}

// ---------- 每日配额 ----------

// **首次递增设 24 小时窗口**。
func TestCodeStoreIncrDailyFirstSetsWindow(t *testing.T) {
	fake := newFakeRedis()
	store := newRedisCodeStore(fake, "ns:")
	ctx := context.Background()

	count, err := store.IncrDaily(ctx, "u")
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if count != 1 {
		t.Fatalf("首次应是 1：%d", count)
	}
	if fake.ttls[store.dailyPrefix+"u"] != codeDailyWindow {
		t.Fatalf("窗口应是 %v：%v", codeDailyWindow, fake.ttls[store.dailyPrefix+"u"])
	}
}

// **每日配额累加**。
func TestCodeStoreIncrDailyAccumulates(t *testing.T) {
	store := newRedisCodeStore(newFakeRedis(), "ns:")
	ctx := context.Background()

	for expected := 1; expected <= 5; expected++ {
		count, _ := store.IncrDaily(ctx, "u")
		if count != expected {
			t.Fatalf("第 %d 次应是 %d：%d", expected, expected, count)
		}
	}
}

// ---------- 不可用 ----------

// **rdb 为 nil 时全部返回错误**。
//
// 这是每个方法的统一前置检查：没有 Redis 就不能假装成功。
func TestCodeStoreNilRedis(t *testing.T) {
	store := redisCodeStore{}
	ctx := context.Background()

	if err := store.SetCode(ctx, "u", "123", time.Minute); err == nil {
		t.Error("SetCode 应报错")
	}
	if _, err := store.GetCode(ctx, "u"); err == nil {
		t.Error("GetCode 应报错")
	}
	if err := store.DelCode(ctx, "u"); err == nil {
		t.Error("DelCode 应报错")
	}
	if _, err := store.IncrTries(ctx, "u"); err == nil {
		t.Error("IncrTries 应报错")
	}
	if err := store.ResetTries(ctx, "u"); err == nil {
		t.Error("ResetTries 应报错")
	}
	if err := store.MarkCooldown(ctx, "u", time.Minute); err == nil {
		t.Error("MarkCooldown 应报错")
	}
	if _, err := store.InCooldown(ctx, "u"); err == nil {
		t.Error("InCooldown 应报错")
	}
	if _, err := store.IncrDaily(ctx, "u"); err == nil {
		t.Error("IncrDaily 应报错")
	}
}

// ---------- 端到端 ----------

// 一次完整的登录验证码流程。
func TestCodeStoreLoginFlowEndToEnd(t *testing.T) {
	fake := newFakeRedis()
	store := newRedisCodeStore(fake, "login:")
	ctx := context.Background()
	const user = "13800000000"

	// 1. **发码**
	if err := store.SetCode(ctx, user, "654321", 5*time.Minute); err != nil {
		t.Fatalf("发码失败：%v", err)
	}
	// 2. **每日配额 +1**
	daily, _ := store.IncrDaily(ctx, user)
	if daily != 1 {
		t.Fatalf("配额不对：%d", daily)
	}

	// 3. **校验成功一次**
	code, _ := store.GetCode(ctx, user)
	if code != "654321" {
		t.Fatalf("码不对：%q", code)
	}

	// 4. **输错三次**
	for attempt := 1; attempt <= 3; attempt++ {
		tries, _ := store.IncrTries(ctx, user)
		if tries != attempt {
			t.Fatalf("第 %d 次尝试计数不对：%d", attempt, tries)
		}
	}

	// 5. **进入冷却**
	_ = store.MarkCooldown(ctx, user, 10*time.Minute)
	in, _ := store.InCooldown(ctx, user)
	if !in {
		t.Fatal("应进入冷却")
	}

	// 6. **成功后清理**
	_ = store.DelCode(ctx, user)
	_ = store.ResetTries(ctx, user)
	code, _ = store.GetCode(ctx, user)
	if code != "" {
		t.Fatalf("应已清理：%q", code)
	}
	tries, _ := store.IncrTries(ctx, user)
	if tries != 1 {
		t.Fatalf("计数应已重置：%d", tries)
	}
}
