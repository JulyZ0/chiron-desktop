package tools

import (
	"fmt"
	"sort"
	"strings"
)

// GitSafeConfigBase 是 git 的安全配置基线。
//
// 对应 _GIT_SAFE_CONFIG。**每一条都是执行或凭据通道**：
//
//	core.hooksPath            → 钩子脚本（任意命令）
//	core.fsmonitor            → 外部监视程序（任意命令）
//	core.pager                → 分页程序（任意命令）
//	core.alternateRefsCommand → 任意命令
//	credential.helper         → 凭据外泄通道
//	diff.external             → 任意命令
//	core.sshCommand           → 任意命令
//	core.gitProxy             → 任意命令
//	core.askPass              → 任意命令
//	gpg.program               → 任意命令
//	protocol.allow            → 协议白名单（默认一条都不许）
//
// 置空字符串不是「不设置」而是「覆盖为无」——两者在 git 里
// 语义完全不同。
var GitSafeConfigBase = [][2]string{
	{"core.hooksPath", "/dev/null"},
	{"core.fsmonitor", "false"},
	{"core.pager", "cat"},
	{"core.alternateRefsCommand", ""},
	{"credential.helper", ""},
	{"diff.external", ""},
	{"commit.gpgSign", "false"},
	{"tag.gpgSign", "false"},
	{"log.showSignature", "false"},
	{"gpg.program", ""},
	{"core.sshCommand", ""},
	{"core.gitProxy", ""},
	{"core.askPass", ""},
	{"protocol.allow", "never"},
}

// GitNetworkProtocols 是允许放行的协议。
//
// 对应 GIT_NETWORK_PROTOCOLS。**file 也在列表里**：
// 本地路径克隆是合法用法，但在「网络允许」时才一起放行。
var GitNetworkProtocols = []string{"file", "git", "http", "https", "ssh"}

// GitEnvKeys 是传给 git 进程的环境变量白名单。
//
// 对应 _GIT_ENV_KEYS。**白名单而不是黑名单**：
// 黑名单永远会漏——每加一个新变量就是一个新的注入面。
var GitEnvKeys = []string{
	"PATH", "SYSTEMROOT", "WINDIR", "COMSPEC", "TEMP", "TMP",
	// 网络开关由 policy 决定，单独处理
	"CHIRON_NETWORK_ALLOWED",
}

// GitForbiddenOptions 是禁止出现在 argv 里的 git 选项。
//
// 对应 _GIT_FORBIDDEN_OPTIONS。这些选项都能把配置
// 或目录指向沙箱之外。
var GitForbiddenOptions = []string{
	"-c",
	"--config",
	"--config-env",
	"--exec-path",
	"--git-dir",
	"--work-tree",
	"--namespace",
	"--upload-pack",
	"--receive-pack",
	"--super-prefix",
}

// GitSafeConfig 生成安全配置。
//
// 对应 git_safe_config。**网络放行时改写协议策略**：
//
//	protocol.allow = never        ← 默认全部禁止
//	protocol.<name>.allow = always  ← 只放行白名单里的
//
// 先设全局 never 再逐个放行，比只设全局 always 精确得多：
// 后者会连白名单之外的新协议一起放开。
func GitSafeConfig(networkAllowed bool) [][2]string {
	if !networkAllowed {
		out := make([][2]string, len(GitSafeConfigBase))
		copy(out, GitSafeConfigBase)
		return out
	}

	// 去掉原有的 protocol.allow
	base := make([][2]string, 0, len(GitSafeConfigBase)+len(GitNetworkProtocols)+1)
	for _, entry := range GitSafeConfigBase {
		if entry[0] == "protocol.allow" {
			continue
		}
		base = append(base, entry)
	}

	base = append(base, [2]string{"protocol.allow", "never"})
	for _, name := range GitNetworkProtocols {
		base = append(base, [2]string{"protocol." + name + ".allow", "always"})
	}
	return base
}

// GitAllowProtocolEnv 生成 GIT_ALLOW_PROTOCOL 的值。
//
// 对应 git_allow_protocol_env。未放行时返回空串——
// 空串在 git 里表示「一个都不许」。
func GitAllowProtocolEnv(networkAllowed bool) string {
	if !networkAllowed {
		return ""
	}
	return strings.Join(GitNetworkProtocols, ":")
}

// BuildGitEnvironment 构造 git 进程环境。
//
// 对应 _git_environment。**只从 base 里挑白名单键**，
// 然后无条件覆盖固定的十个变量。
//
// 关键的三条：
//
//	GIT_CONFIG_NOSYSTEM=1    → 不读 /etc/gitconfig
//	GIT_CONFIG_GLOBAL=/dev/null → 不读 ~/.gitconfig
//	GIT_TERMINAL_PROMPT=0    → 不弹交互提示（会挂住进程）
//
// 前两条让「用户全局配置」完全失效，否则用户在自己机器上配的
// hooks 与 credential helper 会全部生效。
func BuildGitEnvironment(base map[string]string, networkAllowed bool,
	devNull string) map[string]string {

	env := make(map[string]string, len(GitEnvKeys)+10)

	allowed := make(map[string]struct{}, len(GitEnvKeys))
	for _, key := range GitEnvKeys {
		allowed[key] = struct{}{}
	}
	for key, value := range base {
		if _, ok := allowed[key]; ok {
			env[key] = value
		}
	}

	env["GIT_CONFIG_NOSYSTEM"] = "1"
	env["GIT_CONFIG_GLOBAL"] = devNull
	env["GIT_TERMINAL_PROMPT"] = "0"
	env["GIT_PAGER"] = "cat"
	env["PAGER"] = "cat"
	env["GIT_OPTIONAL_LOCKS"] = "0"
	env["GIT_ALLOW_PROTOCOL"] = GitAllowProtocolEnv(networkAllowed)
	env["GIT_PROTOCOL_FROM_USER"] = "0"
	env["LC_ALL"] = "C"
	env["LANG"] = "C"

	return env
}

// ConfigOverrides 从 git 配置列表生成中和用的覆盖项。
//
// 对应 _config_overrides。**这是本文件的安全核心**。
//
// 仓库本地配置可以定义 filter / diff 驱动：
//
//	filter.<driver>.clean / smudge / process   → 任意命令
//	diff.<driver>.textconv / command           → 任意命令
//
// 这些在 `git add` / `git diff` 时会被执行。而 `-c` 覆盖必须
// **知道驱动名**才能写——所以先 dump 全量配置，再针对
// 发现的驱动逐个置空。
//
// `filter.<driver>.required=false` 是必需的：否则 git 会因为
// 「必需的命令为空」直接报错而不是跳过。
//
// 输入格式：每条记录是 `key\nvalue`，记录之间用 NUL 分隔
// （对应 `git config --list -z`）。
func ConfigOverrides(configList string) ([][2]string, error) {
	filterDrivers := map[string]struct{}{}
	diffDrivers := map[string]struct{}{}

	for _, entry := range strings.Split(configList, "\x00") {
		if entry == "" {
			continue
		}
		key, _, found := strings.Cut(entry, "\n")
		if !found || key == "" {
			return nil, fmt.Errorf("malformed git configuration listing")
		}

		lowered := strings.ToLower(key)
		attribute := lastSegment(lowered)

		if strings.HasPrefix(lowered, "filter.") {
			if attribute != "clean" && attribute != "smudge" && attribute != "process" {
				continue
			}
			driver := midSegment(key, len("filter."), len(attribute))
			if driver == "" {
				return nil, fmt.Errorf("malformed git filter configuration")
			}
			filterDrivers[driver] = struct{}{}
			continue
		}

		if strings.HasPrefix(lowered, "diff.") {
			if attribute != "textconv" && attribute != "command" {
				continue
			}
			driver := midSegment(key, len("diff."), len(attribute))
			if driver == "" {
				return nil, fmt.Errorf("malformed git diff configuration")
			}
			diffDrivers[driver] = struct{}{}
		}
	}

	overrides := make([][2]string, 0)
	for _, driver := range sortedKeys(filterDrivers) {
		for _, attribute := range []string{"clean", "smudge", "process"} {
			overrides = append(overrides, [2]string{"filter." + driver + "." + attribute, ""})
		}
		overrides = append(overrides, [2]string{"filter." + driver + ".required", "false"})
	}
	for _, driver := range sortedKeys(diffDrivers) {
		for _, attribute := range []string{"textconv", "command"} {
			overrides = append(overrides, [2]string{"diff." + driver + "." + attribute, ""})
		}
	}
	return overrides, nil
}

// lastSegment 取最后一个点之后的部分。
func lastSegment(value string) string {
	if index := strings.LastIndex(value, "."); index >= 0 {
		return value[index+1:]
	}
	return value
}

// midSegment 取出 `prefix.<driver>.<attribute>` 里的 driver。
//
// **用原串而不是小写串**：驱动名保持原有大小写，
// 用 `-c filter.LFS.clean=` 才能命中 `filter.LFS.clean`。
func midSegment(key string, prefixLen, attributeLen int) string {
	end := len(key) - (attributeLen + 1)
	if end <= prefixLen || end > len(key) {
		return ""
	}
	return key[prefixLen:end]
}

// sortedKeys 返回排序后的键。
func sortedKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// ForbiddenGitOption 检查 argv 里是否含禁用选项。
//
// 对应 _forbidden_git_option。返回命中的参数（空串表示通过）。
//
// **`-c` 有一条特殊规则**：
//
//	arg == "-c"                    → 命中
//	arg 以 "-c=" 开头               → 命中
//	**arg 以 "-c" 开头（无等号）**  → 命中
//
// 最后一条是因为 `-c` 是短选项，值可以直接贴在后面：
// `git -ccore.hooksPath=...` 是合法语法，不按前缀匹配就会漏。
// 长选项 `--config` 则必须带 `=`，否则会被当成独立参数。
func ForbiddenGitOption(argv []string) string {
	for _, arg := range argv {
		for _, option := range GitForbiddenOptions {
			if arg == option || strings.HasPrefix(arg, option+"=") {
				return arg
			}
			if option == "-c" && len(option) < len(arg) && strings.HasPrefix(arg, option) {
				return arg
			}
		}
	}
	return ""
}

// BuildGitConfigArgs 把配置项展开成 `-c key=value` 参数。
//
// 供命令构造使用。**值一律不许为空时省略**：
// `-c key=` 与不传 `-c key` 语义不同，前者是「覆盖为空」。
func BuildGitConfigArgs(entries [][2]string) []string {
	out := make([]string, 0, len(entries)*2)
	for _, entry := range entries {
		out = append(out, "-c", entry[0]+"="+entry[1])
	}
	return out
}

// DescribeGitPolicy 返回策略的一行描述。
func DescribeGitPolicy(networkAllowed bool) string {
	if networkAllowed {
		return "git network: allowed for " + strings.Join(GitNetworkProtocols, ", ")
	}
	return "git network: disabled (all protocols denied)"
}
