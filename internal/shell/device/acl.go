// acl.go 迁移 data-dir-acl.cjs 的可移植一半：账户解析、icacls 参数构造、ACL 文本解析、
// 授权主体判定、脱敏与摘要。
//
// 平台落点见 acl_windows.go（DACL 读取 + icacls 执行）与 acl_other.go（chmod 0700）。
//
// 三条与源文件**刻意不同**的地方：
//
//  1. 不再执行 `icacls <dir> /inheritance:r`。源实现用它把继承链整体切断，
//     副作用是把从 %APPDATA% 继承来的 DENY 条目、上层策略与审计口径一起丢掉。
//     底线要求「保留 deny 条目、所有者、继承与 SACL」，因此这里只做「显式 ACE 收口」。
//  2. 不再对 deny 条目执行 `/remove:d`。源实现会把不在允许名单里的 DENY 条目删掉，
//     等于替攻击者放宽权限。这里一律保留并单独报告。
//  3. **审计改用 SID，不再比对账户名字符串**。源实现在 data-dir-acl.cjs:137/153 把
//     icacls 的 OEM 代码页输出按 UTF-8 解码，中文/日文用户名会变成乱码 → 账户自己
//     被判成非授权主体 → `/remove:g` 用乱码名字必然失败 → `acl-residual` → 敏感闸门
//     永久关闭（token 与模型密钥一辈子写不进去）。现在 DACL 由 GetNamedSecurityInfo
//     直接读出 SID（见 acl_windows.go），名字只用于人读的报告；文本解析与 OEM 解码
//     仅作为 API 失败时的诊断回退。
//
// 另外修掉 approved-roots 那一类「失败但报成功」的问题：icacls 任一调用失败都会
// 让结果变成 ok:false，绝不返回「加固完成」。
package device

import (
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// 与源实现一致的常量。
const (
	// ownerGrant 对应 data-dir-acl.cjs OWNER_GRANT。
	ownerGrant = "(OI)(CI)F"
	// dataDirPerm 是非 Windows 上「仅所有者可读写」的等价收口（chmod 0700）。
	dataDirPerm os.FileMode = 0o700
)

// builtinAllowedPrincipals 对应 data-dir-acl.cjs BUILTIN_ALLOWED_PRINCIPALS。
var builtinAllowedPrincipals = map[string]struct{}{
	"SYSTEM":              {},
	`NT AUTHORITY\SYSTEM`: {},
	"CREATOR OWNER":       {},
}

// 内置允许 SID：S-1-5-18 = NT AUTHORITY\SYSTEM，S-1-3-0 = CREATOR OWNER。
// SID 是 ASCII 串，天然绕开代码页问题，因此它是审计的主依据。
const (
	sidLocalSystem  = "S-1-5-18"
	sidCreatorOwner = "S-1-3-0"
	// sidAdministrators 只用于日志提示「这台机器的目录是管理员建的」。
	sidAdministrators = "S-1-5-32-544"
)

// builtinAllowedSIDs 是 SID 形式的允许集合。
var builtinAllowedSIDs = map[string]struct{}{
	sidLocalSystem:  {},
	sidCreatorOwner: {},
}

// icaclsPermPattern 对应源实现 `:((?:\([^)]*\))+)\s*$`：行尾的权限串。
var icaclsPermPattern = regexp.MustCompile(`:((?:\([^)]*\))+)\s*$`)

// spacesPattern 对应 normalizePrincipal 里的 `\s+`。
var spacesPattern = regexp.MustCompile(`\s+`)

// icaclsExec 是 icacls 的注入点：返回 stdout 文本。
// 生产实现见 acl_windows.go；测试直接给替身，从而在没有 ACL 的机器上也能覆盖判定逻辑。
type icaclsExec func(file string, args []string) (string, error)

// currentAccount 对应 data-dir-acl.cjs currentAccount：
// USERDOMAIN\USERNAME 优先，取不到再退 os/user。
//
// 与 secure 包里同名的包级函数是**有意重复**：02-shell.md 的通用规则要求组间不互相
// import，两边都只是四行环境变量读取，共享一个 internal 类型不值得开洞。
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
		return strings.TrimSpace(info.Username)
	}
	return ""
}

// 授予参数的构造在 acl_windows.go 的 buildIcaclsArgsFor：它优先用 `*SID`，
// 与源实现 buildIcaclsArgs 的差别只有两点 —— 主体用 SID 而不是名字、以及不下发
// `/inheritance:r`（后者见本文件顶部第 1 条）。

// normalizePrincipal 对应 data-dir-acl.cjs normalizePrincipal。
func normalizePrincipal(name string) string {
	return strings.ToUpper(spacesPattern.ReplaceAllString(strings.TrimSpace(name), " "))
}

// maskPrincipal 对应 data-dir-acl.cjs maskPrincipal：日志与返回值里只留可辨认的形状。
//
// 与源实现按 UTF-16 code unit 切分不同，这里按 rune 切，中文账户名不会切出半个字符。
func maskPrincipal(name string) string {
	raw := strings.TrimSpace(name)
	if raw == "" {
		return "***"
	}
	if len(raw) > 2 && (raw[0] == 'S' || raw[0] == 's') && raw[1] == '-' &&
		raw[2] >= '0' && raw[2] <= '9' {
		parts := strings.Split(raw, "-")
		if len(parts) >= 3 {
			return strings.Join(parts[:3], "-") + "-***"
		}
		return "S-***"
	}
	domain := ""
	person := raw
	if cut := strings.LastIndex(raw, `\`); cut >= 0 {
		domain = raw[:cut]
		person = raw[cut+1:]
	}
	runes := []rune(person)
	masked := "***"
	if len(runes) > 1 {
		last := ""
		if len(runes) > 2 {
			last = string(runes[len(runes)-1])
		}
		masked = string(runes[0]) + "***" + last
	}
	if domain == "" {
		return masked
	}
	domainRunes := []rune(domain)
	return string(domainRunes[0]) + "***\\" + masked
}

// ace 是 DACL 里的一条访问控制项。
//
// SID / Mask 只有 API 读取路径会填（acl_windows.go）；icacls 文本回退只填
// Principal/Perms/Inherited/Deny。审计优先看 SID，缺失时才退回名字比对。
type ace struct {
	Principal string
	Perms     string
	Inherited bool
	Deny      bool
	SID       string
	Mask      uint32
}

// parseIcaclsAcl 对应 data-dir-acl.cjs parseIcaclsAcl。
//
// 逐行取「行尾权限串」，把它之前的部分当主体名；首行带目录前缀，按不区分大小写剥掉。
// 不含权限串的行（空行、表头、统计行）直接跳过。
func parseIcaclsAcl(text, dir string) []ace {
	out := make([]ace, 0, 8)
	strippedDir := strings.TrimRight(strings.TrimSpace(dir), `\/`)
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		loc := icaclsPermPattern.FindStringSubmatchIndex(line)
		if loc == nil || loc[2] < 0 {
			continue
		}
		head := line[:loc[0]]
		perms := line[loc[2]:loc[3]]
		if strippedDir != "" && len(head) >= len(strippedDir) &&
			strings.EqualFold(head[:len(strippedDir)], strippedDir) {
			head = head[len(strippedDir):]
		}
		principal := strings.TrimSpace(head)
		if principal == "" {
			continue
		}
		upper := strings.ToUpper(perms)
		out = append(out, ace{
			Principal: principal,
			Perms:     perms,
			Inherited: strings.Contains(upper, "(I)"),
			Deny:      strings.Contains(upper, "(DENY)") || strings.Contains(upper, "(D;"),
		})
	}
	return out
}

// aceAudit 是一次审计的分类结果。
//
// offenders 是要删的显式授权项；preserved / inherited 只报告不动手：
// deny 条目留着（删 deny 是放宽权限），继承条目留着（切断继承会把上层策略一起丢掉）。
type aceAudit struct {
	offenders   []ace
	preserved   []ace
	inherited   []ace
	undecodable bool
}

// auditIdentity 是审计时的「我是谁」。
//
// SID 是主依据（ASCII、与代码页无关）；Account 只用于报告和「DACL 里没有 SID」的
// 文本回退路径。修 A1 的关键就是：中文用户名下 Account 可能是乱码，SID 不会。
type auditIdentity struct {
	Account string
	SID     string
}

// looksLikeSID 判断字符串是否形如 `S-1-...`。
func looksLikeSID(value string) bool {
	upper := strings.ToUpper(strings.TrimSpace(value))
	if !strings.HasPrefix(upper, "S-1-") {
		return false
	}
	for _, r := range upper[2:] {
		if r != '-' && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// auditAces 对应 data-dir-acl.cjs unauthorizedAces，但分成三类而不是一类。
//
// 判定顺序：(1) SID 命中允许集合 → 合规；(2) 名字命中允许集合 → 合规（文本回退）；
// (3) deny → 保留并报告；(4) 继承 → 保留并报告；(5) 其余显式授权项 → 待删。
func auditAces(aces []ace, id auditIdentity, allowedExtra []string) aceAudit {
	allowed := make(map[string]struct{}, len(builtinAllowedPrincipals)+len(allowedExtra)+2)
	for key := range builtinAllowedPrincipals {
		allowed[key] = struct{}{}
	}
	normalizedAccount := normalizePrincipal(id.Account)
	if normalizedAccount != "" {
		allowed[normalizedAccount] = struct{}{}
	}
	accountUser := normalizedAccount
	if cut := strings.LastIndex(normalizedAccount, `\`); cut >= 0 {
		accountUser = normalizedAccount[cut+1:]
	}

	allowedSIDs := make(map[string]struct{}, len(builtinAllowedSIDs)+len(allowedExtra)+1)
	for key := range builtinAllowedSIDs {
		allowedSIDs[key] = struct{}{}
	}
	if sid := strings.ToUpper(strings.TrimSpace(id.SID)); sid != "" {
		allowedSIDs[sid] = struct{}{}
	}
	for _, extra := range allowedExtra {
		if looksLikeSID(extra) {
			allowedSIDs[strings.ToUpper(strings.TrimSpace(extra))] = struct{}{}
			continue
		}
		if normalized := normalizePrincipal(extra); normalized != "" {
			allowed[normalized] = struct{}{}
		}
	}

	var result aceAudit
	for _, entry := range aces {
		normalized := normalizePrincipal(entry.Principal)
		if normalized == "" && entry.SID == "" {
			continue
		}
		if normalized == "CREATOR OWNER" {
			continue
		}

		permitted := false
		if entry.SID != "" {
			if _, ok := allowedSIDs[strings.ToUpper(strings.TrimSpace(entry.SID))]; ok {
				permitted = true
			}
		}
		if !permitted && normalized != "" {
			var userPart string
			if cut := strings.LastIndex(normalized, `\`); cut >= 0 {
				userPart = normalized[cut+1:]
			} else {
				userPart = normalized
			}
			if _, ok := allowed[normalized]; ok {
				permitted = true
			}
			if !permitted && accountUser != "" && userPart == accountUser {
				permitted = true
			}
		}

		switch {
		case permitted:
			// 正常条目，不进任何一类。
		case entry.Deny:
			result.preserved = append(result.preserved, entry)
		case entry.Inherited:
			result.inherited = append(result.inherited, entry)
		default:
			// 走到这里说明这条 ACE 既不是允许的 SID，也不是允许的名字。
			// SID 路径下名字可能有乱码，但 SID 是权威的 —— 只有「连 SID 都没有、
			// 名字又不是合法 UTF-8」时才可能是编码问题（A1 的旧症状）。
			if entry.SID == "" && !utf8.ValidString(entry.Principal) {
				result.undecodable = true
			}
			result.offenders = append(result.offenders, entry)
		}
	}
	return result
}

// DACLEntry 是脱敏后的单条 ACE（对外只给这个形状）。
type DACLEntry struct {
	Principal string `json:"principal"`
	Perms     string `json:"perms"`
	Inherited bool   `json:"inherited"`
}

// describeDacl 对应 data-dir-acl.cjs describeDacl。
func describeDacl(aces []ace) []DACLEntry {
	if len(aces) == 0 {
		return nil
	}
	out := make([]DACLEntry, 0, len(aces))
	for _, entry := range aces {
		out = append(out, DACLEntry{
			Principal: maskPrincipal(entry.Principal),
			Perms:     entry.Perms,
			Inherited: entry.Inherited,
		})
	}
	return out
}

// DACLSummary 对应源实现返回的 `dacl` 字段。
//
// Source 是 2d 新增：`api` 表示用 GetNamedSecurityInfo 读的 SID 级 DACL，
// `icacls` 表示 API 失败后走的文本回退；排障时能立刻看出是哪条路。
// inherited / denyPreserved 也是新增的两个报告位：它们的内容不会被移除，
// 但必须可见 —— 否则「为什么闸门关了」和「为什么不切继承」都无从查起。
type DACLSummary struct {
	Platform      string      `json:"platform,omitempty"`
	Mode          string      `json:"mode,omitempty"`
	Source        string      `json:"source,omitempty"`
	Entries       []DACLEntry `json:"entries,omitempty"`
	Residual      []DACLEntry `json:"residual,omitempty"`
	Inherited     []DACLEntry `json:"inherited,omitempty"`
	DenyPreserved []DACLEntry `json:"denyPreserved,omitempty"`
}

// HardeningResult 对应 hardenDataDir 的返回对象。
type HardeningResult struct {
	OK      bool         `json:"ok"`
	Reason  string       `json:"reason,omitempty"`
	Skipped bool         `json:"skipped,omitempty"`
	DACL    *DACLSummary `json:"dacl,omitempty"`
}

// HardenOptions 是 hardenDataDir 的入参。
type HardenOptions struct {
	// Dir 是要收口的目录；必须是绝对路径、非 UNC，且严格位于 Base 内部。
	Dir string
	// Base 是允许根，默认 appData（%APPDATA%）。
	Base string
	// Account 留空则用 currentAccount()。
	Account string
	// Audit 为 true 时做一次审计并清理显式非授权 ACE（main.cjs:2268 传的是 true）。
	Audit bool
	// AllowedExtra 额外允许的主体（支持 `DOMAIN\user` 或 `S-1-5-...`，排障用）。
	AllowedExtra []string
	// Exec 覆盖 icacls 执行器（测试用）。
	Exec icaclsExec
	// ReadDACL 覆盖 DACL 读取器；默认走 GetNamedSecurityInfo（acl_windows.go），
	// 拿到的是带 SID 的 ACE 列表，因此账户名是什么语言都不影响判定。
	ReadDACL func(path string) ([]ace, error)
	// Identity 覆盖「我是谁」；默认 currentAccount() + 当前进程令牌的 SID。
	Identity *auditIdentity
}

// defaultAllowedBase 对应 Electron 的 app.getPath('appData')。
func defaultAllowedBase() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(dir)
}

// hardenDataDir 对应 data-dir-acl.cjs hardenDataDir。
//
// 与源实现的差别：加了一道「目录必须严格位于允许根内部」的闸（底线 3）。
// 源实现只信任调用方传进来的 dir，一旦有人把 appData 根或盘根传进来，
// icacls 就会去改那个目录的 ACL —— 这里直接拒绝。
func hardenDataDir(opts HardenOptions) HardeningResult {
	rawDir := strings.TrimSpace(opts.Dir)
	if rawDir == "" {
		return HardeningResult{Reason: "empty-dir"}
	}
	if !filepath.IsAbs(rawDir) {
		return HardeningResult{Reason: "not-absolute"}
	}
	if isUncPath(rawDir) {
		return HardeningResult{Reason: "unc-dir"}
	}

	base := strings.TrimSpace(opts.Base)
	if base == "" {
		base = defaultAllowedBase()
	}
	if base == "" {
		return HardeningResult{Reason: "no-allowed-base"}
	}

	// 第一道：还没落盘之前先按文本规范化判一次，避免往允许根外面 mkdir。
	if reason := checkHardeningScope(rawDir, base, false); reason != "" {
		return HardeningResult{Reason: reason}
	}
	if err := os.MkdirAll(rawDir, 0o700); err != nil {
		return HardeningResult{Reason: "mkdir-failed: " + err.Error()}
	}
	// 第二道：目录已存在，再用解析过符号链接/短名的真实路径复核一次。
	if reason := checkHardeningScope(rawDir, base, true); reason != "" {
		return HardeningResult{Reason: reason}
	}
	dir := canonicalizeDir(rawDir)
	if dir == "" {
		return HardeningResult{Reason: "not-absolute"}
	}
	return hardenDataDirPlatform(opts, dir)
}

// checkHardeningScope 判断 dir 是否严格位于 base 内部。
//
// 返空串表示通过；否则返回 reason（与源实现的 reason 风格一致）。
// resolve=true 时两边都过 canonicalizeDir（解析符号链接、8.3 短名、大小写）。
func checkHardeningScope(dir, base string, resolve bool) string {
	left, right := dir, base
	if resolve {
		left = canonicalizeDir(dir)
		right = canonicalizeDir(base)
		if left == "" || right == "" {
			return "outside-allowed-root"
		}
	}
	if !isWithin(right, left) {
		return "outside-allowed-root"
	}
	if compareKey(right) == compareKey(left) {
		// 只允许「严格在内部」：把允许根自己交给 icacls 等于改 %APPDATA% 的权限。
		return "allowed-root-itself"
	}
	return ""
}

// auditOptions 是审计阶段的参数集合。
type auditOptions struct {
	account      string
	allowedExtra []string
}

// summarizeDacl 对应 data-dir-acl.cjs summarizeDacl。
func summarizeDacl(result HardeningResult) string {
	summary := result.DACL
	if summary == nil {
		return "dacl=<none>"
	}
	entries := len(summary.Entries)
	residual := len(summary.Residual)
	if entries == 0 && residual == 0 {
		return "dacl=<none>"
	}
	parts := []string{
		"entries=" + itoa(entries),
		"residual=" + itoa(residual),
	}
	if residual > 0 {
		names := make([]string, 0, residual)
		for _, entry := range summary.Residual {
			names = append(names, entry.Principal)
		}
		parts = append(parts, "residual_principals="+strings.Join(names, ","))
	}
	return "dacl=(" + strings.Join(parts, " ") + ")"
}

// itoa 只用于拼摘要，避免为一行格式化引入 strconv 的额外 import 语义。
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append(digits, byte('0'+value%10))
		value /= 10
	}
	for i, j := 0, len(digits)-1; i < j; i, j = i+1, j-1 {
		digits[i], digits[j] = digits[j], digits[i]
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}
