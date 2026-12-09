package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// VerifyWriteTools 是算作"改了文件"的工具。对应 _WRITE_TOOLS。
var VerifyWriteTools = stringSet("write_file", "edit_file", "delete_file")

// 验证配置的常量。对应 VERIFY_CONFIG_PATH 与两个上限。
const (
	// VerifyConfigPath 是验证配置的相对路径。
	VerifyConfigPath = ".chiron/verify.json"
	// MaxVerifyConfigBytes 是配置文件的读取上限。
	//
	// 64KB：配置只有几十条命令，超过这个大小说明文件不对。
	MaxVerifyConfigBytes = 64 * 1024
	// MaxVerifyConfigCommands 是配置命令数上限。
	MaxVerifyConfigCommands = 50
)

// 验证命令的类别。
const (
	// VerifyKindTest 是测试。
	VerifyKindTest = "test"
	// VerifyKindTypecheck 是类型检查。
	VerifyKindTypecheck = "typecheck"
	// VerifyKindLint 是静态检查。
	VerifyKindLint = "lint"
	// VerifyKindBuild 是构建。
	VerifyKindBuild = "build"
	// VerifyKindCustom 是配置里自定义的命令。
	VerifyKindCustom = "custom"
)

// verifyPatterns 是四类验证命令的识别模式。
//
// 分成四类而不是一类：失败时告诉用户"测试挂了"还是"构建挂了"，
// 排查方向完全不同。
var verifyPatterns = []struct {
	kind    string
	pattern *regexp.Regexp
}{
	{VerifyKindTest, regexp.MustCompile(
		`(?i)\b(pytest|py\.test|unittest|go\s+test|npm\s+(run\s+)?test|pnpm\s+(run\s+)?test` +
			`|yarn\s+(run\s+)?test|bun\s+test|vitest|jest|mocha|rspec|cargo\s+test` +
			`|mvn\s+test|gradle\s+test|make\s+(test|check))\b`)},
	{VerifyKindTypecheck, regexp.MustCompile(
		`(?i)\b(tsc|vue-tsc|mypy|pyright|go\s+vet|dart\s+analyze)\b`)},
	{VerifyKindLint, regexp.MustCompile(
		`(?i)\b(eslint|ruff\s+check|golangci-lint|flake8|pylint|prettier\s+--check|gofmt\s+-l)\b`)},
	{VerifyKindBuild, regexp.MustCompile(
		`(?i)\b(go\s+build|npm\s+run\s+build|pnpm\s+(run\s+)?build|yarn\s+build` +
			`|cargo\s+build|make\s+build|mvn\s+(compile|package)|gradle\s+build)\b`)},
}

// ClassifyVerificationCommand 判断一条命令属于哪类验证。
//
// 对应 classify_verification_command。按 test → typecheck → lint → build
// 的顺序匹配，第一个命中的就是答案。
//
// 返回空串表示"这不是验证命令"。
func ClassifyVerificationCommand(command string) string {
	text := strings.TrimSpace(command)
	if text == "" {
		return ""
	}
	for _, entry := range verifyPatterns {
		if entry.pattern.MatchString(text) {
			return entry.kind
		}
	}
	return ""
}

// CommandOf 从工具参数里提取命令文本。
//
// 对应 _command_of。参数可能是 map（已解析），
// 也可能是 JSON 字符串（模型输出的原始形态）。
func CommandOf(arguments any) string {
	switch typed := arguments.(type) {
	case map[string]any:
		value, _ := typed["command"].(string)
		return value
	case string:
		var parsed map[string]any
		if err := json.Unmarshal([]byte(typed), &parsed); err != nil {
			return ""
		}
		value, _ := parsed["command"].(string)
		return value
	default:
		return ""
	}
}

// cdPrefixPattern 匹配 `cd xxx && ` 前缀。
var cdPrefixPattern = regexp.MustCompile(`(?i)^cd\s+[^&;]+\s*&&\s*`)

// NormalizeVerifyCommand 归一化命令以便比较。
//
// 对应 _normalize_command。两件事：
//   - 空白折叠成单个空格
//   - **反复剥掉 `cd xxx && ` 前缀**
//
// 剥前缀的原因：用户配置的是 `go test ./...`，而模型执行的是
// `cd sub && go test ./...`。不剥的话匹配不上，那次验证就被当成没跑。
func NormalizeVerifyCommand(command string) string {
	text := strings.TrimSpace(strings.Join(strings.Fields(command), " "))

	for {
		match := cdPrefixPattern.FindString(text)
		if match == "" {
			break
		}
		text = strings.TrimSpace(text[len(match):])
	}
	return text
}

// CommandMatchesConfig 判断命令是否匹配配置里的某条。
//
// 对应 command_matches_config。匹配规则是**前缀匹配**：
// 配置 `go test ./...`，执行 `go test ./... -count=1` 也算匹配
// （后者只是加了参数）。
//
// 返回匹配到的配置项，空串表示不匹配。
func CommandMatchesConfig(command string, configured []string) string {
	text := NormalizeVerifyCommand(command)
	if text == "" {
		return ""
	}

	for _, item := range configured {
		want := NormalizeVerifyCommand(item)
		if want == "" {
			continue
		}
		if text == want || strings.HasPrefix(text, want+" ") {
			return item
		}
	}
	return ""
}

// LoadVerifyConfig 从项目根目录读验证配置。
//
// 对应 load_verify_config。**路径逃逸要拒绝**：
// 配置路径是相对根目录的，但如果中间有符号链接指到外面，
// 就会读到不该读的文件。
func LoadVerifyConfig(root string) []string {
	projectRoot := strings.TrimSpace(root)
	if projectRoot == "" {
		return nil
	}

	base, err := filepath.EvalSymlinks(projectRoot)
	if err != nil {
		return nil
	}
	base, err = filepath.Abs(base)
	if err != nil {
		return nil
	}

	path, err := filepath.EvalSymlinks(filepath.Join(base, VerifyConfigPath))
	if err != nil {
		// 文件不存在是最常见的情况
		return nil
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil
	}

	// 解析后的路径必须在根目录之内
	relative, err := filepath.Rel(base, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return nil
	}

	handle, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = handle.Close() }()

	// 多读 1 字节用于判断是否超限
	buffer := make([]byte, MaxVerifyConfigBytes+1)
	read, err := handle.Read(buffer)
	if err != nil && read == 0 {
		return nil
	}
	if read > MaxVerifyConfigBytes {
		return nil
	}

	var data map[string]any
	if err := json.Unmarshal(buffer[:read], &data); err != nil {
		return nil
	}

	rawCommands, ok := data["commands"].([]any)
	if !ok {
		return nil
	}

	out := make([]string, 0, len(rawCommands))
	seen := make(map[string]struct{}, len(rawCommands))
	for _, item := range rawCommands {
		text, ok := item.(string)
		if !ok {
			continue
		}
		command := strings.TrimSpace(strings.Join(strings.Fields(text), " "))
		if command == "" {
			continue
		}
		if _, exists := seen[command]; exists {
			continue
		}
		seen[command] = struct{}{}
		out = append(out, command)
		if len(out) >= MaxVerifyConfigCommands {
			break
		}
	}
	return out
}

// VerificationRecord 是一次验证执行的记录。对应 VerificationRecord。
type VerificationRecord struct {
	Command  string
	Kind     string
	ExitCode int
	Passed   bool
}

// 验证摘要的状态。对应 VerificationSummary.status。
const (
	// VerifyStatusPassed 表示验证通过。
	VerifyStatusPassed = "passed"
	// VerifyStatusFailed 表示验证失败。
	VerifyStatusFailed = "failed"
	// VerifyStatusUnverified 表示改了文件但没验证。
	//
	// **这是最重要的状态**：它抓的是"改了就说好了"这种失败模式。
	VerifyStatusUnverified = "unverified"
	// VerifyStatusNotNeeded 表示没改文件，不需要验证。
	VerifyStatusNotNeeded = "not-needed"
)

// VerificationSummary 是一轮对话的验证摘要。对应 VerificationSummary。
type VerificationSummary struct {
	Status     string
	Command    string
	Kind       string
	ExitCode   *int
	WroteFiles bool
	Source     string
}

// Dict 转成对外字典。对应 to_event。
func (s VerificationSummary) Dict() map[string]any {
	out := map[string]any{
		"status":      s.Status,
		"command":     s.Command,
		"kind":        s.Kind,
		"exit_code":   nil,
		"wrote_files": s.WroteFiles,
		"source":      s.Source,
	}
	if s.ExitCode != nil {
		out["exit_code"] = *s.ExitCode
	}
	return out
}

// VerificationTracker 追踪一轮里的验证情况。对应 VerificationTracker。
type VerificationTracker struct {
	Records    []VerificationRecord
	WroteFiles bool
	Configured []string
}

// NewVerificationTracker 返回一个追踪器。
func NewVerificationTracker(configured []string) *VerificationTracker {
	return &VerificationTracker{Configured: configured}
}

// NoteExecution 记录一次工具执行。
//
// 对应 note_execution。三条规则：
//
//  1. **未真正执行的调用不算**（executed=false 直接返回）——
//     被拒绝或被取消的调用不产生副作用，也就不构成"改了文件"
//  2. 写类工具 → 标记写了文件
//  3. 只有 shell_exec 且有整数 exit_code 才可能是验证
//
// 第 3 条里 exit_code 必须是 int 而不是 bool：
// Python 的 `True` 是 int 的子类，不排除的话会把 true 当成 exit code 1。
func (t *VerificationTracker) NoteExecution(name string, arguments, result any, executed bool) {
	if !executed {
		return
	}

	if _, isWrite := VerifyWriteTools[name]; isWrite {
		t.WroteFiles = true
		return
	}
	if name != "shell_exec" {
		return
	}

	resultMap, ok := result.(map[string]any)
	if !ok {
		return
	}

	exitCode, ok := toIntStrict(resultMap["exit_code"])
	if !ok {
		return
	}

	command := CommandOf(arguments)

	if len(t.Configured) > 0 {
		// 有配置时只认配置里的命令
		if CommandMatchesConfig(command, t.Configured) == "" {
			return
		}
		kind := ClassifyVerificationCommand(command)
		if kind == "" {
			kind = VerifyKindCustom
		}
		t.Records = append(t.Records, VerificationRecord{
			Command:  strings.TrimSpace(command),
			Kind:     kind,
			ExitCode: exitCode,
			Passed:   exitCode == 0,
		})
		return
	}

	// 无配置时靠启发式识别
	kind := ClassifyVerificationCommand(command)
	if kind == "" {
		return
	}
	t.Records = append(t.Records, VerificationRecord{
		Command:  strings.TrimSpace(command),
		Kind:     kind,
		ExitCode: exitCode,
		Passed:   exitCode == 0,
	})
}

// toIntStrict 严格取整数，bool 不算。
func toIntStrict(value any) (int, bool) {
	switch typed := value.(type) {
	case bool:
		// **bool 不算**：Python 的 True 是 int 子类，会变成 exit code 1
		return 0, false
	case int:
		return typed, true
	case int32:
		return int(typed), true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, false
		}
		return int(parsed), true
	default:
		return 0, false
	}
}

// Summary 生成验证摘要。
//
// 对应 summary。判定顺序：
//
//  1. 有记录 → 有失败则 failed（取第一条失败的），否则 passed（取最后一条）
//  2. 没记录但写了文件 → **unverified**
//  3. 没记录没写文件 → not-needed
//
// 第 1 步取第一条失败而不是最后一条：先失败的更接近根因。
// 但它可能已被后续修复——所以摘要里同时给出 command 与 exit_code
// 让调用方能判断。
func (t *VerificationTracker) Summary() VerificationSummary {
	source := "heuristic"
	if len(t.Configured) > 0 {
		source = "config"
	}

	if len(t.Records) > 0 {
		var failed *VerificationRecord
		for i := range t.Records {
			if !t.Records[i].Passed {
				failed = &t.Records[i]
				break
			}
		}

		chosen := t.Records[len(t.Records)-1]
		status := VerifyStatusPassed
		if failed != nil {
			chosen = *failed
			status = VerifyStatusFailed
		}

		exitCode := chosen.ExitCode
		return VerificationSummary{
			Status:     status,
			Command:    chosen.Command,
			Kind:       chosen.Kind,
			ExitCode:   &exitCode,
			WroteFiles: t.WroteFiles,
			Source:     source,
		}
	}

	if t.WroteFiles {
		return VerificationSummary{
			Status:     VerifyStatusUnverified,
			WroteFiles: true,
			Source:     source,
		}
	}

	return VerificationSummary{Status: VerifyStatusNotNeeded, Source: source}
}

// NeedsRevision 判断这一轮是否需要返工。
//
// 对应 needs_revision。**只在写了文件时才有意义**：
// 没改东西就没什么要修的。
func (t *VerificationTracker) NeedsRevision() bool {
	summary := t.Summary()
	if !summary.WroteFiles {
		return false
	}
	return summary.Status == VerifyStatusFailed || summary.Status == VerifyStatusUnverified
}

// RevisionNudge 生成返工提示。
//
// 对应 revision_nudge。两种情形给不同的引导：
//
//   - failed：先修失败原因再重跑；修不了就说明阻塞点、已试过的办法、剩余风险
//   - unverified：**改动未经验证**；跑项目的验证命令，没有就说明原因与风险
//
// 两种都明确要求"不要直接结束"——这正是这个模块要防的行为。
func RevisionNudge(summary VerificationSummary) string {
	if summary.Status == VerifyStatusFailed {
		exitCode := 0
		if summary.ExitCode != nil {
			exitCode = *summary.ExitCode
		}
		return fmt.Sprintf(
			"本轮验证命令失败了（`%s`，exit %d）。"+
				"请先修复失败原因并重新运行验证；如果无法修复，请明确说明阻塞点、"+
				"已尝试的办法与剩余风险，不要直接结束。",
			summary.Command, exitCode)
	}

	return "本轮修改了文件，但没有运行任何测试/类型检查/构建，因此改动**未经验证**。" +
		"请运行项目对应的验证命令；如果仓库里没有可用的验证命令，" +
		"请说明原因以及这次改动未被覆盖的风险。"
}

// ShouldEmitVerification 判断要不要发出验证事件。
//
// 只有 not-needed 时不发——其余三种都是调用方需要知道的信息。
func ShouldEmitVerification(summary VerificationSummary) bool {
	return summary.Status != VerifyStatusNotNeeded
}
