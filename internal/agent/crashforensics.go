package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 崩溃取证的常量。对应 crash_forensics.py:18-47。
const (
	// CrashEventTail 是报告里附带的事件条数。
	CrashEventTail = 20
	// CrashEventBuffer 是事件环形缓冲的容量。
	CrashEventBuffer = 200
	// CrashFieldLimit 是单个字段值的字符上限。
	CrashFieldLimit = 160
	// CrashSessionLimit 是活跃会话的条数上限。
	CrashSessionLimit = 50
	// CrashEventLineLimit 是报告里单条事件行的字符上限。
	//
	// **320 = 字段上限 × 2**：每个值已经按 160 截过，但一行里
	// 可能有多个字段，整行还要再截一次。
	CrashEventLineLimit = CrashFieldLimit * 2
	// CrashLogDirEnv 是崩溃日志目录的环境变量。
	CrashLogDirEnv = "CHIRON_CRASH_LOG_DIR"
	// CrashFaulthandlerFile 是 faulthandler 输出文件名。
	CrashFaulthandlerFile = "engine-faulthandler.log"
	// CrashExitLogFile 是退出记录文件名。
	CrashExitLogFile = "engine-exit.log"
	// CrashReportPrefix 是崩溃报告文件名前缀。
	CrashReportPrefix = "engine-crash-"
	// CrashReportSuffix 是崩溃报告文件名后缀。
	CrashReportSuffix = ".log"
	// CrashAtomicTmpPrefix 是原子写临时文件前缀。
	CrashAtomicTmpPrefix = ".engine-crash-"
	// CrashRedactedPlaceholder 是脱敏占位。
	CrashRedactedPlaceholder = "<redacted>"
	// CrashTruncateSuffix 是截断标记。
	CrashTruncateSuffix = "…"
	// CrashReportHeader 是报告首行。
	CrashReportHeader = "=== Chiron python-engine crash report ==="
	// CrashReportFooter 是报告末行。
	CrashReportFooter = "=== end ==="
	// CrashExitReasonAtexit 是默认退出原因。
	CrashExitReasonAtexit = "atexit"
	// CrashExitReasonSystemExit 是判定为崩溃后的原因。
	CrashExitReasonSystemExit = "system-exit"
)

// CrashKeyEnvNames 是报告里要列出的关键环境变量名。
//
// **只列名字不列值**：报告可能被上传或贴到工单里，
// 值是密钥。列出名字回答了「配了什么」这个诊断问题。
var CrashKeyEnvNames = []string{
	"APP_SECRET",
	"POSTGRES_DSN",
	"DATABASE_URL",
	"REDIS_URL",
	"INTERNAL_TOKEN",
	"JWT_SECRET",
	"LLM_API_KEY",
	"OPENAI_API_KEY",
	"ANTHROPIC_API_KEY",
	"LOG_DIR",
	"DATA_DIR",
	"CHIRON_DATA_DIR",
	"GATEWAY_INTERNAL_URL",
	"KNOWLEDGE_SERVICE_URL",
	"SANDBOX_BACKEND",
	"SANDBOX_ROOT",
	"CHIRON_RESOURCES_DIR",
	"HTTP_HOST",
	"HTTP_PORT",
	"DEGRADED_MODE",
	"OTEL_ENDPOINT",
}

// CrashRedactHints 是触发脱敏的键名子串。
var CrashRedactHints = []string{
	"secret", "token", "password", "passwd", "apikey", "api_key", "dsn",
}

// ShouldRedactKey 判断一个字段名是否必须脱敏。
//
// **大小写不敏感的子串匹配**：`ANTHROPIC_API_KEY` 与
// `api_key`、`DbPassword` 与 `password` 都要命中。
func ShouldRedactKey(key string) bool {
	lowered := strings.ToLower(key)
	for _, hint := range CrashRedactHints {
		if strings.Contains(lowered, hint) {
			return true
		}
	}
	return false
}

// RedactCrashField 脱敏并规整一个字段值。
//
// 对应 `_redact`。**三步，顺序有意义**：
//
//  1. **先按键名判断是否需要脱敏**：先截断再判脱敏的话，
//     密钥的前 160 字符已经进了报告——那就等于没脱敏
//  2. 超过 160 字符截断并加省略号
//  3. **换行与回车替换成空格**
//
// 第 3 步最关键：事件流是「一行一条」，值里含换行会让报告结构
// 崩掉，而且能伪造出看起来像另一条事件的行。
//
// 截断按**字符**而不是字节：Python 的 `len(str)` 是字符数，
// Go 的 `len(string)` 是字节数，中文一个字三字节。
func RedactCrashField(key, value string) string {
	if ShouldRedactKey(key) {
		return CrashRedactedPlaceholder
	}

	runes := []rune(value)
	if len(runes) > CrashFieldLimit {
		return string(runes[:CrashFieldLimit]) + CrashTruncateSuffix
	}
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(value)
}

// FormatCrashEventLine 构造一条事件行。
//
// 对应 `record_event` 的行拼装。**跳过空值字段**：
// 一个 `key=` 的空字段在报告里是噪音，不如不写。
//
// 时间戳精确到毫秒：崩溃前最后几毫秒里可能有连续多条事件，
// 秒级精度看不出顺序。
func FormatCrashEventLine(kind string, timestamp string, fields map[string]string) string {
	line := timestamp + " " + kind

	names := make([]string, 0, len(fields))
	for name, value := range fields {
		if value == "" {
			continue
		}
		names = append(names, name)
	}
	// **排序**：map 遍历无序，不排序会让同一组事件每次顺序不同
	sort.Strings(names)

	if len(names) == 0 {
		return line
	}
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, name+"="+RedactCrashField(name, fields[name]))
	}
	return line + " " + strings.Join(parts, " ")
}

// FormatCrashTimestamp 返回毫秒精度的 UTC 时间戳。
func FormatCrashTimestamp(moment time.Time) string {
	return moment.UTC().Format("2006-01-02T15:04:05.000Z")
}

// FormatCrashSecondTimestamp 返回秒精度的 UTC 时间戳。
func FormatCrashSecondTimestamp(moment time.Time) string {
	return moment.UTC().Format("2006-01-02T15:04:05Z")
}

// ---------- 事件缓冲 ----------

// CrashEventBufferState 是事件环形缓冲。
//
// 对应模块级的 `_events` deque。抽成结构体让测试可以建独立实例。
type CrashEventBufferState struct {
	mu     sync.Mutex
	events []string
}

// NewCrashEventBuffer 返回一个空缓冲。
func NewCrashEventBuffer() *CrashEventBufferState {
	return &CrashEventBufferState{events: make([]string, 0, CrashEventBuffer)}
}

// Record 记一条事件。
//
// **超容量时丢最旧的**：崩溃报告要的是「最近发生了什么」，
// 保留最新的 200 条比保留最早的 200 条有用得多。
func (b *CrashEventBufferState) Record(line string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.events = append(b.events, line)
	if len(b.events) > CrashEventBuffer {
		overflow := len(b.events) - CrashEventBuffer
		b.events = append(b.events[:0], b.events[overflow:]...)
	}
}

// Tail 返回最后 n 条事件。
func (b *CrashEventBufferState) Tail(limit int) []string {
	b.mu.Lock()
	defer b.mu.Unlock()

	if limit <= 0 || limit > len(b.events) {
		limit = len(b.events)
	}
	out := make([]string, limit)
	copy(out, b.events[len(b.events)-limit:])
	return out
}

// Size 返回缓冲里的条数。
func (b *CrashEventBufferState) Size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.events)
}

// ---------- 目录解析 ----------

// CrashLogDirOptions 是日志目录解析的输入。
//
// 六条回退全部由调用方观测后注入：这个包不该知道配置系统。
type CrashLogDirOptions struct {
	// Override 是已设置的目录（最高优先）。
	Override string
	// EnvOverride 是环境变量里的目录。
	EnvOverride string
	// LogDir 是配置里的日志目录。
	LogDir string
	// DataDir 是配置里的数据目录。
	DataDir string
	// LocalAppData 是平台级应用数据目录。
	LocalAppData string
	// HomeDir 是家目录。
	HomeDir string
}

// ResolveCrashLogDir 解析崩溃日志目录。
//
// 对应 `crash_log_dir`。**六级回退**，顺序即优先级：
//
//	已设置 → 环境变量 → 配置日志目录 → 数据目录/logs
//	→ LOCALAPPDATA/chiron/logs → 家目录/.local/share/chiron/logs
//
// 中间两级是「配置坏了也要能取证」：`settings` 抛异常时
// 前两级为空，仍然落到平台默认目录。
func ResolveCrashLogDir(options CrashLogDirOptions) string {
	if strings.TrimSpace(options.Override) != "" {
		return strings.TrimSpace(options.Override)
	}
	if env := strings.TrimSpace(options.EnvOverride); env != "" {
		return env
	}
	if logDir := strings.TrimSpace(options.LogDir); logDir != "" {
		return logDir
	}
	if dataDir := strings.TrimSpace(options.DataDir); dataDir != "" {
		return filepath.Join(dataDir, "logs")
	}
	if base := strings.TrimSpace(options.LocalAppData); base != "" {
		return filepath.Join(base, "chiron", "logs")
	}
	home := strings.TrimSpace(options.HomeDir)
	if home == "" {
		home = "."
	}
	return filepath.Join(home, ".local", "share", "chiron", "logs")
}

// ---------- 报告构建 ----------

// CrashReportInput 是构建报告所需的一切。
type CrashReportInput struct {
	Kind      string
	Timestamp string
	PID       int
	// HasCode 表示退出码有效。
	HasCode bool
	Code    int
	Signal  string
	// UptimeSeconds 是运行时长（秒）。
	UptimeSeconds float64
	Runtime       string
	Platform      string
	Argv0         string
	// PresentEnv / MissingEnv 是设置与未设置的关键变量名。
	PresentEnv []string
	MissingEnv []string
	// ActiveRuns 是活跃会话的描述行。
	ActiveRuns []string
	// EventTail 是最后若干条事件行。
	EventTail []string
	// Traceback 是异常栈文本。
	Traceback string
}

// BuildCrashReport 构建崩溃报告文本。
//
// 对应 `build_report`。**结构**：
//
//	10 行固定头部（时间 / pid / 退出类型 / 退出码 / 信号 /
//	                  运行时长 / 运行时 / 平台 / argv0）
//	env-set  与 env-unset（**只有名字**）
//	active-runs
//	最后 20 条事件（**每条再截到 320 字符**）
//	traceback（有才写）
//	=== end ===
//
// 报告永远以换行结尾：有些日志收集器按行切分，
// 末尾没换行会丢掉最后一行。
func BuildCrashReport(input CrashReportInput) string {
	lines := make([]string, 0, 32)

	lines = append(lines,
		CrashReportHeader,
		"time: "+input.Timestamp,
		fmt.Sprintf("pid: %d", input.PID),
		"exit-type: "+input.Kind,
	)

	codeText := "-"
	if input.HasCode {
		codeText = strconv.Itoa(input.Code)
	}
	lines = append(lines, "exit-code: "+codeText)

	signalText := input.Signal
	if signalText == "" {
		signalText = "-"
	}
	lines = append(lines, "signal: "+signalText)

	lines = append(lines,
		fmt.Sprintf("uptime-s: %s", formatThreeDecimals(input.UptimeSeconds)),
		"python: "+orPlaceholder(input.Runtime),
		"platform: "+orPlaceholder(input.Platform),
		"argv0: "+orPlaceholder(input.Argv0),
	)

	present := "-"
	if len(input.PresentEnv) > 0 {
		present = strings.Join(input.PresentEnv, ", ")
	}
	lines = append(lines, "env-set(names-only): "+present)

	missing := "-"
	if len(input.MissingEnv) > 0 {
		missing = strings.Join(input.MissingEnv, ", ")
	}
	lines = append(lines, "env-unset(names-only): "+missing)

	active := "-"
	if len(input.ActiveRuns) > 0 {
		active = strings.Join(input.ActiveRuns, "; ")
	}
	lines = append(lines, "active-runs: "+active)

	lines = append(lines, fmt.Sprintf("--- last %d events ---", CrashEventTail))
	if len(input.EventTail) == 0 {
		lines = append(lines, "-")
	} else {
		// **整行再截一次**：单条值已按 160 截过，多字段行会更长
		for _, event := range input.EventTail {
			lines = append(lines, truncateCrashRunes(event, CrashEventLineLimit))
		}
	}

	if input.Traceback != "" {
		lines = append(lines, "--- traceback ---")
		lines = append(lines, strings.TrimRight(input.Traceback, "\n"))
	}
	lines = append(lines, CrashReportFooter)

	return strings.Join(lines, "\n") + "\n"
}

// orPlaceholder 空值给占位。
func orPlaceholder(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}

// formatThreeDecimals 保留三位小数。
func formatThreeDecimals(value float64) string {
	return strconv.FormatFloat(value, 'f', 3, 64)
}

// truncateRunes 按字符截断。
func truncateCrashRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// ---------- 报告路径 ----------

// CrashReportPath 决定报告文件路径。
//
// 对应 `write_report` 里的命名。**同一秒内重名时加 pid**：
// 多个进程同时崩溃会撞同一个秒级时间戳，覆盖掉对方的报告
// 等于丢证据。
func CrashReportPath(logDir string, timestamp time.Time, pid int, exists func(string) bool) string {
	stamp := timestamp.UTC().Format("20060102T150405")
	base := CrashReportPrefix + stamp + CrashReportSuffix
	candidate := filepath.Join(logDir, base)
	if exists != nil && exists(candidate) {
		return filepath.Join(logDir,
			CrashReportPrefix+stamp+"-"+strconv.Itoa(pid)+CrashReportSuffix)
	}
	return candidate
}

// AtomicWriteCrashFile 原子写一个文本文件。
//
// 对应 `_atomic_write`。**临时文件 + rename + fsync**：
// 崩溃报告写到一半就断电时，直接覆盖会留下半份报告——
// 而半份报告比没有更误导人（它看起来像完整的）。
func AtomicWriteCrashFile(path, text string) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}

	handle, err := os.CreateTemp(directory, CrashAtomicTmpPrefix+"*.tmp")
	if err != nil {
		return err
	}
	tmpPath := handle.Name()

	cleanup := func() {
		_ = handle.Close()
		_ = os.Remove(tmpPath)
	}

	if _, writeErr := handle.WriteString(text); writeErr != nil {
		cleanup()
		return writeErr
	}
	if syncErr := handle.Sync(); syncErr != nil {
		cleanup()
		return syncErr
	}
	if closeErr := handle.Close(); closeErr != nil {
		_ = os.Remove(tmpPath)
		return closeErr
	}
	if renameErr := os.Rename(tmpPath, path); renameErr != nil {
		_ = os.Remove(tmpPath)
		return renameErr
	}
	return nil
}

// ---------- 退出判定 ----------

// CrashGuardDecision 是 `run_guarded` 的判定结果。
type CrashGuardDecision struct {
	// IsCrash 表示应写崩溃报告。
	IsCrash bool
	// NewCode 是记录下来的退出码。
	NewCode int
	// NewReason 是新的退出原因。
	NewReason string
	// ShouldReraise 恒为 true —— SystemExit 永远要重新抛出。
	ShouldReraise bool
}

// DecideCrashGuard 判断一次 SystemExit 是否是崩溃。
//
// 对应 `run_guarded`。**两个条件必须同时成立**：
//
//  1. 退出码非 0 且非空
//  2. **退出原因仍是 `atexit`**
//
// 第 2 条是关键：如果信号处理器已经把原因改成 `signal:SIGTERM`，
// 那说明进程是被信号终止的，`SystemExit` 只是它的后果。
// 再报一次崩溃会让同一个事件产生两份报告，而运维会以为是
// 两个独立问题。
func DecideCrashGuard(code int, hasCode bool, currentReason string) CrashGuardDecision {
	isCrash := hasCode && code != 0 && currentReason == CrashExitReasonAtexit

	decision := CrashGuardDecision{
		IsCrash:       isCrash,
		NewCode:       code,
		NewReason:     currentReason,
		ShouldReraise: true,
	}
	if isCrash {
		decision.NewReason = CrashExitReasonSystemExit
	}
	return decision
}

// ---------- 活跃会话 ----------

// FormatCrashActiveRun 格式化一条活跃会话描述。
//
// 对应 `_active_scope` 里的行格式。**token 截到 8 位**：
// 它是标识不是密钥，但完整 token 进报告没必要。
func FormatCrashActiveRun(sessionID, runToken string) string {
	token := runToken
	if len(token) > 8 {
		token = token[:8]
	}
	if token == "" {
		token = "-"
	}
	return "session=" + sessionID + " run=" + token
}

// MergeCrashActiveRuns 合并两处来源的活跃会话。
//
// **先到的优先**（对应 `setdefault`）：模块级登记比本地登记
// 更权威，因为它反映的是真正在跑的运行时。
//
// 两边都限制 50 条：报告不是审计，不需要全量。
func MergeCrashActiveRuns(moduleSessions, localSessions []CrashActiveSession) []string {
	seen := map[string]string{}
	order := make([]string, 0, len(moduleSessions)+len(localSessions))

	add := func(sessionID, token string, authoritative bool) {
		if sessionID == "" {
			return
		}
		if existing, exists := seen[sessionID]; exists {
			if authoritative {
				seen[sessionID] = token
			}
			_ = existing
			return
		}
		seen[sessionID] = token
		order = append(order, sessionID)
	}

	for index, session := range moduleSessions {
		if index >= CrashSessionLimit {
			break
		}
		add(session.SessionID, session.RunToken, true)
	}
	for index, session := range localSessions {
		if index >= CrashSessionLimit {
			break
		}
		add(session.SessionID, session.RunToken, false)
	}

	out := make([]string, 0, len(order))
	for _, sessionID := range order {
		out = append(out, FormatCrashActiveRun(sessionID, seen[sessionID]))
	}
	return out
}

// CrashActiveSession 是一条活跃会话。
type CrashActiveSession struct {
	SessionID string
	RunToken  string
}

// ---------- 退出记录 ----------

// BuildCrashExitRecord 构造退出记录的 JSON 行。
//
// 对应 `_on_exit` 里的 `record` 字典。**六个字段**；
// 退出码与信号用 null 表示「没有」。
func BuildCrashExitRecord(timestamp string, pid int, reason string,
	code *int, signal string, uptimeSeconds float64) (string, error) {

	if reason == "" {
		reason = CrashExitReasonAtexit
	}

	record := map[string]any{
		"ts":       timestamp,
		"pid":      pid,
		"reason":   reason,
		"uptime_s": parseFloatRound(uptimeSeconds, 3),
	}
	if code != nil {
		record["code"] = *code
	} else {
		record["code"] = nil
	}
	if signal != "" {
		record["signal"] = signal
	} else {
		record["signal"] = nil
	}

	encoded, err := json.Marshal(record)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// parseFloatRound 保留小数位。
func parseFloatRound(value float64, places int) float64 {
	parsed, err := strconv.ParseFloat(strconv.FormatFloat(value, 'f', places, 64), 64)
	if err != nil {
		return value
	}
	return parsed
}

// DescribeCrashReport 返回报告的一行描述。
func DescribeCrashReport(input CrashReportInput) string {
	codeText := "-"
	if input.HasCode {
		codeText = strconv.Itoa(input.Code)
	}
	return fmt.Sprintf("crash report: type=%s code=%s signal=%s events=%d traceback=%v",
		input.Kind, codeText, orPlaceholder(input.Signal),
		len(input.EventTail), input.Traceback != "")
}
