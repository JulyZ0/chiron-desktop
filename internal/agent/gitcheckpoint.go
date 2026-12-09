package agent

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// git 检查点的常量与 glob 表。对应 agent/git_checkpoint.py:25-71 / 153-210。
const (
	// MaxCheckpointPathBytes 是检查点路径的长度上限。
	//
	// **1000**：Windows 的 MAX_PATH 是 260，但检查点走的是
	// git 对象库路径而不是工作区路径，后者上限宽松得多。
	// 1000 是给「路径拼接 + 临时后缀」留足余量。
	MaxCheckpointPathBytes = 1000
	// MinCheckpointBytes 是检查点体积的下限。
	//
	// **4 GiB**：低于这个值的预算是没意义的——一次稍大的
	// 仓库快照就能超过它，而那会让检查点功能形同虚设。
	MinCheckpointBytes = 4 * 1024 * 1024 * 1024
	// DefaultMaxCheckpointFileBytes 是单文件的上限。
	DefaultMaxCheckpointFileBytes = 64 * 1024 * 1024
	// GitBinEnv 是覆盖 git 可执行文件的环境变量。
	GitBinEnv = "CHIRON_GIT_BIN"
	// CheckpointRefRoot 是检查点 ref 的根前缀。
	CheckpointRefRoot = "refs/chiron/checkpoints/"
	// CheckpointRestoreIntentDir 是还原意图的目录名。
	CheckpointRestoreIntentDir = "restore-intent"
	// CheckpointRestoreIntentFile 是还原意图的文件名。
	CheckpointRestoreIntentFile = "pending.json"
	// CheckpointRestoreIntentSchema 是还原意图的格式版本。
	CheckpointRestoreIntentSchema = 1
)

// CheckpointLFSFingerprintPrefix 是 LFS 指针文件的开头。
var CheckpointLFSFingerprintPrefix = []byte("version https://git-lfs.github.com/spec/v1")

// CheckpointSecretGlobs 是绝不进检查点的密钥文件。
var CheckpointSecretGlobs = []string{
	".env", ".env.*", "*.env",
	"*.pem", "*.key", "*.p12", "*.pfx", "*.keystore", "*.jks", "*.ppk",
	"id_rsa*", "id_dsa*", "id_ecdsa*", "id_ed25519*",
	".ssh/**", ".aws/**", ".gnupg/**",
	".npmrc", ".netrc", "credentials*", "*.kdbx",
}

// CheckpointNoiseGlobs 是不该进检查点的产物与缓存。
var CheckpointNoiseGlobs = []string{
	".git/**", "node_modules/**", "__pycache__/**", "*.pyc", "*.pyo",
	".venv/**", "venv/**", "dist/**", "build/**", "target/**", "out/**",
	".idea/**", ".vscode/**", ".pytest_cache/**", ".mypy_cache/**",
	".ruff_cache/**", ".next/**", ".nuxt/**", ".turbo/**",
}

// CheckpointBlacklistGlobs 是快照时要挡住的路径。
//
// 与 `NoiseGlobs` 的差别：这里多的是**二进制与临时文件**
// （`*.exe` / `*.dll` / `*.swp` / `*~`）。它们的共同点是
// 「体积大且每次构建都变」——放进检查点只会让每次快照都
// 产生一个全新的对象，而那个对象没有恢复价值。
var CheckpointBlacklistGlobs = []string{
	"*.exe", "*.exe~", "*.dll", "*.dylib", "*.test", "*.out",
	"go.work",
	"build/**", "out/**", "dist/**", "__pycache__/**", "*.py[cod]",
	".pytest_cache/**", ".ruff_cache/**", "*.egg-info/**",
	"node_modules/**", ".next/**", ".idea/**", ".vscode/**",
	"*.swp", "*.swo", "*~",
}

// CheckpointProtectedGlobs 是永不覆盖的路径。
//
// **密钥 + 噪音 + `.git` 与 `.gitmodules`**：前两组不进快照，
// 后两个是仓库元数据本身——覆盖它们会让仓库失效。
var CheckpointProtectedGlobs = concatStrings(
	CheckpointSecretGlobs, CheckpointNoiseGlobs, []string{".git", ".gitmodules"})

// concatStrings 拼接多个切片。
func concatStrings(parts ...[]string) []string {
	total := 0
	for _, part := range parts {
		total += len(part)
	}
	out := make([]string, 0, total)
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

// ---------- glob 匹配 ----------

// NormalizeCheckpointPath 归一一个相对路径。
//
// 对应 `_is_excluded` 开头三行：反斜杠转正斜杠、循环去掉
// `./` 前缀、去掉前导 `/`。
//
// **循环去掉 `./`**：`././a.txt` 要变成 `a.txt`。只去一次的话
// 剩下的 `./` 会让 glob 匹配全部失效。
func NormalizeCheckpointPath(relative string) string {
	normalized := strings.ReplaceAll(relative, "\\", "/")
	for strings.HasPrefix(normalized, "./") {
		normalized = normalized[2:]
	}
	return strings.TrimPrefix(normalized, "/")
}

// IsCheckpointExcluded 判断一个路径是否命中任一 glob。
//
// 对应 `_is_excluded`。**三段匹配**：
//
//  1. 整个相对路径直接匹配 pattern
//  2. **`pattern` 以 `/**` 结尾** → 拆出 `stem`，匹配
//     `stem/**` 或用「两侧加斜杠后包含 `/stem/`」做目录级匹配
//  3. **`pattern` 不含斜杠** → 再拿基名匹配一次
//
// 第 2 步的两个判据分工不同：`fnmatch` 处理 `node_modules/**`
// 这种；「两侧加斜杠」处理**任意深度**下的该目录——
// `a/node_modules/x` 里的 `node_modules` 也要命中。
//
// 加斜杠是关键：直接找 `node_modules` 子串会让
// `my_node_modules` 也命中，而那是用户的正常目录。
//
// 第 3 步的意义：`*.pem` 这种不含斜杠的 pattern 要能匹配
// `dir/sub/a.pem`，所以拿基名再试一次。
func IsCheckpointExcluded(relative string, globs []string) bool {
	normalized := NormalizeCheckpointPath(relative)
	base := normalized
	if index := strings.LastIndex(normalized, "/"); index >= 0 {
		base = normalized[index+1:]
	}
	paddedPath := "/" + normalized + "/"

	for _, pattern := range globs {
		if checkpointGlobMatch(normalized, pattern) {
			return true
		}
		if strings.HasSuffix(pattern, "/**") {
			stem := strings.TrimSuffix(pattern, "/**")
			if checkpointGlobMatch(normalized, stem+"/**") {
				return true
			}
			// **目录级匹配：两侧加斜杠**
			if strings.Contains(paddedPath, "/"+stem+"/") {
				return true
			}
		} else if !strings.Contains(pattern, "/") {
			if checkpointGlobMatch(base, pattern) {
				return true
			}
		}
	}
	return false
}

// checkpointGlobMatch 做一次 shell 风格的通配匹配。
//
// 对应 `fnmatch.fnmatch`：`*` 匹配任意（含 `/`）、`?` 匹配单字符、
// `[...]` 是字符集。**`*` 跨 `/`** 是 fnmatch 与 glob 的关键
// 差别——`*.pem` 在 fnmatch 里能匹配 `a/b.pem`。
func checkpointGlobMatch(name, pattern string) bool {
	matched, err := filepath.Match(pattern, name)
	if err == nil && matched {
		return true
	}
	// filepath.Match 的 `*` 不跨分隔符，补一遍手写的
	return checkpointGlobMatchLoose(name, pattern)
}

// checkpointGlobMatchLoose 实现 `*` 跨 `/` 的匹配。
func checkpointGlobMatchLoose(name, pattern string) bool {
	// **迭代式回溯匹配，避免递归爆栈**
	nameIndex, patternIndex := 0, 0
	starIndex, starNameIndex := -1, 0

	for nameIndex < len(name) {
		if patternIndex < len(pattern) {
			switch pattern[patternIndex] {
			case '*':
				starIndex = patternIndex
				starNameIndex = nameIndex
				patternIndex++
				continue
			case '?':
				patternIndex++
				nameIndex++
				continue
			default:
				if pattern[patternIndex] == name[nameIndex] {
					patternIndex++
					nameIndex++
					continue
				}
			}
		}
		if starIndex >= 0 {
			patternIndex = starIndex + 1
			starNameIndex++
			nameIndex = starNameIndex
			continue
		}
		return false
	}
	for patternIndex < len(pattern) && pattern[patternIndex] == '*' {
		patternIndex++
	}
	return patternIndex == len(pattern)
}

// CheckpointExcludeSpec 构造 git 的排除规格。
//
// 对应 `_exclude_spec`。**每个 pattern 产出两条**（除非已经
// 以 `**` 开头）：
//
//	:(exclude,glob)P
//	:(exclude,glob)**\/P
//
// 第二条的意义：git 的 `glob` 模式里 `P` 只匹配**工作区根**
// 下的路径，`**\/P` 才匹配任意深度。少了它，`node_modules/**`
// 只能挡住根目录下的那个。
func CheckpointExcludeSpec(globs []string) []string {
	spec := make([]string, 0, len(globs)*2)
	for _, pattern := range globs {
		spec = append(spec, ":(exclude,glob)"+pattern)
		if !strings.HasPrefix(pattern, "**/") {
			spec = append(spec, ":(exclude,glob)**/"+pattern)
		}
	}
	return spec
}

// ---------- 数值归一 ----------

// checkpointByteUnits 是字节单位的倍数。
var checkpointByteUnits = map[string]int64{
	"": 1, "b": 1,
	"k": 1024, "kb": 1024,
	"m": 1024 * 1024, "mb": 1024 * 1024,
	"g": 1024 * 1024 * 1024, "gb": 1024 * 1024 * 1024,
	"t": 1024 * 1024 * 1024 * 1024, "tb": 1024 * 1024 * 1024 * 1024,
}

// ParseCheckpointBytes 把带单位的值解析成字节数。
//
// 对应 `_as_bytes`。**六步，两处关键**：
//
//  1. **bool 优先排掉** —— Python 里 `isinstance(True, int)` 为真，
//     不排的话 `True` 会变成 1 字节
//  2. 整数 >= 0 → 原值；负数 → 无值
//  3. 归一：去空白、转小写、去空格与下划线（`4 294 967 296` 与
//     `4_294_967_296` 都要能读）
//  4. **单位按长度降序匹配** —— `4kb` 必须先命中 `kb` 再命中 `b`，
//     否则会算出 4 字节
//  5. 浮点解析失败 → 无值
//  6. **负数或 NaN → 无值**
func ParseCheckpointBytes(value any) (int64, bool) {
	switch typed := value.(type) {
	case bool:
		// **布尔不是字节数**
		return 0, false
	case int:
		if typed < 0 {
			return 0, false
		}
		return int64(typed), true
	case int64:
		if typed < 0 {
			return 0, false
		}
		return typed, true
	case float64:
		if typed < 0 || typed != typed {
			return 0, false
		}
		return int64(typed), true
	case string:
		return parseCheckpointByteString(typed)
	default:
		return 0, false
	}
}

// parseCheckpointByteString 解析带单位的字符串。
func parseCheckpointByteString(raw string) (int64, bool) {
	text := strings.ToLower(strings.TrimSpace(raw))
	text = strings.ReplaceAll(text, " ", "")
	text = strings.ReplaceAll(text, "_", "")
	if text == "" {
		return 0, false
	}

	// **单位按长度降序**
	units := make([]string, 0, len(checkpointByteUnits))
	for unit := range checkpointByteUnits {
		if unit != "" {
			units = append(units, unit)
		}
	}
	sort.Slice(units, func(left, right int) bool {
		return len(units[left]) > len(units[right])
	})

	number := text
	unit := ""
	for _, suffix := range units {
		if strings.HasSuffix(text, suffix) {
			number = text[:len(text)-len(suffix)]
			unit = suffix
			break
		}
	}

	amount, err := strconv.ParseFloat(number, 64)
	if err != nil {
		return 0, false
	}
	if amount < 0 || amount != amount {
		return 0, false
	}
	return int64(amount * float64(checkpointByteUnits[unit])), true
}

// ParseCheckpointBool 把值归一成布尔。
//
// 对应 `_as_bool`。**只认六个词**：`1/true/yes/on` 与
// `0/false/no/off`（大小写不敏感）。
//
// `"2"` 或 `"maybe"` 返回「无值」而不是 `true`——宽松解析会让
// `max_file_bytes=2`（误填）被当成开启某个开关。
func ParseCheckpointBool(value any) (bool, bool) {
	switch typed := value.(type) {
	case bool:
		return typed, true
	case string:
		text := strings.ToLower(strings.TrimSpace(typed))
		switch text {
		case "1", "true", "yes", "on":
			return true, true
		case "0", "false", "no", "off":
			return false, true
		}
	}
	return false, false
}

// ---------- 限额 ----------

// CheckpointLimits 是检查点的体积上限。
type CheckpointLimits struct {
	MaxFileBytes       int64
	MaxCheckpointBytes int64
}

// DefaultCheckpointLimits 返回默认限额。
func DefaultCheckpointLimits() CheckpointLimits {
	return CheckpointLimits{
		MaxFileBytes:       DefaultMaxCheckpointFileBytes,
		MaxCheckpointBytes: MinCheckpointBytes,
	}
}

// AdaptiveCheckpointLimits 按对象库大小自适应预算。
//
// 对应 `adaptive_limits`。**两条分支**：
//
//	override > 0        → max(4 GiB, override)
//	否则                → max(4 GiB, objects × 10)
//
// `×10` 的依据：一次快照的对象量大致是「新增内容」的量，
// 而影子仓库要保留多次快照。10 倍是个经验倍数——对象库
// 越大说明仓库越大，检查点也该留更多空间。
//
// 两种情况都抬到 4 GiB 下限：小于它的预算会立刻被一个
// 稍大的仓库打穿。
func AdaptiveCheckpointLimits(repoObjectsBytes int64, override int64) CheckpointLimits {
	limits := DefaultCheckpointLimits()

	budget := repoObjectsBytes * 10
	if override > 0 {
		budget = override
	}
	if budget < MinCheckpointBytes {
		budget = MinCheckpointBytes
	}
	limits.MaxCheckpointBytes = budget
	return limits
}

// ResolveCheckpointLimits 按配置解析限额。
//
// 对应 `Limits.resolve`。**两处条件覆盖**：
//
//   - 检查点预算：只要 `override > 0` 就覆盖（否则走自适应）
//   - **单文件上限：必须 `> 0` 才覆盖**，`0` 或负数退回默认
//
// 单文件上限的 `<= 0` 判据比检查点预算严一档：`0` 在这里
// 表示「没配」，而「单文件 0 字节」是个会让所有文件都被排除
// 的荒谬配置。
func ResolveCheckpointLimits(maxFileBytes any, maxCheckpointBytes any,
	repoObjectsBytes int64) CheckpointLimits {

	override := int64(0)
	if parsed, ok := ParseCheckpointBytes(maxCheckpointBytes); ok {
		override = parsed
	}
	limits := AdaptiveCheckpointLimits(repoObjectsBytes, override)

	fileLimit, ok := ParseCheckpointBytes(maxFileBytes)
	if !ok || fileLimit <= 0 {
		return limits
	}
	limits.MaxFileBytes = fileLimit
	return limits
}

// ---------- LFS ----------

// IsLFSFingerprint 判断一段内容是否是 LFS 指针文件。
//
// 对应 `is_lfs_pointer`。**只看前 120 字节**：LFS 指针是一份
// 三行的文本清单，任何真实内容都不会在开头 120 字节里恰好
// 匹配那个 URL。限定长度让判定 O(1) 而不必读整个文件。
func IsLFSFingerprint(data []byte) bool {
	window := data
	if len(window) > 120 {
		window = window[:120]
	}
	return len(window) >= len(CheckpointLFSFingerprintPrefix) &&
		string(window[:len(CheckpointLFSFingerprintPrefix)]) ==
			string(CheckpointLFSFingerprintPrefix)
}

// ---------- ref 命名 ----------

// CheckpointRefPrefixForSession 返回一个会话的 ref 前缀。
//
// 对应 `checkpoint_ref_prefix`。复用 `checkpointgc.go` 里
// 的同名前缀常量，避免两处定义漂移。
func CheckpointRefPrefixForSession(sessionID string) string {
	return CheckpointRefRoot + sessionID + "/"
}

// FormatCheckpointRef 构造一条检查点 ref。
//
// 对应 `checkpoint_ref`。**`{seq:06d}` 六位零填充**：
//
//	这让 ref 名字典序等于数字序，于是 `git for-each-ref`
//	的输出天然有序，调用方不必再排序。六位能撑到 99 万次
//	检查点，远超任何真实会话。
func FormatCheckpointRef(sessionID string, seq int, kind string) string {
	return fmt.Sprintf("%s%s/%06d-%s", CheckpointRefRoot, sessionID, seq, kind)
}

// NextCheckpointSeq 从已有 ref 里算出下一个序号。
//
// 对应 `next_checkpoint_seq`。**三段解析**：
//
//	去掉前缀 → 取 `-` 之前那段 → 是纯数字才参与比较
//
// 返回 `max + 1`。没有有效 ref 时返回 1。
//
// 「是纯数字才参与」：ref 前缀下可能有别的记录（比如
// `manifest`），它们的尾部不是数字，跳过而不是报错。
func NextCheckpointSeq(refs []string, sessionID string) int {
	prefix := CheckpointRefPrefixForSession(sessionID)

	best := 0
	for _, ref := range refs {
		if !strings.HasPrefix(ref, prefix) {
			continue
		}
		tail := ref[len(prefix):]
		head := tail
		if index := strings.Index(tail, "-"); index >= 0 {
			head = tail[:index]
		}
		parsed, err := strconv.Atoi(head)
		if err != nil {
			continue
		}
		if parsed > best {
			best = parsed
		}
	}
	return best + 1
}

// ParseCheckpointRefSeq 从一条 ref 里解析 (序号, 类型)。
//
// 返回的第二个值表示解析是否成功。**序号必须是纯数字**：
// 带字母的尾部说明这不是一条检查点 ref。
func ParseCheckpointRefSeq(ref, sessionID string) (int, string, bool) {
	prefix := CheckpointRefPrefixForSession(sessionID)
	if !strings.HasPrefix(ref, prefix) {
		return 0, "", false
	}
	tail := ref[len(prefix):]

	head := tail
	kind := ""
	if index := strings.Index(tail, "-"); index >= 0 {
		head = tail[:index]
		kind = tail[index+1:]
	}
	parsed, err := strconv.Atoi(head)
	if err != nil {
		return 0, "", false
	}
	return parsed, kind, true
}

// ---------- 还原意图 ----------

// CheckpointRestoreIntentPath 返回还原意图文件的路径。
func CheckpointRestoreIntentPath(stateDir string) string {
	return filepath.Join(stateDir, CheckpointRestoreIntentDir, CheckpointRestoreIntentFile)
}

// ---------- 描述 ----------

// DescribeCheckpointGlobs 返回 glob 表规模的一行描述。
func DescribeCheckpointGlobs() string {
	return fmt.Sprintf(
		"checkpoint globs: %d secret, %d noise, %d blacklist, %d protected",
		len(CheckpointSecretGlobs), len(CheckpointNoiseGlobs),
		len(CheckpointBlacklistGlobs), len(CheckpointProtectedGlobs))
}

// DescribeCheckpointLimits 返回限额的一行描述。
func DescribeCheckpointLimits(limits CheckpointLimits) string {
	return fmt.Sprintf("checkpoint limits: file=%d MB, checkpoint=%d MB",
		limits.MaxFileBytes/(1024*1024), limits.MaxCheckpointBytes/(1024*1024))
}
