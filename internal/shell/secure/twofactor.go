// twofactor.go 迁移 totp.cjs + two-factor.cjs，外加 main.cjs 里那条
// `desktop:verify-lock-password` 编排（账户密码 + 第二因素）。
//
// TOTP 参数逐条对齐源文件（不取默认值猜）：
//
//	STEP_SECONDS=30、DIGITS=6、ALLOWED_DRIFT_STEPS=1、HMAC-SHA1、20 字节随机密钥。
//
// 容错窗口是 ±1 步（前后各 30 秒），并且用「最后使用步数」拒绝重放：
// 源实现在 verify() 里比较 check.matchedStep <= state.lastUsedStep。
package secure

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
)

// ── totp.cjs ────────────────────────────────────────────────────────────────

const (
	totpStepSeconds  = 30
	totpDigits       = 6
	totpAllowedDrift = 1
	totpIssuer       = "Chiron"
	totpAccountLabel = "local"
	totpSecretBytes  = 20
	totpAlphabet     = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
)

// generateTOTPSecret 对应 totp.cjs generateSecret：20 字节 CSPRNG → base32（无填充）。
func generateTOTPSecret() (string, error) {
	buf := make([]byte, totpSecretBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base32Encode(buf), nil
}

// base32Encode 对应 totp.cjs base32Encode（大写、无填充）。
func base32Encode(buf []byte) string {
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf)
}

// base32Decode 对应 totp.cjs base32Decode：忽略空白与 - _ =，含非法字符即失败。
func base32Decode(input string) ([]byte, bool) {
	text := strings.ToUpper(input)
	text = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return -1
		case r == '-' || r == '_' || r == '=':
			return -1
		}
		return r
	}, text)
	if text == "" {
		return nil, false
	}
	for _, r := range text {
		if !strings.ContainsRune(totpAlphabet, r) {
			return nil, false
		}
	}
	out, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(text)
	if err != nil || len(out) == 0 {
		return nil, false
	}
	return out, true
}

// hotp 对应 totp.cjs hotp：RFC 4226 动态截断，取 6 位十进制。
func hotp(key []byte, counter uint64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(buf[:])
	digest := mac.Sum(nil)
	offset := digest[len(digest)-1] & 0x0f
	binaryCode := (uint32(digest[offset]&0x7f) << 24) |
		(uint32(digest[offset+1]) << 16) |
		(uint32(digest[offset+2]) << 8) |
		uint32(digest[offset+3])
	return fmt.Sprintf("%06d", binaryCode%1000000)
}

// totpAt 对应 totp.cjs totpAt。
func totpAt(secret string, nowSeconds int64) string {
	key, ok := base32Decode(secret)
	if !ok {
		return ""
	}
	step := nowSeconds / totpStepSeconds
	if step < 0 {
		return ""
	}
	return hotp(key, uint64(step))
}

// totpVerdict 对应 totp.cjs verifyTotp 的返回面。
type totpVerdict struct {
	OK          bool
	MatchedStep int64
	Reason      string // invalid-secret | invalid-token | mismatch
}

// verifyTOTP 对应 totp.cjs verifyTotp：只用常量时间比较，不提前返回。
func verifyTOTP(secret, token string, nowSeconds int64) totpVerdict {
	key, ok := base32Decode(secret)
	if !ok {
		return totpVerdict{Reason: "invalid-secret"}
	}
	digits := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, token)
	if len(digits) != totpDigits || !allDigits(digits) {
		return totpVerdict{Reason: "invalid-token"}
	}
	currentStep := nowSeconds / totpStepSeconds
	for drift := int64(-totpAllowedDrift); drift <= totpAllowedDrift; drift++ {
		step := currentStep + drift
		if step < 0 {
			continue
		}
		expected := hotp(key, uint64(step))
		if subtle.ConstantTimeCompare([]byte(expected), []byte(digits)) == 1 {
			return totpVerdict{OK: true, MatchedStep: step}
		}
	}
	return totpVerdict{Reason: "mismatch"}
}

// otpauthURI 对应 totp.cjs otpauthUri。
//
// 参数顺序与 URLSearchParams 一致（secret, issuer, algorithm, digits, period），
// 保持与源实现逐字节相同，方便用固定向量做回归。
func otpauthURI(issuer, account, secret string) string {
	if issuer == "" {
		issuer = totpIssuer
	}
	if account == "" {
		account = totpAccountLabel
	}
	label := encodeURIComponent(issuer + ":" + account)
	query := "secret=" + encodeURIComponent(secret) +
		"&issuer=" + encodeURIComponent(issuer) +
		"&algorithm=SHA1" +
		fmt.Sprintf("&digits=%d", totpDigits) +
		fmt.Sprintf("&period=%d", totpStepSeconds)
	return "otpauth://totp/" + label + "?" + query
}

// encodeURIComponent 等价 JS encodeURIComponent：不转义 A-Za-z0-9 - _ . ! ~ * ' ( )。
func encodeURIComponent(value string) string {
	const unreserved = "-_.!~*'()"
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
			out.WriteByte(c)
		case strings.IndexByte(unreserved, c) >= 0:
			out.WriteByte(c)
		default:
			out.WriteString(fmt.Sprintf("%%%02X", c))
		}
	}
	return out.String()
}

func allDigits(text string) bool {
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ── two-factor.cjs ──────────────────────────────────────────────────────────

const (
	twoFactorVersion  = 1
	recoveryCodeCount = 10
	recoveryAlphabet  = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	recoveryGroup     = 4
	recoveryGroups    = 2
)

// recoveryCode 是恢复码的存储形态：只存 sha256，原文只在生成时返回一次。
type recoveryCode struct {
	Hash   string `json:"hash"`
	UsedAt string `json:"usedAt"`
}

// twoFactorState 对应 two-factor.bin 明文结构。
type twoFactorState struct {
	Version       int            `json:"version"`
	Enabled       bool           `json:"enabled"`
	Secret        string         `json:"secret"`
	LastUsedStep  int64          `json:"lastUsedStep"`
	RecoveryCodes []recoveryCode `json:"recoveryCodes"`
	EnabledAt     string         `json:"enabledAt"`

	// Unreadable 只在内存里存在：文件读到了但解不开/解析不了。
	// 源实现用 { ...emptyState(), unreadable: true } 表达同一件事。
	Unreadable bool `json:"-"`
}

func emptyTwoFactorState() twoFactorState {
	return twoFactorState{Version: twoFactorVersion, RecoveryCodes: []recoveryCode{}}
}

// normalizeTwoFactorState 对应 two-factor.cjs normalizeState：
// 只保留 64 位十六进制 hash；secret 为空时 enabled 必须为 false（不允许「开着但没有密钥」）。
func normalizeTwoFactorState(raw any) twoFactorState {
	out := emptyTwoFactorState()
	object, ok := raw.(map[string]any)
	if !ok {
		return out
	}
	out.Enabled = object["enabled"] == true
	if secret, ok := object["secret"].(string); ok {
		out.Secret = strings.TrimSpace(secret)
	}
	if step, ok := object["lastUsedStep"].(float64); ok && step > 0 {
		out.LastUsedStep = int64(step)
	}
	if enabledAt, ok := object["enabledAt"].(string); ok {
		out.EnabledAt = enabledAt
	}
	if codes, ok := object["recoveryCodes"].([]any); ok {
		for _, rawEntry := range codes {
			entry, ok := rawEntry.(map[string]any)
			if !ok {
				continue
			}
			hash, _ := entry["hash"].(string)
			hash = strings.TrimSpace(hash)
			if !hashPattern.MatchString(hash) {
				continue
			}
			usedAt, _ := entry["usedAt"].(string)
			out.RecoveryCodes = append(out.RecoveryCodes, recoveryCode{Hash: hash, UsedAt: usedAt})
		}
	}
	if out.Enabled && out.Secret == "" {
		out.Enabled = false
		out.Secret = ""
	}
	return out
}

// TwoFactorStatus 对应 two-factor.cjs publicStatus，也是前端 TwoFactorStatus 类型
// （frontend-vue/src/stores/device.ts:205）的对等结构。
type TwoFactorStatus struct {
	Enabled           bool   `json:"enabled"`
	EnabledAt         string `json:"enabledAt"`
	RecoveryCodesLeft int    `json:"recoveryCodesLeft"`
	Unreadable        bool   `json:"unreadable"`
}

func twoFactorStatusOf(state twoFactorState) TwoFactorStatus {
	left := 0
	for _, code := range state.RecoveryCodes {
		if code.UsedAt == "" {
			left++
		}
	}
	return TwoFactorStatus{
		Enabled:           state.Enabled,
		EnabledAt:         state.EnabledAt,
		RecoveryCodesLeft: left,
		Unreadable:        state.Unreadable,
	}
}

type twoFactorStore struct {
	env *secureEnv
}

func (s *twoFactorStore) path() (string, error) { return s.env.credentialPath(twoFactorFileName) }

// read 对应 two-factor.cjs readState。
//
// 三个分支必须区分清楚，源实现靠它们决定「是否要求显式重置」：
// 文件不存在 → 空的正常状态；加密不可用 → 空的正常状态；
// 解不开/解析不了 → empty + unreadable（拒绝解锁，要求重置）。
func (s *twoFactorStore) read() twoFactorState {
	if !s.env.secretBoxReady() {
		return emptyTwoFactorState()
	}
	file, err := s.path()
	if err != nil {
		return emptyTwoFactorState()
	}
	raw, err := os.ReadFile(file)
	if err != nil || len(raw) == 0 {
		return emptyTwoFactorState()
	}
	plain, err := s.env.box.Decrypt(raw)
	if err != nil {
		s.env.log.Error("第二因素配置解密失败：按不可读处理")
		return withUnreadable(emptyTwoFactorState())
	}
	var parsed any
	if err := json.Unmarshal(plain, &parsed); err != nil {
		s.env.log.Error("第二因素配置格式损坏：按不可读处理")
		return withUnreadable(emptyTwoFactorState())
	}
	return normalizeTwoFactorState(parsed)
}

func withUnreadable(state twoFactorState) twoFactorState {
	state.Unreadable = true
	return state
}

// write 对应 two-factor.cjs writeState：加密不可用或任何一步失败都返回 false。
func (s *twoFactorStore) write(state twoFactorState) bool {
	if !s.env.secretBoxReady() {
		return false
	}
	state.Unreadable = false
	payload, err := json.Marshal(state)
	if err != nil {
		return false
	}
	encrypted, err := s.env.box.Encrypt(payload)
	if err != nil || len(encrypted) == 0 {
		s.env.log.Warn("第二因素配置加密失败", "err", errText(err))
		return false
	}
	file, err := s.path()
	if err != nil {
		return false
	}
	if err := atomicWriteFile(file, encrypted, 0o600); err != nil {
		s.env.log.Warn("第二因素配置写入失败", "err", err.Error())
		return false
	}
	return true
}

// remove 对应 two-factor.cjs disable/reset 里的 rm(force)。
func (s *twoFactorStore) remove() bool {
	file, err := s.path()
	if err != nil {
		return false
	}
	return removeFile(file)
}

// makeRecoveryCode 对应 two-factor.cjs makeRecoveryCode：31 字符表、两组四位。
func makeRecoveryCode() (string, error) {
	body := make([]byte, recoveryGroup*recoveryGroups)
	limit := big.NewInt(int64(len(recoveryAlphabet)))
	for i := range body {
		index, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", err
		}
		body[i] = recoveryAlphabet[index.Int64()]
	}
	return string(body[:recoveryGroup]) + "-" + string(body[recoveryGroup:]), nil
}

// hashCode 对应 two-factor.cjs hashCode：大写、去非字母数字、sha256 十六进制。
func hashCode(code string) string {
	normalized := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r - ('a' - 'A')
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		}
		return -1
	}, code)
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

type enrollments struct {
	mu        sync.Mutex
	byAccount map[string]string
}

func newEnrollments() *enrollments {
	return &enrollments{byAccount: map[string]string{}}
}

func (e *enrollments) set(account, secret string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.byAccount[account] = secret
}

func (e *enrollments) get(account string) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	secret, ok := e.byAccount[account]
	return secret, ok
}

func (e *enrollments) take(account string) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	secret, ok := e.byAccount[account]
	if ok {
		delete(e.byAccount, account)
	}
	return secret, ok
}

func (e *enrollments) clear() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.byAccount = map[string]string{}
}

// accountKey 对应 two-factor.cjs accountKey：拿不到账户名时统一用 "local"。
//
// 这条归一化很重要：begin 与 confirm 必须落在同一个键上，否则用户在
// 「拿不到账户名」的环境里启用 2FA 会一直返回 no-enrollment。
func accountKey(account string) string {
	trimmed := strings.TrimSpace(account)
	if trimmed == "" {
		return totpAccountLabel
	}
	return trimmed
}

// ── 绑定面 ──────────────────────────────────────────────────────────────────

// TwoFactorStatusResult 对应 `desktop:get-two-factor-status`。
type TwoFactorStatusResult struct {
	OK     bool            `json:"ok"`
	Status TwoFactorStatus `json:"status"`
}

// BeginTwoFactorResult 对应 `desktop:begin-two-factor`。
type BeginTwoFactorResult struct {
	OK      bool   `json:"ok"`
	Secret  string `json:"secret,omitempty"`
	OTPAuth string `json:"otpauth,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// TwoFactorCodesResult 对应 `confirm-two-factor` / `regenerate-recovery-codes`。
type TwoFactorCodesResult struct {
	OK            bool     `json:"ok"`
	RecoveryCodes []string `json:"recoveryCodes,omitempty"`
	Reason        string   `json:"reason,omitempty"`
	Message       string   `json:"message,omitempty"`
}

// TwoFactorActionResult 对应 `disable-two-factor`。
type TwoFactorActionResult struct {
	OK      bool   `json:"ok"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// ResetTwoFactorResult 对应 two-factor.cjs reset 的返回面。
type ResetTwoFactorResult struct {
	OK      bool            `json:"ok"`
	Reason  string          `json:"reason,omitempty"`
	Message string          `json:"message,omitempty"`
	Status  TwoFactorStatus `json:"status"`
}

// LockVerifyPayload 对应 `desktop:verify-lock-password` 的 payload。
// preload 允许传字符串（只有密码）或 {password,token}，由 shim 归一成这个结构。
type LockVerifyPayload struct {
	Password string `json:"password"`
	Token    string `json:"token"`
}

// LockVerifyResult 对应前端 LockVerifyResult（device.ts:198）。
type LockVerifyResult struct {
	OK          bool   `json:"ok"`
	Reason      string `json:"reason,omitempty"`
	Message     string `json:"message,omitempty"`
	Account     string `json:"account,omitempty"`
	Recoverable string `json:"recoverable,omitempty"`
}

// TwoFactorService 迁移 2FA 六个通道 + 解锁校验 + 自动锁定推送。
type TwoFactorService struct {
	env      *secureEnv
	store    *twoFactorStore
	enrolled *enrollments

	watcherMu sync.Mutex
	watcher   *autolockWatcher
}

// NewTwoFactorService 构造 2FA 服务。
func NewTwoFactorService(env *secureEnv) *TwoFactorService {
	return &TwoFactorService{
		env:      env,
		store:    &twoFactorStore{env: env},
		enrolled: newEnrollments(),
	}
}

// ServiceName 覆盖 Wails 服务名。
func (s *TwoFactorService) ServiceName() string { return "TwoFactor" }

// Status 对应 `desktop:get-two-factor-status`。
func (s *TwoFactorService) Status() TwoFactorStatusResult {
	return TwoFactorStatusResult{OK: true, Status: twoFactorStatusOf(s.store.read())}
}

// Begin 对应 `desktop:begin-two-factor`。
func (s *TwoFactorService) Begin() BeginTwoFactorResult {
	if s.env.resolveCurrentMode() != "local" {
		return BeginTwoFactorResult{OK: false, Reason: "not-local", Message: "只有本地模式支持第二因素"}
	}
	if s.store.read().Enabled {
		return BeginTwoFactorResult{OK: false, Reason: "already-enabled", Message: "第二因素已启用"}
	}
	secret, err := generateTOTPSecret()
	if err != nil {
		s.env.log.Error("第二因素密钥生成失败")
		return BeginTwoFactorResult{OK: false, Reason: "generate-failed", Message: "密钥生成失败"}
	}
	account := accountKey(s.env.currentAccount())
	s.enrolled.set(account, secret)
	return BeginTwoFactorResult{
		OK:      true,
		Secret:  secret,
		OTPAuth: otpauthURI(totpIssuer, account, secret),
	}
}

// Confirm 对应 `desktop:confirm-two-factor`。
func (s *TwoFactorService) Confirm(token string) TwoFactorCodesResult {
	if s.env.resolveCurrentMode() != "local" {
		return TwoFactorCodesResult{OK: false, Reason: "not-local", Message: "只有本地模式支持第二因素"}
	}
	account := accountKey(s.env.currentAccount())
	secret, ok := s.enrolled.get(account)
	if !ok {
		return TwoFactorCodesResult{OK: false, Reason: "no-enrollment", Message: "验证码不正确或配置写入失败"}
	}
	verdict := verifyTOTP(secret, token, s.env.nowSeconds())
	if !verdict.OK {
		reason := verdict.Reason
		if reason == "" {
			reason = "mismatch"
		}
		s.env.log.Warn("第二因素启用失败", "reason", reason)
		return TwoFactorCodesResult{OK: false, Reason: reason, Message: "验证码不正确或配置写入失败"}
	}
	codes, err := s.newRecoveryCodes()
	if err != nil {
		s.env.log.Error("恢复码生成失败")
		return TwoFactorCodesResult{OK: false, Reason: "generate-failed", Message: "恢复码生成失败"}
	}
	state := emptyTwoFactorState()
	state.Enabled = true
	state.Secret = secret
	state.EnabledAt = isoMillis(time.Unix(s.env.nowSeconds(), 0))
	state.LastUsedStep = verdict.MatchedStep
	state.RecoveryCodes = hashCodes(codes)
	if !s.store.write(state) {
		return TwoFactorCodesResult{OK: false, Reason: "write-failed", Message: "验证码不正确或配置写入失败"}
	}
	s.enrolled.take(account)
	s.env.log.Info("第二因素已启用")
	return TwoFactorCodesResult{OK: true, RecoveryCodes: codes}
}

// Disable 对应 `desktop:disable-two-factor`。
//
// 说明（inventory A1）：源实现把 `reset-two-factor` 的注册写在 disable 的处理函数体内，
// 导致启动时 reset 通道根本没注册、第二次 disable 会因重复注册抛错。
// 这里 disable 与 reset 是两个平级的绑定方法，互不嵌套，重复调用幂等。
func (s *TwoFactorService) Disable(password string) TwoFactorActionResult {
	if s.env.resolveCurrentMode() != "local" {
		return TwoFactorActionResult{OK: false, Reason: "not-local", Message: "只有本地模式支持第二因素"}
	}
	if password == "" {
		return TwoFactorActionResult{OK: false, Reason: "needs-password", Message: "停用第二因素需要验证账户密码"}
	}
	verified := s.env.account.verify(s.env.currentAccount(), password)
	if !verified.OK {
		return TwoFactorActionResult{
			OK:      false,
			Reason:  disableVerifyReason(verified.Reason),
			Message: messageOr(verified.Message, "账户密码验证未通过"),
		}
	}
	s.enrolled.clear()
	if !s.store.remove() {
		return TwoFactorActionResult{OK: false, Reason: "delete-failed", Message: "删除配置失败"}
	}
	s.env.log.Info("第二因素已停用")
	return TwoFactorActionResult{OK: true}
}

// Reset 对应 two-factor.cjs reset：只允许在配置不可读时使用。
//
// 不跟着源实现嵌进 disable 里（A1），而是平级方法；preload 目前没有任何方法暴露它
// （inventory 3.4），因此 Go 侧是否可达由绑定面决定，不靠字符串白名单。
func (s *TwoFactorService) Reset() ResetTwoFactorResult {
	status := twoFactorStatusOf(s.store.read())
	if !status.Unreadable {
		return ResetTwoFactorResult{
			OK:      false,
			Reason:  "not-unreadable",
			Message: "2FA 状态正常，重置请走「停用」并输入密码",
			Status:  status,
		}
	}
	if !s.store.remove() {
		s.env.log.Error("2FA 重置失败：删除配置失败")
		return ResetTwoFactorResult{
			OK:      false,
			Reason:  "reset-failed",
			Message: "无法删除损坏的 2FA 配置",
			Status:  status,
		}
	}
	s.enrolled.clear()
	s.env.log.Warn("已重置不可读的 2FA 配置")
	return ResetTwoFactorResult{
		OK:      true,
		Reason:  "reset",
		Message: "已清除无法读取的 2FA 配置，请重新启用",
		Status:  twoFactorStatusOf(s.store.read()),
	}
}

// RegenerateRecoveryCodes 对应 `desktop:regenerate-recovery-codes`。
func (s *TwoFactorService) RegenerateRecoveryCodes(password string) TwoFactorCodesResult {
	if s.env.resolveCurrentMode() != "local" {
		return TwoFactorCodesResult{OK: false, Reason: "not-local", Message: "只有本地模式支持第二因素"}
	}
	if password == "" {
		return TwoFactorCodesResult{OK: false, Reason: "needs-password", Message: "重新生成恢复码需要验证账户密码"}
	}
	verified := s.env.account.verify(s.env.currentAccount(), password)
	if !verified.OK {
		return TwoFactorCodesResult{
			OK:      false,
			Reason:  disableVerifyReason(verified.Reason),
			Message: messageOr(verified.Message, "账户密码验证未通过"),
		}
	}
	state := s.store.read()
	if !state.Enabled {
		return TwoFactorCodesResult{OK: false, Reason: "not-enabled", Message: "第二因素未启用"}
	}
	codes, err := s.newRecoveryCodes()
	if err != nil {
		return TwoFactorCodesResult{OK: false, Reason: "generate-failed", Message: "恢复码生成失败"}
	}
	state.RecoveryCodes = hashCodes(codes)
	if !s.store.write(state) {
		return TwoFactorCodesResult{OK: false, Reason: "write-failed", Message: "写入失败"}
	}
	return TwoFactorCodesResult{OK: true, RecoveryCodes: codes}
}

// VerifyLockPassword 对应 `desktop:verify-lock-password`。
//
// 这是信任边界：账户密码不过、第二因素不可读、验证码不对，统统返回 ok=false，
// 没有任何一条分支会「默认解锁」。
func (s *TwoFactorService) VerifyLockPassword(payload LockVerifyPayload) LockVerifyResult {
	if s.env.resolveCurrentMode() != "local" {
		return LockVerifyResult{OK: false, Reason: "not-local", Message: "只有本地模式需要解锁"}
	}
	if payload.Password == "" {
		return LockVerifyResult{OK: false, Reason: "needs-password", Message: "请输入当前 Windows 账户密码"}
	}
	account := s.env.currentAccount()
	verified := s.env.account.verify(account, payload.Password)
	if !verified.OK {
		if verified.Reason == accountReasonUnavailable || verified.Reason == accountReasonUnsupported {
			s.env.log.Warn("解锁验证不可用", "reason", messageOr(verified.Message, verified.Reason))
			return LockVerifyResult{
				OK:      false,
				Reason:  "verification-unavailable",
				Message: verified.Message,
				Account: account,
			}
		}
		s.env.log.Warn("解锁验证未通过", "reason", verified.Reason)
		return LockVerifyResult{OK: false, Reason: verified.Reason, Message: verified.Message, Account: account}
	}

	state := s.store.read()
	if state.Unreadable {
		s.env.log.Error("2FA 配置不可读：拒绝解锁，要求显式重置")
		return LockVerifyResult{
			OK:          false,
			Reason:      "second-factor-unreadable",
			Recoverable: "reset-two-factor",
			Message:     "第二因素配置无法读取（密钥损坏或被系统重置）。已拒绝解锁；请在 2FA 面板重置后重试。",
			Account:     account,
		}
	}
	if state.Enabled {
		if payload.Token == "" {
			return LockVerifyResult{OK: false, Reason: "needs-second-factor", Message: "请输入验证码", Account: account}
		}
		outcome := s.verifySecondFactor(state, payload.Token)
		if !outcome.OK {
			s.env.log.Warn("第二因素验证未通过", "reason", outcome.Reason)
			reason := outcome.Reason
			if reason == "needs-token" {
				reason = "needs-second-factor"
			}
			if reason == "" {
				reason = "bad-second-factor"
			}
			message := "验证码不正确"
			if outcome.Reason == "replayed" {
				message = "这个验证码刚用过，请等下一个"
			}
			return LockVerifyResult{OK: false, Reason: reason, Message: message, Account: account}
		}
	}
	s.env.log.Info("解锁验证通过")
	return LockVerifyResult{OK: true, Reason: "verified", Message: ""}
}

// secondFactorOutcome 对应 two-factor.cjs verify 的返回面。
type secondFactorOutcome struct {
	OK                bool
	Via               string // totp | recovery
	Reason            string
	RecoveryCodesLeft int
}

// verifySecondFactor 对应 two-factor.cjs verify：先试恢复码，再试 TOTP，并拒绝重放。
func (s *TwoFactorService) verifySecondFactor(state twoFactorState, token string) secondFactorOutcome {
	if !state.Enabled {
		// 未启用第二因素时源实现返回 {ok:true, skipped:true}：这不是绕过校验，
		// 而是「没有配置这个因素」时不会有可用凭据；启用与否由调用方先判定。
		return secondFactorOutcome{OK: true}
	}
	raw := strings.TrimSpace(token)
	if raw == "" {
		return secondFactorOutcome{Reason: "needs-token"}
	}
	asHash := hashCode(raw)
	for index := range state.RecoveryCodes {
		if state.RecoveryCodes[index].Hash == asHash && state.RecoveryCodes[index].UsedAt == "" {
			state.RecoveryCodes[index].UsedAt = isoMillis(time.Unix(s.env.nowSeconds(), 0))
			if !s.store.write(state) {
				return secondFactorOutcome{Reason: "write-failed"}
			}
			return secondFactorOutcome{
				OK:                true,
				Via:               "recovery",
				RecoveryCodesLeft: twoFactorStatusOf(state).RecoveryCodesLeft,
			}
		}
	}
	verdict := verifyTOTP(state.Secret, raw, s.env.nowSeconds())
	if !verdict.OK {
		reason := verdict.Reason
		if reason == "" {
			reason = "mismatch"
		}
		return secondFactorOutcome{Reason: reason}
	}
	if verdict.MatchedStep <= state.LastUsedStep {
		return secondFactorOutcome{Reason: "replayed"}
	}
	state.LastUsedStep = verdict.MatchedStep
	if !s.store.write(state) {
		return secondFactorOutcome{Reason: "write-failed"}
	}
	return secondFactorOutcome{OK: true, Via: "totp"}
}

func (s *TwoFactorService) newRecoveryCodes() ([]string, error) {
	codes := make([]string, 0, recoveryCodeCount)
	for i := 0; i < recoveryCodeCount; i++ {
		code, err := makeRecoveryCode()
		if err != nil {
			return nil, err
		}
		codes = append(codes, code)
	}
	return codes, nil
}

func hashCodes(codes []string) []recoveryCode {
	out := make([]recoveryCode, 0, len(codes))
	for _, code := range codes {
		out = append(out, recoveryCode{Hash: hashCode(code), UsedAt: ""})
	}
	return out
}

func disableVerifyReason(reason string) string {
	if reason == "bad-credential" {
		return "bad-credential"
	}
	return "verify-failed"
}

func messageOr(message, fallback string) string {
	if message != "" {
		return message
	}
	return fallback
}
