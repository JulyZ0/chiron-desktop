package secure

import (
	"strings"
	"testing"
	"time"
)

// rfcSecret 是 RFC 6238 附录 B 用的明文种子 "12345678901234567890" 的 base32 形式。
const rfcSecret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

// TestTOTPRFC6238Vectors 用 RFC 6238 的已知向量钉死 HMAC-SHA1 + 30s + 6 位的实现。
//
// RFC 向量是 8 位；截断算法取模 10^digits，因此 6 位结果就是 8 位结果的后 6 位。
func TestTOTPRFC6238Vectors(t *testing.T) {
	cases := []struct {
		unix int64
		want string
	}{
		{59, "287082"},          // RFC: 94287082
		{1111111109, "081804"},  // RFC: 07081804
		{1111111111, "050471"},  // RFC: 14050471
		{1234567890, "005924"},  // RFC: 89005924
		{2000000000, "279037"},  // RFC: 69279037
		{20000000000, "353130"}, // RFC: 65353130
	}
	for _, tc := range cases {
		if got := totpAt(rfcSecret, tc.unix); got != tc.want {
			t.Fatalf("totpAt(%d) = %q, want %q", tc.unix, got, tc.want)
		}
	}
}

// TestTOTPParamsMatchSource 把三个参数钉死：改任何一个都会让存量用户的下一次验证失败。
func TestTOTPParamsMatchSource(t *testing.T) {
	if totpStepSeconds != 30 || totpDigits != 6 || totpAllowedDrift != 1 {
		t.Fatalf("TOTP 参数与 totp.cjs 不一致: step=%d digits=%d drift=%d",
			totpStepSeconds, totpDigits, totpAllowedDrift)
	}
	if totpSecretBytes != 20 {
		t.Fatalf("种子长度应为 20 字节（totp.cjs generateSecret），实际 %d", totpSecretBytes)
	}
}

// TestVerifyTOTPDriftWindow 覆盖容错窗口：前后各一步接受，两步拒绝。
func TestVerifyTOTPDriftWindow(t *testing.T) {
	now := int64(1234567890)
	key, ok := base32Decode(rfcSecret)
	if !ok {
		t.Fatal("测试种子解码失败")
	}
	currentStep := now / totpStepSeconds

	codeAt := func(step int64) string { return hotp(key, uint64(step)) }

	for _, delta := range []int64{-1, 0, 1} {
		verdict := verifyTOTP(rfcSecret, codeAt(currentStep+delta), now)
		if !verdict.OK {
			t.Fatalf("drift=%d 的验证码应被接受，实际 %+v", delta, verdict)
		}
		if verdict.MatchedStep != currentStep+delta {
			t.Fatalf("drift=%d 命中步数错误: got %d want %d", delta, verdict.MatchedStep, currentStep+delta)
		}
	}
	for _, delta := range []int64{-2, 2, 5} {
		verdict := verifyTOTP(rfcSecret, codeAt(currentStep+delta), now)
		if verdict.OK {
			t.Fatalf("drift=%d 超出窗口必须拒绝", delta)
		}
		if verdict.Reason != "mismatch" {
			t.Fatalf("drift=%d 期望 reason=mismatch，实际 %q", delta, verdict.Reason)
		}
	}
}

// TestVerifyTOTPRejectsBadInput 覆盖输入校验：非法种子、位数不足、含字母都不能过。
func TestVerifyTOTPRejectsBadInput(t *testing.T) {
	now := int64(1234567890)
	cases := []struct {
		name   string
		secret string
		token  string
		reason string
	}{
		{"非法种子", "NOT-BASE32-1", "123456", "invalid-secret"},
		{"空种子", "", "123456", "invalid-secret"},
		{"位数不足", rfcSecret, "12345", "invalid-token"},
		{"含字母", rfcSecret, "12a456", "invalid-token"},
		{"空串", rfcSecret, "", "invalid-token"},
	}
	for _, tc := range cases {
		verdict := verifyTOTP(tc.secret, tc.token, now)
		if verdict.OK {
			t.Fatalf("%s: 不应通过", tc.name)
		}
		if verdict.Reason != tc.reason {
			t.Fatalf("%s: reason=%q, want %q", tc.name, verdict.Reason, tc.reason)
		}
	}
}

// TestVerifyTOTPAcceptsSurroundingWhitespace 对齐源实现的 .replace(/\s/g, ”)。
func TestVerifyTOTPAcceptsSurroundingWhitespace(t *testing.T) {
	now := int64(1234567890)
	key, _ := base32Decode(rfcSecret)
	code := hotp(key, uint64(now/totpStepSeconds))
	if verdict := verifyTOTP(rfcSecret, " "+code+"\n", now); !verdict.OK {
		t.Fatalf("带空白包裹的验证码应被接受: %+v", verdict)
	}
}

// TestGenerateTOTPSecretShape 校验种子形态：20 字节 → 32 位 base32，四轮不重复。
func TestGenerateTOTPSecretShape(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 4; i++ {
		secret, err := generateTOTPSecret()
		if err != nil {
			t.Fatalf("生成种子失败: %v", err)
		}
		if len(secret) != 32 {
			t.Fatalf("种子长度应为 32（20 字节 base32 无填充），实际 %d", len(secret))
		}
		for _, r := range secret {
			if !strings.ContainsRune(totpAlphabet, r) {
				t.Fatalf("种子含非法字符 %q", r)
			}
		}
		if seen[secret] {
			t.Fatal("生成的种子重复，随机源有问题")
		}
		seen[secret] = true
	}
}

// TestBase32RoundTrip 覆盖 base32 编解码与容错字符。
func TestBase32RoundTrip(t *testing.T) {
	buf := []byte("hello, chiron device identity")
	encoded := base32Encode(buf)
	decoded, ok := base32Decode(encoded)
	if !ok || string(decoded) != string(buf) {
		t.Fatalf("base32 往返失败: %q -> %q", encoded, string(decoded))
	}
	if _, ok := base32Decode(strings.ToLower(encoded)); !ok {
		t.Fatal("小写 base32 应被接受")
	}
	if _, ok := base32Decode("GEZD-GNBV GY3T=QOJQ"); !ok {
		t.Fatal("分隔符应被忽略")
	}
}

// TestOtpauthURIMatchesSource 用固定向量钉死 otpauth URI 的字段顺序与转义。
func TestOtpauthURIMatchesSource(t *testing.T) {
	got := otpauthURI("Chiron", `CORP\alice`, rfcSecret)
	want := "otpauth://totp/Chiron%3ACORP%5Calice?secret=" + rfcSecret +
		"&issuer=Chiron&algorithm=SHA1&digits=6&period=30"
	if got != want {
		t.Fatalf("otpauth URI 不一致:\n got=%s\nwant=%s", got, want)
	}
	// 默认值必须与 totp.cjs 的 issuer/account 缺省一致。
	if def := otpauthURI("", "", "ABC"); !strings.Contains(def, "/Chiron%3Alocal?") {
		t.Fatalf("默认 issuer/account 不对: %s", def)
	}
}

// TestHashCodeAndRecoveryCode 覆盖恢复码形态与哈希归一化。
func TestHashCodeAndRecoveryCode(t *testing.T) {
	// sha256("TEST")——源实现先大写、再去掉非字母数字，所以大小写与分隔符都不影响。
	const testHash = "94ee059335e587e501cc4bf90613e0814f00a7b08bc7c648fd865a2af6a22cc2"
	if got := hashCode("t-e sT"); got != testHash {
		t.Fatalf("hashCode 归一化不符合源实现: %s", got)
	}
	if hashCode("test") != hashCode("TEST") {
		t.Fatal("恢复码哈希应大小写无关")
	}
	for i := 0; i < 32; i++ {
		code, err := makeRecoveryCode()
		if err != nil {
			t.Fatalf("生成恢复码失败: %v", err)
		}
		if len(code) != recoveryGroup*recoveryGroups+1 || code[recoveryGroup] != '-' {
			t.Fatalf("恢复码形态不对: %q", code)
		}
		body := strings.ReplaceAll(code, "-", "")
		for _, r := range body {
			if !strings.ContainsRune(recoveryAlphabet, r) {
				t.Fatalf("恢复码含表外字符 %q（源实现的表是 31 个字符）", r)
			}
		}
		if !hashPattern.MatchString(hashCode(code)) {
			t.Fatalf("恢复码哈希不满足 64 位十六进制: %s", hashCode(code))
		}
	}
	if got := len(recoveryAlphabet); got != 31 {
		t.Fatalf("恢复码字符表长度应为 31，实际 %d", got)
	}
	if recoveryCodeCount != 10 {
		t.Fatalf("恢复码数量应为 10，实际 %d", recoveryCodeCount)
	}
}

var _ = time.Now
