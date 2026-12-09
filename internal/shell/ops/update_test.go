package ops

// update_test.go：semver、latest.yml 解析、发布挑选，以及三条更新通道的端到端流程。
//
// 重点覆盖主控 2026-12-09 的三项决定：
//   - D2：`latest.yml` 路径「检查 → 安装」必须真的走到启动安装包（不许再 no-update）；
//   - D1：签名三态（验签通过 / 配了公钥没签名 → 拒绝 / 没配公钥 → 放行但显式标记）；
//   - D8：未设置 CHIRON_UPDATE_CHANNEL 时默认 stable，不主动推荐 rc 版。

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseSemver(t *testing.T) {
	strict := ParseSemver("v1.2.3-beta.1+build.7")
	if !strict.OK || strict.Major != 1 || strict.Minor != 2 || strict.Patch != 3 {
		t.Fatalf("严格解析失败：%+v", strict)
	}
	if strings.Join(strict.Prerelease, ".") != "beta.1" || strict.Build != "build.7" {
		t.Fatalf("预发布/构建号解析错：%+v", strict)
	}
	loose := ParseSemver("2")
	if !loose.OK || loose.Major != 2 || loose.Minor != 0 || loose.Patch != 0 {
		t.Fatalf("宽松解析失败：%+v", loose)
	}
	if parsed := ParseSemver("not-a-version"); parsed.OK {
		t.Fatalf("非法版本不该解析成功：%+v", parsed)
	}
	if !IsPrereleaseVersion("1.0.0-rc.1") || IsPrereleaseVersion("1.0.0") {
		t.Fatal("预发布判定不对")
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		left, right string
		want        int
	}{
		{"1.0.0", "1.0.0", 0},
		{"1.0.1", "1.0.0", 1},
		{"1.1.0", "1.2.0", -1},
		{"2.0.0", "1.9.9", 1},
		{"1.0.0", "1.0.0-rc.1", 1}, // 正式版高于预发布
		{"1.0.0-rc.1", "1.0.0-rc.2", -1},
		{"1.0.0-rc.1", "1.0.0-rc.1.1", -1},
		{"1.0.0-alpha", "1.0.0-beta", -1},
		{"1.0.0-2", "1.0.0-10", -1},    // 纯数字按数值比
		{"1.0.0-1", "1.0.0-alpha", -1}, // 数字串 < 字母串
		{"garbage", "1.0.0", 0},        // 解析失败按 0（源实现的宽松口径）
		{"v1.2.3", "1.2.3", 0},
	}
	for _, testCase := range cases {
		if got := CompareVersions(testCase.left, testCase.right); got != testCase.want {
			t.Fatalf("CompareVersions(%q,%q) = %d，期望 %d", testCase.left, testCase.right, got, testCase.want)
		}
	}
}

func TestComparePrereleaseIdentifier(t *testing.T) {
	if ComparePrereleaseIdentifier("2", "10") != -1 {
		t.Fatal("数字段应按数值比较")
	}
	if ComparePrereleaseIdentifier("1", "alpha") != -1 {
		t.Fatal("数字段应小于字母段")
	}
	if ComparePrereleaseIdentifier("alpha", "alpha") != 0 {
		t.Fatal("相同标识符应相等")
	}
	if ComparePrereleaseIdentifier("beta", "alpha") != 1 {
		t.Fatal("字母段应按字典序")
	}
}

const sampleLatestYML = `version: 1.4.0
files:
  - url: Chiron-Setup-1.4.0-x64.exe
    sha512: abcdef==
    size: 1234
  - url: Chiron-Setup-1.4.0-arm64.exe
    sha512: fedcba==
    size: 1240
path: Chiron-Setup-1.4.0-x64.exe
sha512: abcdef==
releaseDate: '2026-12-01T00:00:00.000Z'
`

func TestParseLatestYML(t *testing.T) {
	manifest := ParseLatestYML(sampleLatestYML)
	if manifest.Version != "1.4.0" {
		t.Fatalf("版本解析错：%q", manifest.Version)
	}
	if manifest.File == nil || manifest.File.URL != "Chiron-Setup-1.4.0-x64.exe" {
		t.Fatalf("应优先选 x64 安装包：%+v", manifest.File)
	}
	if manifest.File.Sha512 != "abcdef==" || manifest.File.Size != "1234" {
		t.Fatalf("摘要/大小解析错：%+v", manifest.File)
	}

	pathOnly := ParseLatestYML("version: 1.0.0\npath: Chiron-1.0.0.exe\n")
	if pathOnly.File == nil || pathOnly.File.URL != "Chiron-1.0.0.exe" || pathOnly.File.Sha512 != "" {
		t.Fatalf("path 回退失败：%+v", pathOnly.File)
	}

	noInstaller := ParseLatestYML("version: 1.0.0\nfiles:\n  - url: Chiron-1.0.0.zip\n")
	if noInstaller.Version != "1.0.0" || noInstaller.File != nil {
		t.Fatalf("非安装包不该被选中：%+v", noInstaller.File)
	}

	weirdIndent := ParseLatestYML("version: 1.0.0\nfiles:\n- url: a.exe\nsha512: deadbeef\n")
	if weirdIndent.File == nil || weirdIndent.File.URL != "a.exe" {
		t.Fatalf("顶层 url 行不该被漏掉：%+v", weirdIndent.File)
	}
	if weirdIndent.File.Sha512 != "" {
		t.Fatalf("顶层 sha512 不属于 files[] 项：%+v", weirdIndent.File)
	}
}

func TestPickLatestRelease(t *testing.T) {
	withManifest := func(tag string) GitHubRelease {
		return GitHubRelease{
			TagName: tag,
			HTMLURL: "https://github.com/JulyZ0/chiron-desktop/releases/tag/" + tag,
			Assets:  []GitHubReleaseAsset{{Name: "latest.yml"}, {Name: "Chiron-Setup-" + tag + "-x64.exe"}},
		}
	}
	releases := []GitHubRelease{
		withManifest("v1.2.0"),
		withManifest("v1.3.0"),
		{TagName: "v1.4.0", Draft: true, Assets: []GitHubReleaseAsset{{Name: "latest.yml"}}}, // 草稿
		{TagName: "v1.5.0", Assets: []GitHubReleaseAsset{{Name: "other.zip"}}},               // 没有清单
		withManifest("v2.0.0-rc.1"), // 预发布
	}

	// 空 channel 仍表示「允许预发布」——这是函数自身的契约（调用方的默认值是 stable，
	// 见 updateChannel 与 TestUpdateChannelDefault）。
	defaultPick := PickLatestRelease(releases, PickLatestReleaseOptions{Current: "1.0.0"})
	if defaultPick == nil || defaultPick.Tag != "v2.0.0-rc.1" {
		t.Fatalf("空 channel 应允许预发布：%+v", defaultPick)
	}
	stable := PickLatestRelease(releases, PickLatestReleaseOptions{Current: "1.0.0", Channel: "stable"})
	if stable == nil || stable.Tag != "v1.3.0" {
		t.Fatalf("stable 通道应选 v1.3.0：%+v", stable)
	}
	withPre := PickLatestRelease(releases, PickLatestReleaseOptions{Current: "1.0.0", Channel: "prerelease"})
	if withPre == nil || withPre.Tag != "v2.0.0-rc.1" {
		t.Fatalf("预发布通道应选 v2.0.0-rc.1：%+v", withPre)
	}
	if allowed := PickLatestRelease(releases, PickLatestReleaseOptions{Current: "1.0.0", AllowPrerelease: true}); allowed == nil || allowed.Tag != "v2.0.0-rc.1" {
		t.Fatalf("allowPrerelease 应生效：%+v", allowed)
	}
	if pinned := PickLatestRelease(releases, PickLatestReleaseOptions{Current: "1.0.0", Pin: "V1.2.0"}); pinned == nil || pinned.Tag != "v1.2.0" {
		t.Fatalf("指定版本应精确命中（大小写不敏感）：%+v", pinned)
	}
	if missing := PickLatestRelease(releases, PickLatestReleaseOptions{Pin: "v9.9.9"}); missing != nil {
		t.Fatalf("指定版本不存在应返回 nil：%+v", missing)
	}
	if withdrawn := PickLatestRelease(releases, PickLatestReleaseOptions{
		Current: "1.0.0", Channel: "stable", Withdrawn: []string{"v1.3.0"},
	}); withdrawn == nil || withdrawn.Tag != "v1.2.0" {
		t.Fatalf("已撤回版本应被跳过：%+v", withdrawn)
	}
	if notNewer := PickLatestRelease(releases, PickLatestReleaseOptions{Current: "1.3.0", Channel: "stable"}); notNewer != nil {
		t.Fatalf("当前已是最新应返回 nil：%+v", notNewer)
	}
	if empty := PickLatestRelease(nil, PickLatestReleaseOptions{}); empty != nil {
		t.Fatalf("空列表应返回 nil：%+v", empty)
	}
}

// TestUpdateChannelDefault 钉住 D8 的修法：未设置环境变量时默认 stable。
func TestUpdateChannelDefault(t *testing.T) {
	// 未设置：stable。
	t.Setenv(envUpdateChannel, "") // 先设再删，确保 LookupEnv 为 false
	if err := os.Unsetenv(envUpdateChannel); err != nil {
		t.Fatalf("清理环境变量失败：%v", err)
	}
	if got := updateChannel(); got != updateDefaultChannel {
		t.Fatalf("未设置时应默认 %q，得到 %q", updateDefaultChannel, got)
	}
	// 显式设为空串：允许预发布（空 channel 的语义）。
	t.Setenv(envUpdateChannel, "")
	if got := updateChannel(); got != "" {
		t.Fatalf("显式空串应保留空串，得到 %q", got)
	}
	// 显式 prerelease。
	t.Setenv(envUpdateChannel, "PRERELEASE")
	if got := updateChannel(); got != "prerelease" {
		t.Fatalf("应小写化为 prerelease，得到 %q", got)
	}
	// 显式 stable。
	t.Setenv(envUpdateChannel, " stable ")
	if got := updateChannel(); got != "stable" {
		t.Fatalf("应去空白后为 stable，得到 %q", got)
	}
}

// TestCheckUpdateDefaultChannelExcludesPrerelease 证明「全新安装不会推荐 rc」。
func TestCheckUpdateDefaultChannelExcludesPrerelease(t *testing.T) {
	server := newUpdateServer(t, "v1.1.0", "Chiron-Setup-1.1.0-x64.exe", []byte("installer"))
	server.noLatest = true
	// 列表里同时有稳定版与更高版本的 rc。
	server.releaseTags = []string{"v1.1.0", "v2.0.0-rc.1"}
	service, _ := newUpdateServiceFor(t, server, "1.0.0", true)
	// 未设置环境变量 → 默认 stable。
	t.Setenv(envUpdateChannel, "")
	if err := os.Unsetenv(envUpdateChannel); err != nil {
		t.Fatalf("清理环境变量失败：%v", err)
	}
	result := service.CheckUpdate()
	if !result.OK || !result.HasUpdate {
		t.Fatalf("应当发现稳定版更新：%+v", result)
	}
	if result.Latest != "1.1.0" {
		t.Fatalf("默认通道不该推荐 rc（得到 %q）", result.Latest)
	}
}

// updateServer 造一个「GitHub 形状」的更新源。
type updateServer struct {
	*httptest.Server
	repo      string
	tag       string
	assetName string
	payload   []byte
	manifest  string

	// redirectLatest=true 时 `/releases/latest/download/latest.yml` 会 302 到
	// `/releases/download/<tag>/latest.yml`（GitHub 的真实行为，D2 的 tag 来源）。
	redirectLatest bool
	// releaseTags 是发布列表返回的 tag（默认只含 tag）。
	releaseTags []string
	// signature 非空时在 `<asset>.sig` 提供它。
	signature string

	noLatest bool
	failList bool
	// requests 记录被请求过的路径（排障用）。
	requests []string
}

func newUpdateServer(t *testing.T, tag, assetName string, payload []byte) *updateServer {
	t.Helper()
	server := &updateServer{
		repo:      "JulyZ0/chiron-desktop",
		tag:       tag,
		assetName: assetName,
		payload:   payload,
	}
	server.manifest = fmt.Sprintf(
		"version: %s\nfiles:\n  - url: %s\n    sha512: %s\n    size: %d\n",
		strings.TrimPrefix(tag, "v"), assetName, Sha512Base64(payload), len(payload),
	)
	server.Server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		path := request.URL.Path
		server.requests = append(server.requests, path)
		switch {
		case strings.HasSuffix(path, "/releases/latest/download/latest.yml"):
			if server.noLatest {
				writer.WriteHeader(http.StatusNotFound)
				return
			}
			if server.redirectLatest {
				http.Redirect(writer, request, "/"+server.repo+"/releases/download/"+server.tag+"/latest.yml", http.StatusFound)
				return
			}
			_, _ = writer.Write([]byte(server.manifest))
		case path == "/repos/"+server.repo+"/releases" && request.URL.Query().Get("per_page") == "30":
			if server.failList {
				writer.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = writer.Write([]byte(server.releasesJSON()))
		case strings.Contains(path, "/releases/download/") && strings.HasSuffix(path, "latest.yml"):
			_, _ = writer.Write([]byte(server.manifest))
		case strings.HasSuffix(path, server.assetName+".sig"):
			if server.signature == "" {
				writer.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = writer.Write([]byte(server.signature))
		case strings.HasSuffix(path, server.assetName):
			_, _ = writer.Write(server.payload)
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// releasesJSON 生成发布列表 JSON。
func (s *updateServer) releasesJSON() string {
	tags := s.releaseTags
	if len(tags) == 0 {
		tags = []string{s.tag}
	}
	parts := make([]string, 0, len(tags))
	for _, tag := range tags {
		parts = append(parts, fmt.Sprintf(
			`{"tag_name":%q,"html_url":"https://github.com/%s/releases/tag/%s","assets":[{"name":"latest.yml"}]}`,
			tag, s.repo, tag,
		))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// newUpdateServiceFor 造一个指向假 GitHub 的 UpdateService。
func newUpdateServiceFor(t *testing.T, server *updateServer, version string, packaged bool) (*UpdateService, *opsEnv) {
	t.Helper()
	env := newTestEnv(t, version, packaged)
	env.httpClient = server.Client()
	env.openPath = func(string) error { return nil }
	service := NewUpdateService(env)
	service.webBase = server.URL
	service.apiBase = server.URL
	return service, env
}

func TestCheckUpdateUnpackaged(t *testing.T) {
	server := newUpdateServer(t, "v1.1.0", "Chiron-Setup-1.1.0-x64.exe", []byte("installer"))
	service, _ := newUpdateServiceFor(t, server, "1.0.0", false)
	result := service.CheckUpdate()
	if result.OK || result.Reason != "unpackaged" || result.Current != "1.0.0" {
		t.Fatalf("开发模式必须直接返回 unpackaged：%+v", result)
	}
}

func TestCheckUpdateFindsNewer(t *testing.T) {
	server := newUpdateServer(t, "v1.1.0", "Chiron-Setup-1.1.0-x64.exe", []byte("installer"))
	service, _ := newUpdateServiceFor(t, server, "1.0.0", true)
	result := service.CheckUpdate()
	if !result.OK || !result.HasUpdate {
		t.Fatalf("应发现新版本：%+v", result)
	}
	if result.Latest != "1.1.0" || result.Current != "1.0.0" {
		t.Fatalf("版本字段不对：%+v", result)
	}
	if !strings.Contains(result.ReleaseURL, "/releases/latest") {
		t.Fatalf("releaseUrl 应指向发布页：%q", result.ReleaseURL)
	}
}

func TestCheckUpdateUpToDate(t *testing.T) {
	server := newUpdateServer(t, "v1.0.0", "Chiron-Setup-1.0.0-x64.exe", []byte("installer"))
	service, _ := newUpdateServiceFor(t, server, "1.0.0", true)
	result := service.CheckUpdate()
	if !result.OK || result.HasUpdate {
		t.Fatalf("同版本不该报有更新：%+v", result)
	}
}

func TestCheckUpdateFallsBackToReleaseList(t *testing.T) {
	server := newUpdateServer(t, "v1.2.0", "Chiron-Setup-1.2.0-x64.exe", []byte("installer"))
	server.noLatest = true
	service, _ := newUpdateServiceFor(t, server, "1.0.0", true)
	result := service.CheckUpdate()
	if !result.OK || !result.HasUpdate || result.Latest != "1.2.0" {
		t.Fatalf("latest.yml 404 时应走发布列表回退：%+v", result)
	}
	if !strings.Contains(result.ReleaseURL, "releases/tag/v1.2.0") {
		t.Fatalf("回退路径应给出具体发布页：%q", result.ReleaseURL)
	}
}

func TestCheckUpdateNetworkFailure(t *testing.T) {
	server := newUpdateServer(t, "v1.2.0", "a-x64.exe", []byte("x"))
	server.noLatest = true
	server.failList = true
	service, _ := newUpdateServiceFor(t, server, "1.0.0", true)
	result := service.CheckUpdate()
	if result.OK || result.Reason != "not-published" {
		t.Fatalf("两条链路都失败时应报 not-published：%+v", result)
	}
	if !strings.Contains(result.Message, "请到发布页手动下载") {
		t.Fatalf("失败文案应给出发布页：%q", result.Message)
	}
}

func TestCheckUpdateInvalidManifest(t *testing.T) {
	server := newUpdateServer(t, "v1.1.0", "Chiron-Setup-1.1.0-x64.exe", []byte("installer"))
	server.manifest = "version: 1.1.0\nfiles:\n  - url: Chiron-Setup-1.1.0-x64.exe\n    sha512: notbase64\n"
	service, _ := newUpdateServiceFor(t, server, "1.0.0", true)
	result := service.CheckUpdate()
	if result.OK || result.Reason != "manifest-invalid" {
		t.Fatalf("坏清单应报 manifest-invalid：%+v", result)
	}
	if !strings.Contains(result.Message, "sha512-invalid") {
		t.Fatalf("错误文案应列出具体原因：%q", result.Message)
	}
}

func TestInstallUpdateWithoutCheck(t *testing.T) {
	server := newUpdateServer(t, "v1.1.0", "Chiron-Setup-1.1.0-x64.exe", []byte("installer"))
	service, _ := newUpdateServiceFor(t, server, "1.0.0", true)
	result := service.InstallUpdate()
	if result.OK || result.Reason != "no-update" {
		t.Fatalf("没检查过更新时应报 no-update：%+v", result)
	}
}

// TestInstallViaManifestOnlyPath 是 D2 的验收用例：`latest.yml` 发现更新 → 安装，
// 必须真的下载、校验并把安装包交给系统外壳（不再出现 no-update）。
//
// 同时覆盖 D1 的第三分支（没配公钥 → 放行 + 显式标记 signatureSkipped）。
func TestInstallViaManifestOnlyPath(t *testing.T) {
	payload := []byte("fake-installer-bytes")
	server := newUpdateServer(t, "v1.1.0", "Chiron-Setup-1.1.0-x64.exe", payload)
	server.redirectLatest = true // GitHub 真实行为：latest/download → download/<tag>
	service, env := newUpdateServiceFor(t, server, "1.0.0", true)

	launched := newInstallerRecorder(t)
	env.openPath = launched.open
	t.Setenv(envUpdatePublicKey, "") // 没配公钥

	check := service.CheckUpdate()
	if !check.OK || !check.HasUpdate {
		t.Fatalf("最新清单路径应发现更新：%+v", check)
	}
	start := service.InstallUpdate()
	if !start.OK || !start.Started {
		t.Fatalf("安装必须真的开始（D2 修法后不该再 no-update）：%+v", start)
	}
	final := waitForJobSettled(t, service)
	if final.State != UpdateStateReady {
		t.Fatalf("没配公钥时应当放行并落到 ready：%+v", final)
	}
	if !final.SignatureSkipped || final.SignatureVerified {
		t.Fatalf("必须显式标记「跳过验签」：%+v", final)
	}
	if final.SignatureSkipReason != "no-public-key" {
		t.Fatalf("跳过原因应为 no-public-key：%q", final.SignatureSkipReason)
	}
	// 作业 URL 必须钉在具体 tag 上（tag 来自跳转链）。
	dir, _ := env.userData()
	if !strings.Contains(final.URL, "/releases/download/v1.1.0/") {
		t.Fatalf("作业 URL 应该钉住真实 tag：%q", final.URL)
	}
	launched.assertLaunchedWith(t, filepath.Join(dir, updateDirName, "1.1.0", "Chiron-Setup-1.1.0-x64.exe"), payload)
	if encoded, err := json.Marshal(final); err == nil {
		t.Logf("最终作业状态（无公钥分支）：%s", encoded)
	}
	t.Logf("已交给系统外壳的安装包：%v", launched.paths)
}

// TestInstallSignedVerified 是 D1 的第一分支：配了公钥、作业带签名 → 验签通过。
func TestInstallSignedVerified(t *testing.T) {
	payload := []byte("signed-installer-bytes")
	server := newUpdateServer(t, "v1.1.0", "Chiron-Setup-1.1.0-x64.exe", payload)
	publicKey, privateKey := mustEd25519(t)
	server.signature = ed25519Sign(t, privateKey, payload)
	t.Setenv(envUpdatePublicKey, base64SPKI(t, publicKey))

	service, env := newUpdateServiceFor(t, server, "1.0.0", true)
	launched := newInstallerRecorder(t)
	env.openPath = launched.open

	if check := service.CheckUpdate(); !check.HasUpdate {
		t.Fatalf("前置检查失败：%+v", check)
	}
	if start := service.InstallUpdate(); !start.OK {
		t.Fatalf("安装应当启动：%+v", start)
	}
	final := waitForJobSettled(t, service)
	if final.State != UpdateStateReady {
		t.Fatalf("签名齐备时应当 ready：%+v", final)
	}
	if !final.SignatureVerified || final.SignatureSkipped {
		t.Fatalf("必须标记「验签通过」且未跳过：%+v", final)
	}
	if final.Signature == "" {
		t.Fatal("作业里必须带着签名原文（installerSignature 不能再是空串）")
	}
	if len(launched.paths) != 1 {
		t.Fatalf("应当启动一次安装包，实际 %d 次", len(launched.paths))
	}
	if encoded, err := json.Marshal(final); err == nil {
		t.Logf("最终作业状态（验签通过分支）：%s", encoded)
	}
	t.Logf("已交给系统外壳的安装包：%v", launched.paths)
}

// TestInstallKeyWithoutSignatureRefused 是 D1 的第二分支：配了公钥但没有签名 → 拒绝。
func TestInstallKeyWithoutSignatureRefused(t *testing.T) {
	payload := []byte("unsigned-installer")
	server := newUpdateServer(t, "v1.1.0", "Chiron-Setup-1.1.0-x64.exe", payload)
	publicKey, _ := mustEd25519(t)
	t.Setenv(envUpdatePublicKey, base64SPKI(t, publicKey)) // 服务端没有 .sig

	service, env := newUpdateServiceFor(t, server, "1.0.0", true)
	launched := newInstallerRecorder(t)
	env.openPath = launched.open

	if check := service.CheckUpdate(); !check.HasUpdate {
		t.Fatalf("前置检查失败：%+v", check)
	}
	if start := service.InstallUpdate(); !start.OK {
		t.Fatalf("安装应当启动：%+v", start)
	}
	final := waitForJobSettled(t, service)
	if final.State != UpdateStateError {
		t.Fatalf("配了公钥但没签名必须拒绝（fail-closed）：%+v", final)
	}
	if !strings.Contains(final.Message, "missing-signature") {
		t.Fatalf("拒绝原因应为 missing-signature：%q", final.Message)
	}
	if len(launched.paths) != 0 {
		t.Fatalf("被拒绝的安装包不能交给 shell：%v", launched.paths)
	}
}

// TestInstallTagFallbackUsesLatestForm 覆盖 D2 的兜底形态：
// 跳转链里没有 tag、发布列表也反查不到 → 作业 URL 用 `releases/latest/download/…`，
// validJob 必须认这种形态，否则又会退化成 no-update。
func TestInstallTagFallbackUsesLatestForm(t *testing.T) {
	payload := []byte("fallback-installer")
	server := newUpdateServer(t, "v1.1.0", "Chiron-Setup-1.1.0-x64.exe", payload)
	// 列表里只有一个对不上的版本 → 反查失败；latest.yml 也不跳转 → 没有 tag 线索。
	server.releaseTags = []string{"v9.9.9"}
	service, env := newUpdateServiceFor(t, server, "1.0.0", true)
	launched := newInstallerRecorder(t)
	env.openPath = launched.open
	t.Setenv(envUpdatePublicKey, "")

	if check := service.CheckUpdate(); !check.HasUpdate {
		t.Fatalf("前置检查失败：%+v", check)
	}
	if start := service.InstallUpdate(); !start.OK {
		t.Fatalf("tag 未知时也必须能安装（兜底形态）：%+v", start)
	}
	final := waitForJobSettled(t, service)
	if final.State != UpdateStateReady {
		t.Fatalf("兜底形态应走到 ready：%+v", final)
	}
	if !strings.Contains(final.URL, "/releases/latest/download/") {
		t.Fatalf("兜底形态的 URL 应走 latest/download：%q", final.URL)
	}
	if len(launched.paths) != 1 {
		t.Fatalf("应当启动一次安装包，实际 %d 次", len(launched.paths))
	}
}

// TestInstallRejectsBadSignature 覆盖签名存在的负面分支：签名与内容不匹配。
func TestInstallRejectsBadSignature(t *testing.T) {
	payload := []byte("tampered-installer")
	server := newUpdateServer(t, "v1.1.0", "Chiron-Setup-1.1.0-x64.exe", payload)
	publicKey, privateKey := mustEd25519(t)
	server.signature = ed25519Sign(t, privateKey, []byte("another-payload"))
	t.Setenv(envUpdatePublicKey, base64SPKI(t, publicKey))

	service, env := newUpdateServiceFor(t, server, "1.0.0", true)
	launched := newInstallerRecorder(t)
	env.openPath = launched.open
	if check := service.CheckUpdate(); !check.HasUpdate {
		t.Fatalf("前置检查失败：%+v", check)
	}
	if start := service.InstallUpdate(); !start.OK {
		t.Fatalf("安装应当启动：%+v", start)
	}
	final := waitForJobSettled(t, service)
	if final.State != UpdateStateError || !strings.Contains(final.Message, "bad-signature") {
		t.Fatalf("签名不匹配必须拒绝：%+v", final)
	}
	if len(launched.paths) != 0 {
		t.Fatal("验签失败的安装包不能交给 shell")
	}
}

func TestUpdateStatusLoadsPausedState(t *testing.T) {
	server := newUpdateServer(t, "v1.1.0", "Chiron-Setup-1.1.0-x64.exe", []byte("x"))
	service, env := newUpdateServiceFor(t, server, "1.0.0", true)
	dir, _ := env.userData()
	writeFile(t, dir, filepath.Join(updateDirName, updateStateFileName), fmt.Sprintf(
		`{"state":"downloading","version":"1.1.0","asset":"Chiron-Setup-1.1.0-x64.exe","url":%q,"sha512":"%s"}`,
		server.URL+"/"+server.repo+"/releases/download/v1.1.0/Chiron-Setup-1.1.0-x64.exe",
		Sha512Base64([]byte("x")),
	))
	status := service.UpdateStatus()
	if status.State != UpdateStatePaused {
		t.Fatalf("进行中的状态读回应降级为 paused：%+v", status)
	}
	if status.Version != "1.1.0" {
		t.Fatalf("版本应读回：%+v", status)
	}
}

func TestUpdateStatusIgnoresTamperedState(t *testing.T) {
	server := newUpdateServer(t, "v1.1.0", "Chiron-Setup-1.1.0-x64.exe", []byte("x"))
	service, env := newUpdateServiceFor(t, server, "1.0.0", true)
	dir, _ := env.userData()
	writeFile(t, dir, filepath.Join(updateDirName, updateStateFileName),
		`{"state":"downloading","version":"1.1.0","asset":"x.exe","url":"https://evil.example.com/x.exe","sha512":"x"}`)
	if status := service.UpdateStatus(); status.State != UpdateStateIdle {
		t.Fatalf("被篡改的 state.json 必须被忽略：%+v", status)
	}
	// 只换成同仓库的 latest 形态：属于允许的兜底形态。
	writeFile(t, dir, filepath.Join(updateDirName, updateStateFileName), fmt.Sprintf(
		`{"state":"downloading","version":"1.1.0","asset":"x.exe","url":%q,"sha512":"%s"}`,
		server.URL+"/"+server.repo+"/releases/latest/download/x.exe", Sha512Base64([]byte("x")),
	))
	if status := service.UpdateStatus(); status.State != UpdateStatePaused {
		t.Fatalf("latest 形态的作业 URL 应被接受：%+v", status)
	}
}

func TestUpdateStatusIdle(t *testing.T) {
	server := newUpdateServer(t, "v1.1.0", "a-x64.exe", []byte("x"))
	service, _ := newUpdateServiceFor(t, server, "1.0.0", true)
	if status := service.UpdateStatus(); status.State != UpdateStateIdle {
		t.Fatalf("没有作业时应是 idle：%+v", status)
	}
}

func TestTagFromRedirects(t *testing.T) {
	const repo = "JulyZ0/chiron-desktop"
	cases := []struct {
		name string
		hops []string
		want string
	}{
		{
			name: "普通跳转链",
			hops: []string{
				"https://github.com/" + repo + "/releases/latest/download/latest.yml",
				"https://github.com/" + repo + "/releases/download/v1.1.0/latest.yml",
				"https://objects.githubusercontent.com/blob/x",
			},
			want: "v1.1.0",
		},
		{
			name: "转义 tag",
			hops: []string{"https://github.com/" + repo + "/releases/download/v1.1.0%2B2/latest.yml"},
			want: "v1.1.0+2",
		},
		{
			name: "没有 tag 线索",
			hops: []string{"https://github.com/" + repo + "/releases/latest/download/latest.yml"},
			want: "",
		},
		{
			name: "别的仓库不认",
			hops: []string{"https://github.com/other/repo/releases/download/v1.0.0/latest.yml"},
			want: "",
		},
		{name: "空链", hops: nil, want: ""},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := tagFromRedirects(testCase.hops, repo); got != testCase.want {
				t.Fatalf("tag 期望 %q，得到 %q", testCase.want, got)
			}
		})
	}
}

func TestEscapePathSegment(t *testing.T) {
	if got := escapePathSegment("1.2.3-beta.1"); got != "1.2.3-beta.1" {
		t.Fatalf("点与连字符不该被转义：%q", got)
	}
	if got := escapePathSegment("a b/c"); got != "a%20b%2Fc" {
		t.Fatalf("空格与斜杠必须转义：%q", got)
	}
	if got := ManifestURLForTag("o/r", "v1 0"); !strings.HasSuffix(got, "/v1%200/latest.yml") {
		t.Fatalf("清单地址转义错：%q", got)
	}
	if got := InstallerURLForTag("o/r", "", "a.exe"); got != "https://github.com/o/r/releases/latest/download/a.exe" {
		t.Fatalf("无 tag 时应指向 latest：%q", got)
	}
	if got := InstallerURLForTag("o/r", "v1.0.0", "a.exe"); got != "https://github.com/o/r/releases/download/v1.0.0/a.exe" {
		t.Fatalf("带 tag 的安装包地址错：%q", got)
	}
}

// ── 测试替身 ──────────────────────────────────────────────────────────────

// installerRecorder 记录「安装包被交给 shell」这件事，并校验落地文件的内容。
type installerRecorder struct {
	paths []string
}

func newInstallerRecorder(t *testing.T) *installerRecorder {
	t.Helper()
	return &installerRecorder{}
}

func (r *installerRecorder) open(path string) error {
	r.paths = append(r.paths, path)
	return nil
}

// assertLaunchedWith 断言启动路径与内容。
func (r *installerRecorder) assertLaunchedWith(t *testing.T, wantPath string, wantBytes []byte) {
	t.Helper()
	if len(r.paths) != 1 {
		t.Fatalf("应当启动一次安装包，实际 %d 次：%v", len(r.paths), r.paths)
	}
	if r.paths[0] != wantPath {
		t.Fatalf("启动路径应为 %s，得到 %s", wantPath, r.paths[0])
	}
	got, err := os.ReadFile(wantPath)
	if err != nil {
		t.Fatalf("读安装包失败：%v", err)
	}
	if string(got) != string(wantBytes) {
		t.Fatalf("安装包内容不一致：%q", got)
	}
}

// waitForJobSettled 轮询作业状态直到不再是进行中。
func waitForJobSettled(t *testing.T, service *UpdateService) UpdateJobStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		status := service.UpdateStatus()
		switch status.State {
		case UpdateStateDownloading, UpdateStateVerifying, UpdateStateLaunching:
			time.Sleep(20 * time.Millisecond)
			continue
		default:
			return status
		}
	}
	t.Fatalf("更新作业超时未收敛：%+v", service.UpdateStatus())
	return UpdateJobStatus{}
}

// mustEd25519 生成一对测试密钥。
func mustEd25519(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("生成密钥失败：%v", err)
	}
	return publicKey, privateKey
}

// base64SPKI 把公钥编码成 DER/SPKI 的 base64（与 CHIRON_UPDATE_PUBKEY 同格式）。
func base64SPKI(t *testing.T, publicKey ed25519.PublicKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(publicKey)
	if err != nil {
		t.Fatalf("编码公钥失败：%v", err)
	}
	return base64.StdEncoding.EncodeToString(der)
}

// ed25519Sign 返回 payload 的 base64 签名。
func ed25519Sign(t *testing.T, privateKey ed25519.PrivateKey, payload []byte) string {
	t.Helper()
	return base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, payload))
}

// assertJobJSON 校验作业快照的字段名（前端按这些名字读）。
func assertJobJSON(t *testing.T, status UpdateJobStatus) {
	t.Helper()
	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("反序列化失败：%v", err)
	}
	if _, ok := decoded["state"]; !ok {
		t.Fatalf("作业快照缺 state：%s", encoded)
	}
}
