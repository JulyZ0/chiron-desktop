package ops

// manifest_test.go：清单校验（主机白名单、版本/文件名安全、架构、摘要）与安装包闸门。

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"strings"
	"testing"
)

func TestIsAllowedHost(t *testing.T) {
	cases := map[string]bool{
		"https://github.com/JulyZ0/chiron-desktop/releases/download/v1/x.exe": true,
		"https://api.github.com/repos/x":                                      true,
		"https://objects.githubusercontent.com/blob":                          true,
		"https://release-assets.githubusercontent.com/x":                      true,
		"http://github.com/x":                                                 false, // 非 https
		"https://evil.com/x":                                                  false,
		"https://github.com.evil.com/x":                                       false,
		"https://notgithubusercontent.com/x":                                  false,
		"":                                                                    false,
	}
	for raw, want := range cases {
		if got := IsAllowedHost(raw); got != want {
			t.Fatalf("IsAllowedHost(%q) = %v，期望 %v", raw, got, want)
		}
	}
}

func TestIsValidVersion(t *testing.T) {
	valid := []string{"1.0.0", "v1.2.3", "1.2", "1", "1.2.3-beta.1", "1.2.3+build.9", "V2.0.0"}
	for _, version := range valid {
		if !IsValidVersion(version) {
			t.Fatalf("%q 应当合法", version)
		}
	}
	invalid := []string{"", "abc", "1.2.3.4", "1..2", "1.0/2", `1.0\2`, "../1.0.0", "1.0.0-", "-1.0.0"}
	for _, version := range invalid {
		if IsValidVersion(version) {
			t.Fatalf("%q 应当不合法", version)
		}
	}
}

func TestIsValidSha512(t *testing.T) {
	good := Sha512Base64([]byte("hello"))
	if !IsValidSha512(good) {
		t.Fatalf("标准 base64 摘要应合法：%q", good)
	}
	// base64url 变体也要接受（源实现先把 -/_ 换回 +/）。
	urlSafe := strings.NewReplacer("+", "-", "/", "_").Replace(good)
	if !IsValidSha512(urlSafe) {
		t.Fatalf("base64url 摘要应合法：%q", urlSafe)
	}
	for _, bad := range []string{"", "abc", base64.StdEncoding.EncodeToString([]byte("short"))} {
		if IsValidSha512(bad) {
			t.Fatalf("%q 应当不合法", bad)
		}
	}
}

func TestValidateLatestManifestOK(t *testing.T) {
	payload := []byte("installer-bytes")
	manifest := LatestManifest{
		Version: "1.2.3",
		File: &LatestFile{
			URL:    "Chiron-Setup-1.2.3-x64.exe",
			Sha512: Sha512Base64(payload),
			Size:   "15",
		},
	}
	verdict := ValidateLatestManifest(manifest, ManifestOptions{Platform: "windows", Arch: "amd64"})
	if !verdict.OK {
		t.Fatalf("合法清单不该报错：%v", verdict.Errors)
	}
	if verdict.Manifest.Version != "1.2.3" {
		t.Fatalf("版本未回填：%q", verdict.Manifest.Version)
	}
	if verdict.Manifest.File.Size == nil || *verdict.Manifest.File.Size != 15 {
		t.Fatalf("size 未解析成整数：%+v", verdict.Manifest.File.Size)
	}
}

func TestValidateLatestManifestErrors(t *testing.T) {
	payload := []byte("x")
	goodSha := Sha512Base64(payload)
	cases := []struct {
		name     string
		manifest LatestManifest
		options  ManifestOptions
		want     string
	}{
		{
			name:     "缺版本",
			manifest: LatestManifest{Version: "", File: &LatestFile{URL: "a.exe", Sha512: goodSha}},
			want:     "version-invalid",
		},
		{
			name:     "缺安装包",
			manifest: LatestManifest{Version: "1.0.0"},
			want:     "installer-missing",
		},
		{
			name: "主机不在白名单",
			manifest: LatestManifest{Version: "1.0.0", File: &LatestFile{
				URL: "https://evil.example.com/a.exe", Sha512: goodSha,
			}},
			want: "installer-host-not-allowed",
		},
		{
			name:     "非安装包扩展名",
			manifest: LatestManifest{Version: "1.0.0", File: &LatestFile{URL: "a.zip", Sha512: goodSha}},
			want:     "installer-extension",
		},
		{
			name:     "路径穿越",
			manifest: LatestManifest{Version: "1.0.0", File: &LatestFile{URL: "../a.exe", Sha512: goodSha}},
			want:     "installer-name-unsafe",
		},
		{
			name: "架构不匹配",
			manifest: LatestManifest{Version: "1.0.0", File: &LatestFile{
				URL: "Chiron-arm64.exe", Sha512: goodSha,
			}},
			options: ManifestOptions{Platform: "windows", Arch: "amd64"},
			want:    "arch-mismatch",
		},
		{
			name: "size 非法",
			manifest: LatestManifest{Version: "1.0.0", File: &LatestFile{
				URL: "a.exe", Sha512: goodSha, Size: "12.5",
			}},
			want: "size-invalid",
		},
		{
			name:     "缺摘要",
			manifest: LatestManifest{Version: "1.0.0", File: &LatestFile{URL: "a.exe"}},
			want:     "sha512-missing",
		},
		{
			name:     "摘要格式错",
			manifest: LatestManifest{Version: "1.0.0", File: &LatestFile{URL: "a.exe", Sha512: "abc"}},
			want:     "sha512-invalid",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			verdict := ValidateLatestManifest(testCase.manifest, testCase.options)
			if verdict.OK {
				t.Fatalf("应当校验失败（期望 %s）", testCase.want)
			}
			if !containsString(verdict.Errors, testCase.want) {
				t.Fatalf("errors 缺少 %q：%v", testCase.want, verdict.Errors)
			}
		})
	}
}

func TestDigestMatches(t *testing.T) {
	payload := []byte("hello")
	if !DigestMatches(payload, Sha512Base64(payload)) {
		t.Fatal("同内容摘要应当匹配")
	}
	if DigestMatches(payload, Sha512Base64([]byte("other"))) {
		t.Fatal("不同内容摘要不该匹配")
	}
	if DigestMatches(payload, "") {
		t.Fatal("空摘要必须判为不匹配")
	}
}

func TestVerifySignatureEd25519(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("生成密钥失败：%v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(publicKey)
	if err != nil {
		t.Fatalf("编码公钥失败：%v", err)
	}
	payload := []byte("installer")
	signature := ed25519.Sign(privateKey, payload)

	verdict := VerifySignature(payload, base64.StdEncoding.EncodeToString(signature), base64.StdEncoding.EncodeToString(der))
	if !verdict.OK {
		t.Fatalf("合法签名应通过：%s", verdict.Reason)
	}
	// 改一位内容就失败。
	if bad := VerifySignature([]byte("tampered"), base64.StdEncoding.EncodeToString(signature), base64.StdEncoding.EncodeToString(der)); bad.OK || bad.Reason != "bad-signature" {
		t.Fatalf("篡改内容应报 bad-signature：%+v", bad)
	}
	if missing := VerifySignature(payload, "", base64.StdEncoding.EncodeToString(der)); missing.OK || missing.Reason != "missing-signature" {
		t.Fatalf("缺签名应报 missing-signature：%+v", missing)
	}
	if noKey := VerifySignature(payload, base64.StdEncoding.EncodeToString(signature), ""); noKey.OK || noKey.Reason != "no-public-key" {
		t.Fatalf("缺公钥应报 no-public-key：%+v", noKey)
	}
	if badKey := VerifySignature(payload, base64.StdEncoding.EncodeToString(signature), base64.StdEncoding.EncodeToString([]byte("not-a-key"))); badKey.OK || !strings.HasPrefix(badKey.Reason, "signature-error:") {
		t.Fatalf("坏公钥应报 signature-error：%+v", badKey)
	}
}

func TestGateInstallerLaunch(t *testing.T) {
	payload := []byte("installer-bytes")
	sha := Sha512Base64(payload)
	publicKey, privateKey, _ := ed25519.GenerateKey(rand.Reader)
	der, _ := x509.MarshalPKIXPublicKey(publicKey)
	key := base64.StdEncoding.EncodeToString(der)
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, payload))

	// edSign 便捷封装：base64 后的 Ed25519 签名（用于「签名与内容不匹配」这一支）。
	edSign := func(message []byte, key ed25519.PrivateKey) string {
		return base64.StdEncoding.EncodeToString(ed25519.Sign(key, message))
	}

	cases := []struct {
		name  string
		input InstallerGateInput
		want  string
		ok    bool
		// 三态标记（主控决策 2026-12-09）。
		wantVerified bool
		wantSkipped  bool
	}{
		{name: "空安装包", input: InstallerGateInput{}, want: "installer-missing"},
		{name: "缺摘要", input: InstallerGateInput{Buffer: payload}, want: "sha512-missing"},
		{name: "摘要不符", input: InstallerGateInput{Buffer: payload, Sha512: Sha512Base64([]byte("x"))}, want: "sha512-mismatch"},
		{
			// D1 的修法：没配公钥 = 发布管线还没产签名 → 放行但显式标记跳过。
			name:        "没配公钥：放行并标记跳过",
			input:       InstallerGateInput{Buffer: payload, Sha512: sha},
			ok:          true,
			wantSkipped: true,
		},
		{
			name:  "配了公钥但没有签名：拒绝（fail-closed 不变）",
			input: InstallerGateInput{Buffer: payload, Sha512: sha, PublicKey: key},
			want:  "missing-signature",
		},
		{
			name:  "签名与内容不匹配：拒绝",
			input: InstallerGateInput{Buffer: payload, Sha512: sha, PublicKey: key, InstallerSignature: edSign([]byte("other"), privateKey)},
			want:  "bad-signature",
		},
		{
			name:         "公钥 + 签名齐备：验签通过",
			input:        InstallerGateInput{Buffer: payload, Sha512: sha, PublicKey: key, InstallerSignature: signature},
			ok:           true,
			wantVerified: true,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			verdict := GateInstallerLaunch(testCase.input)
			if verdict.OK != testCase.ok {
				t.Fatalf("ok 期望 %v，得到 %+v", testCase.ok, verdict)
			}
			if !testCase.ok && verdict.Reason != testCase.want {
				t.Fatalf("reason 期望 %q，得到 %q", testCase.want, verdict.Reason)
			}
			if verdict.SignatureVerified != testCase.wantVerified {
				t.Fatalf("signatureVerified 期望 %v，得到 %+v", testCase.wantVerified, verdict)
			}
			if verdict.SignatureSkipped != testCase.wantSkipped {
				t.Fatalf("signatureSkipped 期望 %v，得到 %+v", testCase.wantSkipped, verdict)
			}
			if testCase.wantSkipped && verdict.SkipReason != "no-public-key" {
				t.Fatalf("跳过原因应为 no-public-key：%+v", verdict)
			}
		})
	}
}

func TestFileNameOf(t *testing.T) {
	cases := map[string]string{
		"Chiron.exe":                                     "Chiron.exe",
		"https://x/y/Chiron.exe":                         "Chiron.exe",
		"https://x/y/Chiron.exe?token=1":                 "Chiron.exe",
		"https://x/y/a/b/Chiron-Setup-1.0.0-x64.exe?v=2": "Chiron-Setup-1.0.0-x64.exe",
	}
	for raw, want := range cases {
		if got := fileNameOf(raw); got != want {
			t.Fatalf("fileNameOf(%q) = %q，期望 %q", raw, got, want)
		}
	}
}

func containsString(values []string, needle string) bool {
	for _, value := range values {
		if value == needle {
			return true
		}
	}
	return false
}
