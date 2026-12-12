package queue

import (
	"os"
	"strings"
	"testing"
)

func TestIdempotencyConstants(t *testing.T) {
	if IdempotencyDefaultRetentionSeconds != 2592000 {
		t.Fatalf("默认保留期不对：%d", IdempotencyDefaultRetentionSeconds)
	}
	// **30 天**
	if IdempotencyDefaultRetentionSeconds != 30*24*60*60 {
		t.Fatal("应是 30 天")
	}
	if IdempotencyLeaseSeconds != 600 {
		t.Fatalf("租期不对：%d", IdempotencyLeaseSeconds)
	}
	if IdempotencyStateKeyPrefix != "queue:idempotency:" {
		t.Fatalf("前缀不对：%q", IdempotencyStateKeyPrefix)
	}
	if IdempotencyRetentionEnv != "QUEUE_IDEMPOTENCY_RETENTION_SECONDS" {
		t.Fatalf("环境变量名不对：%q", IdempotencyRetentionEnv)
	}
	// **三个状态**
	if len(IdempotencyClaimStatuses) != 3 {
		t.Fatalf("应有 3 个状态：%d", len(IdempotencyClaimStatuses))
	}
}

// ---------- 保留期 ----------

// **两处下限**。
func TestResolveIdempotencyRetentionSeconds(t *testing.T) {
	// 未设置 → 默认
	_ = os.Unsetenv(IdempotencyRetentionEnv)
	if got := ResolveIdempotencyRetentionSeconds(); got != IdempotencyDefaultRetentionSeconds {
		t.Fatalf("应用默认：%d", got)
	}

	// 正常值
	_ = os.Setenv(IdempotencyRetentionEnv, "3600")
	if got := ResolveIdempotencyRetentionSeconds(); got != 3600 {
		t.Fatalf("应读环境变量：%d", got)
	}

	// **解析失败 → 默认**
	_ = os.Setenv(IdempotencyRetentionEnv, "abc")
	if got := ResolveIdempotencyRetentionSeconds(); got != IdempotencyDefaultRetentionSeconds {
		t.Fatalf("应退回默认：%d", got)
	}

	// **0 与负数 → 夹到 1**
	for _, raw := range []string{"0", "-1", "-9999"} {
		_ = os.Setenv(IdempotencyRetentionEnv, raw)
		if got := ResolveIdempotencyRetentionSeconds(); got != 1 {
			t.Errorf("%q 应夹到 1：%d", raw, got)
		}
	}

	// 空白
	_ = os.Setenv(IdempotencyRetentionEnv, "   ")
	if got := ResolveIdempotencyRetentionSeconds(); got != IdempotencyDefaultRetentionSeconds {
		t.Fatalf("空白应用默认：%d", got)
	}

	_ = os.Unsetenv(IdempotencyRetentionEnv)
}

// ---------- 键 ----------

// **显式键完全覆盖**。
func TestIdempotencyKeyFor(t *testing.T) {
	// 无显式 → task_type:task_id
	if got := IdempotencyKeyFor("index", "doc-1", ""); got != "index:doc-1" {
		t.Fatalf("不对：%q", got)
	}

	// **显式键覆盖**
	if got := IdempotencyKeyFor("index", "doc-1", "custom-key"); got != "custom-key" {
		t.Fatalf("应覆盖：%q", got)
	}

	// 空 task_type / task_id
	if got := IdempotencyKeyFor("", "", ""); got != ":" {
		t.Fatalf("不对：%q", got)
	}
}

// **SHA256 摘要，长度恒定**。
func TestIdempotencyStateKey(t *testing.T) {
	short := IdempotencyStateKey("ns", "short")
	long := IdempotencyStateKey("ns", strings.Repeat("x", 10000))

	// **含前缀与命名空间**
	for _, key := range []string{short, long} {
		if !strings.Contains(key, IdempotencyStateKeyPrefix) {
			t.Errorf("应含前缀：%q", key)
		}
		if !strings.Contains(key, "ns") {
			t.Errorf("应含命名空间：%q", key)
		}
	}

	// **长度恒定**（摘要 64 个十六进制字符）
	shortDigest := short[strings.LastIndex(short, ":")+1:]
	longDigest := long[strings.LastIndex(long, ":")+1:]
	if len(shortDigest) != 64 {
		t.Fatalf("摘要应是 64 字符：%d", len(shortDigest))
	}
	if len(longDigest) != 64 {
		t.Fatalf("摘要应是 64 字符：%d", len(longDigest))
	}

	// **相同输入相同键**
	first := IdempotencyStateKey("ns", "same")
	second := IdempotencyStateKey("ns", "same")
	if first != second {
		t.Fatal("应确定性")
	}

	// **不同命名空间不同键**
	if IdempotencyStateKey("a", "k") == IdempotencyStateKey("b", "k") {
		t.Fatal("命名空间应影响结果")
	}
}

// ---------- 令牌 ----------

// **32 个十六进制字符**。
func TestNewIdempotencyToken(t *testing.T) {
	first, err := NewIdempotencyToken()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	second, _ := NewIdempotencyToken()

	if len(first) != 32 {
		t.Fatalf("应是 32 字符：%d", len(first))
	}
	// **两次不同**
	if first == second {
		t.Fatal("两次应不同")
	}
	// **全是十六进制**
	for _, char := range first {
		if (char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') {
			continue
		}
		t.Fatalf("非十六进制字符：%c", char)
	}
}

// ---------- 认领结果解析 ----------

// **四支**。
func TestParseIdempotencyClaimResult(t *testing.T) {
	// **acquired**
	decision := ParseIdempotencyClaimResult("ns", "k",
		[]any{"acquired", "1", "token123"})
	if !decision.Acquired() {
		t.Fatal("应认领成功")
	}
	if decision.Attempt.Attempt != 1 {
		t.Fatalf("尝试次数不对：%d", decision.Attempt.Attempt)
	}
	if decision.Attempt.Token != "token123" {
		t.Fatalf("令牌不对：%q", decision.Attempt.Token)
	}
	if decision.Attempt.Namespace != "ns" || decision.Attempt.Key != "k" {
		t.Fatalf("命名空间/键不对：%+v", decision.Attempt)
	}
	// **StateKey 已填**
	if decision.Attempt.StateKey != IdempotencyStateKey("ns", "k") {
		t.Fatal("StateKey 不对")
	}

	// **busy**
	decision = ParseIdempotencyClaimResult("ns", "k", []any{"busy", "0"})
	if decision.Status != ClaimStatusBusy {
		t.Fatalf("应是 busy：%q", decision.Status)
	}
	if decision.Attempt != nil {
		t.Fatal("busy 不该有凭据")
	}

	// **completed**
	decision = ParseIdempotencyClaimResult("ns", "k", []any{"completed", "0"})
	if decision.Status != ClaimStatusCompleted {
		t.Fatalf("应是 completed：%q", decision.Status)
	}
	if decision.Attempt != nil {
		t.Fatal("completed 不该有凭据")
	}
}

// **非 acquired 时不读令牌**。
func TestParseIdempotencyClaimResultBusyNoToken(t *testing.T) {
	// 即使返回里有第三项，busy 也不填凭据
	decision := ParseIdempotencyClaimResult("ns", "k",
		[]any{"busy", "5", "shouldBeIgnored"})

	if decision.Attempt != nil {
		t.Fatalf("不该有凭据：%+v", decision.Attempt)
	}
}

// **字节值可解析**。
func TestParseIdempotencyClaimResultBytes(t *testing.T) {
	decision := ParseIdempotencyClaimResult("ns", "k",
		[]any{[]byte("acquired"), []byte("3"), []byte("tok")})

	if !decision.Acquired() {
		t.Fatal("应认领成功")
	}
	if decision.Attempt.Attempt != 3 {
		t.Fatalf("尝试次数不对：%d", decision.Attempt.Attempt)
	}
	if decision.Attempt.Token != "tok" {
		t.Fatalf("令牌不对：%q", decision.Attempt.Token)
	}
}

// **未知状态按 busy**。
func TestParseIdempotencyClaimResultUnknown(t *testing.T) {
	for _, status := range []any{"weird", "", nil, 42} {
		decision := ParseIdempotencyClaimResult("ns", "k", []any{status, "0"})
		if decision.Status != ClaimStatusBusy {
			t.Errorf("%v 应按 busy：%q", status, decision.Status)
		}
	}
}

// **结果太短**。
func TestParseIdempotencyClaimResultShort(t *testing.T) {
	for _, result := range [][]any{nil, {}, {"acquired"}} {
		decision := ParseIdempotencyClaimResult("ns", "k", result)
		if decision.Status != ClaimStatusBusy {
			t.Errorf("%v 应按 busy：%q", result, decision.Status)
		}
	}
}

// ---------- 字段扁平化 ----------

// **键与值交替，字节要解码**。
func TestFlattenIdempotencyFields(t *testing.T) {
	fields := map[string]any{"a": "1"}
	flat := FlattenIdempotencyFields(fields)

	if len(flat) != 2 {
		t.Fatalf("应是 2 项：%v", flat)
	}
	if flat[0] != "a" || flat[1] != "1" {
		t.Fatalf("顺序不对：%v", flat)
	}

	// **字节解码**
	flat = FlattenIdempotencyFields(map[string]any{"k": []byte("hello")})
	if flat[1] != "hello" {
		t.Fatalf("应解码字节：%q", flat[1])
	}
	// **不该是数字数组**
	if strings.HasPrefix(flat[1], "[") {
		t.Fatalf("不该字节串化：%q", flat[1])
	}

	// 空
	if got := FlattenIdempotencyFields(nil); len(got) != 0 {
		t.Fatalf("应是空：%v", got)
	}
}

// 多字段。
func TestFlattenIdempotencyFieldsMultiple(t *testing.T) {
	flat := FlattenIdempotencyFields(map[string]any{"a": 1, "b": 2})

	// **2 个字段 → 4 项**
	if len(flat) != 4 {
		t.Fatalf("应是 4 项：%v", flat)
	}
}

// ---------- 转换校验 ----------

// **三条判据**。
func TestIsValidIdempotencyTransition(t *testing.T) {
	// **操作类型**
	reason, ok := IsValidIdempotencyTransition(IdempotencyTransition{
		Operation: "unknown", Status: TransitionStatusCompleted,
	})
	if ok || !strings.Contains(reason, "unknown transition operation") {
		t.Fatalf("应拒：%q %v", reason, ok)
	}

	// **状态**
	reason, ok = IsValidIdempotencyTransition(IdempotencyTransition{
		Operation: TransitionOpNone, Status: "weird",
	})
	if ok || !strings.Contains(reason, "unknown transition status") {
		t.Fatalf("应拒：%q %v", reason, ok)
	}

	// **zadd 缺 member**
	reason, ok = IsValidIdempotencyTransition(IdempotencyTransition{
		Operation: TransitionOpZAdd, Status: TransitionStatusFailed,
	})
	if ok || !strings.Contains(reason, "member") {
		t.Fatalf("应拒：%q %v", reason, ok)
	}

	// **zadd 空 member**
	reason, ok = IsValidIdempotencyTransition(IdempotencyTransition{
		Operation: TransitionOpZAdd, Status: TransitionStatusFailed,
		Fields: map[string]any{"member": ""},
	})
	if ok || !strings.Contains(reason, "non-empty") {
		t.Fatalf("应拒空 member：%q %v", reason, ok)
	}

	// 通过
	if _, ok := IsValidIdempotencyTransition(IdempotencyTransition{
		Operation: TransitionOpZAdd, Status: TransitionStatusFailed,
		Fields: map[string]any{"member": "m1"},
	}); !ok {
		t.Fatal("应通过")
	}

	// **none 与 xadd 不要求 member**
	for _, op := range []string{TransitionOpNone, TransitionOpXAdd} {
		if _, ok := IsValidIdempotencyTransition(IdempotencyTransition{
			Operation: op, Status: TransitionStatusCompleted,
		}); !ok {
			t.Errorf("%q 不该要求 member", op)
		}
	}
}

// ---------- 描述 ----------

// **不含令牌内容**。
func TestDescribeIdempotencyClaim(t *testing.T) {
	// 无凭据
	desc := DescribeIdempotencyClaim(IdempotencyClaimDecision{Status: ClaimStatusBusy})
	if !strings.Contains(desc, "busy") {
		t.Fatalf("应说 busy：%q", desc)
	}

	// 有凭据
	desc = DescribeIdempotencyClaim(IdempotencyClaimDecision{
		Status: ClaimStatusAcquired,
		Attempt: &IdempotencyAttempt{
			Attempt: 2, Token: "supersecrettoken123",
		},
	})
	if !strings.Contains(desc, "attempt 2") {
		t.Fatalf("应含尝试次数：%q", desc)
	}
	// **绝不泄露令牌**
	if strings.Contains(desc, "supersecrettoken123") {
		t.Fatalf("不该含令牌：%q", desc)
	}
	// `supersecrettoken123` 是 19 个字符
	if !strings.Contains(desc, "19 chars") {
		t.Fatalf("应报令牌长度：%q", desc)
	}
}

func TestDescribeIdempotencyTransition(t *testing.T) {
	desc := DescribeIdempotencyTransition(IdempotencyTransition{
		Operation: TransitionOpXAdd, Source: "src", Target: "dst",
		Status: TransitionStatusFailed,
	})

	for _, expected := range []string{"xadd", "src", "dst", "failed"} {
		if !strings.Contains(desc, expected) {
			t.Errorf("应含 %q：%q", expected, desc)
		}
	}
}

// ---------- base64 编码 ----------

func TestEncodeIdempotencyTokenBase64(t *testing.T) {
	encoded := EncodeIdempotencyTokenBase64("mytoken")

	// **无填充**
	if strings.Contains(encoded, "=") {
		t.Fatalf("不该有填充：%q", encoded)
	}
	if encoded == "" {
		t.Fatal("不该是空")
	}
}

// ---------- 端到端 ----------

// 一次认领的完整链。
func TestIdempotencyClaimEndToEnd(t *testing.T) {
	// 1. **构造键**
	key := IdempotencyKeyFor("index", "doc-42", "")
	if key != "index:doc-42" {
		t.Fatalf("键不对：%q", key)
	}

	// 2. **状态键**
	stateKey := IdempotencyStateKey("engine", key)
	if !strings.Contains(stateKey, "engine") {
		t.Fatalf("状态键不对：%q", stateKey)
	}

	// 3. **生成令牌**
	token, err := NewIdempotencyToken()
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}

	// 4. **模拟 Lua 返回 acquired**
	decision := ParseIdempotencyClaimResult("engine", key,
		[]any{"acquired", "1", token})

	if !decision.Acquired() {
		t.Fatal("应认领成功")
	}
	if decision.Attempt.StateKey != stateKey {
		t.Fatalf("状态键不一致：%q vs %q", decision.Attempt.StateKey, stateKey)
	}

	// 5. **第二次认领 → busy**
	decision = ParseIdempotencyClaimResult("engine", key, []any{"busy", "1"})
	if decision.Status != ClaimStatusBusy {
		t.Fatalf("应 busy：%q", decision.Status)
	}

	// 6. 描述安全
	desc := DescribeIdempotencyClaim(decision)
	if strings.Contains(desc, token) {
		t.Fatal("描述泄露令牌")
	}
}

// 一次状态转换的完整链。
func TestIdempotencyTransitionEndToEnd(t *testing.T) {
	// 1. **完成**：none 操作
	complete := IdempotencyTransition{
		Source: "stream:in", Target: "stream:in",
		Group: "workers", Consumer: "w1", MessageID: "1-0",
		Operation: TransitionOpNone, Status: TransitionStatusCompleted,
	}
	if reason, ok := IsValidIdempotencyTransition(complete); !ok {
		t.Fatalf("应有效：%q", reason)
	}

	// 2. **重试**：xadd 操作
	retry := IdempotencyTransition{
		Source: "stream:in", Target: "stream:retry",
		Operation: TransitionOpXAdd, Status: TransitionStatusFailed,
		Fields: map[string]any{"attempt": "2"},
	}
	if reason, ok := IsValidIdempotencyTransition(retry); !ok {
		t.Fatalf("应有效：%q", reason)
	}
	// **字段可扁平化**
	flat := FlattenIdempotencyFields(retry.Fields)
	if len(flat) != 2 {
		t.Fatalf("字段不对：%v", flat)
	}

	// 3. **延迟**：zadd 操作
	deferral := IdempotencyTransition{
		Source: "stream:in", Target: "delayed",
		Operation: TransitionOpZAdd, Status: TransitionStatusFailed,
		Fields: map[string]any{"member": "msg-1"}, Score: 1000,
	}
	if reason, ok := IsValidIdempotencyTransition(deferral); !ok {
		t.Fatalf("应有效：%q", reason)
	}

	// 4. **描述**
	desc := DescribeIdempotencyTransition(deferral)
	if !strings.Contains(desc, "zadd") {
		t.Fatalf("描述不对：%q", desc)
	}
}

// 保留期配置错误的完整链。
func TestIdempotencyRetentionMisconfigEndToEnd(t *testing.T) {
	defer func() { _ = os.Unsetenv(IdempotencyRetentionEnv) }()

	// **配成 0**
	_ = os.Setenv(IdempotencyRetentionEnv, "0")
	retention := ResolveIdempotencyRetentionSeconds()

	// **夹到 1 而不是 0**
	if retention != 1 {
		t.Fatalf("应夹到 1：%d", retention)
	}
	// **仍然是一个有效的正数**（幂等逻辑还成立）
	if retention <= 0 {
		t.Fatal("不该是 0 或负数")
	}
}
