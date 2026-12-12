package secure

import (
	"errors"
	"runtime"
	"strings"
	"testing"
)

// TestEnsureDeviceIdentityCreatesAndReuses 覆盖设备密钥：首次生成、再次复用、权限位。
func TestEnsureDeviceIdentityCreatesAndReuses(t *testing.T) {
	dir := t.TempDir()
	identity, err := ensureDeviceIdentity(dir, "")
	if err != nil {
		t.Fatalf("首次生成失败: %v", err)
	}
	if len(identity.keyID) != 32 || identity.publicKeySPKI() == "" {
		t.Fatalf("身份字段不完整: keyID=%q", identity.keyID)
	}
	info, err := statFileAt(dir + "/" + deviceKeyFileDefault)
	if err != nil {
		t.Fatalf("私钥文件应落盘: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("私钥文件权限位必须是 0600，实际 %o", info.Mode().Perm())
	}
	raw, err := readFileAt(dir + "/" + deviceKeyFileDefault)
	if err != nil {
		t.Fatalf("读私钥失败: %v", err)
	}
	if !strings.Contains(string(raw), "BEGIN PRIVATE KEY") {
		t.Fatal("私钥应为 PKCS#8 PEM")
	}

	again, err := ensureDeviceIdentity(dir, "")
	if err != nil {
		t.Fatalf("复用失败: %v", err)
	}
	if again.keyID != identity.keyID {
		t.Fatal("重复调用必须复用同一把密钥（否则设备身份会漂移）")
	}
}

// TestEnsureDeviceIdentityFailsClosed 覆盖读不出私钥时「报错而不是换一把新的」。
func TestEnsureDeviceIdentityFailsClosed(t *testing.T) {
	dir := t.TempDir()
	if err := writeFileAt(dir+"/"+deviceKeyFileDefault, []byte("not a pem")); err != nil {
		t.Fatalf("准备坏文件失败: %v", err)
	}
	if _, err := ensureDeviceIdentity(dir, ""); err == nil || err.Error() != "read-failed" {
		t.Fatalf("损坏的私钥必须报 read-failed，实际 %v", err)
	}
	if _, err := ensureDeviceIdentity("", ""); err == nil || err.Error() != "no-dir" {
		t.Fatalf("缺目录必须报 no-dir，实际 %v", err)
	}
}

// TestDeviceProofRoundTrip 覆盖设备证明的签名与校验。
func TestDeviceProofRoundTrip(t *testing.T) {
	dir := t.TempDir()
	identity, err := ensureDeviceIdentity(dir, "")
	if err != nil {
		t.Fatalf("生成身份失败: %v", err)
	}
	proof, err := buildDeviceProof(identity, "device-123", 1767225600000, "abc")
	if err != nil {
		t.Fatalf("生成证明失败: %v", err)
	}
	if proof.Version != deviceProofVersion || proof.KeyID != identity.keyID {
		t.Fatalf("证明字段不对: %+v", proof)
	}
	if !verifyDeviceProof(proof, "device-123", nil) {
		t.Fatal("正常证明应校验通过")
	}
	if verifyDeviceProof(proof, "device-999", nil) {
		t.Fatal("deviceId 不一致必须失败")
	}
	tampered := proof
	tampered.Nonce = "abc-changed"
	if verifyDeviceProof(tampered, "device-123", nil) {
		t.Fatal("篡改 nonce 必须失败")
	}
	tampered = proof
	tampered.Version = 9
	if verifyDeviceProof(tampered, "device-123", nil) {
		t.Fatal("版本不符必须失败")
	}
	tampered = proof
	tampered.PublicKey = "!!not-base64!!"
	if verifyDeviceProof(tampered, "device-123", nil) {
		t.Fatal("公钥解不开必须失败")
	}
	// 缺 deviceId / 缺私钥都必须拒绝，不能签出「谁都能用」的证明。
	if _, err := buildDeviceProof(identity, "  ", 0, ""); err == nil {
		t.Fatal("缺 deviceId 必须报错")
	}
	if _, err := buildDeviceProof(deviceIdentity{}, "device-123", 0, ""); err == nil {
		t.Fatal("缺私钥必须报错")
	}
}

// TestProofMessageFormat 钉死签名报文格式（服务端按同一格式验签）。
func TestProofMessageFormat(t *testing.T) {
	got := proofMessage("dev-1", 1767225600000, "n1")
	want := "chiron-device-proof/v1\ndevice_id=dev-1\nissued_at=1767225600000\nnonce=n1"
	if got != want {
		t.Fatalf("报文格式不一致:\n got=%q\nwant=%q", got, want)
	}
}

// TestParseAccount 覆盖账户解析：域\用户、裸用户、缺用户。
//
// 注意 `\alice` 这种「域为空」的写法：源实现的判断是 idx <= 0 就当作裸账户，
// 因此它会被当成用户名 "\alice"（domain="."），而不是解析失败。这里保持一致。
func TestParseAccount(t *testing.T) {
	cases := []struct {
		in     string
		ok     bool
		user   string
		domain string
	}{
		{`CORP\alice`, true, "alice", "CORP"},
		{"alice", true, "alice", "."},
		{`\alice`, true, `\alice`, "."},
		{"CORP\\", false, "", ""},
		{"", false, "", ""},
		{"  ", false, "", ""},
	}
	for _, tc := range cases {
		got := parseAccount(tc.in)
		if got.OK != tc.ok || got.User != tc.user || got.Domain != tc.domain {
			t.Fatalf("parseAccount(%q) = %+v", tc.in, got)
		}
	}
}

// TestAccountVerifyMapping 覆盖错误码到 reason/message 的映射（顺序与源实现一致）。
func TestAccountVerifyMapping(t *testing.T) {
	verifierWith := func(verdict *logonVerdict, err error) accountVerifier {
		return accountVerifier{run: func(accountParts, string) (*logonVerdict, error) {
			return verdict, err
		}}
	}
	cases := []struct {
		name    string
		verdict *logonVerdict
		err     error
		ok      bool
		reason  string
		message string
	}{
		{"验证通过", &logonVerdict{Verified: true}, nil, true, "verified", ""},
		{"密码错误", &logonVerdict{Code: 1326}, nil, false, "bad-credential", "密码不正确"},
		{"域控不可达", &logonVerdict{Code: 1311}, nil, false, "unavailable", "无法联系登录服务器（域控不可达，可能处于离线状态）"},
		{"账户锁定", &logonVerdict{Code: 1909}, nil, false, "unavailable", "账户已被锁定（本次验证不计入失败次数）"},
		{"密码过期", &logonVerdict{Code: 1330}, nil, false, "account-issue", "密码已过期，请先在 Windows 中更新密码"},
		{"未知码", &logonVerdict{Code: 42}, nil, false, "error", "验证失败（代码 42）"},
		{"零码失败", &logonVerdict{}, nil, false, "error", "验证未通过"},
		{"执行异常", nil, errors.New("spawn failed"), false, "error", "验证执行异常"},
		{"无结论", nil, nil, false, "error", "验证进程未返回结果"},
	}
	for _, tc := range cases {
		outcome := verifierWith(tc.verdict, tc.err).verify(currentAccount(), "pw")
		if outcome.OK != tc.ok || outcome.Reason != tc.reason || outcome.Message != tc.message {
			t.Fatalf("%s: got %+v", tc.name, outcome)
		}
	}
}

// TestAccountVerifyRejectsBadInput 覆盖输入校验：空账户、空密码。
func TestAccountVerifyRejectsBadInput(t *testing.T) {
	verifier := accountVerifier{run: func(accountParts, string) (*logonVerdict, error) {
		t.Fatal("输入不合法时不应真的去验证")
		return nil, nil
	}}
	if outcome := verifier.verify("", "pw"); outcome.Reason != accountReasonUnsupported {
		t.Fatalf("空账户应报 unsupported: %+v", outcome)
	}
	if outcome := verifier.verify(currentAccount(), ""); outcome.Reason != "empty-password" {
		t.Fatalf("空密码应报 empty-password: %+v", outcome)
	}
}

// TestAccountVerifyScript 确认脚本形态：走 LogonUser、类型码与源实现一致、命令不含口令。
func TestAccountVerifyScript(t *testing.T) {
	script := accountVerifyScript()
	for _, want := range []string{
		"ChironLogonApi",
		"LogonUser($user, $domain, $pw, 2, 0, [ref]$tok)",
		"[Console]::In.ReadToEnd()",
		"CHIRON_VERIFY_USER",
		"Write-Output 'Verify=Verified'",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("校验脚本缺少 %q", want)
		}
	}
	// 口令只在 stdin，脚本本身不含任何口令占位串。
	if strings.Contains(script, "correct-horse") {
		t.Fatal("脚本里不应出现口令")
	}
}

// TestAccountVerifyEnvKeepsParentEnvironment 覆盖子进程环境：
// 必须继承父进程（尤其 TEMP，Add-Type 编译 C# 要用），只覆盖校验相关变量。
func TestAccountVerifyEnvKeepsParentEnvironment(t *testing.T) {
	t.Setenv("CHIRON_VERIFY_USER", "stale")
	t.Setenv("CHIRON_TEST_MARKER", "keep-me")
	env := accountVerifyEnv(accountParts{User: "alice", Domain: "WORKGROUP"})
	counts := map[string]int{}
	values := map[string]string{}
	for _, kv := range env {
		key, value, _ := strings.Cut(kv, "=")
		counts[key]++
		values[key] = value
	}
	if values["CHIRON_TEST_MARKER"] != "keep-me" {
		t.Fatal("必须继承父进程环境（TEMP 等 Add-Type 依赖的变量）")
	}
	if counts["CHIRON_VERIFY_USER"] != 1 || values["CHIRON_VERIFY_USER"] != "alice" {
		t.Fatalf("CHIRON_VERIFY_USER 应只出现一次且为新值：%d/%q", counts["CHIRON_VERIFY_USER"], values["CHIRON_VERIFY_USER"])
	}
	if values["CHIRON_VERIFY_DOMAIN"] != "WORKGROUP" {
		t.Fatalf("CHIRON_VERIFY_DOMAIN = %q", values["CHIRON_VERIFY_DOMAIN"])
	}
}

// TestEncodePowerShellCommand 覆盖 -EncodedCommand 的编码（UTF-16LE + base64）。
func TestEncodePowerShellCommand(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("非 Windows 不实现编码")
	}
	encoded := encodePowerShellCommand("A")
	// "A" 的 UTF-16LE 是 0x41 0x00 → base64 "QQA="
	if encoded != "QQA=" {
		t.Fatalf("UTF-16LE base64 不对: %q", encoded)
	}
}

// TestFindScriptValue 覆盖 Key=Value 解析（含首尾空白与缺失）。
func TestFindScriptValue(t *testing.T) {
	stdout := "noise\r\n  Verify=Failed \r\nCode=1326\r\n"
	if value, ok := findScriptValue(stdout, "Verify"); !ok || value != "Failed" {
		t.Fatalf("应取到 Verify=Failed，实际 %q/%v", value, ok)
	}
	if value, ok := findScriptValue(stdout, "Code"); !ok || value != "1326" {
		t.Fatalf("应取到 Code=1326，实际 %q/%v", value, ok)
	}
	if _, ok := findScriptValue(stdout, "Missing"); ok {
		t.Fatal("缺失的键应返回 false")
	}
}

// TestIdentityGuardSurface 覆盖守卫层的公开面：只给 keyId/公钥，不给私钥。
func TestIdentityGuardSurface(t *testing.T) {
	harness := newTestEnv(t)
	service := newIdentityGuard(harness.env)

	identity := service.DeviceIdentity()
	if !identity.OK || identity.KeyID == "" || identity.PublicKey == "" {
		t.Fatalf("设备身份应可用: %+v", identity)
	}
	proof := service.BuildProof("device-xyz")
	if !proof.OK || proof.Proof == nil {
		t.Fatalf("应能生成证明: %+v", proof)
	}
	if !service.VerifyProof(*proof.Proof, "device-xyz") {
		t.Fatal("自生成的证明应校验通过")
	}
	if service.VerifyProof(*proof.Proof, "other") {
		t.Fatal("deviceId 不符必须校验失败")
	}
	if bad := service.BuildProof(" "); bad.OK {
		t.Fatalf("缺 deviceId 必须失败: %+v", bad)
	}
	// 账户口令校验走注入的验证器。
	if result := service.VerifyAccountPassword("correct-horse"); !result.OK {
		t.Fatalf("正确口令应通过: %+v", result)
	}
	if result := service.VerifyAccountPassword("wrong"); result.OK || result.Reason != "bad-credential" {
		t.Fatalf("错误口令必须拒绝: %+v", result)
	}
	// userData 不可用时设备身份必须报错而不是返回空身份。
	harness.env.dir = func() (string, error) { return "", errNoUserDataDir }
	if broken := service.DeviceIdentity(); broken.OK || broken.Reason != "no-dir" {
		t.Fatalf("拿不到目录必须失败: %+v", broken)
	}
}
