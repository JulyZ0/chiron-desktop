package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// LSP 配置的常量。对应 config.py:13-19。
const (
	// LSPEnvPrefix 是 LSP 配置环境变量的前缀。
	LSPEnvPrefix = "CHIRON_LSP_"
	// LSPDefaultRequestTimeout 是请求的默认超时（秒）。
	//
	// 20 秒：语言服务器的首次索引可能很慢，但单个查询不该等太久。
	LSPDefaultRequestTimeout = 20.0
	// LSPDefaultKillGrace 是终止进程的默认宽限（秒）。
	LSPDefaultKillGrace = 2.0
	// LSPEnvSuffix 是额外环境变量的后缀。
	//
	// `CHIRON_LSP_PYTHON_ENV=KEY=VALUE;KEY2=VALUE2`
	LSPEnvSuffix = "_ENV"
)

// languagePattern 匹配合法的语言键。
//
// 小写字母或数字开头，后跟小写字母/数字/`_ . + -`。
// 不允许大写的理由：键最终会变成环境变量名的一部分（会转成大写），
// 允许大写会让 `python` 与 `Python` 变成同一个配置但看起来是两个。
var languagePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.+-]*$`)

// LanguageBySuffix 是扩展名到语言的映射。对应 LANGUAGE_BY_SUFFIX。
var LanguageBySuffix = map[string]string{
	".py":    "python",
	".pyi":   "python",
	".ts":    "typescript",
	".tsx":   "typescript",
	".mts":   "typescript",
	".cts":   "typescript",
	".js":    "javascript",
	".jsx":   "javascript",
	".mjs":   "javascript",
	".cjs":   "javascript",
	".go":    "go",
	".rs":    "rust",
	".java":  "java",
	".kt":    "kotlin",
	".cs":    "csharp",
	".rb":    "ruby",
	".php":   "php",
	".lua":   "lua",
	".swift": "swift",
	".c":     "c_cpp",
	".h":     "c_cpp",
	".cc":    "c_cpp",
	".cpp":   "c_cpp",
	".hpp":   "c_cpp",
	".json":  "json",
	".jsonc": "json",
	".yaml":  "yaml",
	".yml":   "yaml",
	".css":   "css",
	".html":  "html",
}

// LspConfigError 是 LSP 配置错误。
type LspConfigError struct {
	Message string
}

// Error 实现 error 接口。
func (e LspConfigError) Error() string {
	return e.Message
}

// newLspConfigError 构造配置错误。
func newLspConfigError(format string, args ...any) error {
	return LspConfigError{Message: fmt.Sprintf(format, args...)}
}

// NormalizeLanguage 归一化语言键。
//
// 对应 normalize_language。三处处理：
//   - 小写
//   - `-` 与空格都换成 `_`（`c-cpp` / `c cpp` → `c_cpp`）
//   - 校验正则
func NormalizeLanguage(language string) (string, error) {
	key := strings.ToLower(strings.TrimSpace(language))
	key = strings.ReplaceAll(key, "-", "_")
	key = strings.ReplaceAll(key, " ", "_")

	if key == "" {
		return "", newLspConfigError(
			"language 为空：请传入语言键（如 python / typescript）或指定可识别的文件扩展名")
	}
	if !languagePattern.MatchString(key) {
		return "", newLspConfigError(
			"language 不合法：%q。只允许小写字母/数字与 `_ . + -`，例如 python、typescript、c_cpp",
			language)
	}
	return key, nil
}

// LSPEnvVarName 返回语言对应的环境变量名。
//
// 对应 env_var_name。`python` → `CHIRON_LSP_PYTHON`。
func LSPEnvVarName(language string) (string, error) {
	key, err := NormalizeLanguage(language)
	if err != nil {
		return "", err
	}
	return LSPEnvPrefix + strings.ToUpper(key), nil
}

// LanguageForPath 按文件扩展名推断语言。
//
// 对应 language_for_path。**推不出来就报错**：猜一个语言
// 会让用户拿到完全无关的服务器（用 TypeScript 服务器打开 Python 文件）。
func LanguageForPath(path string) (string, error) {
	suffix := strings.ToLower(filepath.Ext(path))
	if language, ok := LanguageBySuffix[suffix]; ok {
		return language, nil
	}

	known := make([]string, 0, len(LanguageBySuffix))
	seen := make(map[string]struct{}, len(LanguageBySuffix))
	for _, language := range LanguageBySuffix {
		if _, exists := seen[language]; exists {
			continue
		}
		seen[language] = struct{}{}
		known = append(known, language)
	}

	return "", newLspConfigError(
		"无法从扩展名推断语言：%q。请显式传入 `language`（已识别：%s）",
		filepath.Base(path), strings.Join(known, ", "))
}

// SplitCommand 解析语言服务器的启动命令。
//
// 对应 split_command。**平台差异在这里**：
//   - POSIX 用标准分词（单双引号都处理，去引号）
//   - Windows 的命令行分词保留引号（`posix=False`），要手工剥
//
// 直接复用 LexShell：它已经处理了两种方言的引号规则。
func SplitCommand(raw string) ([]string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil, newLspConfigError("语言服务器命令为空")
	}

	dialect := DialectPOSIX
	if os.PathSeparator == '\\' || strings.Contains(os.Getenv("OS"), "Windows") {
		dialect = DialectCmd
	}
	// 用 GOOS 判断更可靠
	if isWindowsPlatform() {
		dialect = DialectCmd
	}

	tokens, err := LexShell(text, dialect)
	if err != nil {
		return nil, newLspConfigError("语言服务器命令无法解析：%v", err)
	}

	parts := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if token.Kind != "word" {
			continue
		}
		value, err := WordValue(token.Raw, dialect)
		if err != nil {
			return nil, newLspConfigError("语言服务器命令无法解析：%v", err)
		}
		if value == "" {
			continue
		}
		parts = append(parts, value)
	}

	if len(parts) == 0 {
		return nil, newLspConfigError("语言服务器命令解析后为空：%q", raw)
	}
	return parts, nil
}

// isWindowsPlatform 判断是否 Windows。
func isWindowsPlatform() bool {
	return filepath.Separator == '\\'
}

// ParseEnvPairs 解析 `KEY=VALUE;KEY2=VALUE2` 形式的额外环境变量。
//
// 对应 parse_env_pairs。**分号分隔而不是逗号**：环境变量的值里
// 可能含逗号（比如 JSON 配置），用分号更安全。
func ParseEnvPairs(raw, varName string) (map[string]string, error) {
	pairs := make(map[string]string)

	for _, chunk := range strings.Split(raw, ";") {
		item := strings.TrimSpace(chunk)
		if item == "" {
			continue
		}

		index := strings.Index(item, "=")
		if index < 0 || strings.TrimSpace(item[:index]) == "" {
			name := varName
			if name == "" {
				name = "额外环境变量"
			}
			return nil, newLspConfigError(
				"%s 格式应为 KEY=VALUE，实际 %q", name, item)
		}
		pairs[strings.TrimSpace(item[:index])] = item[index+1:]
	}
	return pairs, nil
}

// readEnvFloat 从环境里读一个浮点值。
//
// 对应 _read_float。**有下限**：超时为 0 会让每个请求立刻失败，
// kill 宽限为 0 会让进程来不及清理。
func readEnvFloat(environ map[string]string, name string, defaultValue, minimum float64) (float64, error) {
	raw := strings.TrimSpace(environ[name])
	if raw == "" {
		return defaultValue, nil
	}

	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, newLspConfigError("%s 必须是数字（秒），实际 %q", name, raw)
	}
	if value < minimum {
		return 0, newLspConfigError("%s 必须 >= %g，实际 %g", name, minimum, value)
	}
	return value, nil
}

// LSPRequestTimeout 返回请求超时。
func LSPRequestTimeout(environ map[string]string) (float64, error) {
	if environ == nil {
		environ = currentEnviron()
	}
	return readEnvFloat(environ, LSPEnvPrefix+"TIMEOUT", LSPDefaultRequestTimeout, 0.1)
}

// LSPKillGrace 返回终止进程的宽限。
func LSPKillGrace(environ map[string]string) (float64, error) {
	if environ == nil {
		environ = currentEnviron()
	}
	return readEnvFloat(environ, LSPEnvPrefix+"KILL_GRACE", LSPDefaultKillGrace, 0.01)
}

// currentEnviron 返回当前进程的环境变量。
func currentEnviron() map[string]string {
	out := map[string]string{}
	for _, entry := range os.Environ() {
		if index := strings.Index(entry, "="); index > 0 {
			out[entry[:index]] = entry[index+1:]
		}
	}
	return out
}

// LspServerConfig 是一个语言服务器的配置。对应 LspServerConfig。
type LspServerConfig struct {
	Language string
	Command  []string
	ExtraEnv map[string]string
	// RequestTimeout 是单次请求的超时（秒）。
	RequestTimeout float64
	// KillGrace 是终止进程的宽限（秒）。
	KillGrace float64
}

// Dict 转成对外字典。
//
// **只给命令名，不给参数**。刚开始我写成「截到前 3 个元素」，
// 但测试证明那不够：`server --token secret-token` 的密钥恰好在第三个位置。
// 参数里任何位置都可能有密钥，截断不等于脱敏。
func (c LspServerConfig) Dict() map[string]any {
	var command []string
	if len(c.Command) > 0 {
		command = []string{c.Command[0]}
	}
	return map[string]any{
		"language":           c.Language,
		"command":            command,
		"command_argv_count": len(c.Command),
		"extra_env_keys":     mapKeys(c.ExtraEnv),
		"request_timeout":    c.RequestTimeout,
		"kill_grace":         c.KillGrace,
	}
}

func mapKeys(source map[string]string) []string {
	keys := make([]string, 0, len(source))
	for key := range source {
		keys = append(keys, key)
	}
	return keys
}

// LoadServerConfig 读取语言服务器的配置。
//
// 对应 load_server_config。**不内置任何服务器命令**：
// 用户必须显式配置 `CHIRON_LSP_{LANGUAGE}`。
//
// 不猜的理由：每种语言都有多个 LSP 实现（pylsp / pyright / jedi），
// 它们的参数与行为不同。猜错会让用户拿到错误的诊断。
func LoadServerConfig(language string, environ map[string]string) (LspServerConfig, error) {
	if environ == nil {
		environ = currentEnviron()
	}

	key, err := NormalizeLanguage(language)
	if err != nil {
		return LspServerConfig{}, err
	}

	variable := LSPEnvPrefix + strings.ToUpper(key)
	raw := strings.TrimSpace(environ[variable])
	if raw == "" {
		return LspServerConfig{}, newLspConfigError(
			"未配置语言服务器（language=%q）：请设置环境变量 %s=<启动命令>，"+
				"例如 %s=pylsp --stdio。本工具不内置、也不猜测任何第三方语言服务器的命令。",
			key, variable, variable)
	}

	command, err := SplitCommand(raw)
	if err != nil {
		return LspServerConfig{}, err
	}

	extraEnv, err := ParseEnvPairs(environ[variable+LSPEnvSuffix], variable+LSPEnvSuffix)
	if err != nil {
		return LspServerConfig{}, err
	}

	timeout, err := LSPRequestTimeout(environ)
	if err != nil {
		return LspServerConfig{}, err
	}

	grace, err := LSPKillGrace(environ)
	if err != nil {
		return LspServerConfig{}, err
	}

	return LspServerConfig{
		Language:       key,
		Command:        command,
		ExtraEnv:       extraEnv,
		RequestTimeout: timeout,
		KillGrace:      grace,
	}, nil
}

// IsLspConfigured 判断某语言是否配置了语言服务器。
//
// 便于上层在调用前先判断，避免直接拿到错误。
func IsLspConfigured(language string, environ map[string]string) bool {
	if environ == nil {
		environ = currentEnviron()
	}
	key, err := NormalizeLanguage(language)
	if err != nil {
		return false
	}
	return strings.TrimSpace(environ[LSPEnvPrefix+strings.ToUpper(key)]) != ""
}

// ConfiguredLanguages 返回已配置的语言列表。
func ConfiguredLanguages(environ map[string]string) []string {
	if environ == nil {
		environ = currentEnviron()
	}

	out := make([]string, 0)
	for name := range environ {
		if !strings.HasPrefix(name, LSPEnvPrefix) {
			continue
		}
		suffix := strings.TrimPrefix(name, LSPEnvPrefix)
		if suffix == "TIMEOUT" || suffix == "KILL_GRACE" {
			continue
		}
		if strings.HasSuffix(suffix, LSPEnvSuffix) {
			continue
		}
		if strings.TrimSpace(environ[name]) == "" {
			continue
		}
		out = append(out, strings.ToLower(suffix))
	}
	return out
}
