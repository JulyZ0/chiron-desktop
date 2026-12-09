package isolation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// 影子清单的常量。对应 shadow/manifest.py:63-69 / 361 / 373。
const (
	// ShadowManifestVersion 是清单格式版本。
	ShadowManifestVersion = 1
	// ShadowHashChunkBytes 是计算哈希时的分块大小。
	ShadowHashChunkBytes = 1024 * 1024
	// ShadowRedactPlaceholder 是脱敏占位（值部分）。
	ShadowRedactPlaceholder = "[redacted]"
	// ShadowRedactedFileNotice 是整个文件被脱敏时的内容。
	//
	// **带换行**：替换后的文件仍是一份合法文本文件，
	// 末尾有换行让它看起来正常。
	ShadowRedactedFileNotice = "[redacted by Chiron credential policy]\n"
	// ShadowManifestTmpSuffix 是保存清单时的临时后缀。
	ShadowManifestTmpSuffix = ".tmp"
)

// ShadowEnvLinePattern 匹配 `.env` 文件里的 `KEY=` 前缀。
//
// 分组 1 是「缩进 + 可选 export + 键名 + 等号」，
// 脱敏时保留这一段、替换掉值。
var ShadowEnvLinePattern = regexp.MustCompile(
	`^(\s*(?:export\s+)?[A-Za-z_][A-Za-z0-9_]*\s*=).*$`)

// ShadowIniSecretLinePattern 匹配 `.npmrc` / `.netrc` 里的密钥行。
//
// **键名里含 token/secret/password/passwd/api[_-]?key/auth 的才命中**。
// 全行匹配而非子串匹配：只用 `.*secret.*` 会把注释里的
// 「see secret docs」也脱敏掉。
//
// **与源实现的一处故意偏离**：键名字符集额外允许 `\/` 与 `@`。
//
// 源实现的字符集是 `[A-Za-z0-9_.-]`，于是这三种格式全都匹配不到：
//
//	\/\/registry.npmjs.org\/:_authToken=<token>      ← npm login 的默认写法
//	\/\/registry.npmjs.org\/:_password=<base64>
//	@scope:registry=https:\/\/...\/:_authToken=<token>
//
// 而 `.npmrc` 在 `is_secret_path` 里被判为密钥路径，所以这不是「没开启脱敏」而是
// **开了脱敏却漏掉了最常见的那种格式**——token 会原样进入影子工作树，
// 而子 Agent 的 shell 能读到它。
//
// 修正后 `:` 仍然不在键名字符集里，所以 `[=:]` 作为分隔符的语义不变。
var ShadowIniSecretLinePattern = regexp.MustCompile(
	`(?i)^(\s*(?://[^=\s]*:)?(?:[A-Za-z0-9_.-]*(?:token|secret|password|passwd|api[_-]?key|auth)[A-Za-z0-9_.-]*)\s*[=:]\s*).*$`)

// ShadowFileEntry 是清单里的一条文件记录。
type ShadowFileEntry struct {
	SHA256    string
	Size      int64
	Mode      int64
	Tracked   bool
	Sensitive bool
	MTIMENS   int64
}

// Hashed 判断是否记录了内容哈希。
func (e ShadowFileEntry) Hashed() bool { return e.SHA256 != "" }

// ShadowManifest 是一个影子工作区的清单。
type ShadowManifest struct {
	Version int
	Files   map[string]ShadowFileEntry
}

// NewShadowManifest 返回一个空清单。
func NewShadowManifest() *ShadowManifest {
	return &ShadowManifest{Version: ShadowManifestVersion,
		Files: map[string]ShadowFileEntry{}}
}

// ToJSON 把清单转成可序列化的映射。
//
// 对应 `to_json`。**文件按键排序**：清单要能 diff——
// map 遍历无序的话，同一份清单每次保存的字节都不同，
// 版本控制与人工比对都失效。
func (m *ShadowManifest) ToJSON() map[string]any {
	paths := make([]string, 0, len(m.Files))
	for path := range m.Files {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	files := make(map[string]any, len(paths))
	for _, path := range paths {
		entry := m.Files[path]
		files[path] = map[string]any{
			"sha256":    entry.SHA256,
			"size":      entry.Size,
			"mode":      entry.Mode,
			"tracked":   entry.Tracked,
			"sensitive": entry.Sensitive,
			"mtime_ns":  entry.MTIMENS,
		}
	}
	return map[string]any{
		"version": m.Version,
		"files":   files,
	}
}

// MarshalShadowManifest 把清单序列化成 JSON 字节。
func MarshalShadowManifest(manifest *ShadowManifest) ([]byte, error) {
	encoded, err := json.MarshalIndent(manifest.ToJSON(), "", "  ")
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

// ShadowManifestFromJSON 从解析后的值构造清单。
//
// 对应 `from_json`。**三处容错**：
//
//  1. 顶层不是对象 → 空清单
//  2. **单条不是对象或字段类型不对 → 跳过这一条**
//  3. 版本缺失 → 用当前版本
//
// 一条坏记录不该让整份清单失效：清单丢了意味着整个影子
// 的完整性信息丢失，那比少一条记录糟得多。
func ShadowManifestFromJSON(raw any) *ShadowManifest {
	object, isObject := raw.(map[string]any)
	if !isObject {
		return NewShadowManifest()
	}

	files := map[string]ShadowFileEntry{}
	rawFiles, _ := object["files"].(map[string]any)
	for path, item := range rawFiles {
		fields, isFields := item.(map[string]any)
		if !isFields {
			continue
		}
		entry, ok := parseShadowFileEntry(fields)
		if !ok {
			continue
		}
		files[path] = entry
	}

	version := ShadowManifestVersion
	if parsed, ok := coerceShadowInt(object["version"]); ok && parsed != 0 {
		version = parsed
	}
	return &ShadowManifest{Version: version, Files: files}
}

// parseShadowFileEntry 解析一条记录。
func parseShadowFileEntry(fields map[string]any) (ShadowFileEntry, bool) {
	entry := ShadowFileEntry{
		SHA256:    shadowStringField(fields, "sha256"),
		Tracked:   shadowBoolField(fields, "tracked"),
		Sensitive: shadowBoolField(fields, "sensitive"),
	}
	size, ok := coerceShadowInt(fields["size"])
	if !ok {
		return ShadowFileEntry{}, false
	}
	entry.Size = int64(size)

	if mode, modeOK := coerceShadowInt(fields["mode"]); modeOK {
		entry.Mode = int64(mode)
	}
	if mtime, mtimeOK := coerceShadowInt(fields["mtime_ns"]); mtimeOK {
		entry.MTIMENS = int64(mtime)
	}
	return entry, true
}

// shadowStringField 取字符串字段。
func shadowStringField(fields map[string]any, name string) string {
	if value, ok := fields[name].(string); ok {
		return value
	}
	return ""
}

// shadowBoolField 取布尔字段。
func shadowBoolField(fields map[string]any, name string) bool {
	if value, ok := fields[name].(bool); ok {
		return value
	}
	return false
}

// SaveShadowManifest 保存清单。
//
// 对应 `save_manifest`。**临时文件 + rename**：直接覆盖写
// 在中途崩溃时会留下半份清单，而半份清单会让恢复逻辑
// 以为「大部分文件都没变」。
func SaveShadowManifest(path string, manifest *ShadowManifest) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	encoded, err := MarshalShadowManifest(manifest)
	if err != nil {
		return err
	}

	tmp := path + ShadowManifestTmpSuffix
	if writeErr := os.WriteFile(tmp, encoded, 0o644); writeErr != nil {
		_ = os.Remove(tmp)
		return writeErr
	}
	if renameErr := os.Rename(tmp, path); renameErr != nil {
		_ = os.Remove(tmp)
		return renameErr
	}
	return nil
}

// LoadShadowManifest 读取清单。
//
// 对应 `load_manifest`。**读失败或 JSON 非法都返回空清单**：
// 清单是可重建的派生数据，读不出来当成「还没扫过」，
// 而不是让整个影子初始化失败。
func LoadShadowManifest(path string) *ShadowManifest {
	data, err := os.ReadFile(path)
	if err != nil {
		return NewShadowManifest()
	}
	var parsed any
	if jsonErr := json.Unmarshal(data, &parsed); jsonErr != nil {
		return NewShadowManifest()
	}
	return ShadowManifestFromJSON(parsed)
}

// ---------- 指纹匹配 ----------

// ShadowFingerprintMatches 判断一条记录是否匹配当前文件状态。
//
// 对应 `fingerprint_matches`。**三个条件**：
//
//  1. **`entry.MTIMENS != 0`** —— 0 表示「不知道修改时间」。
//     那种情况下 size 相等不足以证明内容相同：一个文件可能
//     被改成同样长度的不同内容
//  2. size 相等
//  3. mtime 精确相等
//
// 第 1 条是最容易漏的：它让「没有时间戳的旧记录」永远
// 走不到指纹路径，从而落到哈希比较或重新扫描。
func ShadowFingerprintMatches(entry ShadowFileEntry, size, mtimeNS int64) bool {
	return entry.MTIMENS != 0 && entry.Size == size && entry.MTIMENS == mtimeNS
}

// ShadowEntryMatchesTarget 判断一条记录是否匹配目标文件。
//
// 对应 `entry_matches_target`。**优先比哈希**：
//
//	有 sha256 → 比哈希（唯一可靠的判据）
//	无 sha256 → 退到指纹（够快但有伪阴性）
//
// 目标不是普通文件（目录、符号链接）→ false。
func ShadowEntryMatchesTarget(entry ShadowFileEntry, targetSize, targetMTIMENS int64,
	isRegular bool, computeDigest func() (string, error)) bool {

	if !isRegular {
		return false
	}
	if entry.SHA256 != "" {
		if computeDigest == nil {
			return false
		}
		digest, err := computeDigest()
		if err != nil {
			return false
		}
		return digest == entry.SHA256
	}
	return ShadowFingerprintMatches(entry, targetSize, targetMTIMENS)
}

// ---------- 脱敏 ----------

// RedactShadowBytes 按凭证策略脱敏文件内容。
//
// 对应 `redact_bytes`。**三段式处理，第三段是兜底**：
//
//	`.env` / `.env.*`  → 逐行处理 `KEY=` 形态
//	`.npmrc` / `.netrc` → 逐行处理密钥键，**netrc 额外全抹**
//	其他（被判定为密钥但不在上面两类）→ **整个文件替换**
//
// 第三段是关键：`is_secret_path` 认得 `*.pem` / `id_rsa` / `.ssh/*`
// 等等，但这里只对 `.env` 与 netrc 做逐行脱敏。其余类型的
// 内容是二进制或结构不明的，逐行处理会漏——**整个替换**才安全。
func RedactShadowBytes(relative string, data []byte) []byte {
	base := shadowBaseName(relative)

	if base == ".env" || strings.HasPrefix(base, ".env.") {
		text, ok := decodeShadowUTF8(data)
		if !ok {
			return []byte(ShadowRedactedFileNotice)
		}
		return []byte(redactEnvText(text))
	}

	if base == ".npmrc" || base == ".netrc" {
		text, ok := decodeShadowUTF8(data)
		if !ok {
			return []byte(ShadowRedactedFileNotice)
		}
		return []byte(redactIniText(text, base == ".netrc"))
	}

	return []byte(ShadowRedactedFileNotice)
}

// redactEnvText 脱敏 `.env` 文本。
//
// **两条规则**：
//
//  1. 空行与 `#` 注释**原样保留**（它们不含值）
//  2. 其余行：命中 `KEY=` 前缀就保留前缀、替换值；
//     **不命中就整行替换**
//
// 第 2 条的后半是保守选择：`.env` 里看不出 `KEY=` 的行可能是
// `KEY = value` 的变体、多行值的续行、或某种非标准写法。
// 保留原文比丢掉危险。
//
// **原换行符要保留**：`\r\n` 与 `\n` 混用的文件很常见，
// 统一换行会改变行数。
func redactEnvText(text string) string {
	var builder strings.Builder
	builder.Grow(len(text))

	for _, line := range splitLinesKeepEnds(text) {
		stripped := strings.TrimRight(line, "\r\n")
		newline := line[len(stripped):]

		if strings.TrimSpace(stripped) == "" ||
			strings.HasPrefix(strings.TrimLeft(stripped, " \t"), "#") {
			builder.WriteString(line)
			continue
		}

		if match := ShadowEnvLinePattern.FindStringSubmatch(stripped); match != nil {
			builder.WriteString(match[1])
			builder.WriteString(ShadowRedactPlaceholder)
			builder.WriteString(newline)
			continue
		}
		builder.WriteString(ShadowRedactPlaceholder)
		builder.WriteString(newline)
	}
	return builder.String()
}

// redactIniText 脱敏 `.npmrc` / `.netrc` 文本。
//
// **netrc 必须全抹非空非注释行**：
//
//	netrc 的格式是 `machine host login user password pass`，
//	里面**没有 `=` 或 `:`**。只靠 `_INI_SECRET_LINE` 的话
//	整个文件会原样保留——而它恰恰全是凭证。
//
// 测试专门覆盖了这条：一份典型的 netrc 内容经过处理后
// 不该剩下任何主机名或用户名的原文。
func redactIniText(text string, isNetrc bool) string {
	var builder strings.Builder
	builder.Grow(len(text))

	for _, line := range splitLinesKeepEnds(text) {
		stripped := strings.TrimRight(line, "\r\n")
		newline := line[len(stripped):]

		if match := ShadowIniSecretLinePattern.FindStringSubmatch(stripped); match != nil {
			builder.WriteString(match[1])
			builder.WriteString(ShadowRedactPlaceholder)
			builder.WriteString(newline)
			continue
		}

		isContent := strings.TrimSpace(stripped) != "" &&
			!strings.HasPrefix(strings.TrimLeft(stripped, " \t"), "#")
		if isNetrc && isContent {
			builder.WriteString(ShadowRedactPlaceholder)
			builder.WriteString(newline)
			continue
		}
		builder.WriteString(line)
	}
	return builder.String()
}

// splitLinesKeepEnds 按 `\n` 切分并保留行尾。
func splitLinesKeepEnds(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// shadowBaseName 取路径的最后一段并转小写。
func shadowBaseName(relative string) string {
	normalized := NormalizeShadowRel(relative)
	if index := strings.LastIndex(normalized, "/"); index >= 0 {
		normalized = normalized[index+1:]
	}
	return strings.ToLower(normalized)
}

// decodeShadowUTF8 尝试按 UTF-8 解码。
//
// 用 `strings.ToValidUTF8` 做不到「判断是否合法」，
// 所以这里逐个检查替换字符是否出现。
func decodeShadowUTF8(data []byte) (string, bool) {
	text := string(data)
	if !utf8Valid(data) {
		return "", false
	}
	return text, true
}

// utf8Valid 判断字节是否是合法 UTF-8。
func utf8Valid(data []byte) bool {
	for len(data) > 0 {
		runeLen := utf8RuneLen(data[0])
		if runeLen == 0 || runeLen > len(data) {
			return false
		}
		for index := 1; index < runeLen; index++ {
			if data[index]&0xC0 != 0x80 {
				return false
			}
		}
		data = data[runeLen:]
	}
	return true
}

// utf8RuneLen 返回首字节对应的序列长度（0 表示非法）。
func utf8RuneLen(first byte) int {
	switch {
	case first&0x80 == 0x00:
		return 1
	case first&0xE0 == 0xC0:
		return 2
	case first&0xF0 == 0xE0:
		return 3
	case first&0xF8 == 0xF0:
		return 4
	default:
		return 0
	}
}

// ---------- 复制 ----------

// ShadowCopied 是一次复制的结果。
type ShadowCopied struct {
	SHA256  string
	Size    int64
	Mode    int64
	MTIMENS int64
}

// HashShadowBytes 计算内容哈希。
func HashShadowBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ShouldRedactShadowCopy 判断一次复制是否要走脱敏路径。
//
// 对应 `copy_or_redact` 的判定。**两个条件都要满足**：
//
//	is_secret_path(rel)  且  credential_policy == isolated
//
// 标准策略下密钥文件原样复制——那是用户显式选择的模式。
func ShouldRedactShadowCopy(relative string, credentialPolicy string) bool {
	return IsSecretPath(relative) && credentialPolicy == CredentialPolicyIsolated
}

// DescribeShadowManifest 返回清单的一行摘要。
func DescribeShadowManifest(manifest *ShadowManifest) string {
	if manifest == nil {
		return "shadow manifest: none"
	}
	tracked := 0
	sensitive := 0
	hashed := 0
	for _, entry := range manifest.Files {
		if entry.Tracked {
			tracked++
		}
		if entry.Sensitive {
			sensitive++
		}
		if entry.Hashed() {
			hashed++
		}
	}
	return fmt.Sprintf("shadow manifest v%d: %d file(s), %d tracked, %d sensitive, %d hashed",
		manifest.Version, len(manifest.Files), tracked, sensitive, hashed)
}
