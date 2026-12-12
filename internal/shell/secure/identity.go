// identity.go 迁移 device-identity.cjs（Ed25519 设备身份 + 设备证明）与
// account-verify.cjs（Windows 账户口令校验）。
//
// 两条安全底线：
//   - 私钥只留在 device-key.pem（PKCS#8，0600），对外只给 SPKI 与 keyId；
//   - 口令校验走 LogonUser，密码只经 stdin 传给 PowerShell，不进命令行、
//     不进日志、不进返回值。
package secure

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/user"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// keyFileDefault 对应 device-identity.cjs KEY_FILE。
const (
	deviceKeyFileDefault = deviceKeyFileName
	deviceProofVersion   = 1
	deviceProofNonceSize = 16
)

// 账户校验的 reason 常量（account-verify.cjs 与 main.cjs 共用这套字符串）。
const (
	accountReasonUnavailable = "unavailable"
	accountReasonUnsupported = "unsupported"
	accountBadCredential     = 1326
)

// hashPattern 校验恢复码哈希形态（two-factor.cjs normalizeState 里的 /^[0-9a-f]{64}$/）。
var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ── device-identity.cjs ─────────────────────────────────────────────────────

// deviceIdentity 是设备身份的内存表示。
type deviceIdentity struct {
	privateKey ed25519.PrivateKey
	publicSPKI []byte
	keyID      string
}

// publicKeySPKI 返回 base64(SPKI DER)，与源实现 describeIdentity 一致。
func (d deviceIdentity) publicKeySPKI() string {
	return base64.StdEncoding.EncodeToString(d.publicSPKI)
}

// proofMessage 对应 device-identity.cjs proofMessage：四行、换行分隔、固定版本前缀。
func proofMessage(deviceID string, issuedAt int64, nonce string) string {
	return strings.Join([]string{
		fmt.Sprintf("chiron-device-proof/v%d", deviceProofVersion),
		"device_id=" + deviceID,
		fmt.Sprintf("issued_at=%d", issuedAt),
		"nonce=" + nonce,
	}, "\n")
}

// describeIdentity 对应 device-identity.cjs describeIdentity。
func describeIdentity(privateKey ed25519.PrivateKey) deviceIdentity {
	publicKey := privateKey.Public().(ed25519.PublicKey)
	spki, err := x509.MarshalPKIXPublicKey(publicKey)
	if err != nil {
		// ed25519 公钥一定能编出 SPKI，真失败说明调用方传了错的密钥类型。
		return deviceIdentity{privateKey: privateKey, keyID: ""}
	}
	sum := sha256.Sum256(spki)
	return deviceIdentity{
		privateKey: privateKey,
		publicSPKI: spki,
		keyID:      hex.EncodeToString(sum[:])[:32],
	}
}

// ensureDeviceIdentity 对应 device-identity.cjs ensureDeviceIdentity：
// 已有私钥就复用，读不出来必须是失败（不能悄悄换一把新密钥，那会让设备身份漂移）。
func ensureDeviceIdentity(dir, keyFile string) (deviceIdentity, error) {
	if strings.TrimSpace(dir) == "" {
		return deviceIdentity{}, errors.New("no-dir")
	}
	if keyFile == "" {
		keyFile = deviceKeyFileDefault
	}
	file := strings.TrimSuffix(dir, string(os.PathSeparator)) + string(os.PathSeparator) + keyFile

	if raw, err := os.ReadFile(file); err == nil {
		block, _ := pem.Decode(raw)
		if block == nil {
			return deviceIdentity{}, errors.New("read-failed")
		}
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return deviceIdentity{}, errors.New("read-failed")
		}
		priv, ok := parsed.(ed25519.PrivateKey)
		if !ok {
			return deviceIdentity{}, errors.New("read-failed")
		}
		return describeIdentity(priv), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return deviceIdentity{}, errors.New("read-failed")
	}

	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return deviceIdentity{}, errors.New("generate-failed")
	}
	der, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return deviceIdentity{}, errors.New("generate-failed")
	}
	encoded := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := atomicWriteFile(file, encoded, 0o600); err != nil {
		return deviceIdentity{}, errors.New("generate-failed")
	}
	return describeIdentity(privateKey), nil
}

// DeviceProof 对应 device-identity.cjs buildDeviceProof 的返回对象。
type DeviceProof struct {
	Version   int    `json:"version"`
	Nonce     string `json:"nonce"`
	IssuedAt  int64  `json:"issued_at"`
	Signature string `json:"signature"`
	PublicKey string `json:"public_key"`
	KeyID     string `json:"key_id"`
}

// buildDeviceProof 对应 device-identity.cjs buildDeviceProof。
//
// deviceID 为空必须报错：否则会签出「任何设备都能用」的证明。
func buildDeviceProof(identity deviceIdentity, deviceID string, issuedAt int64, nonce string) (DeviceProof, error) {
	if len(identity.privateKey) == 0 {
		return DeviceProof{}, errors.New("device identity unavailable")
	}
	trimmed := strings.TrimSpace(deviceID)
	if trimmed == "" {
		return DeviceProof{}, errors.New("device id required")
	}
	if issuedAt == 0 {
		issuedAt = time.Now().UnixMilli()
	}
	if nonce == "" {
		buf := make([]byte, deviceProofNonceSize)
		if _, err := rand.Read(buf); err != nil {
			return DeviceProof{}, err
		}
		nonce = hex.EncodeToString(buf)
	}
	signature := ed25519.Sign(identity.privateKey, []byte(proofMessage(trimmed, issuedAt, nonce)))
	return DeviceProof{
		Version:   deviceProofVersion,
		Nonce:     nonce,
		IssuedAt:  issuedAt,
		Signature: base64.StdEncoding.EncodeToString(signature),
		PublicKey: identity.publicKeySPKI(),
		KeyID:     identity.keyID,
	}, nil
}

// verifyDeviceProof 对应 device-identity.cjs verifyDeviceProof：任何异常都返回 false。
func verifyDeviceProof(proof DeviceProof, deviceID string, publicKey ed25519.PublicKey) bool {
	if proof.Version != deviceProofVersion {
		return false
	}
	trimmed := strings.TrimSpace(deviceID)
	if trimmed == "" {
		return false
	}
	key := publicKey
	if len(key) == 0 {
		der, err := base64.StdEncoding.DecodeString(proof.PublicKey)
		if err != nil {
			return false
		}
		parsed, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			return false
		}
		cast, ok := parsed.(ed25519.PublicKey)
		if !ok {
			return false
		}
		key = cast
	}
	signature, err := base64.StdEncoding.DecodeString(proof.Signature)
	if err != nil {
		return false
	}
	message := []byte(proofMessage(trimmed, proof.IssuedAt, proof.Nonce))
	return ed25519.Verify(key, message, signature)
}

// ── account-verify.cjs ──────────────────────────────────────────────────────

// 对应 account-verify.cjs 的常量。
const (
	logonTypeInteractive = 2
	logonProviderDefault = 0
	accountVerifyTimeout = 30 * time.Second
)

// unavailableCodes 对应 UNAVAILABLE_CODES。
var unavailableCodes = map[int]string{
	1311: "无法联系登录服务器（域控不可达，可能处于离线状态）",
	1355: "指定的域不存在或无法联系",
	1722: "RPC 服务器不可用",
	5:    "拒绝访问：当前账户没有验证所需的权限",
	1909: "账户已被锁定（本次验证不计入失败次数）",
}

// accountIssueCodes 对应 ACCOUNT_ISSUES。
var accountIssueCodes = map[int]string{
	1330: "密码已过期，请先在 Windows 中更新密码",
	1907: "需要先修改密码才能登录",
	1331: "账户已被禁用",
	1327: "账户限制：可能是空密码被策略禁止",
}

// accountVerifyScript 对应 account-verify.cjs VERIFY_SCRIPT（逐行一致）。
func accountVerifyScript() string {
	return strings.Join([]string{
		"$ErrorActionPreference = 'Stop'",
		`$src = @"`,
		"using System;",
		"using System.Runtime.InteropServices;",
		"public class ChironLogonApi {",
		`  [DllImport("advapi32.dll", SetLastError=true, CharSet=CharSet.Unicode)]`,
		"  public static extern bool LogonUser(string user, string domain, string password,",
		"    int logonType, int logonProvider, out IntPtr token);",
		`  [DllImport("kernel32.dll", SetLastError=true)]`,
		"  public static extern bool CloseHandle(IntPtr h);",
		"}",
		`"@`,
		"Add-Type -TypeDefinition $src",
		"",
		"$pw = [Console]::In.ReadToEnd()",
		"$pw = $pw.TrimEnd([char]13, [char]10)",
		"if ($pw.Length -eq 0) { Write-Output 'Verify=Empty'; exit 0 }",
		"$user = $env:CHIRON_VERIFY_USER",
		"$domain = $env:CHIRON_VERIFY_DOMAIN",
		"if (-not $user) { Write-Output 'Verify=NoUser'; exit 0 }",
		"",
		"$tok = [IntPtr]::Zero",
		fmt.Sprintf("$ok = [ChironLogonApi]::LogonUser($user, $domain, $pw, %d, %d, [ref]$tok)",
			logonTypeInteractive, logonProviderDefault),
		"$err = [System.Runtime.InteropServices.Marshal]::GetLastWin32Error()",
		"if ($tok -ne [IntPtr]::Zero) { [ChironLogonApi]::CloseHandle($tok) | Out-Null }",
		"",
		"if ($ok) { Write-Output 'Verify=Verified' }",
		"else { Write-Output 'Verify=Failed'; Write-Output ('Code=' + $err) }",
	}, "\n")
}

// accountParts 对应 account-verify.cjs parseAccount 的结果。
type accountParts struct {
	User   string
	Domain string
	OK     bool
}

// parseAccount 对应 account-verify.cjs parseAccount：
// 没有分隔符时域取 "."（本机），`\user` 这种缺域的写法视为非法。
func parseAccount(account string) accountParts {
	raw := strings.TrimSpace(account)
	if raw == "" {
		return accountParts{}
	}
	index := strings.Index(raw, `\`)
	if index <= 0 {
		return accountParts{User: raw, Domain: ".", OK: true}
	}
	domain := raw[:index]
	name := raw[index+1:]
	if name == "" {
		return accountParts{}
	}
	return accountParts{User: name, Domain: domain, OK: true}
}

// accountVerifyOutcome 是本包内部的口令校验结论。
type accountVerifyOutcome struct {
	OK      bool
	Reason  string
	Message string
}

// logonVerdict 对应 runVerify 的 resolve 值。
type logonVerdict struct {
	Verified bool
	Code     int
}

// accountVerifier 把「怎么真正校验」抽出来，生产默认走 PowerShell + LogonUser。
type accountVerifier struct {
	// run 返回 nil 表示「进程没给出结论」。
	run func(parts accountParts, password string) (*logonVerdict, error)
}

func newAccountVerifier() accountVerifier {
	return accountVerifier{run: runAccountVerify}
}

func (v accountVerifier) verify(account, password string) accountVerifyOutcome {
	parts := parseAccount(account)
	if !parts.OK {
		return accountVerifyOutcome{Reason: accountReasonUnsupported, Message: "拿不到当前 Windows 账户"}
	}
	if runtime.GOOS != "windows" {
		return accountVerifyOutcome{Reason: accountReasonUnsupported, Message: "仅 Windows 支持账户密码验证"}
	}
	if password == "" {
		return accountVerifyOutcome{Reason: "empty-password", Message: "请输入当前 Windows 账户密码"}
	}
	if v.run == nil {
		return accountVerifyOutcome{Reason: "error", Message: "验证执行异常"}
	}
	verdict, err := v.run(parts, password)
	if err != nil {
		return accountVerifyOutcome{Reason: "error", Message: "验证执行异常"}
	}
	if verdict == nil {
		return accountVerifyOutcome{Reason: "error", Message: "验证进程未返回结果"}
	}
	if verdict.Verified {
		return accountVerifyOutcome{OK: true, Reason: "verified"}
	}
	if verdict.Code == accountBadCredential {
		return accountVerifyOutcome{Reason: "bad-credential", Message: "密码不正确"}
	}
	if message, ok := unavailableCodes[verdict.Code]; ok {
		return accountVerifyOutcome{Reason: accountReasonUnavailable, Message: message}
	}
	if message, ok := accountIssueCodes[verdict.Code]; ok {
		return accountVerifyOutcome{Reason: "account-issue", Message: message}
	}
	if verdict.Code != 0 {
		return accountVerifyOutcome{
			Reason:  "error",
			Message: fmt.Sprintf("验证失败（代码 %d）", verdict.Code),
		}
	}
	return accountVerifyOutcome{Reason: "error", Message: "验证未通过"}
}

// accountVerifyEnv 在完整父进程环境上追加校验参数。
//
// **不能只给 SystemRoot/PATH**：PowerShell 的 Add-Type 需要 %TEMP% 编译
// C# 类型；缺了它会把临时文件写到 %SystemRoot%（普通用户无写权限），
// 在 `$ErrorActionPreference='Stop'` 下脚本直接终止，调用方看到的就是
// 「验证执行异常」。源实现 account-verify.cjs 用 spawn 的 inherit 环境，
// 这里必须保持一致。
func accountVerifyEnv(parts accountParts) []string {
	parent := os.Environ()
	env := make([]string, 0, len(parent)+3)
	for _, kv := range parent {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		switch strings.ToUpper(key) {
		case "CHIRON_VERIFY_USER", "CHIRON_VERIFY_DOMAIN":
			continue
		}
		env = append(env, kv)
	}
	if os.Getenv("SystemRoot") == "" {
		env = append(env, `SystemRoot=C:\Windows`)
	}
	env = append(env,
		"CHIRON_VERIFY_USER="+parts.User,
		"CHIRON_VERIFY_DOMAIN="+parts.Domain,
	)
	return env
}

// runAccountVerify 对应 account-verify.cjs runVerify：密码走 stdin，结果按 Verify=/Code= 解析。
func runAccountVerify(parts accountParts, password string) (*logonVerdict, error) {
	env := accountVerifyEnv(parts)
	out, err := runEncodedPowerShell(accountVerifyScript(), password+"\n", accountVerifyTimeout, env)
	if err != nil {
		return nil, err
	}
	verdictValue, _ := findScriptValue(out, "Verify")
	switch verdictValue {
	case "Verified":
		return &logonVerdict{Verified: true}, nil
	case "Failed":
		code := 0
		if raw, ok := findScriptValue(out, "Code"); ok {
			if parsed, err := parseIntStrict(raw); err == nil {
				code = parsed
			}
		}
		return &logonVerdict{Code: code}, nil
	}
	return nil, nil
}

func parseIntStrict(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, errors.New("empty")
	}
	value := 0
	negative := false
	for i, r := range trimmed {
		if i == 0 && r == '-' {
			negative = true
			continue
		}
		if r < '0' || r > '9' {
			return 0, errors.New("not a number")
		}
		value = value*10 + int(r-'0')
	}
	if negative {
		value = -value
	}
	return value, nil
}

// currentAccount 对应 data-dir-acl.cjs currentAccount：USERDOMAIN\USERNAME，兜底 os/user。
func currentAccount() string {
	domain := strings.TrimSpace(os.Getenv("USERDOMAIN"))
	name := strings.TrimSpace(os.Getenv("USERNAME"))
	if name != "" {
		if domain != "" {
			return domain + `\` + name
		}
		return name
	}
	if info, err := user.Current(); err == nil {
		if fallback := strings.TrimSpace(info.Username); fallback != "" {
			return fallback
		}
	}
	return ""
}

// ── 绑定面 ──────────────────────────────────────────────────────────────────

// AccountVerifyResult 是账户口令校验的对外返回面。
type AccountVerifyResult struct {
	OK      bool   `json:"ok"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	Account string `json:"account"`
}

// DeviceIdentityResult 只暴露公开部分：私钥永不出包。
type DeviceIdentityResult struct {
	OK        bool   `json:"ok"`
	KeyID     string `json:"keyId,omitempty"`
	PublicKey string `json:"publicKeySpki,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Message   string `json:"message,omitempty"`
}

// DeviceProofResult 是设备证明的返回面。
type DeviceProofResult struct {
	OK      bool         `json:"ok"`
	Proof   *DeviceProof `json:"proof,omitempty"`
	Reason  string       `json:"reason,omitempty"`
	Message string       `json:"message,omitempty"`
}

// identityGuard 是设备身份与账户口令校验的守卫。
//
// 为什么不注册成 Wails 服务：一旦绑定，渲染端就能直接调用
//   - BuildProof(任意 deviceId) —— 等于拿到「以本机设备身份签名」的能力；
//   - VerifyAccountPassword —— 一个绕过模式判定与第二因素的裸密码校验口，
//     也就是把 verify-lock-password 的信任边界拆掉。
//
// 因此这些能力只给聚合层用（包级函数），渲染端唯一的口令入口仍是
// TwoFactorService.VerifyLockPassword（带模式判定 + 第二因素 + 重放保护）。
//
// 说明：device-id 本体（userData/device-id）属于 2d 的 device-fs，不在本组；
// 这里只负责 device-key.pem 这把签名密钥。
type identityGuard struct {
	env *secureEnv
}

func newIdentityGuard(env *secureEnv) *identityGuard { return &identityGuard{env: env} }

// DeviceIdentity 返回（必要时创建）设备签名身份，只含公开信息。
func (g *identityGuard) DeviceIdentity() DeviceIdentityResult {
	dir, err := g.env.userData()
	if err != nil {
		return DeviceIdentityResult{OK: false, Reason: "no-dir", Message: "拿不到 userData 目录"}
	}
	identity, err := ensureDeviceIdentity(dir, "")
	if err != nil {
		g.env.log.Warn("设备身份不可用", "reason", err.Error())
		return DeviceIdentityResult{OK: false, Reason: err.Error()}
	}
	return DeviceIdentityResult{
		OK:        true,
		KeyID:     identity.keyID,
		PublicKey: identity.publicKeySPKI(),
	}
}

// BuildProof 为指定 deviceId 生成设备证明。
func (g *identityGuard) BuildProof(deviceID string) DeviceProofResult {
	dir, err := g.env.userData()
	if err != nil {
		return DeviceProofResult{OK: false, Reason: "no-dir", Message: "拿不到 userData 目录"}
	}
	identity, err := ensureDeviceIdentity(dir, "")
	if err != nil {
		return DeviceProofResult{OK: false, Reason: err.Error(), Message: "设备身份不可用"}
	}
	proof, err := buildDeviceProof(identity, deviceID, 0, "")
	if err != nil {
		return DeviceProofResult{OK: false, Reason: "build-failed", Message: err.Error()}
	}
	return DeviceProofResult{OK: true, Proof: &proof}
}

// VerifyProof 校验设备证明；失败不返回错误细节，避免给攻击者提示。
func (g *identityGuard) VerifyProof(proof DeviceProof, deviceID string) bool {
	return verifyDeviceProof(proof, deviceID, nil)
}

// VerifyAccountPassword 是 `desktop:verify-lock-password` 里账户密码那一段的独立入口。
// 只给聚合层用：需要第二因素的地方必须走 VerifyLockPassword。
func (g *identityGuard) VerifyAccountPassword(password string) AccountVerifyResult {
	account := currentAccount()
	outcome := g.env.account.verify(account, password)
	return AccountVerifyResult{
		OK:      outcome.OK,
		Reason:  outcome.Reason,
		Message: outcome.Message,
		Account: account,
	}
}

// ── 包级缝（给聚合层/相邻组用，不进绑定面） ─────────────────────────────────

// DeviceIdentityInfo 返回设备签名身份的公开部分（2d 的 device-fs 上报用）。
func DeviceIdentityInfo() DeviceIdentityResult {
	return newIdentityGuard(sharedEnv()).DeviceIdentity()
}

// BuildDeviceProof 为指定 deviceId 生成设备证明（2d 的设备桥鉴权用）。
func BuildDeviceProof(deviceID string) DeviceProofResult {
	return newIdentityGuard(sharedEnv()).BuildProof(deviceID)
}

// VerifyDeviceProof 校验设备证明。
func VerifyDeviceProof(proof DeviceProof, deviceID string) bool {
	return newIdentityGuard(sharedEnv()).VerifyProof(proof, deviceID)
}

// VerifyAccountPassword 是账户口令校验的包级入口。
//
// 注意：这里没有模式判定与第二因素，只应在「已经确认过场景」的流程里用；
// 渲染端可达的入口始终是 TwoFactorService.VerifyLockPassword。
func VerifyAccountPassword(password string) AccountVerifyResult {
	return newIdentityGuard(sharedEnv()).VerifyAccountPassword(password)
}
