// Package tools 是 python-engine/app/tools 的 Go 对等实现。
//
// tools 是 SCC-5 的成员（与 agent/subagent 互相引用），但内部有大量
// 文件不依赖其他 SCC 包。按「先做零 SCC 交叉依赖的文件」的原则推进。
package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// 隔离策略的环境变量名。对应 isolation_policy.py:10-12。
const (
	// NetworkEnvKey 携带网络策略。
	NetworkEnvKey = "isolation_network_policy"
	// CredentialEnvKey 携带凭据策略。
	CredentialEnvKey = "isolation_credential_policy"
	// GitNetworkEnvKey 携带 git 网络策略。
	GitNetworkEnvKey = "isolation_git_network_policy"
)

// NetworkPolicy 的取值。对应 NetworkPolicy。
const (
	NetworkDefault = "default"
	NetworkOffline = "offline"
)

// SandboxRootEnv 是覆盖沙箱根目录的环境变量。对应 sandbox.py:16。
const SandboxRootEnv = "SANDBOX_ROOT"

// proxyEnvKeys 是沙箱环境里必须剔除的代理变量。
//
// 对应 _PROXY_ENV_KEYS。不剔除的话，子进程会走宿主机的代理，
// 等于绕过了网络策略。
var proxyEnvKeys = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY",
	"http_proxy", "https_proxy", "all_proxy",
	"NO_PROXY", "no_proxy",
}

// envAllowlist 是沙箱环境里保留的变量。
//
// 对应 sandboxed_env 里的 allow 集合。**白名单而不是黑名单**：
// 黑名单永远会漏掉新出现的注入点（比如某个库开始读新的环境变量）。
var envAllowlist = []string{
	"PATH", "SYSTEMROOT", "WINDIR", "COMSPEC",
	"TEMP", "TMP", "HOME", "USERPROFILE",
}

// envAllowlistSet 是 envAllowlist 的预计算集合，避免每次构造沙箱环境都重建 map。
var envAllowlistSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(envAllowlist))
	for _, key := range envAllowlist {
		m[key] = struct{}{}
	}
	return m
}()

// pythonInjectionKeys 是必须剔除的 Python 环境注入点。
//
// 对应 sandboxed_env 里的三次 pop。PYTHONPATH 能让子进程加载任意目录的模块，
// 那等于绕过了整个沙箱。
var pythonInjectionKeys = []string{"PYTHONPATH", "PYTHONHOME", "PYTHONSTARTUP"}

// SandboxRoot 返回沙箱根目录。
//
// 对应 sandbox_root。SANDBOX_ROOT 环境变量优先；否则取「当前目录的上两级
// 加 chiron-sandbox」——这个默认值是源实现的约定，仓库布局变化时需要一起改。
func SandboxRoot() string {
	if env := strings.TrimSpace(os.Getenv(SandboxRootEnv)); env != "" {
		if abs, err := filepath.Abs(env); err == nil {
			return filepath.Clean(abs)
		}
		return filepath.Clean(env)
	}

	cwd, err := os.Getwd()
	if err != nil {
		return "chiron-sandbox"
	}
	return filepath.Join(filepath.Dir(filepath.Dir(cwd)), "chiron-sandbox")
}

// SandboxDir 返回某租户某用户的沙箱目录。
//
// 对应 get_sandbox_dir。租户/用户为空时用占位名：
// 没有目录比无法执行更糟，先用一个共享目录让流程走通，再由上层决定是否拒绝。
func SandboxDir(root, tenant, user string) string {
	if tenant == "" {
		tenant = "default"
	}
	if user == "" {
		user = "anonymous"
	}
	return filepath.Join(root, sanitizeSegment(tenant), sanitizeSegment(user))
}

// sanitizeSegment 把租户/用户名里的路径分隔符换掉。
//
// 不处理的话，一个叫 `../..` 的租户名会让沙箱目录跑到根上去。
func sanitizeSegment(value string) string {
	replacer := strings.NewReplacer("/", "_", "\\", "_", "..", "_", ":", "_")
	out := replacer.Replace(value)
	if out == "" || out == "_" {
		return "unnamed"
	}
	return out
}

// SafeJoin 把相对路径解析到 base 之下，越界时报错。
//
// 对应 safe_join。三类输入分别处理：
//  1. Windows 盘符绝对路径（`C:\...`）与 UNC（`\\server\...`）→ 先 resolve 再校验
//  2. 普通相对路径 → 拼到 base 上再 resolve（处理 `..`）
//  3. 越界 → 报错
//
// resolve 必须在校验**之前**：`base/a/../../etc` 在字面上以 base 开头，
// 但 resolve 之后已经跑到外面去了。
func SafeJoin(base, rel string) (string, error) {
	absoluteBase, err := filepath.Abs(base)
	if err != nil {
		return "", fmt.Errorf("tools: 解析沙箱基准目录: %w", err)
	}
	absoluteBase = filepath.Clean(absoluteBase)

	raw := strings.ReplaceAll(rel, "\\", "/")

	// 盘符绝对路径与 UNC 都当作绝对路径处理
	isAbsolute := false
	if len(raw) >= 2 && raw[1] == ':' {
		isAbsolute = true
	}
	if strings.HasPrefix(raw, "//") {
		isAbsolute = true
	}

	var target string
	if isAbsolute {
		resolved, resolveErr := filepath.Abs(filepath.FromSlash(raw))
		if resolveErr != nil {
			return "", fmt.Errorf("tools: 路径逃逸: %s", rel)
		}
		target = filepath.Clean(resolved)
	} else {
		resolved, resolveErr := filepath.Abs(filepath.Join(absoluteBase, filepath.FromSlash(raw)))
		if resolveErr != nil {
			return "", fmt.Errorf("tools: 路径逃逸: %s", rel)
		}
		target = filepath.Clean(resolved)
	}

	if err := RaiseIfOutside(absoluteBase, target, rel); err != nil {
		return "", err
	}
	return target, nil
}

// RaiseIfOutside 校验 target 是否在 base 之内，越界返回错误。
//
// 对应 raise_if_outside。**用 Rel 而不是字符串前缀**：
// `HasPrefix("/sandbox-evil", "/sandbox")` 是 true，但那是另一个目录。
// 这个区别正是路径逃逸漏网的经典方式。
func RaiseIfOutside(base, target, shown string) error {
	normalizedBase := normalizePath(base)
	normalizedTarget := normalizePath(target)

	if normalizedBase == normalizedTarget {
		return nil
	}

	rel, err := filepath.Rel(normalizedBase, normalizedTarget)
	if err != nil {
		return fmt.Errorf("tools: 路径逃逸: %s", shown)
	}
	// Rel 给出 `..` 开头说明 target 在 base 之外
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("tools: 路径逃逸: %s", shown)
	}
	return nil
}

// normalizePath 在 Windows 上小写化，与 os.path.normcase 等价。
//
// 必须做：Windows 上 `C:\Foo` 与 `c:\foo` 是同一目录，
// 不归一化会让大小写不同的路径绕过越界检查。
func normalizePath(path string) string {
	cleaned := filepath.Clean(path)
	if runtime.GOOS == "windows" {
		return strings.ToLower(cleaned)
	}
	return cleaned
}

// EnvOptions 是构造沙箱环境的参数。
type EnvOptions struct {
	// BaseEnv 是源环境，通常传 os.Environ 的结果。
	BaseEnv map[string]string
	// Workspace 会覆盖 HOME 与 USERPROFILE。
	Workspace string
	// TmpDir 会覆盖 TEMP 与 TMP。
	TmpDir string
	// NetworkPolicy 是网络策略，空串时用 default。
	NetworkPolicy string
}

// SandboxedEnv 构造沙箱子进程的环境。
//
// 对应 sandboxed_env。四步：
//  1. 只保留白名单里的变量
//  2. 剔除 Python 注入点（PYTHONPATH / PYTHONHOME / PYTHONSTARTUP）
//  3. 剔除全部代理变量
//  4. 用沙箱路径覆盖 HOME / USERPROFILE / TEMP / TMP，并写入网络策略
//
// 第 2 步与第 3 步是安全边界：前者能加载任意模块绕过沙箱，
// 后者能让子进程直连外网绕过网络策略。
func SandboxedEnv(opts EnvOptions) map[string]string {
	env := make(map[string]string, len(envAllowlist)+4)
	for key, value := range opts.BaseEnv {
		if _, ok := envAllowlistSet[key]; ok {
			env[key] = value
		}
	}

	for _, key := range pythonInjectionKeys {
		delete(env, key)
	}
	for _, key := range proxyEnvKeys {
		delete(env, key)
	}

	workspace := opts.Workspace
	if workspace == "" {
		workspace = SandboxRoot()
	}
	tmpDir := opts.TmpDir
	if tmpDir == "" {
		tmpDir = filepath.Join(workspace, ".tmp")
	}

	env["HOME"] = workspace
	env["USERPROFILE"] = workspace
	env["TEMP"] = tmpDir
	env["TMP"] = tmpDir
	// 让子进程里的 tools 跳过注册表初始化：沙箱里不该有任何全局副作用。
	env["CHIRON_TOOLS_SKIP_REGISTRY"] = "1"

	policy := opts.NetworkPolicy
	if policy == "" {
		policy = NetworkDefault
	}
	env[NetworkEnvKey] = policy

	return env
}

// ResolveNetworkPolicy 决定沙箱的网络策略。
//
// 对应 _egress_env_overrides 的 fail-closed 逻辑：
// 策略读不到时退到 **offline** 而不是 default。
//
// 这个方向不能反。读不到策略说明某个环节坏了，此时放行网络等于
// 在最需要限制的时候取消了限制。
func ResolveNetworkPolicy(policyKnown bool, current string) string {
	if !policyKnown {
		return NetworkOffline
	}
	if current == "" {
		return NetworkDefault
	}
	return current
}

// IsOffline 判断策略是否为离线。
func IsOffline(policy string) bool { return policy == NetworkOffline }

// ErrPathEscape 是路径逃逸错误的哨兵值，便于调用方用 errors.Is 判断。
var ErrPathEscape = errors.New("tools: path escapes sandbox")

// WrapEscape 把普通错误转成可识别的逃逸错误。
func WrapEscape(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %v", ErrPathEscape, err)
}
