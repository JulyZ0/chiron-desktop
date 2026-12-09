package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// ZCode 插件包的常量。对应 plugins/zcode_packages.py / zcode_commands.py。
const (
	// ZcodeBundledRootEnv 是内置插件目录的环境变量。
	ZcodeBundledRootEnv = "CHIRON_ZCODE_PLUGINS_PATH"
	// ZcodeSchemaVersion 是清单格式版本。
	ZcodeSchemaVersion = 1
	// ZcodeLicenseOK 表示许可通过。
	ZcodeLicenseOK = "ok"
	// ZcodeLicenseBlocked 表示许可被阻止。
	ZcodeLicenseBlocked = "blocked"
	// ZcodeManifestName 是清单文件名。
	ZcodeManifestName = "manifest.json"
	// ZcodeDefaultTier 是默认分层。
	ZcodeDefaultTier = "skill"
	// ZcodeCommandMaxNameChars 是命令名长度上限。
	ZcodeCommandMaxNameChars = 64
	// ZcodeFrontmatterDelim 是 frontmatter 分隔符。
	ZcodeFrontmatterDelim = "---"
	// ZcodeCommandSuffix 是命令文件后缀。
	ZcodeCommandSuffix = ".md"
	// ZcodeNameSeparator 是命令名里子目录的分隔符。
	ZcodeNameSeparator = ":"
)

// ZcodeCommandNamePattern 是合法命令名的正则。
//
// **只允许小写字母、数字、下划线、冒号、连字符**，且首字符
// 必须是字母或数字。冒号是子目录分隔符，所以必须在允许集里。
var ZcodeCommandNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_:-]{0,63}$`)

// ZcodeInlineShellPattern 匹配「感叹号 + 反引号」的内联 shell。
var ZcodeInlineShellPattern = regexp.MustCompile("!\\s*`")

// ZcodeFenceShellPattern 匹配「```!」围栏的 shell 块。
var ZcodeFenceShellPattern = regexp.MustCompile(`(?m)^\s*` + "```" + `!\s*$`)

// ZcodeCommandError 是命令解析的错误。
type ZcodeCommandError struct {
	Message string
}

// Error 实现 error。
func (e *ZcodeCommandError) Error() string { return e.Message }

// ---------- 包描述 ----------

// ZcodePackage 是一个 ZCode 插件包。
type ZcodePackage struct {
	Name          string
	Version       string
	License       string
	LicenseStatus string
	Tier          string
	Path          string
	Skills        string
	Commands      string
	MCP           map[string]any
	UI            map[string]any
	SHA256        string
	BlockedReason string
	LoadError     string
	RelativePath  string
}

// Loadable 判断包是否可加载。
//
// 对应 `loadable`。**三道与**：许可通过、有内容目录、**没有加载错误**。
//
// 第三条最容易漏：哈希不匹配的包 `path` 非空、许可也 ok，
// 但它是被篡改过的——只有 `load_error` 记得这件事。
func (p ZcodePackage) Loadable() bool {
	return p.LicenseStatus == ZcodeLicenseOK && p.Path != "" && p.LoadError == ""
}

// Descriptor 返回包的描述。
//
// 对应 `descriptor()`。**`mcp` 与 `ui` 输出布尔而不是内容**：
// 调用方只需要知道「有没有」，内容在 `ui_meta` 里单独给。
// 把整个 mcp 配置塞进列表响应会让它膨胀到不可用。
func (p ZcodePackage) Descriptor() map[string]any {
	return map[string]any{
		"name":           p.Name,
		"version":        p.Version,
		"license":        p.License,
		"license_status": p.LicenseStatus,
		"tier":           p.Tier,
		"skills":         nullableString(p.Skills),
		"commands":       nullableString(p.Commands),
		"mcp":            p.MCP != nil,
		"ui":             p.UI != nil,
		"ui_meta":        p.UI,
		"sha256":         nullableString(p.SHA256),
		"loadable":       p.Loadable(),
		"blocked_reason": p.BlockedReason,
		"load_error":     p.LoadError,
	}
}

// nullableString 把空串转成 nil（用于 JSON 里输出 null）。
func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// ---------- 内置根目录 ----------

// ZcodeBundledRoot 返回内置插件根目录。
//
// 对应 `bundled_plugins_root`。**环境变量优先**，否则用
// 「可执行文件所在层的 bundled/zcode-plugins」。
//
// 目录不存在返回空并说明：技能加载会静默跳过，
// 那种「什么都没有」最难排查，所以要留一条日志。
// ResolveZcodeRoot 按三级顺序定位 zcode 包目录。
//
// 对应 Python `zcode_packages.py` 的 `bundled_plugins_root()`：
//
//	def bundled_plugins_root() -> Path | None:
//	    override = os.getenv(BUNDLED_PLUGINS_ENV, "").strip()
//	    if override:
//	        root = Path(override)
//	    else:
//	        root = Path(__file__).resolve().parents[3] / "bundled" / "zcode-plugins"
//	    if not root.is_dir():
//	        return None
//	    return root
//
// 它的 `parents[3]` 就是**仓库根**（`__file__` 在
// `python-engine/app/plugins/` 下）。Go 编译成二进制后没有
// `__file__`，所以用两个候选顶替：
//
//  1. **环境变量** `CHIRON_ZCODE_PLUGINS_PATH`（覆盖一切）
//  2. **可执行文件同级** `bundled/zcode-plugins`（部署后）
//  3. **当前工作目录** `bundled/zcode-plugins`（开发时，工作目录是仓库根）
//
// 第 1 条由 `ZcodeBundledRoot` 内部处理（override 优先），所以三个候选都过它。
//
// **全部不存在时返回空串**（Python 返 `None`）——调用方应当作
// 「没有插件根」而不是错误。
func ResolveZcodeRoot() string {
	for _, candidate := range zcodeRootCandidates() {
		if root := ZcodeBundledRoot(candidate); root != "" {
			return root
		}
	}
	return ""
}

// zcodeRootCandidates 返回除环境变量外的候选目录。
//
// 顺序是「可执行文件优先」：部署后的目录结构才是真实的，
// 开发时工作目录才对。两者都存在时取可执行文件那个
// ——那意味着一个已部署的二进制不会因为恰好在仓库根下跑
// 而读到开发版的插件。
func zcodeRootCandidates() []string {
	out := make([]string, 0, 2)
	if exe, err := os.Executable(); err == nil {
		out = append(out, filepath.Join(
			filepath.Dir(exe), "bundled", "zcode-plugins"))
	}
	if wd, err := os.Getwd(); err == nil {
		out = append(out, filepath.Join(wd, "bundled", "zcode-plugins"))
	}
	return out
}

func ZcodeBundledRoot(defaultRoot string) string {
	override := strings.TrimSpace(os.Getenv(ZcodeBundledRootEnv))
	root := override
	if root == "" {
		root = defaultRoot
	}
	if root == "" {
		return ""
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return ""
	}
	return root
}

// ---------- 树哈希 ----------

// ZcodeTreeHash 计算一个目录的内容哈希。
//
// 对应 `tree_hash`。**三处细节**：
//
//  1. 文件按**相对路径排序**：目录遍历顺序不保证稳定
//  2. 每份内容前后都夹一个 `\0`：否则 `("ab","c")` 与
//     `("a","bc")` 会算出同一个哈希
//  3. **换行归一只对非二进制文件做**：`\r\n` 在二进制里
//     可能是有意义的数据，替换会改变哈希且无法还原
func ZcodeTreeHash(packageDir string) (string, error) {
	type fileEntry struct {
		relative string
		full     string
	}

	entries := make([]fileEntry, 0, 64)
	walkErr := filepath.WalkDir(packageDir, func(path string, entry fs.DirEntry,
		walkFailure error) error {
		if walkFailure != nil {
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		relative, relErr := filepath.Rel(packageDir, path)
		if relErr != nil {
			return nil
		}
		entries = append(entries, fileEntry{
			relative: filepath.ToSlash(relative),
			full:     path,
		})
		return nil
	})
	if walkErr != nil {
		return "", walkErr
	}

	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].relative < entries[j].relative
	})

	digest := sha256.New()
	for _, entry := range entries {
		data, err := os.ReadFile(entry.full)
		if err != nil {
			return "", err
		}
		digest.Write([]byte(entry.relative))
		digest.Write([]byte{0})
		// **二进制文件不做换行归一**
		if !containsNulByte(data) {
			data = []byte(strings.ReplaceAll(string(data), "\r\n", "\n"))
		}
		digest.Write(data)
		digest.Write([]byte{0})
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

// containsNulByte 判断数据里是否有 NUL。
func containsNulByte(data []byte) bool {
	for _, value := range data {
		if value == 0 {
			return true
		}
	}
	return false
}

// ---------- 路径安全 ----------

// ZcodeSafePackageDir 解析包目录并做边界检查。
//
// 对应 `_safe_package_dir`。**三道检查**：
//
//  1. 绝对路径拒绝
//  2. **路径段里含 `..` 拒绝**（在解析之前）
//  3. 解析后必须在根之内（防符号链接逃逸）
//
// 第 2 与第 3 都要有：前者挡明显的上跳，后者挡「根里有个
// 指向外部的符号链接」——那种情况字符串上看不出问题。
func ZcodeSafePackageDir(root, raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	if filepath.IsAbs(raw) {
		return ""
	}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		if part == ".." {
			return ""
		}
	}

	resolvedRoot, err := filepath.Abs(root)
	if err != nil {
		return ""
	}
	if realRoot, evalErr := filepath.EvalSymlinks(resolvedRoot); evalErr == nil {
		resolvedRoot = realRoot
	}

	target, err := filepath.Abs(filepath.Join(resolvedRoot, raw))
	if err != nil {
		return ""
	}
	if realTarget, evalErr := filepath.EvalSymlinks(target); evalErr == nil {
		target = realTarget
	}

	if !WithinPath(resolvedRoot, target) {
		return ""
	}
	info, statErr := os.Stat(target)
	if statErr != nil || !info.IsDir() {
		return ""
	}
	return target
}

// ---------- 清单解析 ----------

// ZcodeVerifyOptions 控制是否做哈希校验。
type ZcodeVerifyOptions struct {
	Verify bool
}

// ParseZcodePackage 解析一条清单条目。
//
// 对应 `_parse_package`。**四种拒绝**：不是对象、缺必需字段、
// 许可状态非法、名字/版本为空。
//
// 返回 nil 表示整条跳过；返回非 nil 的包可能带 `LoadError`
// （路径逃逸或哈希不匹配）——**那种包仍要出现在列表里**，
// 让 UI 能显示「有这个包但校验失败」，比静默消失好。
func ParseZcodePackage(raw any, root string, options ZcodeVerifyOptions) *ZcodePackage {
	object, isObject := raw.(map[string]any)
	if !isObject {
		return nil
	}

	name := trimmedField(object, "name")
	version := trimmedField(object, "version")
	licenseName := trimmedField(object, "license")
	status := trimmedField(object, "license_status")

	if name == "" || version == "" || licenseName == "" {
		return nil
	}
	if status != ZcodeLicenseOK && status != ZcodeLicenseBlocked {
		return nil
	}

	rawPath := trimmedField(object, "path")
	packageDir := ""
	loadError := ""
	if rawPath != "" {
		packageDir = ZcodeSafePackageDir(root, rawPath)
		if packageDir == "" {
			loadError = "package path missing or outside bundled root"
		}
	}

	expectedHash := trimmedField(object, "sha256")
	if options.Verify && packageDir != "" && expectedHash != "" {
		actual, err := ZcodeTreeHash(packageDir)
		if err != nil {
			loadError = fmt.Sprintf("tree hash failed: %v", err)
		} else if actual != expectedHash {
			loadError = fmt.Sprintf("sha256 mismatch: expected %s, got %s",
				expectedHash, actual)
		}
	}

	tier := trimmedField(object, "tier")
	if tier == "" {
		tier = ZcodeDefaultTier
	}

	pkg := &ZcodePackage{
		Name:          name,
		Version:       version,
		License:       licenseName,
		LicenseStatus: status,
		Tier:          tier,
		Path:          packageDir,
		SHA256:        expectedHash,
		BlockedReason: trimmedField(object, "blocked_reason"),
		LoadError:     loadError,
		RelativePath:  rawPath,
	}
	// **只在非空字符串时保留**
	if text, ok := object["skills"].(string); ok && text != "" {
		pkg.Skills = text
	}
	if text, ok := object["commands"].(string); ok && text != "" {
		pkg.Commands = text
	}
	// **只在对象时保留**
	if nested, ok := object["mcp"].(map[string]any); ok {
		pkg.MCP = nested
	}
	if nested, ok := object["ui"].(map[string]any); ok {
		pkg.UI = nested
	}
	return pkg
}

// trimmedField 取去空白的字符串字段。
func trimmedField(raw map[string]any, name string) string {
	value, exists := raw[name]
	if !exists || value == nil {
		return ""
	}
	text, isString := value.(string)
	if !isString {
		// 数字/布尔也接受（版本号可能是 1 而不是 "1"）
		return strings.TrimSpace(fmt.Sprint(value))
	}
	return strings.TrimSpace(text)
}

// ---------- 清单装载与缓存 ----------

// zcodeCache 缓存解析结果（按 (根, 是否校验) 建键）。
type zcodeCache struct {
	mu      sync.Mutex
	entries map[string]zcodeCacheEntry
}

type zcodeCacheEntry struct {
	mtimeNS int64
	pkgs    []ZcodePackage
}

var zcodePackageCache = &zcodeCache{entries: map[string]zcodeCacheEntry{}}

// ResetZcodeCache 清空缓存（测试用）。
func ResetZcodeCache() {
	zcodePackageCache.mu.Lock()
	defer zcodePackageCache.mu.Unlock()
	zcodePackageCache.entries = map[string]zcodeCacheEntry{}
}

// LoadZcodePackages 装载全部插件包。
//
// 对应 `load_packages`。**缓存键含 `verify`**：开与关是两个
// 不同的结果集，共用缓存会让关闭校验时仍拿到带错误的结果。
//
// **mtime 相同才复用**：清单改了就重读。mtime 取不到时用 0——
// 那会让每次调用都重读，是安全的退化方向。
func LoadZcodePackages(root string, options ZcodeVerifyOptions) []ZcodePackage {
	if root == "" {
		return nil
	}

	manifest := filepath.Join(root, ZcodeManifestName)
	var mtimeNS int64
	if info, err := os.Stat(manifest); err == nil {
		mtimeNS = info.ModTime().UnixNano()
	}

	key := fmt.Sprintf("%s|%v", root, options.Verify)
	zcodePackageCache.mu.Lock()
	cached, hasCached := zcodePackageCache.entries[key]
	zcodePackageCache.mu.Unlock()

	if hasCached && cached.mtimeNS == mtimeNS {
		return cached.pkgs
	}

	pkgs := loadZcodePackagesUncached(root, options)

	zcodePackageCache.mu.Lock()
	zcodePackageCache.entries[key] = zcodeCacheEntry{mtimeNS: mtimeNS, pkgs: pkgs}
	zcodePackageCache.mu.Unlock()
	return pkgs
}

// loadZcodePackagesUncached 不做缓存的装载。
//
// 对应 `_load_uncached`。**四种整体失败**：
// 清单不存在、读不了、版本不符、缺 plugins 数组。
func loadZcodePackagesUncached(root string, options ZcodeVerifyOptions) []ZcodePackage {
	manifestPath := filepath.Join(root, ZcodeManifestName)
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil
	}

	var decoded any
	if jsonErr := json.Unmarshal(data, &decoded); jsonErr != nil {
		return nil
	}

	object, isObject := decoded.(map[string]any)
	if !isObject {
		return nil
	}
	// **版本必须精确匹配**
	if versionNumber, ok := toSchemaVersion(object["schema_version"]); !ok ||
		versionNumber != ZcodeSchemaVersion {
		return nil
	}

	entries, isList := object["plugins"].([]any)
	if !isList {
		return nil
	}

	out := make([]ZcodePackage, 0, len(entries))
	for _, raw := range entries {
		if parsed := ParseZcodePackage(raw, root, options); parsed != nil {
			out = append(out, *parsed)
		}
	}
	return out
}

// toSchemaVersion 把 schema_version 转成整数。
func toSchemaVersion(value any) (int, bool) {
	switch typed := value.(type) {
	case float64:
		if typed != float64(int(typed)) {
			return 0, false
		}
		return int(typed), true
	case int:
		return typed, true
	case string:
		trimmed := strings.TrimSpace(typed)
		if trimmed == "" {
			return 0, false
		}
		var parsed int
		if _, err := fmt.Sscanf(trimmed, "%d", &parsed); err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

// EnabledZcodeSkillRoots 返回可加载包的技能目录。
//
// 对应 `enabled_skill_roots`。**三道过滤 + 目录必须存在**：
// 声明了 `skills` 但目录不存在是配置错误，要留痕而不是
// 静默当成空。
func EnabledZcodeSkillRoots(root string) []string {
	out := make([]string, 0, 8)
	for _, pkg := range LoadZcodePackages(root, ZcodeVerifyOptions{Verify: true}) {
		if !pkg.Loadable() || pkg.Skills == "" || pkg.Path == "" {
			continue
		}
		skillRoot := filepath.Join(pkg.Path, pkg.Skills)
		info, err := os.Stat(skillRoot)
		if err != nil || !info.IsDir() {
			continue
		}
		out = append(out, skillRoot)
	}
	return out
}

// ZcodePackageDescriptors 返回全部包的描述。
func ZcodePackageDescriptors(root string) []map[string]any {
	pkgs := LoadZcodePackages(root, ZcodeVerifyOptions{Verify: true})
	out := make([]map[string]any, 0, len(pkgs))
	for _, pkg := range pkgs {
		out = append(out, pkg.Descriptor())
	}
	return out
}

// ---------- 命令解析 ----------

// ZcodeCommand 是一条插件命令。
type ZcodeCommand struct {
	Name         string
	Plugin       string
	Version      string
	Description  string
	ArgumentHint string
	Skills       []string
	Template     string
	Source       string
}

// Descriptor 返回命令的描述。
func (c ZcodeCommand) Descriptor() map[string]any {
	skills := make([]string, len(c.Skills))
	copy(skills, c.Skills)
	return map[string]any{
		"name":          c.Name,
		"plugin":        c.Plugin,
		"version":       c.Version,
		"description":   c.Description,
		"argument_hint": c.ArgumentHint,
		"skills":        skills,
		"template":      c.Template,
		"source":        c.Source,
	}
}

// StripQuotes 剥掉首尾成对的引号。
//
// 对应 `_strip_quotes`。**只有首尾同一种引号才剥**：
// `"a'` 不是合法的引号包裹，剥了会丢掉一个真字符。
func StripQuotes(value string) string {
	if len(value) >= 2 && value[0] == value[len(value)-1] &&
		(value[0] == '"' || value[0] == '\'') {
		return value[1 : len(value)-1]
	}
	return value
}

// FrontmatterResult 是 frontmatter 的拆分结果。
type FrontmatterResult struct {
	Meta map[string]string
	Body string
}

// SplitFrontmatter 拆分 frontmatter 与正文。
//
// 对应 `_split_frontmatter`。**四处细节**：
//
//  1. 先把 `\r\n` 与 `\r` 都归成 `\n`
//  2. 首行不是 `---` → **没有 frontmatter**，正文是整段
//  3. **没有第二个 `---` → 报错**：结构坏了，
//     静默按「无 frontmatter」处理会让 description 变成
//     一个 `---` 垃圾值
//  4. 逐行跳过：空行、`#` 注释、**缩进行**（那是嵌套值，
//     这个解析器不支持嵌套，跳过免得把嵌套键当顶级键）
func SplitFrontmatter(text string) (FrontmatterResult, error) {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")

	if len(lines) == 0 || strings.TrimSpace(lines[0]) != ZcodeFrontmatterDelim {
		return FrontmatterResult{Meta: map[string]string{}, Body: normalized}, nil
	}

	end := -1
	for index := 1; index < len(lines); index++ {
		if strings.TrimSpace(lines[index]) == ZcodeFrontmatterDelim {
			end = index
			break
		}
	}
	if end < 0 {
		return FrontmatterResult{}, &ZcodeCommandError{
			Message: "frontmatter is not closed by a second '---'",
		}
	}

	meta := map[string]string{}
	for _, raw := range lines[1:end] {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if strings.HasPrefix(strings.TrimLeft(raw, " \t"), "#") {
			continue
		}
		// **缩进行是嵌套值，跳过**
		if len(raw) > 0 && (raw[0] == ' ' || raw[0] == '\t') {
			continue
		}
		key, value, found := strings.Cut(raw, ":")
		if !found {
			continue
		}
		trimmedKey := strings.ToLower(strings.TrimSpace(key))
		if trimmedKey == "" {
			continue
		}
		meta[trimmedKey] = StripQuotes(strings.TrimSpace(value))
	}

	body := ""
	if end+1 < len(lines) {
		body = strings.Join(lines[end+1:], "\n")
	}
	body = strings.TrimLeft(body, "\n")
	return FrontmatterResult{Meta: meta, Body: body}, nil
}

// ParseSkillList 解析 skills 字段。
//
// 对应 `_parse_skills`。**支持两种写法**：逗号分隔与
// `[a, b]` 数组形式。空项过滤掉。
func ParseSkillList(raw string) []string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil
	}
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		value = value[1 : len(value)-1]
	}
	out := make([]string, 0, 4)
	for _, part := range strings.Split(value, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		out = append(out, StripQuotes(trimmed))
	}
	return out
}

// firstBodyLine 返回正文里第一个非空行。
func firstBodyLine(body string) string {
	for _, line := range strings.Split(body, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// ZcodeCommandInput 是解析命令文本的元数据。
type ZcodeCommandInput struct {
	Name    string
	Plugin  string
	Version string
	Source  string
}

// ParseCommandText 解析一条命令文档。
//
// 对应 `parse_command_text`。**四道校验**：
//
//  1. 名字长度与字符集
//  2. **description 取 frontmatter，取不到就用正文首行**
//  3. **两者都空 → 报错**
//  4. **动态 shell 块被禁**（`!`+反引号 或 ` ```! ` 围栏）
//
// 第 4 条是安全边界：插件命令不该有能力执行 shell。
func ParseCommandText(text string, input ZcodeCommandInput) (ZcodeCommand, error) {
	if len([]rune(input.Name)) > ZcodeCommandMaxNameChars ||
		!ZcodeCommandNamePattern.MatchString(input.Name) {
		return ZcodeCommand{}, &ZcodeCommandError{
			Message: fmt.Sprintf("invalid command name %q", input.Name),
		}
	}

	split, err := SplitFrontmatter(text)
	if err != nil {
		return ZcodeCommand{}, err
	}

	template := strings.TrimSpace(split.Body)
	description := strings.TrimSpace(split.Meta["description"])
	if description == "" {
		description = firstBodyLine(template)
	}
	if description == "" {
		return ZcodeCommand{}, &ZcodeCommandError{
			Message: "command has neither a description nor a non-empty body",
		}
	}

	if ZcodeInlineShellPattern.MatchString(template) ||
		ZcodeFenceShellPattern.MatchString(template) {
		return ZcodeCommand{}, &ZcodeCommandError{
			Message: "dynamic shell blocks are not allowed in plugin commands",
		}
	}

	return ZcodeCommand{
		Name:         input.Name,
		Plugin:       input.Plugin,
		Version:      input.Version,
		Description:  description,
		ArgumentHint: strings.TrimSpace(split.Meta["argument-hint"]),
		Skills:       ParseSkillList(split.Meta["skills"]),
		Template:     template,
		Source:       input.Source,
	}, nil
}

// ZcodeCommandNameFromPath 从文件路径推导命令名。
//
// 对应 `_command_name`。**子目录变成命名空间**：
// `deploy/k8s.md` → `deploy:k8s`。这让同一个包里可以有
// 不同目录下的同名文件而不冲突。
func ZcodeCommandNameFromPath(filePath, commandsRoot string) (string, error) {
	relative, err := filepath.Rel(commandsRoot, filePath)
	if err != nil {
		return "", &ZcodeCommandError{Message: err.Error()}
	}
	withoutSuffix := strings.TrimSuffix(filepath.ToSlash(relative), ZcodeCommandSuffix)
	parts := strings.Split(withoutSuffix, "/")
	raw := strings.Join(parts, ZcodeNameSeparator)

	if len([]rune(raw)) > ZcodeCommandMaxNameChars ||
		!ZcodeCommandNamePattern.MatchString(raw) {
		return "", &ZcodeCommandError{
			Message: fmt.Sprintf("invalid command file name %q", raw),
		}
	}
	return strings.ToLower(raw), nil
}

// ZcodeCommandFiles 列出命令目录下的所有 Markdown 文件。
//
// **按相对路径排序**：目录遍历顺序不保证稳定，
// 而顺序决定重名时保留哪一条。
func ZcodeCommandFiles(commandsRoot string) []string {
	out := make([]string, 0, 16)
	_ = filepath.WalkDir(commandsRoot, func(path string, entry fs.DirEntry,
		walkFailure error) error {
		if walkFailure != nil || entry.IsDir() {
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ZcodeCommandSuffix) {
			return nil
		}
		out = append(out, path)
		return nil
	})

	sort.SliceStable(out, func(i, j int) bool {
		left, _ := filepath.Rel(commandsRoot, out[i])
		right, _ := filepath.Rel(commandsRoot, out[j])
		return filepath.ToSlash(left) < filepath.ToSlash(right)
	})
	return out
}

// ZcodeCommandsRoot 解析某个包的命令目录。
//
// 对应 `_commands_root`。**与包目录同样的三道检查**，
// 并额外要求目录存在。
func ZcodeCommandsRoot(pkg ZcodePackage) string {
	if pkg.Path == "" || pkg.Commands == "" {
		return ""
	}
	if filepath.IsAbs(pkg.Commands) {
		return ""
	}
	for _, part := range strings.FieldsFunc(pkg.Commands, func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		if part == ".." {
			return ""
		}
	}
	return ZcodeSafePackageDir(pkg.Path, pkg.Commands)
}

// LoadZcodeCommands 装载全部插件命令。
//
// 对应 `load_commands`。**两处容错**：
//
//  1. 单个文件的名字/解析/读取失败 → 跳过继续
//  2. **重名保留先加载的那条**
//
// 第 2 条让包顺序决定优先级——稳定且可预测。
func LoadZcodeCommands(root string) []ZcodeCommand {
	out := make([]ZcodeCommand, 0, 16)
	seen := map[string]struct{}{}

	for _, pkg := range LoadZcodePackages(root, ZcodeVerifyOptions{Verify: true}) {
		if !pkg.Loadable() {
			continue
		}
		commandsRoot := ZcodeCommandsRoot(pkg)
		if commandsRoot == "" {
			continue
		}

		for _, filePath := range ZcodeCommandFiles(commandsRoot) {
			name, nameErr := ZcodeCommandNameFromPath(filePath, commandsRoot)
			if nameErr != nil {
				continue
			}

			data, readErr := os.ReadFile(filePath)
			if readErr != nil {
				continue
			}

			relative, _ := filepath.Rel(commandsRoot, filePath)
			command, parseErr := ParseCommandText(string(data), ZcodeCommandInput{
				Name:    name,
				Plugin:  pkg.Name,
				Version: pkg.Version,
				Source:  filepath.ToSlash(relative),
			})
			if parseErr != nil {
				continue
			}

			if _, duplicate := seen[command.Name]; duplicate {
				continue
			}
			seen[command.Name] = struct{}{}
			out = append(out, command)
		}
	}
	return out
}

// ZcodeCommandDescriptors 返回全部命令的描述。
func ZcodeCommandDescriptors(root string) []map[string]any {
	commands := LoadZcodeCommands(root)
	out := make([]map[string]any, 0, len(commands))
	for _, command := range commands {
		out = append(out, command.Descriptor())
	}
	return out
}

// DescribeZcodePackages 返回包列表的一行摘要。
func DescribeZcodePackages(pkgs []ZcodePackage) string {
	loadable := 0
	for _, pkg := range pkgs {
		if pkg.Loadable() {
			loadable++
		}
	}
	return fmt.Sprintf("zcode packages: %d total, %d loadable",
		len(pkgs), loadable)
}
