package ops

// manifest.go 迁移 update-manifest.cjs（152 行）：更新清单的准入校验与安装包启动闸门。
//
// 这个模块是整条更新链路的信任边界，四条规则一条都不能放宽：
//
//  1. 安装包地址只允许 https + GitHub 白名单主机（ALLOWED_MANIFEST_HOSTS
//     与 *.githubusercontent.com）；
//  2. 版本号只允许 semver 形状，且不含 `/`、`\`、`..`（版本号会进文件路径）；
//  3. 文件名不许有路径成分（`/`、`\`、`..`），Windows 上必须是 .exe/.msi；
//  4. 摘要（sha512）在任何分支都必须一致——这是完整性底座，不是可选项。
//
// 签名策略与源实现不同（主控决策 2026-12-09）：源实现要求「签名必须通过」，
// 但发布管线从未产出签名（缺陷 D1），结果是安装包永远启动不了。现在改成
// 「签名可选、配了公钥就 fail-closed、没配公钥就显式标记跳过」，见
// GateInstallerLaunch 的注释与 InstallerGateVerdict 的三个布尔量。
//
// 签名算法的等价性说明：源实现用 `crypto.verify(null, data, key, sig)`，
// Node 里 algorithm 为 null 时按密钥类型推断，实际只对 Ed25519/Ed448 成立，
// RSA/EC 会抛错。Go 侧因此只实现 Ed25519；其他密钥类型返回
// `signature-error:unsupported-key`，与源实现「抛错即拒绝」一致，不偷偷降级。

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"math"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// AllowedManifestHosts 对应 ALLOWED_MANIFEST_HOSTS。
var AllowedManifestHosts = []string{"github.com", "api.github.com", "objects.githubusercontent.com"}

// Sha512Bytes 对应 SHA512_BYTES。
const Sha512Bytes = 64

var (
	absoluteURLPattern = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*:`)
	versionPattern     = regexp.MustCompile(`^\d+(\.\d+){0,2}(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
)

// IsAllowedHost 对应 isAllowedHost：https 且落在白名单域内。
func IsAllowedHost(rawURL string) bool {
	text := strings.TrimSpace(rawURL)
	if text == "" {
		return false
	}
	scheme := ""
	rest := text
	if index := strings.Index(text, "://"); index > 0 {
		scheme = strings.ToLower(text[:index])
		rest = text[index+3:]
	}
	if scheme != "https" {
		return false
	}
	host := rest
	if at := strings.LastIndex(host, "@"); at >= 0 {
		host = host[at+1:]
	}
	for _, separator := range []string{"/", "?", "#"} {
		if index := strings.Index(host, separator); index >= 0 {
			host = host[:index]
		}
	}
	// 去端口（IPv6 字面量不在白名单里，这里不需要特殊处理）。
	if colon := strings.LastIndex(host, ":"); colon >= 0 && !strings.Contains(host, "]") {
		host = host[:colon]
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return false
	}
	for _, allowed := range AllowedManifestHosts {
		if host == allowed {
			return true
		}
	}
	return strings.HasSuffix(host, ".githubusercontent.com")
}

// IsValidVersion 对应 isValidVersion。
func IsValidVersion(version string) bool {
	text := strings.TrimSpace(version)
	text = strings.TrimPrefix(text, "v")
	text = strings.TrimPrefix(text, "V")
	if text == "" {
		return false
	}
	if strings.Contains(text, "/") || strings.Contains(text, `\`) || strings.Contains(text, "..") {
		return false
	}
	return versionPattern.MatchString(text)
}

// IsValidSha512 对应 isValidSha512：base64url 也接受，解码后必须 64 字节。
func IsValidSha512(value string) bool {
	text := normalizeBase64(value)
	buffer, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return false
	}
	return len(buffer) == Sha512Bytes
}

// normalizeBase64 对应 `.replace(/-/g,'+').replace(/_/g,'/')`。
func normalizeBase64(value string) string {
	text := strings.TrimSpace(value)
	text = strings.ReplaceAll(text, "-", "+")
	text = strings.ReplaceAll(text, "_", "/")
	return text
}

// Sha512Base64 对应 sha512Base64。
func Sha512Base64(buffer []byte) string {
	sum := sha512.Sum512(buffer)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// DigestMatches 对应 digestMatches：两边都先归一化成字节再定长比较。
func DigestMatches(buffer []byte, expected string) bool {
	want := strings.TrimSpace(expected)
	if want == "" {
		return false
	}
	got := Sha512Base64(buffer)
	left, err := base64.StdEncoding.DecodeString(normalizeBase64(got))
	if err != nil {
		return false
	}
	right, err := base64.StdEncoding.DecodeString(normalizeBase64(want))
	if err != nil {
		return false
	}
	if len(left) != len(right) {
		return false
	}
	return hmac.Equal(left, right)
}

// SignatureVerdict 对应 verifySignature 的返回面。
type SignatureVerdict struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

// VerifySignature 对应 verifySignature：DER/SPKI 公钥 + Ed25519 裸签名。
func VerifySignature(payload []byte, signatureBase64, publicKeyBase64 string) SignatureVerdict {
	key := strings.TrimSpace(publicKeyBase64)
	if key == "" {
		return SignatureVerdict{OK: false, Reason: "no-public-key"}
	}
	signature := strings.TrimSpace(signatureBase64)
	if signature == "" {
		return SignatureVerdict{OK: false, Reason: "missing-signature"}
	}
	der, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		return SignatureVerdict{OK: false, Reason: "signature-error:" + err.Error()}
	}
	parsed, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return SignatureVerdict{OK: false, Reason: "signature-error:" + err.Error()}
	}
	publicKey, ok := parsed.(ed25519.PublicKey)
	if !ok {
		return SignatureVerdict{OK: false, Reason: "signature-error:unsupported-key"}
	}
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return SignatureVerdict{OK: false, Reason: "signature-error:" + err.Error()}
	}
	if !ed25519.Verify(publicKey, payload, sig) {
		return SignatureVerdict{OK: false, Reason: "bad-signature"}
	}
	return SignatureVerdict{OK: true}
}

// ManifestOptions 对应 validateLatestManifest 的 options（platform / arch）。
type ManifestOptions struct {
	Platform string
	Arch     string
}

// ValidatedFile 是校验通过后的安装包描述。
//
// Size 用指针：源实现没有 size 时返回 null（前端与作业机都读它）。
// SizeRaw 保留清单原始文本，供作业机按字符串口径传递。
type ValidatedFile struct {
	URL     string `json:"url"`
	Size    *int64 `json:"size"`
	Sha512  string `json:"sha512"`
	SizeRaw string `json:"-"`
}

// ValidatedManifest 是校验通过后的清单。
type ValidatedManifest struct {
	Version string         `json:"version"`
	File    *ValidatedFile `json:"file"`
	Notes   string         `json:"notes"`
}

// ManifestValidation 对应 validateLatestManifest 的返回面。
type ManifestValidation struct {
	OK       bool               `json:"ok"`
	Errors   []string           `json:"errors,omitempty"`
	Manifest *ValidatedManifest `json:"manifest,omitempty"`
}

// ValidateLatestManifest 对应 validateLatestManifest。
//
// 注意两处「提前返回」的语义：parsed 不是对象 → manifest-missing；
// 安装包缺失 → 只报 installer-missing 就返回（后面的 host/扩展名/摘要检查都跳过）。
func ValidateLatestManifest(parsed LatestManifest, options ManifestOptions) ManifestValidation {
	platform := options.Platform
	if platform == "" {
		platform = runtime.GOOS
	}
	arch := options.Arch
	if arch == "" {
		arch = runtime.GOARCH
	}
	// Electron 的 process.platform 是 win32；Go 是 windows。两个都认。
	onWindows := platform == "win32" || platform == "windows"

	errorsList := make([]string, 0, 4)
	version := strings.TrimSpace(parsed.Version)
	if !IsValidVersion(version) {
		errorsList = append(errorsList, "version-invalid")
	}
	file := parsed.File
	if file == nil || strings.TrimSpace(file.URL) == "" {
		errorsList = append(errorsList, "installer-missing")
		return ManifestValidation{OK: false, Errors: errorsList}
	}
	rawURL := file.URL
	if absoluteURLPattern.MatchString(rawURL) && !IsAllowedHost(rawURL) {
		errorsList = append(errorsList, "installer-host-not-allowed")
	}
	name := fileNameOf(rawURL)
	if onWindows && !latestInstallerPattern.MatchString(name) {
		errorsList = append(errorsList, "installer-extension")
	}
	if strings.Contains(rawURL, "..") || strings.Contains(rawURL, `\`) ||
		strings.Contains(name, "/") || strings.Contains(name, `\`) {
		errorsList = append(errorsList, "installer-name-unsafe")
	}

	lowerName := strings.ToLower(name)
	wantsArm := arch == "arm64"
	if strings.Contains(lowerName, "arm64") && !wantsArm {
		errorsList = append(errorsList, "arch-mismatch")
	}
	if strings.Contains(lowerName, "x64") && wantsArm {
		errorsList = append(errorsList, "arch-mismatch")
	}

	sizeRaw := strings.TrimSpace(file.Size)
	var size *int64
	if sizeRaw != "" {
		// 源实现：Number(file.size) 后要求 Number.isInteger(size) && size > 0。
		// Number 接受 "1e3"、前导空白等写法，因此这里也走浮点解析再判整数。
		number, err := strconv.ParseFloat(sizeRaw, 64)
		if err != nil || number != math.Trunc(number) || number <= 0 {
			errorsList = append(errorsList, "size-invalid")
		} else {
			value := int64(number)
			size = &value
		}
	}

	sha512Value := strings.TrimSpace(file.Sha512)
	if sha512Value == "" {
		errorsList = append(errorsList, "sha512-missing")
	} else if !IsValidSha512(sha512Value) {
		errorsList = append(errorsList, "sha512-invalid")
	}

	if len(errorsList) > 0 {
		return ManifestValidation{OK: false, Errors: errorsList}
	}
	return ManifestValidation{
		OK: true,
		Manifest: &ValidatedManifest{
			Version: version,
			File: &ValidatedFile{
				URL:     rawURL,
				Size:    size,
				Sha512:  sha512Value,
				SizeRaw: sizeRaw,
			},
			Notes: "",
		},
	}
}

// fileNameOf 对应 `url.split('?')[0].split('/').pop() || ”`。
func fileNameOf(rawURL string) string {
	withoutQuery := rawURL
	if index := strings.Index(withoutQuery, "?"); index >= 0 {
		withoutQuery = withoutQuery[:index]
	}
	if index := strings.LastIndex(withoutQuery, "/"); index >= 0 {
		return withoutQuery[index+1:]
	}
	return withoutQuery
}

// InstallerGateInput 对应 gateInstallerLaunch 的入参。
type InstallerGateInput struct {
	Buffer             []byte
	Sha512             string
	InstallerSignature string
	PublicKey          string
}

// InstallerGateVerdict 是安装包启动闸门的判决。
//
// 三个布尔量把「验过」「跳过」「拒绝」区分开，UI 因此能如实告诉用户
// 「本次更新未校验来源」，而不是把「没验」当成「验过」：
//
//	OK + SignatureVerified       配了公钥且验签通过
//	OK + SignatureSkipped        没配公钥，摘要已校验、签名跳过（SkipReason 说明原因）
//	!OK                          一律不启动安装包
type InstallerGateVerdict struct {
	OK                bool   `json:"ok"`
	Reason            string `json:"reason,omitempty"`
	SignatureVerified bool   `json:"signatureVerified,omitempty"`
	SignatureSkipped  bool   `json:"signatureSkipped,omitempty"`
	SkipReason        string `json:"signatureSkipReason,omitempty"`
}

// GateInstallerLaunch 是 gateInstallerLaunch 的三态版本（主控决策，2026-12-09）。
//
// 与源实现的差别：源实现把「没配公钥」直接判成 `no-public-key` 失败，于是
// install-update 永远停在 error（缺陷 D1）。现在按「签名可选、默认 fail-closed、
// 缺失时显式告知」处理：
//
//	空安装包                        → installer-missing（拒绝）
//	没有摘要                        → sha512-missing（拒绝）
//	摘要不符                        → sha512-mismatch（拒绝）
//	没配公钥（CHIRON_UPDATE_PUBKEY）→ 放行 + SignatureSkipped/SkipReason=no-public-key
//	配了公钥、没有签名              → missing-signature（拒绝，fail-closed 不变）
//	配了公钥、签名不过              → bad-signature / signature-error:*（拒绝）
//	配了公钥、签名通过              → 放行 + SignatureVerified
//
// 注意「跳过验签」不是「跳过完整性」：摘要校验在任何分支都先跑，没有摘要等于拒绝。
func GateInstallerLaunch(input InstallerGateInput) InstallerGateVerdict {
	if len(input.Buffer) == 0 {
		return InstallerGateVerdict{OK: false, Reason: "installer-missing"}
	}
	expected := strings.TrimSpace(input.Sha512)
	if expected == "" {
		return InstallerGateVerdict{OK: false, Reason: "sha512-missing"}
	}
	if !DigestMatches(input.Buffer, expected) {
		return InstallerGateVerdict{OK: false, Reason: "sha512-mismatch"}
	}
	// 公钥缺失 = 发布管线还没产签名：放行但**显式标记**，由 UI 告知用户。
	if strings.TrimSpace(input.PublicKey) == "" {
		return InstallerGateVerdict{
			OK:               true,
			SignatureSkipped: true,
			SkipReason:       "no-public-key",
		}
	}
	verdict := VerifySignature(input.Buffer, input.InstallerSignature, input.PublicKey)
	if !verdict.OK {
		return InstallerGateVerdict{OK: false, Reason: verdict.Reason}
	}
	return InstallerGateVerdict{OK: true, SignatureVerified: true}
}
