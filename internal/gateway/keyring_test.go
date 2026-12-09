package gateway

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// fixedClock 是可控时钟。
type fixedClock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock() *fixedClock {
	return &fixedClock{now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
}

func (c *fixedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fixedClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func TestKeyRingConstants(t *testing.T) {
	// 与 key_ring.py:15-18 一致
	if FailWindow != 60*time.Second {
		t.Fatalf("FailWindow 应为 60s，实际 %v", FailWindow)
	}
	if FailThreshold != 5 {
		t.Fatalf("FailThreshold 应为 5，实际 %d", FailThreshold)
	}
	if CooldownSoft != 30*time.Second {
		t.Fatalf("CooldownSoft 应为 30s，实际 %v", CooldownSoft)
	}
	if CooldownHard != 60*time.Second {
		t.Fatalf("CooldownHard 应为 60s，实际 %v", CooldownHard)
	}
}

func TestSources(t *testing.T) {
	if got := Sources("openai"); len(got) != 1 || got[0] != "openai" {
		t.Fatalf("普通 provider 应只有自身：%v", got)
	}
	got := Sources("opencode-go-anthropic")
	if len(got) != 2 {
		t.Fatalf("anthropic 变体应查两个源：%v", got)
	}
	if got[0] != "opencode-go-anthropic" || got[1] != "opencode-go" {
		t.Fatalf("源顺序不对：%v", got)
	}
}

func TestKeyID(t *testing.T) {
	id := KeyID("openai", "sk-test")
	if len(id) != 12 {
		t.Fatalf("应为 12 字符，实际 %d", len(id))
	}
	if id != KeyID("openai", "sk-test") {
		t.Fatal("同输入应同 ID")
	}
	if id == KeyID("openai", "sk-other") {
		t.Fatal("不同 key 应不同 ID")
	}
	if id == KeyID("anthropic", "sk-test") {
		t.Fatal("不同 provider 应不同 ID")
	}
}

func TestSanitizeReason(t *testing.T) {
	ring := NewKeyRing(nil, nil, "", nil)

	// 合并空白
	if got := ring.sanitizeReason("a\n\n  b\tc"); got != "a b c" {
		t.Fatalf("空白未合并：%q", got)
	}
	// URL 打码
	got := ring.sanitizeReason("failed to call https://api.example.com/v1?key=secret123")
	if strings.Contains(got, "secret123") {
		t.Fatalf("URL 里的密钥泄漏了：%q", got)
	}
	if !strings.Contains(got, "[url]") {
		t.Fatalf("URL 应被打码：%q", got)
	}
	// 长度截断（按字符数而不是字节数：省略号是 3 字节）
	long := strings.Repeat("x", 400)
	if got := ring.sanitizeReason(long); len([]rune(got)) > LastErrorMaxChars {
		t.Fatalf("应截断到 %d 字符，实际 %d", LastErrorMaxChars, len([]rune(got)))
	}
	// 多字节字符不该被砍成半个
	chinese := strings.Repeat("中", 400)
	chineseTrimmed := ring.sanitizeReason(chinese)
	if !utf8.ValidString(chineseTrimmed) {
		t.Fatal("截断后产生了非法 UTF-8")
	}
}

func TestLastErrorLifecycle(t *testing.T) {
	clock := newClock()
	ring := NewKeyRing(nil, nil, "", nil)
	ring.Now = clock.Now

	if got := ring.LastErrorOf("openai"); got != "" {
		t.Fatalf("初始应为空，实际 %q", got)
	}

	ring.NoteLastError("openai", errors.New("connection refused"))
	if got := ring.LastErrorOf("openai"); !strings.Contains(got, "connection refused") {
		t.Fatalf("应记住错误，实际 %q", got)
	}
	// 其他 provider 不受影响
	if got := ring.LastErrorOf("anthropic"); got != "" {
		t.Fatalf("其他 provider 应为空，实际 %q", got)
	}

	// TTL 过期
	clock.Advance(LastErrorTTL + time.Second)
	if got := ring.LastErrorOf("openai"); got != "" {
		t.Fatalf("过期后应为空，实际 %q", got)
	}
}

func TestClearLastError(t *testing.T) {
	ring := NewKeyRing(nil, nil, "", nil)
	ring.NoteLastError("a", errors.New("x"))
	ring.NoteLastError("b", errors.New("y"))

	ring.ClearLastError("a")
	if ring.LastErrorOf("a") != "" {
		t.Fatal("a 应被清除")
	}
	if ring.LastErrorOf("b") == "" {
		t.Fatal("b 不该被清除")
	}

	ring.ClearLastError("")
	if ring.LastErrorOf("b") != "" {
		t.Fatal("空参数应清空全部")
	}
}

func TestNoUsableKeyError(t *testing.T) {
	err := &NoUsableKeyError{
		Provider:      "openai",
		Configured:    5,
		Blocked:       1,
		Cooling:       3,
		RetryAfterSec: 42.4,
		LastError:     "rate limited",
	}
	message := err.Error()

	for _, want := range []string{"openai", "configured=5", "blocked=1", "cooling=3", "retry_after_seconds=42"} {
		if !strings.Contains(message, want) {
			t.Errorf("错误信息缺 %q：%s", want, message)
		}
	}
	if !strings.Contains(message, "last_error=rate limited") {
		t.Errorf("应含 last_error：%s", message)
	}
}

func TestIsNoUsableKey(t *testing.T) {
	var err error = &NoUsableKeyError{Provider: "x"}
	if !IsNoUsableKey(err) {
		t.Fatal("应识别为 NoUsableKeyError")
	}
	if IsNoUsableKey(errors.New("other")) {
		t.Fatal("普通错误不该被识别")
	}
}

// ---------- 环境变量模式的选 key ----------

func TestGetKeyFromEnvSingle(t *testing.T) {
	ring := NewKeyRing(nil, map[string][]string{
		"openai": {"sk-only"},
	}, "", nil)

	got, err := ring.GetKey("openai")
	if err != nil {
		t.Fatalf("不应报错：%v", err)
	}
	if got == nil || got.Key != "sk-only" {
		t.Fatalf("应选到唯一的 key，实际 %+v", got)
	}
	if got.ID != KeyID("openai", "sk-only") {
		t.Fatalf("ID 不对：%q", got.ID)
	}
}

func TestGetKeyNoKeys(t *testing.T) {
	ring := NewKeyRing(nil, map[string][]string{}, "", nil)
	got, err := ring.GetKey("openai")
	if err != nil {
		t.Fatalf("不应报错：%v", err)
	}
	if got != nil {
		t.Fatalf("没有 key 时应返回 nil，实际 %+v", got)
	}
}

// smooth WRR 必须真的轮转：连续调用应该覆盖所有 key，而不是永远选同一把。
func TestGetKeyRoundRobins(t *testing.T) {
	ring := NewKeyRing(nil, map[string][]string{
		"openai": {"k1", "k2", "k3"},
	}, "", nil)

	seen := map[string]int{}
	for i := 0; i < 30; i++ {
		got, err := ring.GetKey("openai")
		if err != nil || got == nil {
			t.Fatalf("第 %d 次选取失败：%v", i, err)
		}
		seen[got.Key]++
	}
	if len(seen) != 3 {
		t.Fatalf("30 次应覆盖 3 把 key，实际只用了 %d 把", len(seen))
	}
	// 等权情况下每把应接近 10 次
	for key, count := range seen {
		if count < 8 || count > 12 {
			t.Errorf("key %q 被选 %d 次，等权下应接近 10", key, count)
		}
	}
}

// anthropic 变体要能拿到基础 provider 的 key。
func TestGetKeyAnthropicVariantFallsBack(t *testing.T) {
	ring := NewKeyRing(nil, map[string][]string{
		"opencode-go": {"shared-key"},
	}, "", nil)

	got, err := ring.GetKey("opencode-go-anthropic")
	if err != nil || got == nil {
		t.Fatalf("应回退到基础 provider：err=%v got=%+v", err, got)
	}
	if got.Key != "shared-key" {
		t.Fatalf("key 不对：%q", got.Key)
	}
}

func TestReportFailureCoolsKey(t *testing.T) {
	clock := newClock()
	ring := NewKeyRing(nil, map[string][]string{
		"openai": {"k1"},
	}, "", nil)
	ring.Now = clock.Now

	ring.ReportFailure("openai", "k1")

	keys := ring.ActiveKeys("openai")
	if len(keys) != 0 {
		t.Fatalf("失败后应进入冷却，实际还有 %d 把可用", len(keys))
	}

	// 过了软冷却期应恢复
	clock.Advance(CooldownSoft + time.Second)
	if keys := ring.ActiveKeys("openai"); len(keys) != 1 {
		t.Fatalf("冷却期过后应恢复，实际 %d 把", len(keys))
	}
}

func TestReportFailureUnknownKeyIsHarmless(t *testing.T) {
	ring := NewKeyRing(nil, map[string][]string{
		"openai": {"k1"},
	}, "", nil)

	// 报一个不存在的 key 不该影响其他 key
	ring.ReportFailure("openai", "nonexistent")
	if keys := ring.ActiveKeys("openai"); len(keys) != 1 {
		t.Fatalf("无关 key 的失败不该影响池子，实际 %d 把", len(keys))
	}
}

func TestActiveKeysSkipsEmpty(t *testing.T) {
	ring := NewKeyRing(nil, map[string][]string{
		"openai": {"", "k1", ""},
	}, "", nil)
	if keys := ring.ActiveKeys("openai"); len(keys) != 1 {
		t.Fatalf("空 key 应被跳过，实际 %d 把", len(keys))
	}
}

func TestDiagnoseEnvOnly(t *testing.T) {
	clock := newClock()
	ring := NewKeyRing(nil, map[string][]string{
		"openai": {"k1", "k2"},
	}, "", nil)
	ring.Now = clock.Now

	diag := ring.Diagnose("openai")
	if diag["configured"].(int) != 2 {
		t.Fatalf("configured 应为 2，实际 %v", diag["configured"])
	}
	if diag["blocked"].(int) != 0 {
		t.Fatalf("blocked 应为 0，实际 %v", diag["blocked"])
	}

	ring.ReportFailure("openai", "k1")
	diag = ring.Diagnose("openai")
	if diag["cooling"].(int) != 1 {
		t.Fatalf("cooling 应为 1，实际 %v", diag["cooling"])
	}
	if diag["retry_after"].(float64) <= 0 {
		t.Fatalf("retry_after 应大于 0，实际 %v", diag["retry_after"])
	}
}

func TestNoUsableKeyFor(t *testing.T) {
	ring := NewKeyRing(nil, map[string][]string{"openai": {"k1"}}, "", nil)
	ring.NoteLastError("openai", errors.New("boom"))
	ring.ReportFailure("openai", "k1")

	err := ring.NoUsableKeyFor("openai")
	if err.Configured != 1 || err.Cooling != 1 {
		t.Fatalf("诊断数字不对：%+v", err)
	}
	if !strings.Contains(err.LastError, "boom") {
		t.Fatalf("应带上最近错误：%q", err.LastError)
	}
}

// ---------- 密文 key ----------

func TestDecodeKeyPlaintext(t *testing.T) {
	ring := NewKeyRing(nil, nil, "secret", nil)
	if got := ring.decodeKey("sk-plain", "openai"); got != "sk-plain" {
		t.Fatalf("明文应原样返回：%q", got)
	}
	if got := ring.decodeKey("", "openai"); got != "" {
		t.Fatalf("空值应返回空：%q", got)
	}
}

func TestDecodeKeyCiphertext(t *testing.T) {
	const secret = "test-app-secret-at-least-32-chars-long"
	ring := NewKeyRing(nil, nil, secret, nil)

	ciphertext, err := EncryptSecret("sk-encrypted", secret)
	if err != nil {
		t.Fatalf("加密失败：%v", err)
	}
	if got := ring.decodeKey(ciphertext, "openai"); got != "sk-encrypted" {
		t.Fatalf("解密结果不对：%q", got)
	}
}

// 一条解不开的 key 只跳过自己，不让整个池子失效。
func TestDecodeKeyBadCiphertextSkipped(t *testing.T) {
	ring := NewKeyRing(nil, nil, "wrong-secret", nil)
	ciphertext, _ := EncryptSecret("sk-x", "correct-secret")

	if got := ring.decodeKey(ciphertext, "openai"); got != "" {
		t.Fatalf("解密失败应返回空串，实际 %q", got)
	}
}
