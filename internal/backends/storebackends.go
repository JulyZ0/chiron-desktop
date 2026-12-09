package backends

import (
	"encoding/base64"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// ---------- glob 转正则 ----------

// GlobStarSlashReplacement 是 `**/` 的正则形态。
//
// **`(?:.*/)?` 表示「零个或多个目录」**：`**/*.go` 必须能匹配
// 顶层的 `a.go`。写成 `.*/` 的话只匹配有目录层级的情况，
// 顶层文件会被漏掉。
const GlobStarSlashReplacement = `(?:.*/)?`

// GlobToRegex 把 glob 模式转成正则。
//
// 对应 _glob_to_regex。**四条规则**：
//
//	**\/  → (?:.*/)?     零或多个目录
//	*     → [^/]*        不跨目录
//	?     → [^/]         单个非分隔符
//	[...] → 原样透传      不转义
//
// 两处源实现的限制（保真不修）：
//
//  1. **`[...]` 原样透传**：glob 习惯的 `[!x]` 在正则里不是否定
//     （正则用 `[^x]`），所以 `[!x]` 实际匹配「`!` 或 `x`」。
//  2. **孤立的 `**`（不跟斜杠）退化成两个 `*`**，即 `[^/]*[^/]*`,
//     等价于单个 `[^/]*`——不能跨目录。
//
// 未闭合的 `[` 按字面字符处理（转义），不报错。
func GlobToRegex(pattern string) (*regexp.Regexp, error) {
	var builder strings.Builder
	builder.WriteString("^")

	index := 0
	for index < len(pattern) {
		// **`**/` 优先判断**，否则会被单个 `*` 吃掉
		if strings.HasPrefix(pattern[index:], "**/") {
			builder.WriteString(GlobStarSlashReplacement)
			index += 3
			continue
		}

		char := pattern[index]
		switch char {
		case '*':
			builder.WriteString("[^/]*")
		case '?':
			builder.WriteString("[^/]")
		case '[':
			end := strings.IndexByte(pattern[index+1:], ']')
			if end < 0 {
				// 未闭合：按字面字符
				builder.WriteString(regexp.QuoteMeta("["))
				break
			}
			// **原样透传字符类**
			builder.WriteString(pattern[index : index+1+end+1])
			index = index + 1 + end + 1
			continue
		default:
			builder.WriteString(regexp.QuoteMeta(string(char)))
		}
		index++
	}

	builder.WriteString("$")
	return regexp.Compile(builder.String())
}

// GlobMatches 判断路径是否匹配 glob。
func GlobMatches(pattern, target string) bool {
	compiled, err := GlobToRegex(pattern)
	if err != nil {
		return false
	}
	return compiled.MatchString(target)
}

// ---------- filestore 的纯逻辑 ----------

// FilestoreListPath 是列举接口的路径。
const FilestoreListPath = "/v1/internal/storage/list"

// FilestoreReadPath 是读取接口的路径。
const FilestoreReadPath = "/v1/internal/storage/read"

// FilestoreWritePath 是写入接口的路径。
const FilestoreWritePath = "/v1/internal/storage/write"

// FilestoreDeletePath 是删除接口的路径。
const FilestoreDeletePath = "/v1/internal/storage/delete"

// FilestoreNotConfigured 是后端未配置的错误。
const FilestoreNotConfigured = "file store backend not configured"

// FilestoreBackendKind 是启用文件存储后端的配置值。
const FilestoreBackendKind = "filestore"

// FilestoreInternalTokenHeader 是内部令牌的请求头。
const FilestoreInternalTokenHeader = "X-Internal-Token"

// RootPaths 是表示「根目录」的三种写法。
var RootPaths = []string{".", "./", ""}

// IsRootPath 判断路径是否表示根。
func IsRootPath(value string) bool {
	for _, candidate := range RootPaths {
		if value == candidate {
			return true
		}
	}
	return false
}

// FilestorePrefix 把路径归一成列举前缀。
//
// 对应 `"" if path in (".", "./", "") else path.strip("/")`。
//
// **根路径归一成空串**：列举接口用空前缀表示「全部」，
// 传 `"."` 会让服务端去找名叫 `.` 的目录。
func FilestorePrefix(rawPath string) string {
	if IsRootPath(rawPath) {
		return ""
	}
	return strings.Trim(rawPath, "/")
}

// DecodeFilestoreText 解码读取接口返回的正文。
//
// 对应 `_decode`。**base64 失败返回空串而不是报错**：
// 解不出来就等于没有内容，上层会当成空文件——
// 这比让整次读取失败更宽容，也符合源行为。
func DecodeFilestoreText(payload map[string]any) string {
	encoding := stringValueOfPayload(payload["encoding"])
	content := stringValueOfPayload(payload["content"])

	if encoding != "base64" {
		return content
	}

	decoded, err := base64.StdEncoding.DecodeString(content)
	if err != nil {
		return ""
	}
	return strings.ToValidUTF8(string(decoded), "\uFFFD")
}

// stringValueOfPayload 把载荷值转成字符串。
func stringValueOfPayload(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// SliceFilestoreText 切分读取结果。
//
// **truncated 的算法与 local 后端形式不同但结果等价**：
//
//	filestore: (offset + limit) < len(lines)
//	local:     (offset + len(page)) < total
//
// 看上去不同，实际两者等价。因为切片后
// `len(page) = min(limit, len(lines)-offset)`，所以
// `offset + len(page) = min(offset+limit, len(lines))`；
//
//	若 offset+limit >  len(lines)，两边都是 false
//	若 offset+limit <= len(lines)，两边相等
//
// 这一点是测试发现的：第一版我写了「两个后端
// 不一致、filestore 会误报」，实际不成立。
func SliceFilestoreText(text string, offset, limit int) ReadResult {
	lines := splitPlainLines(text)

	if limit <= 0 {
		return ReadResult{
			Content:    text,
			TotalLines: len(lines),
			Offset:     0,
			Limit:      0,
		}
	}

	page := sliceLines(lines, offset, limit)
	return ReadResult{
		Content:    strings.Join(page, "\n"),
		TotalLines: len(lines),
		Offset:     offset,
		Limit:      limit,
		Truncated:  (offset + limit) < len(lines),
	}
}

// splitPlainLines 按 `\n` 切分（不保留行尾）。
//
// 对应 `str.splitlines()`。**末尾换行不产生额外空行**。
func splitPlainLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// sliceLines 安全取子区间。
func sliceLines(lines []string, offset, limit int) []string {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(lines) {
		return nil
	}
	end := offset + limit
	if limit <= 0 || end > len(lines) {
		end = len(lines)
	}
	out := make([]string, end-offset)
	copy(out, lines[offset:end])
	return out
}

// ShouldUseFilestore 判断是否应使用文件存储后端。
//
// 对应 build_filestore_backend_from_settings 的门控。
// **两个条件都要满足**：配置声明了 filestore **且** 有网关地址。
//
// 只有配置没有地址时不启用——那说明部署漏了配置项，
// 静默退回本地后端比打到一个空地址好。
func ShouldUseFilestore(backendKind, baseURL string) bool {
	kind := strings.TrimSpace(backendKind)
	if kind == "" {
		kind = "local"
	}
	if kind != FilestoreBackendKind {
		return false
	}
	return strings.TrimSpace(baseURL) != ""
}

// FilestoreIdentity 归一租户与用户标识。
//
// 对应 `get_tenant_id() or "default"` / `get_user_id() or "anonymous"`。
func FilestoreIdentity(tenantID, userID string) (string, string) {
	tenant := tenantID
	if tenant == "" {
		tenant = "default"
	}
	user := userID
	if user == "" {
		user = "anonymous"
	}
	return tenant, user
}

// NormalizedFilestoreBaseURL 归一基地址（去尾斜杠）。
func NormalizedFilestoreBaseURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

// ---------- skill 后端的纯逻辑 ----------

// SkillMount 是技能后端的挂载点。
const SkillMount = "/skills/"

// SkillFlatFileName 是扁平技能的唯一文件名。
const SkillFlatFileName = "SKILL.md"

// SkillReadOnlyMessage 是写操作被拒的消息。
const SkillReadOnlyMessage = "skills are read-only through the file backend; " +
	"use the skill management API instead"

// SkillNeedsFilePath 是「路径要指向技能里某个文件」的消息。
const SkillNeedsFilePath = "path must be /skills/<skill-name>/<file>"

// SkillNeedsInnerFile 是「路径要指向技能目录里的文件」的消息。
const SkillNeedsInnerFile = "path must point to a file inside the skill directory"

// SkillGlobUnsupported 是 glob 不支持的消息。
const SkillGlobUnsupported = "glob is not supported on /skills/ (use ls or read)"

// SkillGrepUnsupported 是 grep 不支持的消息。
const SkillGrepUnsupported = "grep is not supported on /skills/ (use read)"

// NormalizeSkillPath 归一技能路径。
//
// 对应 _norm。**两种前缀都要剥**：
//
//	"/skills/foo/bar.md"  →  "foo/bar.md"    挂载点形式
//	"skills/foo/bar.md"   →  "foo/bar.md"    相对形式
//
// 只剥一种的话另一种形式的路径会被当成技能名叫 `skills`。
// 顺序上先试带前导斜杠的，因为它更长更具体。
func NormalizeSkillPath(raw string) string {
	text := strings.TrimSpace(raw)
	if strings.HasPrefix(text, SkillMount) {
		text = text[len(SkillMount):]
	} else if strings.HasPrefix(text, "skills/") {
		text = text[len("skills/"):]
	}
	return strings.Trim(text, "/")
}

// SplitSkillPath 把归一后的路径拆成 (技能名, 内部路径)。
//
// **只按第一个斜杠拆**：内部路径可以有多层。
func SplitSkillPath(relative string) (string, string) {
	name, inner, found := strings.Cut(relative, "/")
	if !found {
		return name, ""
	}
	return name, inner
}

// ResolveSkillFilePath 解析技能目录内的文件路径并做逃逸检查。
//
// 对应 _file 里的边界检查。**用「是否在 parents 里」而不是前缀比较**：
//
//	前缀比较会把 /skills/a 与 /skills/ab 混为一谈
//	（后者以前者开头，但不是它的子路径）
//
// 返回 (解析后路径, 错误消息)。错误消息非空表示拒绝。
func ResolveSkillFilePath(root, inner string) (string, string) {
	if strings.TrimSpace(inner) == "" {
		return "", SkillNeedsInnerFile
	}

	resolvedRoot := path.Clean(strings.ReplaceAll(root, "\\", "/"))
	candidate := path.Clean(strings.ReplaceAll(
		path.Join(resolvedRoot, inner), "\\", "/"))

	if candidate != resolvedRoot && !isDescendantPath(candidate, resolvedRoot) {
		return "", "path escapes the skill directory: " + inner
	}
	return candidate, ""
}

// isDescendantPath 判断 candidate 是否是 root 的后代。
//
// **必须按路径段比较**：`/a/bc` 不是 `/a/b` 的后代，
// 虽然它以前者开头。
func isDescendantPath(candidate, root string) bool {
	if root == "/" {
		return strings.HasPrefix(candidate, "/")
	}
	return strings.HasPrefix(candidate, root+"/")
}

// SkillFlatReadable 判断扁平技能的请求路径是否可读。
//
// 扁平技能（没有 `source_dir`）把内容直接存在技能定义里，
// 只能通过 `SKILL.md` 访问。其他文件名要报错而不是空返回。
func SkillFlatReadable(inner string) bool {
	return strings.Trim(inner, "/") == SkillFlatFileName
}

// SkillFlatMissingMessage 构造扁平技能缺附件的消息。
func SkillFlatMissingMessage(skillName, inner string) string {
	return fmt.Sprintf("skill %q has no attachment %q", skillName, inner)
}

// SkillNotDirectoryMessage 构造「不是目录」的消息。
func SkillNotDirectoryMessage(relative string) string {
	return "not a directory: " + relative
}

// SkillStoreUnavailableMessage 构造存储不可用的消息。
func SkillStoreUnavailableMessage(detail string) string {
	return "skill store unavailable: " + truncateTo(detail, 120)
}

// SkillNotFoundMessageInBackend 构造技能不存在的消息（后端版）。
func SkillNotFoundMessageInBackend(name string) string {
	return "skill not found: " + name
}

// truncateTo 按字符截断。
func truncateTo(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// LsEntrySuffix 返回目录项在 ls 结果里的后缀。
//
// 技能后端的 ls 给目录加尾斜杠：`foo/`。这让调用方一眼
// 看出哪些能继续往下读。
const LsEntrySuffix = "/"
