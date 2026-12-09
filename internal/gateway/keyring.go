package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// KeyRing 的失败与冷却参数。对应 key_ring.py:15-18。
const (
	// FailWindow 是失败计数的时间窗：超出窗口的旧计数不算。
	FailWindow = 60 * time.Second
	// FailThreshold 是升级到硬冷却所需的窗口内失败次数。
	FailThreshold = 5
	// CooldownSoft 是单次失败后的冷却。
	CooldownSoft = 30 * time.Second
	// CooldownHard 是连续失败达阈值后的冷却（更长，且重置计数）。
	CooldownHard = 60 * time.Second
)

// LastErrorTTL 是「最近一次错误」的记忆时长。对应 key_ring.py:50。
const LastErrorTTL = 600 * time.Second

// LastErrorMaxChars 是错误摘要的长度上限。对应 key_ring.py:51。
const LastErrorMaxChars = 300

// pickScript 是 smooth WRR（平滑加权轮询）选 key。
//
// 对应 key_ring.py 的 _PICK_SCRIPT。算法的核心是：
//  1. 每个参与者的当前权重 cw += w
//  2. 选 cw 最大的
//  3. 选中者的 cw -= total
//
// **第 3 步不能只写选中者**：那样其他 key 的 cw 永远停在原地，下次还会选同一把。
// 源实现的注释专门强调了这一点，这里保留。
//
// 权重 w <= 0 表示**不参与选择**（管理员用它把流量从某把 key 上摘掉），
// 而不是「权重为零的等差」。
const pickScript = `
local now = tonumber(ARGV[1])
local flat = redis.call('HGETALL', KEYS[1])
local best_field, best_key, best_cw = nil, nil, nil
local total = 0
local updates = {}
for i = 1, #flat, 2 do
  local field = flat[i]
  local ok, o = pcall(cjson.decode, flat[i + 1])
  if ok and type(o) == 'table' and (o.s or 'active') == 'active' then
    local k = o.k
    local c = tonumber(o.c) or 0
    local w = tonumber(o.w) or 1
    if k and k ~= '' and w > 0 and (c == 0 or c <= now) then
      local cw = (tonumber(o.cw) or 0) + w
      o.cw = cw
      total = total + w
      updates[#updates + 1] = {field, cw}
      if best_cw == nil or cw > best_cw then best_field = field; best_key = k; best_cw = cw end
    end
  end
end
if best_field == nil then return nil end
for j = 1, #updates do
  local field = updates[j][1]
  local cw = updates[j][2]
  local ok2, o2 = pcall(cjson.decode, redis.call('HGET', KEYS[1], field))
  if ok2 and type(o2) == 'table' then
    o2.cw = cw
    if field == best_field then
      o2.cw = cw - total
      o2.u = now
    end
    redis.call('HSET', KEYS[1], field, cjson.encode(o2))
  end
end
return {best_field, best_key}
`

// failScript 记录一次失败并可能升级冷却。
//
// 对应 _FAIL_SCRIPT。返回 1 表示这次触发了升级（计数达阈值），-1 表示字段不存在，
// 0 表示只是普通失败。
const failScript = `
local field = ARGV[1]
local now = tonumber(ARGV[2])
local soft = tonumber(ARGV[3])
local hard = tonumber(ARGV[4])
local win = tonumber(ARGV[5])
local thr = tonumber(ARGV[6])
local raw = redis.call('HGET', KEYS[1], field)
if not raw then return -1 end
local ok, o = pcall(cjson.decode, raw)
if not ok or type(o) ~= 'table' then return -1 end
local f = tonumber(o.f) or 0
local ft = tonumber(o.ft) or 0
if ft == 0 or (now - ft) > win then f = 0; ft = now end
f = f + 1
local cd = soft
local escalated = 0
if f >= thr then cd = hard; f = 0; ft = 0; escalated = 1 end
o.f = f
o.ft = ft
local until_ts = now + cd
local cur = tonumber(o.c) or 0
if until_ts > cur then o.c = until_ts end
redis.call('HSET', KEYS[1], field, cjson.encode(o))
return escalated
`

// NoUsableKeyError 表示某 provider 当前没有任何可用的 key。
//
// 对应 key_ring.py:21。把诊断信息（配了几把、几把被禁用、几把冷却中、
// 最早多久后可用）都带上——这类错误最常见的原因是「全都冷却中」，
// 不带这些数字，运维只能盲猜。
type NoUsableKeyError struct {
	Provider      string
	Configured    int
	Blocked       int
	Cooling       int
	RetryAfterSec float64
	LastError     string
}

func (e *NoUsableKeyError) Error() string {
	message := fmt.Sprintf("no_usable_key provider=%s configured=%d blocked=%d cooling=%d retry_after_seconds=%.0f",
		e.Provider, e.Configured, e.Blocked, e.Cooling, e.RetryAfterSec)
	if e.LastError != "" {
		message += " last_error=" + e.LastError
	}
	return message
}

// KeyMaterial 是一把可用的 API key。
type KeyMaterial struct {
	Key string
	// ID 是 provider:key 的短哈希，用作日志里的标识。
	ID string
}

// KeyRing 管理某 provider 的 API key 池。
//
// 对应 key_ring.py:160 的 KeyRing。三个来源，优先级从高到低：
//  1. Redis hash（持久化、支持权重与状态）
//  2. 环境变量种子（进程启动时给的静态列表）
//
// Redis 不可用时自动退到环境变量——这把「密钥池」和「Redis 可用性」解耦了。
type KeyRing struct {
	// EnvSeeds 是 provider → key 列表。
	EnvSeeds map[string][]string
	// AppSecret 用于解密 v1/v2 密文形式的 key。
	AppSecret string
	// Keys 是 Redis 键前缀函数。
	Keys KeyPrefixer
	// Sanitize 是可选的脱敏函数（对应 subagent.redact.redact_text）。
	Sanitize func(string) string
	// Now 覆盖时钟，测试用。为 nil 时用 time.Now。
	Now func() time.Time

	rdb LuaEvaler

	mu       sync.Mutex
	envCool  map[string]time.Time
	envCW    map[string]int
	envUsed  map[string]time.Time
	lastErrs map[string]lastErrorEntry
}

type lastErrorEntry struct {
	at   time.Time
	text string
}

// NewKeyRing 返回密钥池。rdb 可为 nil（纯环境变量模式）。
func NewKeyRing(rdb LuaEvaler, envSeeds map[string][]string, appSecret string, keys KeyPrefixer) *KeyRing {
	if keys == nil {
		keys = DefaultKeyPrefix
	}
	return &KeyRing{
		EnvSeeds:  envSeeds,
		AppSecret: appSecret,
		Keys:      keys,
		rdb:       rdb,
		envCool:   map[string]time.Time{},
		envCW:     map[string]int{},
		envUsed:   map[string]time.Time{},
		lastErrs:  map[string]lastErrorEntry{},
	}
}

func (r *KeyRing) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// keyHashKey 返回 provider 的 Redis hash 键。对应 LLM_KEY_HASH_PREFIX。
func (r *KeyRing) keyHashKey(provider string) string {
	return r.Keys("llm:keys:" + provider)
}

// Sources 返回要查询的 provider 列表。
//
// 对应 _sources。-anthropic 变体同时查基础 provider：同一套 key 既能走
// OpenAI 兼容端点也能走 Anthropic 端点，配置里只写一次。
func Sources(provider string) []string {
	out := []string{provider}
	if strings.HasSuffix(provider, "-anthropic") {
		out = append(out, strings.TrimSuffix(provider, "-anthropic"))
	}
	return out
}

// KeyID 返回 provider:key 的短标识。对应 _key_id。
func KeyID(provider, key string) string {
	sum := sha256.Sum256([]byte(provider + ":" + key))
	return hex.EncodeToString(sum[:])[:12]
}

var urlPattern = regexp.MustCompile(`https?://\S+`)

// sanitizeReason 把错误文本压成一行安全摘要。
//
// 对应 _sanitize_reason。三步：合并空白、URL 打码、脱敏。
// URL 要打码是因为很多 provider 会把带 key 的请求地址放进错误信息里。
func (r *KeyRing) sanitizeReason(text string) string {
	summary := strings.Join(strings.Fields(text), " ")
	summary = urlPattern.ReplaceAllString(summary, "[url]")
	if r != nil && r.Sanitize != nil {
		summary = r.Sanitize(summary)
	}
	// 按 rune 截断而不是字节：最后一个位置要塞省略号，
	// 按字节切会把多字节字符砍成半个，产生非法 UTF-8。
	runes := []rune(summary)
	if len(runes) > LastErrorMaxChars {
		summary = string(runes[:LastErrorMaxChars-1]) + "…"
	}
	return summary
}

// NoteLastError 记住某 provider 最近一次错误。
//
// 对应 note_last_error。记忆是进程内的，不持久化：它只用于把「为什么没有可用 key」
// 说清楚，重启后没意义。
func (r *KeyRing) NoteLastError(provider string, err error) {
	if provider == "" || err == nil {
		return
	}
	text := err.Error()
	if typed, ok := err.(*NoUsableKeyError); ok {
		text = typed.LastError
	}
	entry := lastErrorEntry{at: r.now(), text: r.sanitizeReason(text)}

	r.mu.Lock()
	r.lastErrs[provider] = entry
	r.mu.Unlock()
}

// LastErrorOf 返回某 provider 最近一次错误摘要，超过 TTL 返回空串。
func (r *KeyRing) LastErrorOf(provider string) string {
	r.mu.Lock()
	entry, ok := r.lastErrs[provider]
	r.mu.Unlock()

	if !ok {
		return ""
	}
	if r.now().Sub(entry.at) > LastErrorTTL {
		return ""
	}
	return entry.text
}

// ClearLastError 清除错误记忆。provider 为空时清空全部。
func (r *KeyRing) ClearLastError(provider string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if provider == "" {
		r.lastErrs = map[string]lastErrorEntry{}
		return
	}
	delete(r.lastErrs, provider)
}

// decodeKey 解密 v1/v2 密文形式的 key；明文形式原样返回。
//
// 对应 _decode_key。单条解密失败只跳过这一把并记日志——
// 一把坏 key 不该让整个镜像失效。
func (r *KeyRing) decodeKey(value string, provider string) string {
	if value == "" {
		return ""
	}
	if !strings.HasPrefix(value, CipherVersionV1) && !strings.HasPrefix(value, CipherVersionV2) {
		return value
	}
	plain, err := DecryptSecret(value, r.AppSecret)
	if err != nil {
		return ""
	}
	return plain
}

// keyRecord 是 Redis 里存的一条 key 记录。
//
// 对应 _usable 读的字段：s(状态) / k(密钥) / c(冷却到期) / w(权重) / cw(当前权重)。
type keyRecord struct {
	Status   string  `json:"s,omitempty"`
	Key      string  `json:"k,omitempty"`
	Cool     float64 `json:"c,omitempty"`
	Weight   int     `json:"w,omitempty"`
	Current  int     `json:"cw,omitempty"`
	Failures int     `json:"f,omitempty"`
	FailAt   float64 `json:"ft,omitempty"`
	UsedAt   float64 `json:"u,omitempty"`
}

// usable 判断一条记录当前是否可用。
//
// 对应 _usable。三个条件：状态 active、有密钥、不在冷却期。
func usable(record keyRecord, now time.Time) (string, bool) {
	status := record.Status
	if status == "" {
		status = "active"
	}
	if status != "active" {
		return "", false
	}
	if record.Key == "" {
		return "", false
	}
	if record.Cool != 0 && float64(now.Unix()) < record.Cool {
		return "", false
	}
	return record.Key, true
}

// ActiveKeys 返回某 provider 当前可用的全部 key。
//
// 对应 active_keys。Redis 有数据就用 Redis 的，否则退环境变量。
func (r *KeyRing) ActiveKeys(provider string) []KeyMaterial {
	now := r.now()
	if r.rdb != nil {
		for _, source := range Sources(provider) {
			if keys := r.activeFromRedis(source, now); len(keys) > 0 {
				return keys
			}
		}
	}
	return r.activeFromEnv(provider, now)
}

func (r *KeyRing) activeFromRedis(provider string, now time.Time) []KeyMaterial {
	raw, err := r.rdb.Eval(ctxBackground(), "return redis.call('HGETALL', KEYS[1])",
		[]string{r.keyHashKey(provider)}).Result()
	if err != nil || raw == nil {
		return nil
	}

	flat, ok := raw.([]interface{})
	if !ok {
		return nil
	}

	var out []KeyMaterial
	for i := 0; i+1 < len(flat); i += 2 {
		field := toStringOr(flat[i])
		payload := toStringOr(flat[i+1])
		var record keyRecord
		if json.Unmarshal([]byte(payload), &record) != nil {
			continue
		}
		key, ok := usable(record, now)
		if !ok {
			continue
		}
		plain := r.decodeKey(key, provider)
		if plain == "" {
			continue
		}
		out = append(out, KeyMaterial{Key: plain, ID: field})
	}
	// 顺序稳定：Redis HGETALL 的顺序不保证，测试与日志都需要可复现。
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (r *KeyRing) activeFromEnv(provider string, now time.Time) []KeyMaterial {
	r.mu.Lock()
	defer r.mu.Unlock()

	var out []KeyMaterial
	for _, source := range Sources(provider) {
		for _, key := range r.EnvSeeds[source] {
			if key == "" {
				continue
			}
			digest := KeyID(source, key)
			if until, cooling := r.envCool[digest]; cooling && now.Before(until) {
				continue
			}
			out = append(out, KeyMaterial{Key: key, ID: digest})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Diagnose 返回某 provider 的密钥池诊断。
//
// 对应 diagnose。四个数字：
//   - configured：配了几把
//   - blocked：状态不是 active 的
//   - cooling：冷却中的
//   - retry_after：最早多久后有 key 可用
func (r *KeyRing) Diagnose(provider string) map[string]any {
	now := r.now()
	out := map[string]any{
		"configured":  0,
		"blocked":     0,
		"cooling":     0,
		"retry_after": 0.0,
	}

	var records []keyRecord
	if r.rdb != nil {
		for _, source := range Sources(provider) {
			raw, err := r.rdb.Eval(ctxBackground(), "return redis.call('HGETALL', KEYS[1])",
				[]string{r.keyHashKey(source)}).Result()
			if err != nil || raw == nil {
				continue
			}
			flat, ok := raw.([]interface{})
			if !ok {
				continue
			}
			for i := 1; i < len(flat); i += 2 {
				var record keyRecord
				if json.Unmarshal([]byte(toStringOr(flat[i])), &record) == nil {
					records = append(records, record)
				}
			}
		}
	}
	// 环境变量的 key 没有 Redis 记录，冷却状态在进程内的 envCool 里。
	// 不查它的话，诊断会报「没有 key 在冷却」而实际全都冷却中——
	// 这是运维最需要看到的那个数字。
	r.mu.Lock()
	for _, key := range r.EnvSeeds[provider] {
		record := keyRecord{Key: key}
		if until, cooling := r.envCool[KeyID(provider, key)]; cooling && now.Before(until) {
			record.Cool = float64(until.Unix())
		}
		records = append(records, record)
	}
	r.mu.Unlock()

	nowUnix := float64(now.Unix())
	for _, record := range records {
		out["configured"] = out["configured"].(int) + 1
		status := record.Status
		if status == "" {
			status = "active"
		}
		if status != "active" {
			out["blocked"] = out["blocked"].(int) + 1
			continue
		}
		if record.Cool != 0 && nowUnix < record.Cool {
			out["cooling"] = out["cooling"].(int) + 1
			if wait := record.Cool - nowUnix; wait > out["retry_after"].(float64) {
				out["retry_after"] = wait
			}
		}
	}
	return out
}

// GetKey 按 smooth WRR 选一把 key。
//
// 对应 get_key。Redis 可用时由 Lua 完成选择（并发安全），否则用进程内的
// 等价实现（_env_pick）。
func (r *KeyRing) GetKey(provider string) (*KeyMaterial, error) {
	now := r.now()
	if r.rdb != nil {
		for _, source := range Sources(provider) {
			picked, err := r.rdb.Eval(ctxBackground(), pickScript,
				[]string{r.keyHashKey(source)}, now.Unix()).Result()
			if err != nil {
				// Redis 出错（含断连）时退环境变量兜底。
				continue
			}
			values, ok := picked.([]interface{})
			if !ok || len(values) < 2 {
				continue
			}
			field := toStringOr(values[0])
			key := toStringOr(values[1])
			plain := r.decodeKey(key, source)
			if plain != "" {
				return &KeyMaterial{Key: plain, ID: field}, nil
			}
		}
	}
	return r.pickFromEnv(provider, now)
}

func (r *KeyRing) pickFromEnv(provider string, now time.Time) (*KeyMaterial, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	type candidate struct {
		digest string
		key    string
		weight int
	}

	var candidates []candidate
	total := 0
	for _, source := range Sources(provider) {
		for _, key := range r.EnvSeeds[source] {
			if key == "" {
				continue
			}
			digest := KeyID(source, key)
			if until, cooling := r.envCool[digest]; cooling && now.Before(until) {
				continue
			}
			candidates = append(candidates, candidate{digest: digest, key: key, weight: 1})
			total += 1
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	// smooth WRR：每个候选 cw += w，取最大，选中者 cw -= total。
	bestIdx := 0
	bestCW := 0
	for i, item := range candidates {
		cw := r.envCW[item.digest] + item.weight
		r.envCW[item.digest] = cw
		if i == 0 || cw > bestCW {
			bestIdx, bestCW = i, cw
		}
	}
	chosen := candidates[bestIdx]
	r.envCW[chosen.digest] = bestCW - total
	r.envUsed[chosen.digest] = now

	return &KeyMaterial{Key: chosen.key, ID: chosen.digest}, nil
}

// ReportFailure 记录一次失败并调整冷却。
//
// 对应 report_failure。窗口内失败达阈值时升级到硬冷却并重置计数，
// 避免一次故障被反复累积成永久冷却。
func (r *KeyRing) ReportFailure(provider, key string) {
	now := r.now()

	if r.rdb != nil {
		for _, source := range Sources(provider) {
			field := KeyID(source, key)
			hit, err := r.rdb.Eval(ctxBackground(), failScript,
				[]string{r.keyHashKey(source)},
				field, now.Unix(),
				int(CooldownSoft.Seconds()), int(CooldownHard.Seconds()),
				int(FailWindow.Seconds()), FailThreshold).Int()
			if err != nil {
				continue
			}
			if hit >= 0 {
				return
			}
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	for _, source := range Sources(provider) {
		if len(r.EnvSeeds[source]) == 0 {
			continue
		}
		digest := KeyID(source, key)
		until := now.Add(CooldownSoft)
		if current, cooling := r.envCool[digest]; !cooling || until.After(current) {
			r.envCool[digest] = until
		}
	}
}

// IsNoUsableKey 判断错误是否为「无可用 key」。
func IsNoUsableKey(err error) bool {
	var target *NoUsableKeyError
	return errors.As(err, &target)
}

// NoUsableKeyFor 用当前诊断构造 NoUsableKeyError。
func (r *KeyRing) NoUsableKeyFor(provider string) *NoUsableKeyError {
	diag := r.Diagnose(provider)
	return &NoUsableKeyError{
		Provider:      provider,
		Configured:    diag["configured"].(int),
		Blocked:       diag["blocked"].(int),
		Cooling:       diag["cooling"].(int),
		RetryAfterSec: diag["retry_after"].(float64),
		LastError:     r.LastErrorOf(provider),
	}
}

// ctxBackground 是内部调用用的上下文。
//
// 这些 Redis 操作没有请求级超时诉求：它们要么很快（HGETALL），
// 要么本来就由上层控制（路由阶段的整体超时）。用 Background 避免
// 每次调用都要把 ctx 透传进来。
func ctxBackground() context.Context { return context.Background() }

// toStringOr 把 Redis 返回的任意值转成字符串。
//
// go-redis 的 Eval 返回 []interface{}，元素类型取决于 Redis 的回复类型，
// 可能是 string、[]byte、int64、nil。这里统一收敛。
func toStringOr(raw any) string {
	switch typed := raw.(type) {
	case nil:
		return ""
	case string:
		return typed
	case []byte:
		return string(typed)
	case int64:
		return fmt.Sprintf("%d", typed)
	case float64:
		return fmt.Sprintf("%v", typed)
	default:
		return fmt.Sprintf("%v", typed)
	}
}
