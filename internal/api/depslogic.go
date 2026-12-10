package api

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// 依赖管理的常量。对应 api/deps.py:33-93。
const (
	// DepsMaxSpecLen 是依赖规格的字符上限。
	DepsMaxSpecLen = 128
	// DepsMaxPackageNameLen 是包名的字符上限。
	DepsMaxPackageNameLen = 128
	// DepsMaxOutputBytes 是工具输出的字节上限。
	DepsMaxOutputBytes = 64 * 1024
	// DepsMaxJobLogChars 是作业日志的字符上限。
	DepsMaxJobLogChars = 8000
	// DepsMaxPackages 是包列表的条数上限。
	//
	// **2000**：一个装满的虚拟环境大约在几百个包的量级。
	// 2000 是「肯定不是正常环境」的界线，防止一个病态环境
	// 把响应撑爆。
	DepsMaxPackages = 2000
	// DepsMaxJobs 是并发作业的上限。
	DepsMaxJobs = 50
	// DepsJobRetentionSeconds 是作业记录的保留时长。
	DepsJobRetentionSeconds = 3600.0
	// DepsSnapshotDirname 是快照目录名。
	DepsSnapshotDirname = "deps-snapshots"
	// DepsMaxSnapshots 是保留的快照数。
	DepsMaxSnapshots = 20
	// DepsMaxRestoreInstalls 是单次恢复的安装上限。
	//
	// **50**：恢复快照会真的装包，每次都改变环境。50 个包的
	// 安装已经要几分钟，更多的话用户该重装环境而不是靠快照。
	DepsMaxRestoreInstalls = 50
	// DepsMaxSnapshotLabelLen 是快照标签的字符上限。
	DepsMaxSnapshotLabelLen = 120
	// DepsSnapshotSchemaVersion 是快照格式版本。
	DepsSnapshotSchemaVersion = 1
	// DepsSnapshotStorageFile 是文件存储。
	DepsSnapshotStorageFile = "file"
	// DepsSnapshotStoragePG 是数据库存储。
	DepsSnapshotStoragePG = "pg"
	// DepsResourcesDirEnv 是资源目录的环境变量。
	DepsResourcesDirEnv = "CHIRON_RESOURCES_DIR"
	// DepsUVBinEnv 是 uv 可执行文件的环境变量。
	DepsUVBinEnv = "CHIRON_UV_BIN"
)

// 工具种类。
const (
	DepsToolUV       = "uv"
	DepsToolPip      = "pip"
	DepsToolMetadata = "metadata"
)

// DepsToolKinds 是全部工具种类。
var DepsToolKinds = []string{DepsToolUV, DepsToolPip, DepsToolMetadata}

// DepsNoMutationToolMessage 是无可用变更工具时的提示。
var DepsNoMutationToolMessage = "no mutation-capable package tool is available " +
	"(install/uninstall need uv or pip)"

// DepsReadOnlyToolHint 是只读工具的提示。
var DepsReadOnlyToolHint = "metadata is read-only; use it to inspect, not to change"

// 依赖规格与包名的正则。
var (
	// DepsPipSpecPattern 匹配 pip 规格。
	//
	// **结构**：一个包名 + 可选的**一个**版本操作符 + 版本号。
	// 名字必须以字母或数字开头结尾，中间可有 `.` `_` `-`。
	//
	// 刻意不允许的：空格、分号、URL、本地路径、`-r` / `-e` 选项、
	// extras（`pkg[extra]`）。这些都是安装任意代码的路径——
	// 一个 `-e git+https://...` 就能从任意仓库装包。
	DepsPipSpecPattern = regexp.MustCompile(
		`^[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?` +
			`(?:[<>=!~]=?[A-Za-z0-9.*+_-]+)?$`)
	// DepsPackageNamePattern 匹配纯包名（不含版本）。
	DepsPackageNamePattern = regexp.MustCompile(
		`^[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?$`)
	// DepsSnapshotIDPattern 匹配快照 ID。
	//
	// **`^\d{8}T\d{9}Z-[a-z0-9]{6}$`**：8 位日期 + `T` +
	// 6 位时分秒 + 3 位毫秒 + `Z` + `-` + 6 位随机。
	// 长度恒定，字典序即时间序。
	DepsSnapshotIDPattern = regexp.MustCompile(`^\d{8}T\d{9}Z-[a-z0-9]{6}$`)
	// DepsUVUnsupportedPattern 匹配 uv 不支持某操作的输出。
	DepsUVUnsupportedPattern = regexp.MustCompile(
		`(?i)unrecognized subcommand|unknown command|no such command|invalid subcommand`)
)

// DepsPipSpecOK 判断一个规格是否合法。
func DepsPipSpecOK(spec string) bool {
	return DepsPipSpecPattern.MatchString(spec)
}

// DepsPackageNameOK 判断一个包名是否合法。
func DepsPackageNameOK(name string) bool {
	return DepsPackageNamePattern.MatchString(name)
}

// ValidateDepsPipSpec 校验一个 pip 规格。
//
// 对应 `validate_pip_spec`。**三道**：非空、长度、正则。
//
// 正则失败时的消息要**列出全部被拒的形态**（空格、分号、URL、
// 本地路径、`-r`/`-e`、extras）——用户看到「不合法」还不够，
// 他需要知道该改成什么。
//
// 返回 `(spec, error)`；error 为 nil 表示通过。
func ValidateDepsPipSpec(raw string) (string, error) {
	spec := strings.TrimSpace(raw)
	if spec == "" {
		return "", fmt.Errorf("spec is required")
	}
	if len([]rune(spec)) > DepsMaxSpecLen {
		return "", fmt.Errorf("spec is too long (max %d characters)", DepsMaxSpecLen)
	}
	if !DepsPipSpecOK(spec) {
		return "", fmt.Errorf(
			"spec must be a package name optionally followed by one version operator " +
				"(examples: requests, requests==2.31.0, requests>=2.31); " +
				"spaces, semicolons, URLs, local paths, -r/-e options and extras are not allowed")
	}
	return spec, nil
}

// ValidateDepsPackageName 校验一个包名。
func ValidateDepsPackageName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("name is required")
	}
	if len([]rune(name)) > DepsMaxPackageNameLen {
		return "", fmt.Errorf("name is too long (max %d characters)", DepsMaxPackageNameLen)
	}
	if !DepsPackageNameOK(name) {
		return "", fmt.Errorf(
			"name must start and end with a letter or digit and contain only letters, " +
				"digits, dot, underscore or hyphen (no version specifiers, spaces, paths or URLs)")
	}
	return name, nil
}

// ---------- 命令构造 ----------

// BuildDepsPipActionCommand 构造 pip 的动作命令。
//
// 对应 `build_pip_action_command`。**每个动作的开关都不是可选的**：
//
//	`list`      → `--format=json`（唯一可解析的输出格式）
//	`list`      → `--disable-pip-version-check`（否则 stderr 会有版本警告）
//	`install`   → `--no-input`（不能因为等输入而挂住）
//	`uninstall` → `--yes`（不能等确认）**+** `--no-input`
//
// `--disable-pip-version-check` 在每个动作上都有：pip 的版本
// 检查会往 stderr 写一行提示，那行会让输出解析出错。
//
// 未知动作**原样传过去**（不加任何开关）：这可能是个未来版本
// 的新动作，加开关反而可能让它失败。
func BuildDepsPipActionCommand(action string, operands []string) []string {
	switch action {
	case "list":
		return []string{"list", "--format=json", "--disable-pip-version-check"}
	case "install":
		return append([]string{"install", "--no-input", "--disable-pip-version-check"},
			operands...)
	case "uninstall":
		return append([]string{"uninstall", "--yes", "--no-input", "--disable-pip-version-check"},
			operands...)
	default:
		return append([]string{action}, operands...)
	}
}

// DepsPipResult 是一次 pip/uv 运行的结果。
type DepsPipResult struct {
	OK         bool
	ReturnCode int
	Output     string
	TimedOut   bool
	Truncated  bool
}

// DepsUVCheckUnsupported 判断 uv 是否不支持某个操作。
//
// 对应 `uv_check_unsupported`。**两处前置**：
//
//	成功 → 不是「不支持」（那就是支持了）
//	**超时 → 不是「不支持」**
//
// 超时那一支是关键：一个因为超时被杀掉的进程按定义是非零退出，
// 但它的输出可能是半截的——那半截里可能碰巧包含类似
// `unknown command` 的文本。**把超时当成「不支持」会让系统
// 永久降级到 pip**，而实际上 uv 只是慢了。
func DepsUVCheckUnsupported(result DepsPipResult) bool {
	if result.OK || result.TimedOut {
		return false
	}
	return DepsUVUnsupportedPattern.MatchString(result.Output)
}

// ---------- 包列表解析 ----------

// ExtractDepsJSONArray 从混合输出里截出 JSON 数组。
//
// 对应 `_extract_json_array`。**找首个 `[` 与末个 `]`**：
//
// pip 的 `list --format=json` 有时会在 JSON 前后混入警告行
// （虚拟环境提示、缓存警告）。截取而不是整段解析让这些干扰
// 不影响结果。
//
// 返回 `(payload, ok)`；ok 为假表示没找到成对括号。
// **`end < start` 也算失败**——避免把 `] ... [` 这种顺序颠倒
// 的文本当成数组。
func ExtractDepsJSONArray(text string) (string, bool) {
	start := strings.Index(text, "[")
	end := strings.LastIndex(text, "]")
	if start < 0 || end < 0 || end < start {
		return "", false
	}
	return text[start : end+1], true
}

// DepsPackage 是一个包的名字与版本。
type DepsPackage struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ParseDepsPipList 解析 pip list 的 JSON 输出。
//
// 对应 `parse_pip_list`。**五步**：
//
//  1. 截出 JSON 数组
//  2. 解析
//  3. **必须是数组**
//  4. 逐项取 name/version，**任一为空则跳过**
//  5. **按小写名去重**（保留首次出现）+ 按名排序 + 截断 2000
//
// 第 4 步的跳过而非报错：一个畸形条目不该让整个列表失败。
//
// 第 5 步的 `setdefault` 语义：**同名不同大小写时保留第一次
// 出现的写法**。`Django` 与 `django` 是同一个包，保留先出现的
// 让输出稳定。
func ParseDepsPipList(text string) ([]DepsPackage, error) {
	payload, ok := ExtractDepsJSONArray(text)
	if !ok {
		return nil, fmt.Errorf("pip list did not return a JSON array")
	}

	var decoded []any
	if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
		return nil, fmt.Errorf("pip list returned invalid JSON: %w", err)
	}

	byName := map[string]DepsPackage{}
	for _, item := range decoded {
		dict, isDict := item.(map[string]any)
		if !isDict {
			continue
		}
		name := strings.TrimSpace(depsText(dict["name"]))
		version := strings.TrimSpace(depsText(dict["version"]))
		if name == "" || version == "" {
			continue
		}
		lowered := strings.ToLower(name)
		if _, exists := byName[lowered]; exists {
			continue
		}
		byName[lowered] = DepsPackage{Name: name, Version: version}
	}

	keys := make([]string, 0, len(byName))
	for key := range byName {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	out := make([]DepsPackage, 0, len(keys))
	for _, key := range keys {
		if len(out) >= DepsMaxPackages {
			break
		}
		out = append(out, byName[key])
	}
	return out, nil
}

// depsText 把值转成字符串。
func depsText(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// ---------- 快照 ----------

// NewDepsSnapshotID 生成一个快照 ID。
//
// 对应 `new_snapshot_id`。**格式是 `YYYYMMDDTHHMMSSmmmZ-rrrrrr`**：
//
//	时间部分用 **UTC**（`time.gmtime`），3 位毫秒补在秒后面
//	随机部分 6 位小写十六进制
//
// **时间用 UTC 而不是本地时区**：快照 ID 会被多实例共享，
// 各自时区不同会让「最新快照」的排序在各处不一致。
//
// 长度恒定 22 字符，**字典序等于时间序**——`list_snapshots`
// 直接按 ID 逆序排就能拿到最新的。
func NewDepsSnapshotID(now float64, randomHex string) (string, error) {
	if len(randomHex) < 6 {
		return "", fmt.Errorf("snapshot random part must be at least 6 hex chars")
	}
	moment := time.Unix(int64(now), 0).UTC()
	stamp := moment.Format("20060102T150405")
	millis := int(now*1000) % 1000
	if millis < 0 {
		millis = 0
	}
	candidate := fmt.Sprintf("%s%03dZ-%s", stamp, millis,
		strings.ToLower(randomHex[:6]))
	if !DepsSnapshotIDPattern.MatchString(candidate) {
		return "", fmt.Errorf("generated snapshot id is malformed: %q", candidate)
	}
	return candidate, nil
}

// NormalizeDepsSnapshotLabel 归一快照标签。
//
// 对应 `normalize_label`。**四步**：
//
//  1. 去掉**非可打印字符**（控制字符、零宽字符）
//  2. 按任意空白切分
//  3. **用单个空格重新连接**（把 `a\n\n b` 变成 `a b`）
//  4. 截断到 120 字符
//
// 第 1 步不是洁癖：标签会出现在列表、日志与导出文件里，
// 一个嵌入的 `\r` 能把终端输出搞乱，而零宽字符能让两个视觉
// 相同的标签实际不同。
func NormalizeDepsSnapshotLabel(raw string) string {
	printable := make([]rune, 0, len(raw))
	for _, char := range raw {
		if unicode.IsPrint(char) {
			printable = append(printable, char)
		}
	}
	joined := strings.Join(strings.Fields(string(printable)), " ")
	runes := []rune(joined)
	if len(runes) > DepsMaxSnapshotLabelLen {
		return string(runes[:DepsMaxSnapshotLabelLen])
	}
	return joined
}

// DepsSnapshotPath 返回一个快照文件的路径。
//
// 对应 `snapshot_path`。**三道**：
//
//  1. ID 必须匹配格式
//  2. 拼成路径
//  3. **结果必须仍在快照目录内**
//
// 第 3 道是路径穿越防护。第 1 道的正则其实已经排除了 `..`
// （只允许数字、T、Z 与连字符），但**两道独立检查**是对的：
// 正则可能被将来放宽，而 containment 检查是最后一道闸。
func DepsSnapshotPath(root, snapshotID string) (string, error) {
	id := strings.TrimSpace(snapshotID)
	if !DepsSnapshotIDPattern.MatchString(id) {
		return "", fmt.Errorf("invalid snapshot id")
	}
	target := filepath.Join(root, id+".json")
	relative, err := filepath.Rel(root, target)
	if err != nil || strings.HasPrefix(relative, "..") {
		return "", fmt.Errorf("snapshot id escapes the snapshot directory")
	}
	return target, nil
}

// DepsSnapshotMeta 是快照的元信息。
//
// **JSON 键名与 Python 的 `snapshot_meta()` 逐字对齐**：这份结构直接进
// 响应体（`GET /snapshots` 的 `snapshots`、`POST /snapshots` 的
// `snapshot`），字段名错一个字符，前端的快照列表就是空白。
type DepsSnapshotMeta struct {
	ID           string  `json:"id"`
	CreatedAt    float64 `json:"created_at"`
	CreatedAtISO string  `json:"created_at_iso"`
	Trigger      string  `json:"trigger"`
	Label        string  `json:"label"`
	PackageCount int     `json:"package_count"`
	Python       string  `json:"python"`
	Storage      string  `json:"storage"`
}

// BuildDepsSnapshotMeta 从快照文档里取元信息。
//
// 对应 `snapshot_meta`。**八处归一**，其中两处值得注意：
//
//   - `package_count` 用 `int(_as_float(...))` —— **先转浮点再截断**。
//     直接 `int("42.0")` 会抛异常，而 JSON 里的数字可能被解成浮点。
//   - `storage` **缺省 `file`**：老快照没有这个字段，它们都是
//     文件存储的。
func BuildDepsSnapshotMeta(doc map[string]any) DepsSnapshotMeta {
	storage := depsText(doc["storage"])
	if storage == "" {
		storage = DepsSnapshotStorageFile
	}
	return DepsSnapshotMeta{
		ID:           depsText(doc["id"]),
		CreatedAt:    depsAsFloat(doc["created_at"]),
		CreatedAtISO: depsText(doc["created_at_iso"]),
		Trigger:      depsText(doc["trigger"]),
		Label:        depsText(doc["label"]),
		PackageCount: int(depsAsFloat(doc["package_count"])),
		Python:       depsText(doc["python"]),
		Storage:      storage,
	}
}

// depsAsFloat 把值转成浮点。
//
// 对应 `_as_float`：**失败返回 0 而不是报错**。快照元信息里
// 一个坏字段不该让整个列表失败。
func depsAsFloat(value any) float64 {
	switch typed := value.(type) {
	case nil:
		return 0
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

// ---------- 恢复差异 ----------

// DepsVersionChange 是一个包的版本变化。
type DepsVersionChange struct {
	Name string `json:"name"`
	From string `json:"from"`
	To   string `json:"to"`
}

// DepsRestoreDiff 是恢复快照的差异。
type DepsRestoreDiff struct {
	Missing        []DepsPackage       `json:"missing"`
	Extra          []DepsPackage       `json:"extra"`
	Changed        []DepsVersionChange `json:"changed"`
	Unchanged      int                 `json:"unchanged"`
	InstallCount   int                 `json:"install_count"`
	UninstallCount int                 `json:"uninstall_count"`
	TotalChanges   int                 `json:"total_changes"`
	Limit          int                 `json:"limit"`
	ExceedsLimit   bool                `json:"exceeds_limit"`
}

// ComputeDepsRestoreDiff 计算恢复快照需要的变更。
//
// 对应 `compute_restore_diff`。**按小写名对齐**（包名大小写不敏感），
// 输出**按小写名排序**让结果稳定。
//
//   - `missing`  = 快照里有、当前没有 → **要装**
//   - `extra`    = 当前有、快照里没有 → **要卸**
//   - `changed`  = 版本不同 → **要装**
//
// `unchanged` 的算法是 `len(snapshot) - len(missing) - len(changed)`：
//
// **用快照的包数做基数**而不是当前包数——因为「不变」的定义是
// 「快照里的这个包在当前环境里已经是对的版本」，而 `extra`
// 里的包不属于这个集合。
//
// `ExceedsLimit` 只比 `install_count`：**卸载不设上限**。
// 卸包不会失败（包可能已经被别的进程用着但卸载本身只是删文件），
// 而装包会拉网络、可能编译、可能冲突。
func ComputeDepsRestoreDiff(snapshotPackages, currentPackages []DepsPackage) DepsRestoreDiff {
	snap := map[string]DepsPackage{}
	for _, pkg := range snapshotPackages {
		if _, exists := snap[strings.ToLower(pkg.Name)]; exists {
			continue
		}
		snap[strings.ToLower(pkg.Name)] = pkg
	}
	cur := map[string]DepsPackage{}
	for _, pkg := range currentPackages {
		if _, exists := cur[strings.ToLower(pkg.Name)]; exists {
			continue
		}
		cur[strings.ToLower(pkg.Name)] = pkg
	}

	missingKeys := make([]string, 0, len(snap))
	for key := range snap {
		if _, exists := cur[key]; exists {
			continue
		}
		missingKeys = append(missingKeys, key)
	}
	sort.Strings(missingKeys)

	extraKeys := make([]string, 0, len(cur))
	for key := range cur {
		if _, exists := snap[key]; exists {
			continue
		}
		extraKeys = append(extraKeys, key)
	}
	sort.Strings(extraKeys)

	changedKeys := make([]string, 0, len(snap))
	for key := range snap {
		current, exists := cur[key]
		if !exists || current.Version == snap[key].Version {
			continue
		}
		changedKeys = append(changedKeys, key)
	}
	sort.Strings(changedKeys)

	missing := make([]DepsPackage, 0, len(missingKeys))
	for _, key := range missingKeys {
		missing = append(missing, snap[key])
	}
	extra := make([]DepsPackage, 0, len(extraKeys))
	for _, key := range extraKeys {
		extra = append(extra, cur[key])
	}
	changed := make([]DepsVersionChange, 0, len(changedKeys))
	for _, key := range changedKeys {
		changed = append(changed, DepsVersionChange{
			Name: cur[key].Name,
			From: cur[key].Version,
			To:   snap[key].Version,
		})
	}

	installCount := len(missing) + len(changed)
	return DepsRestoreDiff{
		Missing:        missing,
		Extra:          extra,
		Changed:        changed,
		Unchanged:      len(snap) - len(missing) - len(changed),
		InstallCount:   installCount,
		UninstallCount: len(extra),
		TotalChanges:   installCount + len(extra),
		Limit:          DepsMaxRestoreInstalls,
		ExceedsLimit:   installCount > DepsMaxRestoreInstalls,
	}
}

// ---------- 描述 ----------

// DescribeDepsRestoreDiff 返回恢复差异的一行描述。
func DescribeDepsRestoreDiff(diff DepsRestoreDiff) string {
	if diff.TotalChanges == 0 {
		return fmt.Sprintf("deps restore: nothing to do (%d unchanged)", diff.Unchanged)
	}
	return fmt.Sprintf("deps restore: %d install, %d uninstall, %d unchanged",
		diff.InstallCount, diff.UninstallCount, diff.Unchanged)
}

// DescribeDepsSnapshotMeta 返回快照元信息的一行描述。
func DescribeDepsSnapshotMeta(meta DepsSnapshotMeta) string {
	return fmt.Sprintf("deps snapshot %s: %d packages, trigger=%s, storage=%s",
		meta.ID, meta.PackageCount, meta.Trigger, meta.Storage)
}
