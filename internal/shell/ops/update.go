package ops

// update.go 迁移 update-check.cjs（166 行）+ main.cjs 里的更新作业机（1867-2235）。
//
// 三条通道：
//
//	desktop:check-update  → UpdateService.CheckUpdate
//	desktop:install-update → UpdateService.InstallUpdate
//	desktop:update-status  → UpdateService.UpdateStatus
//
// ── 为什么不用 Wails 自带的 pkg/updater ──────────────────────────────────────
//
// 02-shell.md 允许二选一，这里选「自实现」并记录放弃/规避了哪些能力（实测依据
// $GOMODCACHE/github.com/wailsapp/wails/v3@v3.1.0/pkg/updater）：
//
//  1. 它的换装模型与本项目不兼容。`updater.Restart` 先把下载到的文件
//     `replaceTarget(target,newPath)` 覆盖**当前可执行文件**再重启（helper_windows.go:132），
//     而本项目的发布物是 NSIS 安装包（latest.yml 里的 *.exe 安装器），语义是
//     「由系统外壳执行安装器」，不是「替换正在运行的 exe」。照它做会把 chiron-desktop.exe
//     换成 Setup.exe。源实现走的是 `shell.openPath(final)`（main.cjs:2099）。
//  2. 它不读 latest.yml。providers/github 打的是 /releases/latest 与资产名启发式
//     （github.go:116-135），而本项目用 electron-updater 的 latest.yml 拿版本 + sha512
//     + 安装包文件名，并且要求清单来自白名单主机（update-manifest.cjs:4）。
//     换成 GitHub API 会丢掉 sha512（安装包完整性）这一层。
//  3. 它没有本项目需要的发布筛选旋钮：CHIRON_UPDATE_CHANNEL / WITHDRAWN / PIN
//     （main.cjs:1921-1926）在 pickLatestRelease 里是显式语义，updater.Config 只有单个 Channel 串。
//  4. 它的 UI 模型是自开窗口（CheckAndInstall 会开 updater 窗口，或 WindowNone 静默），
//     本项目是前端自己画设置页，Go 只回 `{ok,current,latest,hasUpdate,releaseUrl}`。
//     用它的窗口等于改产品交互。
//  5. `DownloadAndInstall` 在 v3.1.0 只「staging 已校验文件」，真正的 swap 在后续 commit
//     （updater.go 注释原文），Restart 之前必须先 Ready；这套状态机与前端
//     UpdateJobState（idle/downloading/paused/verifying/launching/ready/error）对不上。
//
// 保留下来的东西：源实现的「断点续传 + sha512 校验 + 作业状态落盘 + 缓存安装包复用」，
// 一条都没减。放弃的是 pkg/updater 的「helper 进程换装」——对本项目的安装包分发方式
// 不适用（理由见上）。签名策略两边一致：都用「配了公钥就 fail-closed」，
// 差别只在 pkg/updater 的 PublicKey 是编译期常量，而本项目走 CHIRON_UPDATE_PUBKEY
// 环境变量（发布管线还没产签名，见 D1）。
//
// ── 相对 Electron 的三处**修复**（主控决策 2026-12-09，其余行为保持等价） ──────
//
//	D1 作业不再缺签名：`<asset>.sig` 会被抓取并带进作业；公钥缺失时放行但显式标
//	   signatureSkipped，不再出现「永远启动不了安装包」。
//	D2 `latest.yml` 路径也能安装：从 302 跳转链（或发布列表）解出真实 tag 把作业 URL
//	   钉在具体版本上；万一都解不出，`releases/latest/download/…` 形态也被 validJob 接受。
//	D8 未设置 CHIRON_UPDATE_CHANNEL 时默认 stable，不再默认推荐 rc 版。

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/config/brand"
	"github.com/JulyZ0/chiron-desktop/internal/config/endpoints"
	versioninfo "github.com/JulyZ0/chiron-desktop/internal/version"
)

const (
	// defaultUpdateRepo 对应 main.cjs:1867（CHIRON_UPDATE_REPO 可覆盖）。
	defaultUpdateRepo = brand.RepoSlug

	envUpdateRepo      = "CHIRON_UPDATE_REPO"
	envUpdateChannel   = "CHIRON_UPDATE_CHANNEL"
	envUpdateWithdrawn = "CHIRON_UPDATE_WITHDRAWN"
	envUpdatePin       = "CHIRON_UPDATE_PIN"
	envUpdatePublicKey = "CHIRON_UPDATE_PUBKEY"

	// 更新作业状态，与前端 UpdateJobState 一一对应。
	UpdateStateIdle        = "idle"
	UpdateStateDownloading = "downloading"
	UpdateStatePaused      = "paused"
	UpdateStateVerifying   = "verifying"
	UpdateStateLaunching   = "launching"
	UpdateStateReady       = "ready"
	UpdateStateError       = "error"

	updateStateFileName = "state.json"
	updateDirName       = "updates"
	// updateStatePersistInterval 对应 persistUpdateJob 的 1000ms 节流。
	updateStatePersistInterval = time.Second
	// updateDownloadBufferSize 是下载写入缓冲。
	updateDownloadBufferSize = 64 * 1024
	// updateFetchSignatureTimeout 是取 `<asset>.sig` 的超时：签名是可选件，
	// 取不到不影响更新，所以给一个短超时，别把检查更新的等待时间拖长。
	updateFetchSignatureTimeout = 5 * time.Second
	// maxSignatureBytes 限制签名文本大小（Ed25519 的 base64 只有 88 字节）。
	maxSignatureBytes = 4 * 1024
	// updateDefaultChannel 是未设置 CHIRON_UPDATE_CHANNEL 时的通道（缺陷 D8 的修法）。
	updateDefaultChannel = "stable"
)

// updateRepo 对应 `process.env.CHIRON_UPDATE_REPO || 'JulyZ0/chiron-desktop'`。
func updateRepo() string {
	if repo := strings.TrimSpace(os.Getenv(envUpdateRepo)); repo != "" {
		return repo
	}
	return defaultUpdateRepo
}

// ── semver（update-check.cjs:37-105） ──────────────────────────────────────

var (
	semverStrictPattern = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+([0-9A-Za-z.-]+))?$`)
	semverLoosePattern  = regexp.MustCompile(`^(\d+)(?:\.(\d+))?(?:\.(\d+))?(?:-([0-9A-Za-z.-]+))?(?:\+([0-9A-Za-z.-]+))?$`)
)

// Semver 是 parseSemver 的返回面。
type Semver struct {
	OK         bool     `json:"ok"`
	Raw        string   `json:"raw"`
	Major      int      `json:"major"`
	Minor      int      `json:"minor"`
	Patch      int      `json:"patch"`
	Prerelease []string `json:"prerelease"`
	Build      string   `json:"build"`
}

// ParseSemver 对应 parseSemver：先严格三段，再宽松一段（缺省补 0），都不中即 ok=false。
//
// 解析前先归一化：构建版本常带 git describe 痕迹（`-2-g<hash>` / `-dirty`），
// semver 解析器不认识它们。不归一化的后果有两个，都实测过：
//   - 解析失败 → CompareVersions 走「任一侧失败返回 0」的宽松口径 → 永远判已是最新；
//   - 把 `2-g4acab446` 当 prerelease → 脏构建永远"比自己的 tag 还旧"。
func ParseSemver(input string) Semver {
	text := versioninfo.Normalize(input)
	if match := semverStrictPattern.FindStringSubmatch(text); match != nil {
		return Semver{
			OK:         true,
			Raw:        text,
			Major:      atoiOrZero(match[1]),
			Minor:      atoiOrZero(match[2]),
			Patch:      atoiOrZero(match[3]),
			Prerelease: splitPrerelease(match[4]),
			Build:      match[5],
		}
	}
	if match := semverLoosePattern.FindStringSubmatch(text); match != nil {
		return Semver{
			OK:         true,
			Raw:        text,
			Major:      atoiOrZero(match[1]),
			Minor:      atoiOrZero(match[2]),
			Patch:      atoiOrZero(match[3]),
			Prerelease: splitPrerelease(match[4]),
			Build:      match[5],
		}
	}
	return Semver{OK: false, Raw: text}
}

func atoiOrZero(text string) int {
	if text == "" {
		return 0
	}
	value, err := strconv.Atoi(text)
	if err != nil {
		return 0
	}
	return value
}

func splitPrerelease(text string) []string {
	if text == "" {
		return []string{}
	}
	return strings.Split(text, ".")
}

// IsPrereleaseVersion 对应 isPrereleaseVersion。
func IsPrereleaseVersion(input string) bool {
	parsed := ParseSemver(input)
	return parsed.OK && len(parsed.Prerelease) > 0
}

// ComparePrereleaseIdentifier 对应 comparePrereleaseIdentifier：
// 纯数字按数值比，数字串 < 字母串，其余按字典序。
func ComparePrereleaseIdentifier(a, b string) int {
	aNumeric := isDigits(a)
	bNumeric := isDigits(b)
	if aNumeric && bNumeric {
		left := atoiOrZero(a)
		right := atoiOrZero(b)
		switch {
		case left == right:
			return 0
		case left > right:
			return 1
		default:
			return -1
		}
	}
	if aNumeric {
		return -1
	}
	if bNumeric {
		return 1
	}
	if a == b {
		return 0
	}
	if a > b {
		return 1
	}
	return -1
}

func isDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

// CompareVersions 对应 compareVersions：任一侧解析失败返回 0（源实现的宽松口径，
// 不因为「版本号写坏了」就当成有更新）。
func CompareVersions(a, b string) int {
	x := ParseSemver(a)
	y := ParseSemver(b)
	if !x.OK || !y.OK {
		return 0
	}
	for _, pair := range [][2]int{{x.Major, y.Major}, {x.Minor, y.Minor}, {x.Patch, y.Patch}} {
		if pair[0] != pair[1] {
			if pair[0] > pair[1] {
				return 1
			}
			return -1
		}
	}
	xp := x.Prerelease
	yp := y.Prerelease
	if len(xp) == 0 && len(yp) == 0 {
		return 0
	}
	// 有预发布号的更低（1.0.0-rc < 1.0.0）。
	if len(xp) == 0 {
		return 1
	}
	if len(yp) == 0 {
		return -1
	}
	length := len(xp)
	if len(yp) > length {
		length = len(yp)
	}
	for i := 0; i < length; i++ {
		if i >= len(xp) {
			return -1
		}
		if i >= len(yp) {
			return 1
		}
		if delta := ComparePrereleaseIdentifier(xp[i], yp[i]); delta != 0 {
			return delta
		}
	}
	return 0
}

// ── latest.yml（update-check.cjs:1-35） ────────────────────────────────────

// LatestFile 对应 latest.yml 里的一个 files[] 条目。
//
// 源实现把 size/sha512 都当字符串收（YAML 里 may 是数字），校验时才转 Number，
// 这里保留字符串，避免 "12" 与 12 的差异丢失信息。
type LatestFile struct {
	URL    string `json:"url"`
	Sha512 string `json:"sha512,omitempty"`
	Size   string `json:"size,omitempty"`
}

// LatestManifest 对应 parseLatestYml 的返回：version + 选中的安装包。
type LatestManifest struct {
	Version string      `json:"version"`
	File    *LatestFile `json:"file"`
}

var (
	latestTopLinePattern   = regexp.MustCompile(`^([A-Za-z0-9_]+):\s*(.*)$`)
	latestItemURLPattern   = regexp.MustCompile(`^\s*-\s*url:\s*(.*)$`)
	latestItemFieldPattern = regexp.MustCompile(`^\s+(sha512|size):\s*(.*)$`)
	latestInstallerPattern = regexp.MustCompile(`(?i)\.(exe|msi)$`)
	latestX64Pattern       = regexp.MustCompile(`(?i)x64`)
)

// trimYAMLValue 对应 `.trim().replace(/^['"]|['"]$/g, ”)`：去空白 + 去一层引号。
func trimYAMLValue(value string) string {
	trimmed := strings.TrimSpace(value)
	trimmed = strings.TrimPrefix(trimmed, "'")
	trimmed = strings.TrimPrefix(trimmed, `"`)
	trimmed = strings.TrimSuffix(trimmed, "'")
	trimmed = strings.TrimSuffix(trimmed, `"`)
	return trimmed
}

// ParseLatestYML 逐行迁移 parseLatestYml。
//
// 为什么不用 yaml.v3：源实现是手写行解析，只认顶层 `key:`、`  - url:`、
// `    sha512|size:` 三种行，缩进写歪的行会被忽略而不是解析成嵌套结构。
// 换成真正的 YAML 解析器会让「缩进错的清单」从「被忽略」变成「被接受或报错」，
// 那样 manifest 校验的输入就变了。这里保留行解析器，逐条对齐。
func ParseLatestYML(text string) LatestManifest {
	version := ""
	path := ""
	files := make([]*LatestFile, 0, 2)
	var current *LatestFile
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, " \t\r")
		if top := latestTopLinePattern.FindStringSubmatch(line); top != nil {
			key := top[1]
			value := trimYAMLValue(top[2])
			switch key {
			case "version":
				version = value
			case "path":
				path = value
			case "files":
				current = nil
			}
			continue
		}
		if item := latestItemURLPattern.FindStringSubmatch(line); item != nil {
			current = &LatestFile{URL: trimYAMLValue(item[1])}
			files = append(files, current)
			continue
		}
		if field := latestItemFieldPattern.FindStringSubmatch(line); field != nil && current != nil {
			value := trimYAMLValue(field[2])
			switch field[1] {
			case "sha512":
				current.Sha512 = value
			case "size":
				current.Size = value
			}
		}
	}
	installers := make([]*LatestFile, 0, len(files))
	for _, file := range files {
		if file.URL != "" && latestInstallerPattern.MatchString(file.URL) {
			installers = append(installers, file)
		}
	}
	var chosen *LatestFile
	for _, file := range installers {
		if latestX64Pattern.MatchString(file.URL) {
			chosen = file
			break
		}
	}
	if chosen == nil && len(installers) > 0 {
		chosen = installers[0]
	}
	if chosen == nil && path != "" {
		return LatestManifest{Version: version, File: &LatestFile{URL: path, Sha512: ""}}
	}
	return LatestManifest{Version: version, File: chosen}
}

// ── 发布列表挑选（update-check.cjs:106-155） ───────────────────────────────

// GitHubReleaseAsset / GitHubRelease 只取挑选所需的字段。
type GitHubReleaseAsset struct {
	Name string `json:"name"`
}

type GitHubRelease struct {
	TagName    string               `json:"tag_name"`
	HTMLURL    string               `json:"html_url"`
	Draft      bool                 `json:"draft"`
	Prerelease bool                 `json:"prerelease"`
	Assets     []GitHubReleaseAsset `json:"assets"`
}

// ReleaseCandidate 是 pickLatestRelease 的产物。
type ReleaseCandidate struct {
	Tag         string `json:"tag"`
	HTMLURL     string `json:"htmlUrl"`
	Prerelease  bool   `json:"prerelease"`
	HasManifest bool   `json:"hasManifest"`
}

// PickLatestReleaseOptions 对应 pickLatestRelease 的 options。
type PickLatestReleaseOptions struct {
	Channel         string
	AllowPrerelease bool
	Withdrawn       []string
	Pin             string
	Current         string
}

// normalizeReleaseTag 对应 pickLatestRelease 内部的 normalizeTag：
// 能解析成 semver 就用「去 v + 小写」的规范串，否则退化成 trim+lower。
func normalizeReleaseTag(tag string) string {
	parsed := ParseSemver(tag)
	if parsed.OK {
		return strings.ToLower(parsed.Raw)
	}
	return strings.ToLower(strings.TrimSpace(tag))
}

// PickLatestRelease 对应 pickLatestRelease：返回 nil 表示「没有可更新的公开版本」。
func PickLatestRelease(releases []GitHubRelease, options PickLatestReleaseOptions) *ReleaseCandidate {
	channel := strings.ToLower(strings.TrimSpace(options.Channel))
	allowPrerelease := channel == "" || channel == "prerelease" || options.AllowPrerelease
	withdrawn := map[string]bool{}
	for _, tag := range options.Withdrawn {
		withdrawn[normalizeReleaseTag(tag)] = true
	}
	pinned := strings.TrimSpace(options.Pin)
	current := strings.TrimSpace(options.Current)

	candidates := make([]ReleaseCandidate, 0, len(releases))
	for _, release := range releases {
		if release.Draft || strings.TrimSpace(release.TagName) == "" {
			continue
		}
		hasManifest := false
		for _, asset := range release.Assets {
			if strings.ToLower(strings.TrimSpace(asset.Name)) == "latest.yml" {
				hasManifest = true
				break
			}
		}
		if !hasManifest {
			continue
		}
		tag := strings.TrimSpace(release.TagName)
		if withdrawn[normalizeReleaseTag(tag)] {
			continue
		}
		if !allowPrerelease && IsPrereleaseVersion(tag) {
			continue
		}
		candidates = append(candidates, ReleaseCandidate{
			Tag:         tag,
			HTMLURL:     release.HTMLURL,
			Prerelease:  release.Prerelease,
			HasManifest: true,
		})
	}
	if len(candidates) == 0 {
		return nil
	}
	if pinned != "" {
		for index := range candidates {
			if strings.EqualFold(candidates[index].Tag, pinned) {
				return &candidates[index]
			}
		}
		return nil
	}
	// reduce((acc, cur) => compareVersions(cur.tag, acc.tag) > 0 ? cur : acc)
	best := 0
	for index := 1; index < len(candidates); index++ {
		if CompareVersions(candidates[index].Tag, candidates[best].Tag) > 0 {
			best = index
		}
	}
	if current != "" && CompareVersions(candidates[best].Tag, current) <= 0 {
		return nil
	}
	return &candidates[best]
}

// ── URL 构造（update-check.cjs:146-155） ──────────────────────────────────

// ManifestURLForTag 对应 manifestUrlForTag。
func ManifestURLForTag(repo, tag string) string {
	return endpoints.GitHubWeb + "/" + repo + "/releases/download/" + escapePathSegment(tag) + "/latest.yml"
}

// InstallerURLForTag 对应 installerUrlForTag。
func InstallerURLForTag(repo, tag, file string) string {
	dir := "releases/latest/download"
	if tag != "" {
		dir = "releases/download/" + escapePathSegment(tag)
	}
	return endpoints.GitHubWeb + "/" + repo + "/" + dir + "/" + escapePathSegment(file)
}

// escapePathSegment 对应 encodeURIComponent：（保留 A-Za-z0-9 - _ . ! ~ * ' ( )）。
func escapePathSegment(value string) string {
	var builder strings.Builder
	for _, char := range value {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9':
			builder.WriteRune(char)
		case strings.ContainsRune("-_.!~*'()", char):
			builder.WriteRune(char)
		default:
			for _, byteValue := range []byte(string(char)) {
				builder.WriteString(fmt.Sprintf("%%%02X", byteValue))
			}
		}
	}
	return builder.String()
}

// ── 更新作业（main.cjs:1994-2235） ────────────────────────────────────────

// UpdateCheckResult 对应 UpdateCheckResult（前端 device.ts:119）。
type UpdateCheckResult struct {
	OK         bool   `json:"ok"`
	Current    string `json:"current"`
	Latest     string `json:"latest,omitempty"`
	HasUpdate  bool   `json:"hasUpdate,omitempty"`
	ReleaseURL string `json:"releaseUrl,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Message    string `json:"message,omitempty"`
}

// UpdateJobStatus 对应 UpdateJobStatus（前端 device.ts:148）。
//
// 相对前端契约多出四个字段（signature / signatureVerified / signatureSkipped /
// signatureSkipReason），由主控决策 2026-12-09 引入的「签名可选」语义需要：
// UI 必须能如实显示「本次更新未校验来源」，而不是把「没验」当「验过」。
type UpdateJobStatus struct {
	State               string `json:"state"`
	Version             string `json:"version,omitempty"`
	Asset               string `json:"asset,omitempty"`
	URL                 string `json:"url,omitempty"`
	Sha512              string `json:"sha512,omitempty"`
	Total               int64  `json:"total,omitempty"`
	Downloaded          int64  `json:"downloaded,omitempty"`
	Message             string `json:"message,omitempty"`
	Reason              string `json:"reason,omitempty"`
	Signature           string `json:"signature,omitempty"`
	SignatureVerified   bool   `json:"signatureVerified,omitempty"`
	SignatureSkipped    bool   `json:"signatureSkipped,omitempty"`
	SignatureSkipReason string `json:"signatureSkipReason,omitempty"`
}

// UpdateInstallResult 对应 UpdateInstallResult（前端 device.ts:129）。
type UpdateInstallResult struct {
	OK      bool             `json:"ok"`
	Started bool             `json:"started,omitempty"`
	Version string           `json:"version,omitempty"`
	Path    string           `json:"path,omitempty"`
	Reason  string           `json:"reason,omitempty"`
	Message string           `json:"message,omitempty"`
	Status  *UpdateJobStatus `json:"status,omitempty"`
}

// lastUpdate 是「已确认有更新」的清单（对应源实现的 lastUpdate）。
type lastUpdateState struct {
	Version string
	Tag     string
	File    LatestFile
	// Signature 是安装包的分离签名（`<asset>.sig` 的 base64 文本），拿不到就是空串。
	// 源实现里 job.signature 从未被赋值（缺陷 D1），这里是真正的赋值点。
	Signature string
}

// UpdateService 迁移三条更新通道。
type UpdateService struct {
	env *opsEnv

	mu         sync.Mutex
	lastUpdate *lastUpdateState
	job        *UpdateJobStatus
	jobSavedAt time.Time
	running    bool
	jobDone    chan struct{}

	// webBase / apiBase 供测试指向 httptest；生产固定为 GitHub。
	webBase string
	apiBase string
}

// NewUpdateService 构造更新服务。
func NewUpdateService(env *opsEnv) *UpdateService {
	return &UpdateService{
		env:     env,
		webBase: endpoints.GitHubWeb,
		apiBase: endpoints.GitHubAPI,
	}
}

// ServiceName 覆盖 Wails 服务名。
func (s *UpdateService) ServiceName() string { return "OpsUpdate" }

// CheckUpdate 对应 `desktop:check-update`（main.cjs:3081 → checkAppUpdate）。
func (s *UpdateService) CheckUpdate() UpdateCheckResult {
	current := s.currentVersion()
	if !s.env.packaged() {
		return UpdateCheckResult{OK: false, Reason: "unpackaged", Message: "开发模式不检查更新", Current: current}
	}
	repo := updateRepo()
	fetched, err := s.fetchURL(s.manifestURL(repo), updateHTTPTimeout)
	if err != nil {
		return UpdateCheckResult{OK: false, Reason: "network", Message: err.Error(), Current: current}
	}
	if fetched.Status == http.StatusNotFound {
		return s.checkUpdateViaReleaseList(current)
	}
	if fetched.Status < 200 || fetched.Status >= 300 {
		return UpdateCheckResult{
			OK:      false,
			Reason:  "network",
			Message: fmt.Sprintf("HTTP %d", fetched.Status),
			Current: current,
		}
	}
	validated := ValidateLatestManifest(ParseLatestYML(string(fetched.Body)), ManifestOptions{})
	if !validated.OK {
		return UpdateCheckResult{
			OK:      false,
			Reason:  "manifest-invalid",
			Message: "更新清单不合法（" + strings.Join(validated.Errors, ", ") + "）。请到发布页手动下载：" + s.releasesPageURL(repo),
			Current: current,
		}
	}
	// 缺陷 D2 的修法：`/releases/latest/download/latest.yml` 会 302 到
	// `/releases/download/<tag>/latest.yml`，从跳转链里取出真实 tag，作业 URL 就能钉在
	// 具体版本上（可续传、不会在下一个版本发布后指向别的文件）。取不到再按版本反查。
	tag := tagFromRedirects(fetched.Hops, repo)
	result := s.buildUpdateCheckResult(current, validated.Manifest, tag, "")
	if result.HasUpdate {
		s.finalizeLastUpdate(validated.Manifest.Version, tag, manifestFileOf(validated.Manifest))
	}
	return result
}

// checkUpdateViaReleaseList 对应 checkUpdateViaReleaseList（latest.yml 404 时的回退）。
func (s *UpdateService) checkUpdateViaReleaseList(current string) UpdateCheckResult {
	repo := updateRepo()
	listURL := s.apiBase + "/repos/" + repo + "/releases?per_page=30"
	fetched, err := s.fetchURL(listURL, updateHTTPTimeout)
	if err != nil || fetched.Status < 200 || fetched.Status >= 300 {
		detail := ""
		if err != nil {
			detail = err.Error()
		} else {
			detail = fmt.Sprintf("HTTP %d", fetched.Status)
		}
		return UpdateCheckResult{
			OK:      false,
			Reason:  "not-published",
			Message: "更新清单不可用（latest.yml 404），读取发布列表也失败：" + detail + "。请到发布页手动下载：" + s.releasesPageURL(repo),
			Current: current,
		}
	}
	var releases []GitHubRelease
	if err := json.Unmarshal(fetched.Body, &releases); err != nil {
		return UpdateCheckResult{
			OK:      false,
			Reason:  "not-published",
			Message: "更新清单不可用（latest.yml 404），读取发布列表也失败：" + err.Error() + "。请到发布页手动下载：" + s.releasesPageURL(repo),
			Current: current,
		}
	}
	withdrawn := make([]string, 0, 4)
	for _, tag := range strings.Split(os.Getenv(envUpdateWithdrawn), ",") {
		if trimmed := strings.TrimSpace(tag); trimmed != "" {
			withdrawn = append(withdrawn, trimmed)
		}
	}
	release := PickLatestRelease(releases, PickLatestReleaseOptions{
		Channel:   updateChannel(),
		Withdrawn: withdrawn,
		Pin:       strings.TrimSpace(os.Getenv(envUpdatePin)),
		Current:   current,
	})
	if release == nil {
		return UpdateCheckResult{
			OK:      false,
			Reason:  "not-published",
			Message: "没有找到公开的安装包（Release 可能仍是草稿）。请到发布页手动下载：" + s.releasesPageURL(repo),
			Current: current,
		}
	}
	manifestFetched, err := s.fetchURL(s.manifestURLForTag(repo, release.Tag), updateHTTPTimeout)
	if err != nil || manifestFetched.Status < 200 || manifestFetched.Status >= 300 {
		detail := ""
		if err != nil {
			detail = err.Error()
		} else {
			detail = fmt.Sprintf("HTTP %d", manifestFetched.Status)
		}
		fallback := release.HTMLURL
		if fallback == "" {
			fallback = s.releasesPageURL(repo)
		}
		return UpdateCheckResult{
			OK:      false,
			Reason:  "not-published",
			Message: "公开版本 " + release.Tag + " 的更新清单不可用（" + detail + "）。请到发布页手动下载：" + fallback,
			Current: current,
		}
	}
	validated := ValidateLatestManifest(ParseLatestYML(string(manifestFetched.Body)), ManifestOptions{})
	if !validated.OK {
		return UpdateCheckResult{
			OK:      false,
			Reason:  "manifest-invalid",
			Message: "更新清单不合法（" + strings.Join(validated.Errors, ", ") + "）。请到发布页手动下载：" + s.releasesPageURL(repo),
			Current: current,
		}
	}
	result := s.buildUpdateCheckResult(current, validated.Manifest, release.Tag, release.HTMLURL)
	if result.HasUpdate {
		s.finalizeLastUpdate(validated.Manifest.Version, release.Tag, manifestFileOf(validated.Manifest))
	}
	return result
}

// buildUpdateCheckResult 对应 buildUpdateCheckResult：只算结果，不落 lastUpdate。
//
// 拆成两步是因为 D2 需要「先知道有没有更新、再补 tag 与签名」：没有更新就不该
// 再去多打两次网络请求。
func (s *UpdateService) buildUpdateCheckResult(current string, manifest *ValidatedManifest, tag, releaseHTMLURL string) UpdateCheckResult {
	if manifest == nil || manifest.Version == "" || manifest.File == nil || manifest.File.URL == "" {
		return UpdateCheckResult{OK: false, Reason: "manifest", Message: "更新清单缺少版本或安装包地址", Current: current}
	}
	hasUpdate := CompareVersions(manifest.Version, current) > 0
	releaseURL := s.releasesPageURL(updateRepo()) + "/latest"
	if releaseHTMLURL != "" {
		releaseURL = releaseHTMLURL
	}
	return UpdateCheckResult{
		OK:         true,
		Current:    current,
		Latest:     manifest.Version,
		HasUpdate:  hasUpdate,
		ReleaseURL: releaseURL,
	}
}

// finalizeLastUpdate 落 lastUpdate（含 tag 与签名），供 InstallUpdate 组作业。
//
// 顺序即 D2 的修法：tag 已知就用它；未知就按版本反查发布列表；仍未知则保留空 tag
// （作业 URL 回落到 `releases/latest/download/…`，validJob 认识这种形态）。
func (s *UpdateService) finalizeLastUpdate(version, tag string, file LatestFile) {
	resolved := strings.TrimSpace(tag)
	if resolved == "" {
		resolved = s.resolveTagByVersion(version)
	}
	s.mu.Lock()
	s.lastUpdate = &lastUpdateState{
		Version: version,
		Tag:     resolved,
		File:    file,
	}
	s.mu.Unlock()
	// 签名是可选件：拿不到就不带，闸门会显式标记「跳过验签」。
	signature := s.fetchSignature(updateRepo(), resolved, file.URL)
	if signature == "" {
		return
	}
	s.mu.Lock()
	if s.lastUpdate != nil && s.lastUpdate.Version == version {
		s.lastUpdate.Signature = signature
	}
	s.mu.Unlock()
}

// manifestFileOf 把校验通过的清单转成作业用的 LatestFile。
func manifestFileOf(manifest *ValidatedManifest) LatestFile {
	if manifest == nil || manifest.File == nil {
		return LatestFile{}
	}
	return LatestFile{
		URL:    manifest.File.URL,
		Sha512: manifest.File.Sha512,
		Size:   manifest.File.SizeRaw,
	}
}

// resolveTagByVersion 按清单版本反查发布 tag：GitHub 的 latest.yml 不带 tag，
// 而作业 URL 需要 `/releases/download/<tag>/` 才能钉住版本。查不到返回空串。
func (s *UpdateService) resolveTagByVersion(version string) string {
	repo := updateRepo()
	listURL := s.apiBase + "/repos/" + repo + "/releases?per_page=30"
	fetched, err := s.fetchURL(listURL, updateHTTPTimeout)
	if err != nil || fetched.Status < 200 || fetched.Status >= 300 {
		return ""
	}
	var releases []GitHubRelease
	if err := json.Unmarshal(fetched.Body, &releases); err != nil {
		return ""
	}
	for _, release := range releases {
		if release.Draft {
			continue
		}
		normalized := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(release.TagName), "v"), "V")
		if normalized == strings.TrimPrefix(strings.TrimSpace(version), "v") {
			return strings.TrimSpace(release.TagName)
		}
	}
	return ""
}

// fetchSignature 取安装包的分离签名 `<asset>.sig`（base64 文本）。
//
// 拿不到就返回空串——签名是「可选」的：配了公钥才强制，没配就由 job 显式标记跳过。
// 请求失败/非 200/内容不是合法 base64 一律视为「没有签名」，不阻断更新。
func (s *UpdateService) fetchSignature(repo, tag, assetURL string) string {
	if strings.TrimSpace(assetURL) == "" {
		return ""
	}
	target := s.installerURL(repo, tag, assetURL) + ".sig"
	fetched, err := s.fetchURL(target, updateFetchSignatureTimeout)
	if err != nil || fetched.Status < 200 || fetched.Status >= 300 {
		return ""
	}
	text := strings.TrimSpace(string(fetched.Body))
	if text == "" || len(text) > maxSignatureBytes {
		return ""
	}
	if _, err := base64.StdEncoding.DecodeString(normalizeBase64(text)); err != nil {
		return ""
	}
	return text
}

// tagFromRedirects 从跳转链里找出 `/releases/download/<tag>/latest.yml` 的 tag。
//
// 为什么不能只看最终 URL：GitHub 把 release 资产再 302 到
// `objects.githubusercontent.com/...`，最终 URL 里已经没有 tag 了。所以让客户端
// 记录每一跳（fetchURL 的 Hops），在这里按路径反解。
func tagFromRedirects(hops []string, repo string) string {
	for _, hop := range hops {
		parsed, err := url.Parse(hop)
		if err != nil {
			continue
		}
		segments := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		// 期望形态：<owner>/<repo>/releases/download/<tag>/latest.yml
		if len(segments) < 5 {
			continue
		}
		marker := -1
		for index, segment := range segments {
			if segment == "releases" && index+1 < len(segments) && segments[index+1] == "download" {
				marker = index
				break
			}
		}
		if marker < 0 || marker+2 >= len(segments) {
			continue
		}
		if repo != "" && !strings.Contains(strings.Join(segments[:marker], "/"), repo) {
			continue
		}
		tag, err := url.PathUnescape(segments[marker+2])
		if err != nil || tag == "" {
			continue
		}
		return tag
	}
	return ""
}

// InstallUpdate 对应 `desktop:install-update`（main.cjs:3085 → startUpdateInstall）。
func (s *UpdateService) InstallUpdate() UpdateInstallResult {
	s.loadUpdateJob()

	s.mu.Lock()
	if s.running {
		snapshot := s.snapshotLocked()
		s.mu.Unlock()
		return UpdateInstallResult{OK: true, Started: true, Status: snapshot}
	}
	if s.lastUpdate != nil {
		fresh := s.newJobFromLatestLocked()
		if s.job == nil || s.job.Version != fresh.Version {
			s.job = fresh
		}
	}
	if s.job == nil || !s.validJob(s.job) {
		s.mu.Unlock()
		return UpdateInstallResult{OK: false, Reason: "no-update", Message: "请先检查更新"}
	}
	if s.job.State != UpdateStateReady {
		s.job.State = UpdateStateDownloading
		s.job.Message = ""
	}
	job := s.job
	s.running = true
	done := make(chan struct{})
	s.jobDone = done
	s.mu.Unlock()

	s.persistUpdateJob(true)
	go func() {
		defer close(done)
		s.runUpdateJob(job)
		s.mu.Lock()
		s.running = false
		s.jobDone = nil
		s.mu.Unlock()
	}()

	s.mu.Lock()
	snapshot := s.snapshotLocked()
	s.mu.Unlock()
	return UpdateInstallResult{OK: true, Started: true, Status: snapshot}
}

// UpdateStatus 对应 `desktop:update-status`（main.cjs:3089）。
func (s *UpdateService) UpdateStatus() UpdateJobStatus {
	s.loadUpdateJob()
	s.mu.Lock()
	defer s.mu.Unlock()
	return *s.snapshotLocked()
}

// runUpdateJob 逐段迁移 runUpdateJob（main.cjs:2068）。
func (s *UpdateService) runUpdateJob(job *UpdateJobStatus) {
	dir, err := s.updateVersionDir(job.Version)
	if err != nil {
		s.failJob(job, "download", err.Error())
		return
	}
	part := filepath.Join(dir, job.Asset+".part")
	final := filepath.Join(dir, job.Asset)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		s.failJob(job, "download", err.Error())
		return
	}

	// 1) 复用已下载的安装包：摘要对得上就直接进启动校验。
	if stat, statErr := os.Stat(final); statErr == nil && !stat.IsDir() {
		if job.Sha512 == "" {
			s.failJob(job, "download", "缓存安装包缺少摘要，已拒绝启动（请重新下载）")
			return
		}
		actual, hashErr := sha512File(final)
		if hashErr != nil {
			s.failJob(job, "download", "读取安装包失败："+hashErr.Error())
			return
		}
		if actual == job.Sha512 {
			s.mu.Lock()
			if job.Total > 0 {
				job.Downloaded = job.Total
			} else {
				job.Downloaded = stat.Size()
			}
			s.mu.Unlock()
			s.openInstaller(job, final)
			return
		}
		_ = os.Remove(final)
	}

	// 2) 断点续传起点。
	var start int64
	if stat, statErr := os.Stat(part); statErr == nil && !stat.IsDir() {
		start = stat.Size()
	}
	s.mu.Lock()
	job.Downloaded = start
	job.State = UpdateStateDownloading
	s.mu.Unlock()
	s.persistUpdateJob(true)

	ctx, cancel := context.WithTimeout(context.Background(), updateDownloadTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, job.URL, nil)
	if err != nil {
		s.failJob(job, "download", err.Error())
		return
	}
	request.Header.Set("User-Agent", s.userAgent())
	if start > 0 {
		request.Header.Set("Range", fmt.Sprintf("bytes=%d-", start))
	}
	response, err := s.httpClientNoTimeout().Do(request)
	if err != nil {
		s.failJob(job, "download", err.Error())
		return
	}
	defer func() { _ = response.Body.Close() }()
	if (response.StatusCode < 200 || response.StatusCode >= 300) && response.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		s.failJob(job, "download", fmt.Sprintf("HTTP %d", response.StatusCode))
		return
	}

	var flags = os.O_CREATE | os.O_WRONLY
	if response.StatusCode == http.StatusRequestedRangeNotSatisfiable && start > 0 {
		// 服务器说范围不合法：说明 .part 已经完整。
		s.mu.Lock()
		job.Downloaded = start
		job.Total = start
		s.mu.Unlock()
	} else {
		appendMode := response.StatusCode == http.StatusPartialContent && start > 0
		if !appendMode {
			start = 0
			s.mu.Lock()
			job.Downloaded = 0
			s.mu.Unlock()
		}
		rangeTotal := int64(0)
		if contentRange := response.Header.Get("Content-Range"); contentRange != "" {
			if slash := strings.LastIndex(contentRange, "/"); slash >= 0 {
				rangeTotal = atoiOrZero64(contentRange[slash+1:])
			}
		}
		length := response.ContentLength
		s.mu.Lock()
		if rangeTotal > 0 {
			job.Total = rangeTotal
		} else if length > 0 {
			job.Total = start + length
		} else {
			job.Total = 0
		}
		s.mu.Unlock()
		if appendMode {
			flags |= os.O_APPEND
		} else {
			flags |= os.O_TRUNC
		}
		handle, openErr := os.OpenFile(part, flags, 0o600)
		if openErr != nil {
			s.failJob(job, "download", openErr.Error())
			return
		}
		buffer := make([]byte, updateDownloadBufferSize)
		for {
			read, readErr := response.Body.Read(buffer)
			if read > 0 {
				if _, writeErr := handle.Write(buffer[:read]); writeErr != nil {
					_ = handle.Close()
					s.failJob(job, "download", writeErr.Error())
					return
				}
				s.mu.Lock()
				job.Downloaded += int64(read)
				s.mu.Unlock()
				s.persistUpdateJob(false)
			}
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				_ = handle.Close()
				s.failJob(job, "download", readErr.Error())
				return
			}
		}
		if closeErr := handle.Close(); closeErr != nil {
			s.failJob(job, "download", closeErr.Error())
			return
		}
	}

	// 3) 校验 + 落到正式文件名。
	s.mu.Lock()
	job.State = UpdateStateVerifying
	sha := job.Sha512
	s.mu.Unlock()
	s.persistUpdateJob(true)
	if sha != "" {
		actual, hashErr := sha512File(part)
		if hashErr != nil {
			s.failJob(job, "download", "读取安装包失败："+hashErr.Error())
			return
		}
		if actual != sha {
			_ = os.Remove(part)
			s.mu.Lock()
			job.Downloaded = 0
			job.Total = 0
			s.mu.Unlock()
			s.failJob(job, "checksum", "安装包校验失败（SHA-512 不一致），已删除并拒绝执行")
			return
		}
	}
	if err := os.Rename(part, final); err != nil {
		s.failJob(job, "download", err.Error())
		return
	}
	s.mu.Lock()
	job.State = UpdateStateLaunching
	s.mu.Unlock()
	s.persistUpdateJob(true)
	s.openInstaller(job, final)
}

// openInstaller 迁移 openInstaller（main.cjs:2075），并按主控决策修掉缺陷 D1。
//
// 与源实现的差别（2026-12-09 决定）：
//   - 源实现的 job.signature 从未被赋值，安装包永远启动不了。这里把
//     `lastUpdate.Signature`（`<asset>.sig` 的内容）真正带进作业，闸门因此能跑通；
//   - 公钥策略改为三态：配了公钥 → 验签必过（fail-closed）；没配公钥 → 放行但把
//     signatureSkipped/signatureSkipReason 写进作业状态，UI 必须能告诉用户
//     「本次更新未校验来源」；
//   - 摘要（sha512）在任何分支都先校验，没有摘要等于拒绝。
func (s *UpdateService) openInstaller(job *UpdateJobStatus, final string) {
	bytes, err := os.ReadFile(final)
	if err != nil {
		s.failJob(job, "download", "读取安装包失败："+err.Error())
		return
	}
	s.mu.Lock()
	sha := job.Sha512
	signature := job.Signature
	s.mu.Unlock()
	// 三态闸门（主控决策 2026-12-09）：摘要必校验；配了公钥则签名必过（fail-closed）；
	// 没配公钥则跳过验签并在作业状态里显式标记，让 UI 能如实告知用户。
	gate := GateInstallerLaunch(InstallerGateInput{
		Buffer:             bytes,
		Sha512:             sha,
		InstallerSignature: signature,
		PublicKey:          strings.TrimSpace(os.Getenv(envUpdatePublicKey)),
	})
	if !gate.OK {
		s.env.log.Error("installer launch refused", "reason", gate.Reason)
		s.failJob(job, "install", "安装包未通过校验（"+gate.Reason+"），已拒绝启动")
		return
	}
	if gate.SignatureSkipped {
		s.env.log.Warn("安装包未做签名校验（未配置 CHIRON_UPDATE_PUBKEY）", "reason", gate.SkipReason)
	}
	if s.env.openPath == nil {
		s.failJob(job, "install", "当前平台无法启动安装包")
		return
	}
	if failure := s.env.openPath(final); failure != nil {
		s.failJob(job, "install", failure.Error())
		return
	}
	s.mu.Lock()
	job.State = UpdateStateReady
	job.Message = ""
	job.SignatureVerified = gate.SignatureVerified
	job.SignatureSkipped = gate.SignatureSkipped
	job.SignatureSkipReason = gate.SkipReason
	s.mu.Unlock()
	s.persistUpdateJob(true)
}

// failJob 写错误态并落盘（对应 runUpdateJob 的 catch 分支）。
func (s *UpdateService) failJob(job *UpdateJobStatus, reason, message string) {
	s.mu.Lock()
	job.State = UpdateStateError
	job.Message = message
	job.Reason = messageOr(reason, "download")
	s.mu.Unlock()
	s.persistUpdateJob(true)
}

// ── 作业状态机辅助 ─────────────────────────────────────────────────────────

func (s *UpdateService) snapshotLocked() *UpdateJobStatus {
	if s.job == nil {
		return &UpdateJobStatus{State: UpdateStateIdle}
	}
	copied := *s.job
	return &copied
}

// newJobFromLatestLocked 对应 newUpdateJobFromLatest：调用方已持锁。
func (s *UpdateService) newJobFromLatestLocked() *UpdateJobStatus {
	latest := s.lastUpdate
	asset := filepath.Base(latest.File.URL)
	return &UpdateJobStatus{
		State:     UpdateStateDownloading,
		Version:   latest.Version,
		URL:       s.installerURL(updateRepo(), latest.Tag, latest.File.URL),
		Asset:     asset,
		Sha512:    latest.File.Sha512,
		Signature: latest.Signature,
	}
}

// validJob 对应 validUpdateJob：版本/文件名/URL 必须齐全，文件名必须是安装包，
// URL 必须指向本仓库的 releases 下载路径（防止 state.json 被改成任意地址）。
//
// 缺陷 D2 的修法（与原实现的差异）：除了钉住版本的 `…/releases/download/<tag>/…`，
// 也接受 `…/releases/latest/download/…`。后者是「latest.yml 发现更新、但 tag 既没从
// 跳转链里拿到、也没从发布列表反查到」时的兜底形态；只放宽路径形态，
// 依然锚定在本仓库、依然要求 sha512 校验，不构成信任边界放宽。
func (s *UpdateService) validJob(job *UpdateJobStatus) bool {
	if job == nil {
		return false
	}
	if job.Version == "" || job.Asset == "" || job.URL == "" {
		return false
	}
	if !latestInstallerPattern.MatchString(job.Asset) {
		return false
	}
	base := s.webBase + "/" + updateRepo() + "/releases/"
	return strings.HasPrefix(job.URL, base+"download/") || strings.HasPrefix(job.URL, base+"latest/download/")
}

// updateChannel 返回当前的更新通道。
//
// 缺陷 D8 的修法（与原实现的差异）：源实现用 `CHIRON_UPDATE_CHANNEL || ”`，
// 环境变量未设置时得到空串，而 pickLatestRelease 把空 channel 判成「允许预发布」，
// 于是全新安装会主动推荐 rc 版。这里改成「未设置 → stable」；只有显式把环境变量
// 设成空串或 prerelease，才允许预发布。
func updateChannel() string {
	if raw, present := os.LookupEnv(envUpdateChannel); present {
		return strings.ToLower(strings.TrimSpace(raw))
	}
	return updateDefaultChannel
}

// updateVersionDir 对应 `path.join(app.getPath('userData'), 'updates', version)`。
func (s *UpdateService) updateVersionDir(version string) (string, error) {
	root, err := s.updateRootDir()
	if err != nil {
		return "", err
	}
	if version == "" || version != filepath.Base(version) {
		return "", errors.New("安装版本号非法：" + version)
	}
	return filepath.Join(root, version), nil
}

func (s *UpdateService) updateRootDir() (string, error) {
	dir, err := s.env.userData()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, updateDirName), nil
}

func (s *UpdateService) updateStatePath() (string, error) {
	root, err := s.updateRootDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, updateStateFileName), nil
}

// loadUpdateJob 对应 loadUpdateJob：读回上次的作业，进行中的状态降级成 paused。
func (s *UpdateService) loadUpdateJob() {
	s.mu.Lock()
	if s.job != nil {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	path, err := s.updateStatePath()
	if err != nil {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var job UpdateJobStatus
	if err := json.Unmarshal(raw, &job); err != nil {
		return
	}
	if !s.validJob(&job) {
		return
	}
	switch job.State {
	case UpdateStateDownloading, UpdateStateVerifying, UpdateStateLaunching:
		job.State = UpdateStatePaused
	}
	s.mu.Lock()
	if s.job == nil {
		s.job = &job
	}
	s.mu.Unlock()
}

// persistUpdateJob 对应 persistUpdateJob：默认 1 秒节流，force 立即写。
func (s *UpdateService) persistUpdateJob(force bool) {
	s.mu.Lock()
	job := s.job
	if job == nil {
		s.mu.Unlock()
		return
	}
	if !force && s.env.nowTime().Sub(s.jobSavedAt) < updateStatePersistInterval {
		s.mu.Unlock()
		return
	}
	s.jobSavedAt = s.env.nowTime()
	snapshot := *job
	s.mu.Unlock()

	path, err := s.updateStatePath()
	if err != nil {
		return
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		return
	}
	if err := atomicWriteFile(path, encoded, 0o600); err != nil {
		s.env.log.Warn("update state persist failed", "err", err.Error())
	}
}

// ── 网络 ──────────────────────────────────────────────────────────────────

func (s *UpdateService) currentVersion() string {
	if s.env.version == nil {
		return "dev"
	}
	return s.env.version()
}

func (s *UpdateService) userAgent() string {
	return "Chiron/" + s.currentVersion()
}

func (s *UpdateService) httpClientNoTimeout() *http.Client {
	if s.env.httpClient != nil {
		copied := *s.env.httpClient
		copied.Timeout = 0 // 下载走 context 的 30 分钟超时
		return &copied
	}
	return &http.Client{}
}

func (s *UpdateService) manifestURL(repo string) string {
	return s.webBase + "/" + repo + "/releases/latest/download/latest.yml"
}

func (s *UpdateService) manifestURLForTag(repo, tag string) string {
	return s.webBase + "/" + repo + "/releases/download/" + escapePathSegment(tag) + "/latest.yml"
}

func (s *UpdateService) installerURL(repo, tag, file string) string {
	dir := "releases/latest/download"
	if tag != "" {
		dir = "releases/download/" + escapePathSegment(tag)
	}
	return s.webBase + "/" + repo + "/" + dir + "/" + escapePathSegment(file)
}

func (s *UpdateService) releasesPageURL(repo string) string {
	return s.webBase + "/" + repo + "/releases"
}

// fetchResult 是一次 GET 的结果。
//
// Hops 记录**每一跳**的 URL（含起点与最终地址）：GitHub 的 release 资产会 302 到
// objects.githubusercontent.com，只看最终 URL 会丢掉 `releases/download/<tag>/`
// 这一段——而那正是 D2 修法需要的 tag 来源。
type fetchResult struct {
	Body   []byte
	Status int
	Hops   []string
}

// fetchURL 带超时的 GET；4xx/5xx 不当作 Go error，由调用方按源实现的分支处理
// （404 要走发布列表回退）。
func (s *UpdateService) fetchURL(target string, timeout time.Duration) (fetchResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fetchResult{}, err
	}
	request.Header.Set("User-Agent", s.userAgent())

	hops := []string{target}
	client := s.httpClientNoTimeout()
	if client.CheckRedirect == nil {
		client.CheckRedirect = func(next *http.Request, _ []*http.Request) error {
			hops = append(hops, next.URL.String())
			return nil
		}
	}
	response, err := client.Do(request)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fetchResult{}, errors.New("连接超时")
		}
		return fetchResult{}, err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return fetchResult{Status: response.StatusCode, Hops: hops}, err
	}
	return fetchResult{Body: body, Status: response.StatusCode, Hops: hops}, nil
}

// sha512File 对应 sha512File：返回 base64 摘要。
func sha512File(path string) (string, error) {
	handle, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = handle.Close() }()
	hash := sha512.New()
	if _, err := io.Copy(hash, handle); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(hash.Sum(nil)), nil
}

func atoiOrZero64(text string) int64 {
	value, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	if err != nil {
		return 0
	}
	return value
}
