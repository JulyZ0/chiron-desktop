// store.go 迁移三件事：safeStorage 封装（secrets.cjs）、云端 token（token-store.cjs）、
// token 的 origin 绑定（token-origin.cjs）。
//
// 三条不可退让的等价性：
//  1. 文件位置与文件名不变（token.bin / secrets.bin 都在 userData 根），
//     否则升级即丢凭据；
//  2. 落盘永远是系统加密（DPAPI）密文，失败就返回失败，不存在明文兜底；
//  3. token 与 origin 绑定：origin 变了必须清掉旧 token，而不是继续用。
package secure

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strings"
)

// ── token-origin.cjs ────────────────────────────────────────────────────────

// defaultPorts 对应 token-origin.cjs DEFAULT_PORTS。
var defaultPorts = map[string]string{"http": "80", "https": "443"}

// envelopeVersion 对应 token-origin.cjs ENVELOPE_VERSION。
const envelopeVersion = 2

// normalizeOrigin 对应 token-origin.cjs normalizeOrigin：
// 只接受 http/https，输出 `<scheme>://<host>:<port>`，端口缺省补齐。
// 解析失败一律返回空串——调用方据此判定「没有可信 origin」。
func normalizeOrigin(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	parsed, err := url.Parse(text)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return ""
	}
	// IPv6 字面量：url.Hostname() 会去掉方括号，这里加回去，避免拼出非法 origin。
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := parsed.Port()
	if port == "" {
		port = defaultPorts[scheme]
	}
	return scheme + "://" + host + ":" + port
}

// sameOrigin 对应 token-origin.cjs sameOrigin。
func sameOrigin(a, b string) bool {
	left := normalizeOrigin(a)
	return left != "" && left == normalizeOrigin(b)
}

// tokenEnvelope 是 token.bin 解密后的信封结构。
//
// 字段名与源实现一致（v/origin/token/savedAt）：如果将来要做「Go 写的给旧壳读」，
// 结构必须逐字相同。
type tokenEnvelope struct {
	Version int    `json:"v"`
	Origin  string `json:"origin"`
	Token   string `json:"token"`
	SavedAt string `json:"savedAt"`
}

// encodeTokenEnvelope 对应 token-origin.cjs encodeEnvelope。
// token 或 origin 为空时返回 error（源实现是 throw）。
func encodeTokenEnvelope(token, origin, savedAt string) (string, error) {
	if token == "" {
		return "", errors.New("云端凭据不能为空")
	}
	normalized := normalizeOrigin(origin)
	if normalized == "" {
		return "", errors.New("缺少可信的 API origin，拒绝保存云端凭据")
	}
	if savedAt == "" {
		savedAt = isoMillis(nowUTC())
	}
	payload, err := json.Marshal(tokenEnvelope{
		Version: envelopeVersion,
		Origin:  normalized,
		Token:   token,
		SavedAt: savedAt,
	})
	if err != nil {
		return "", err
	}
	return string(payload), nil
}

// tokenDecoded 对应 token-origin.cjs decodeEnvelope 的返回面。
type tokenDecoded struct {
	OK      bool
	Token   string
	Origin  string
	SavedAt string
	Reason  string // empty | legacy | malformed | version
}

// decodeTokenEnvelope 对应 token-origin.cjs decodeEnvelope。
func decodeTokenEnvelope(raw string) tokenDecoded {
	if strings.TrimSpace(raw) == "" {
		return tokenDecoded{Reason: "empty"}
	}
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		// 旧版本存的是裸 token（不是 JSON），按 legacy 处理并由调用方清除。
		return tokenDecoded{Reason: "legacy"}
	}
	object, ok := parsed.(map[string]any)
	if !ok {
		return tokenDecoded{Reason: "malformed"}
	}
	if version, ok := object["v"].(float64); !ok || int(version) != envelopeVersion {
		return tokenDecoded{Reason: "version"}
	}
	token, _ := object["token"].(string)
	origin := normalizeOrigin(stringOrEmpty(object["origin"]))
	if token == "" || origin == "" {
		return tokenDecoded{Reason: "malformed"}
	}
	savedAt, _ := object["savedAt"].(string)
	return tokenDecoded{OK: true, Token: token, Origin: origin, SavedAt: savedAt}
}

// tokenVerdict 对应 token-origin.cjs evaluateStoredToken 的返回面。
type tokenVerdict struct {
	Token  string
	Clear  bool
	Reason string
}

// evaluateStoredToken 对应 token-origin.cjs evaluateStoredToken。
//
// 关键安全语义：expected 为空时不清除但也不返回 token（reason=no-expected-origin），
// 也就是「没有可信 origin 就不给出凭据」——不是「放行」。
func evaluateStoredToken(raw, expectedOrigin string) tokenVerdict {
	expected := normalizeOrigin(expectedOrigin)
	decoded := decodeTokenEnvelope(raw)
	if !decoded.OK {
		return tokenVerdict{Clear: decoded.Reason != "empty", Reason: decoded.Reason}
	}
	if expected == "" {
		return tokenVerdict{Reason: "no-expected-origin"}
	}
	if decoded.Origin != expected {
		return tokenVerdict{Clear: true, Reason: "origin-mismatch"}
	}
	return tokenVerdict{Token: decoded.Token, Reason: "ok"}
}

// ── token-store.cjs ─────────────────────────────────────────────────────────

// tokenReadResult 对应 token-store.cjs readTokenResult 的返回面。
type tokenReadResult struct {
	Token   string `json:"token"`
	Cleared bool   `json:"cleared"`
	Reason  string `json:"reason"`
}

type tokenStore struct {
	env *secureEnv
}

func (s *tokenStore) path() (string, error) { return s.env.credentialPath(tokenFileName) }

func (s *tokenStore) remove() bool {
	file, err := s.path()
	if err != nil {
		return false
	}
	return removeFile(file)
}

// readTokenResult 对应 token-store.cjs readTokenResult。
//
// 返回的第二值是「异常」，只为把「密文解不开」这类非预期情况交给上层成错误；
// 空凭据、加密不可用、origin 不符都是源实现里的正常分支，不算异常。
func (s *tokenStore) readTokenResult(expectedOrigin string) (tokenReadResult, error) {
	available, probeErr := s.env.box.Available()
	if probeErr != nil {
		s.env.log.Warn("凭据加密可用性探测失败，按不可用处理", "err", probeErr.Error())
		return tokenReadResult{Reason: "encryption-unavailable"}, nil
	}
	if !available || !s.env.secretBoxReady() {
		return tokenReadResult{Reason: "encryption-unavailable"}, nil
	}
	file, err := s.path()
	if err != nil {
		return tokenReadResult{Reason: "error"}, err
	}
	raw, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return tokenReadResult{Reason: "empty"}, nil
	}
	if err != nil {
		return tokenReadResult{Reason: "error"}, err
	}
	if len(raw) == 0 {
		// 空文件等价于「解不开」：源实现里 decryptStringAsync 会抛，落到 reason=error。
		return tokenReadResult{Reason: "error"}, fmt.Errorf("%w: %s 为空", errSecretBoxDecrypt, tokenFileName)
	}
	plain, err := s.env.box.Decrypt(raw)
	if err != nil {
		return tokenReadResult{Reason: "error"}, err
	}
	verdict := evaluateStoredToken(string(plain), expectedOrigin)
	if verdict.Clear {
		s.remove()
		return tokenReadResult{Cleared: true, Reason: verdict.Reason}, nil
	}
	return tokenReadResult{Token: verdict.Token, Reason: verdict.Reason}, nil
}

// writeToken 对应 token-store.cjs writeToken：空 token 等价于清除。
//
// 任何失败都返回 false（源实现 catch 后 return false），调用方看到的是「没写成功」，
// 不存在「写失败但返回真」的路径。
func (s *tokenStore) writeToken(token, origin string) bool {
	if token == "" {
		return s.remove()
	}
	envelope, err := encodeTokenEnvelope(token, origin, "")
	if err != nil {
		s.env.log.Warn("拒绝保存云端凭据", "reason", err.Error())
		return false
	}
	if !s.env.secretBoxReady() {
		s.env.log.Warn("系统加密存储不可用，未保存云端凭据")
		return false
	}
	encrypted, err := s.env.box.Encrypt([]byte(envelope))
	if err != nil || len(encrypted) == 0 {
		s.env.log.Warn("云端凭据加密失败", "err", errText(err))
		return false
	}
	file, err := s.path()
	if err != nil {
		return false
	}
	if err := atomicWriteFile(file, encrypted, 0o600); err != nil {
		s.env.log.Warn("云端凭据写入失败", "err", err.Error())
		return false
	}
	return true
}

func (s *tokenStore) clearToken() bool { return s.remove() }

// TokenService 是 `desktop:get-token` / `save-token` / `clear-token` 的对等实现。
//
// 与源实现的差异只在错误面：解不开密文时 GetToken 返回 error（原实现返回空串），
// 其它分支一律返回空串，绝不返回「猜测出来的」凭据。
type TokenService struct {
	env    *secureEnv
	tokens *tokenStore
}

// NewTokenService 构造 token 服务。
func NewTokenService(env *secureEnv) *TokenService {
	return &TokenService{env: env, tokens: &tokenStore{env: env}}
}

// ServiceName 覆盖 Wails 服务名。
func (s *TokenService) ServiceName() string { return "SecureToken" }

// GetToken 对应 `desktop:get-token`。仅 cloud 模式才有期望 origin，
// 也只有在 origin 匹配时才会返回 token。
func (s *TokenService) GetToken() (string, error) {
	result, err := s.tokens.readTokenResult(s.env.cloudTokenOrigin())
	if result.Cleared {
		s.env.log.Warn("已清除不属于当前服务地址的登录凭据", "reason", result.Reason)
	}
	if err != nil {
		s.env.log.Warn("读取登录凭据失败", "reason", result.Reason)
		return "", err
	}
	return result.Token, nil
}

// SaveToken 对应 `desktop:save-token`。
//
// 敏感目录加固未通过时拒绝写入（源实现同样返回 false）：加固没过就没有可信的
// 落盘前提，这时候写 token 等于把凭据放进一个别人可读的目录。
func (s *TokenService) SaveToken(token string) bool {
	next := token
	if next != "" && !s.env.gate.isAllowed() {
		refusal := s.env.gate.refusal("token")
		s.env.log.Error("拒绝保存登录凭据", "reason", refusal.Reason)
		return false
	}
	ok := s.tokens.writeToken(next, s.env.cloudTokenOrigin())
	return ok
}

// ClearToken 对应 `desktop:clear-token`。
func (s *TokenService) ClearToken() bool { return s.tokens.clearToken() }

// ── secrets.cjs ─────────────────────────────────────────────────────────────

// secretsVersion 对应 secrets.cjs SECRETS_VERSION。
const secretsVersion = 1

// providerNames 对应 secrets.cjs PROVIDER_NAMES（顺序即公开面的填充顺序）。
var providerNames = []string{"ollama", "openai-compatible"}

// providerFields 对应 secrets.cjs PROVIDER_FIELDS。
var providerFields = []string{"apiKey", "baseUrl", "model"}

// secretProvider 是单个模型服务的凭据条目；空字段不落盘。
type secretProvider struct {
	APIKey  string `json:"apiKey,omitempty"`
	BaseURL string `json:"baseUrl,omitempty"`
	Model   string `json:"model,omitempty"`
}

// secretsDocument 对应 secrets.bin 明文结构。
type secretsDocument struct {
	Version   int                       `json:"version"`
	Active    string                    `json:"active"`
	Providers map[string]secretProvider `json:"providers"`
}

func emptySecrets() secretsDocument {
	return secretsDocument{Version: secretsVersion, Providers: map[string]secretProvider{}}
}

// normalizeSecrets 对应 secrets.cjs normalizeSecrets：把任意 JSON 值收敛成
// 「version=1、active 小写去空白、providers 只留非空字符串字段」。
func normalizeSecrets(raw any) secretsDocument {
	out := emptySecrets()
	object, ok := raw.(map[string]any)
	if !ok {
		return out
	}
	if active, ok := object["active"].(string); ok {
		out.Active = strings.ToLower(strings.TrimSpace(active))
	}
	providers, ok := object["providers"].(map[string]any)
	if !ok {
		return out
	}
	for name, rawEntry := range providers {
		entry, ok := rawEntry.(map[string]any)
		if !ok {
			continue
		}
		clean := secretProvider{}
		for _, field := range providerFields {
			value, ok := entry[field].(string)
			if !ok {
				continue
			}
			trimmed := strings.TrimSpace(value)
			if trimmed == "" {
				continue
			}
			switch field {
			case "apiKey":
				clean.APIKey = trimmed
			case "baseUrl":
				clean.BaseURL = trimmed
			case "model":
				clean.Model = trimmed
			}
		}
		if clean != (secretProvider{}) {
			out.Providers[name] = clean
		}
	}
	return out
}

// parseSecrets 把 secrets.bin 明文解析成文档；解析失败按空文档处理
// （对应源实现 catch 后 return {}）。
func parseSecrets(text string) secretsDocument {
	var raw any
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		return emptySecrets()
	}
	return normalizeSecrets(raw)
}

// publicProvider 对应 secrets.cjs readPublicSecrets 的单个 provider。
type publicProvider struct {
	BaseURL string `json:"baseUrl"`
	Model   string `json:"model"`
	HasKey  bool   `json:"hasKey"`
}

// PublicSecrets 是模型配置的公开面：只有掩码信息，永远不含 apiKey 原文。
type PublicSecrets struct {
	Active               string                    `json:"active"`
	Providers            map[string]publicProvider `json:"providers"`
	SafeStorageAvailable bool                      `json:"safeStorageAvailable"`
}

type secretsStore struct {
	env *secureEnv
}

func (s *secretsStore) path() (string, error) { return s.env.credentialPath(secretsFileName) }

func (s *secretsStore) read() secretsDocument {
	if !s.env.secretBoxReady() {
		return emptySecrets()
	}
	file, err := s.path()
	if err != nil {
		return emptySecrets()
	}
	raw, err := os.ReadFile(file)
	if err != nil || len(raw) == 0 {
		return emptySecrets()
	}
	plain, err := s.env.box.Decrypt(raw)
	if err != nil {
		s.env.log.Warn("模型凭据解密失败，按空配置处理")
		return emptySecrets()
	}
	return parseSecrets(string(plain))
}

func (s *secretsStore) write(doc secretsDocument) bool {
	if !s.env.secretBoxReady() {
		return false
	}
	normalized := normalizeSecrets(map[string]any{
		"active":    doc.Active,
		"providers": providersToAny(doc.Providers),
	})
	payload, err := json.Marshal(normalized)
	if err != nil {
		return false
	}
	encrypted, err := s.env.box.Encrypt(payload)
	if err != nil || len(encrypted) == 0 {
		s.env.log.Warn("模型凭据加密失败", "err", errText(err))
		return false
	}
	file, err := s.path()
	if err != nil {
		return false
	}
	if err := atomicWriteFile(file, encrypted, 0o600); err != nil {
		s.env.log.Warn("模型凭据写入失败", "err", err.Error())
		return false
	}
	return true
}

// public 对应 secrets.cjs readPublicSecrets。
func (s *secretsStore) public() PublicSecrets {
	doc := s.read()
	providers := make(map[string]publicProvider, len(doc.Providers)+len(providerNames))
	for _, name := range providerNames {
		providers[name] = publicProvider{}
	}
	for name, entry := range doc.Providers {
		providers[name] = publicProvider{
			BaseURL: entry.BaseURL,
			Model:   entry.Model,
			HasKey:  entry.APIKey != "",
		}
	}
	return PublicSecrets{
		Active:               doc.Active,
		Providers:            providers,
		SafeStorageAvailable: s.env.secretBoxReady(),
	}
}

// maskKey 对应 secrets.cjs maskKey：短 key 全遮，长 key 留首尾 4 位。
func maskKey(key string) string {
	if key == "" {
		return ""
	}
	runes := []rune(key)
	if len(runes) <= 12 {
		return "••••••••"
	}
	return string(runes[:4]) + "••••••" + string(runes[len(runes)-4:])
}

// ── get-model-config / save-model-config ────────────────────────────────────

// ModelConfigProviderPatch 是单个 provider 的增补补丁。
//
// 用指针区分「字段缺省」与「字段置空」：源实现用 typeof patch[field] === 'string'
// 判断字段存在，空串也算存在。
type ModelConfigProviderPatch struct {
	BaseURL     *string `json:"baseUrl"`
	Model       *string `json:"model"`
	APIKey      *string `json:"apiKey"`
	ClearAPIKey bool    `json:"clearApiKey"`
}

// ModelConfigPatch 对应 `desktop:save-model-config` 的 payload。
type ModelConfigPatch struct {
	Active    *string                             `json:"active"`
	Providers map[string]ModelConfigProviderPatch `json:"providers"`
}

// ModelConfigResult 对应两个模型配置通道的返回面。
type ModelConfigResult struct {
	OK      bool           `json:"ok"`
	Config  *PublicSecrets `json:"config,omitempty"`
	Reason  string         `json:"reason,omitempty"`
	Message string         `json:"message,omitempty"`
}

// ModelConfigService 迁移 `desktop:get-model-config` / `desktop:save-model-config`。
type ModelConfigService struct {
	env     *secureEnv
	secrets *secretsStore
}

// NewModelConfigService 构造模型配置服务。
func NewModelConfigService(env *secureEnv) *ModelConfigService {
	return &ModelConfigService{env: env, secrets: &secretsStore{env: env}}
}

// ServiceName 覆盖 Wails 服务名。
func (s *ModelConfigService) ServiceName() string { return "ModelConfig" }

// Get 对应 `desktop:get-model-config`。
func (s *ModelConfigService) Get() ModelConfigResult {
	public := s.secrets.public()
	return ModelConfigResult{OK: true, Config: &public}
}

// Save 对应 `desktop:save-model-config`。
//
// 先过敏感目录闸门：源实现在这里返回 refusal 对象（ok=false）而不是静默丢弃。
func (s *ModelConfigService) Save(patch ModelConfigPatch) ModelConfigResult {
	if !s.env.gate.isAllowed() {
		refusal := s.env.gate.refusal("provider key")
		s.env.log.Error("拒绝保存模型密钥", "reason", refusal.Reason)
		return ModelConfigResult{
			OK:      false,
			Reason:  refusal.Reason,
			Message: refusal.Message,
		}
	}
	current := s.secrets.read()
	next := secretsDocument{
		Version:   secretsVersion,
		Active:    current.Active,
		Providers: map[string]secretProvider{},
	}
	for name, entry := range current.Providers {
		next.Providers[name] = entry
	}
	if patch.Active != nil {
		next.Active = strings.ToLower(strings.TrimSpace(*patch.Active))
	}
	known := map[string]bool{}
	for _, name := range providerNames {
		known[name] = true
	}
	for name, merged := range patch.Providers {
		if !known[name] {
			return ModelConfigResult{
				OK:      false,
				Reason:  "unknown-provider",
				Message: fmt.Sprintf("未知的模型服务：%s", name),
			}
		}
		next.Providers[name] = mergeProviderEntry(next.Providers[name], merged)
	}
	if !s.secrets.write(next) {
		return ModelConfigResult{
			OK:     false,
			Reason: "write-failed",
			Message: "无法写入密钥库：系统加密存储（safeStorage）不可用或写入失败，" +
				"配置未保存",
		}
	}
	s.env.log.Info("模型配置已保存", "active", activeOrDefault(next.Active))
	public := s.secrets.public()
	return ModelConfigResult{OK: true, Config: &public}
}

// mergeProviderEntry 对应 main.cjs mergeProviderEntry。
func mergeProviderEntry(previous secretProvider, patch ModelConfigProviderPatch) secretProvider {
	merged := previous
	if patch.BaseURL != nil {
		merged.BaseURL = strings.TrimSpace(*patch.BaseURL)
	}
	if patch.Model != nil {
		merged.Model = strings.TrimSpace(*patch.Model)
	}
	if patch.APIKey != nil {
		if trimmed := strings.TrimSpace(*patch.APIKey); trimmed != "" {
			merged.APIKey = trimmed
		}
	}
	if patch.ClearAPIKey {
		merged.APIKey = ""
	}
	return merged
}

// ── helpers ─────────────────────────────────────────────────────────────────

func stringOrEmpty(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func providersToAny(providers map[string]secretProvider) map[string]any {
	out := make(map[string]any, len(providers))
	for name, entry := range providers {
		fields := map[string]any{}
		if entry.APIKey != "" {
			fields["apiKey"] = entry.APIKey
		}
		if entry.BaseURL != "" {
			fields["baseUrl"] = entry.BaseURL
		}
		if entry.Model != "" {
			fields["model"] = entry.Model
		}
		out[name] = fields
	}
	return out
}

func activeOrDefault(active string) string {
	if active == "" {
		return "default"
	}
	return active
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
