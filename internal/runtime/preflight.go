package runtime

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

// 执行前预检（R2）：缺任何一项就**不执行**，而不是让命令在半个环境里跑。
//
// 为什么必须 fail-closed：agent 的循环是"执行→读错误→修正"。如果环境是残缺的，
// 它会把"没有 python"读成"命令写错了"，然后反复改命令——比直接报错浪费得多。

// PreflightOptions 是预检参数。
type PreflightOptions struct {
	// Overlay 是待注入的 overlay（会再校验一次路径）。
	Overlay Overlay
	// RuntimesRoot、EnvsRoot 是受信根。
	RuntimesRoot string
	EnvsRoot     string
	// Expected 是锁文件要求的绑定；非空时校验"实际注入的版本与它一致"。
	Expected []RuntimeRef
	// Actual 是实际注入的 runtime 列表（用于与 Expected 对照）。
	Actual []RuntimeLocation
	// WorkspaceRoot 是工作区根：**纯写入类**变量（缓存目录）允许指向它。
	//
	// 这个字段存在的理由：R1 的意图是"不能执行任意位置的可执行文件/模块"，
	// 而 R3 要求把包管理器的缓存重定向到工作区。两者不是同一条边界——
	// 把缓存也算作"越界"会让 R3 永远无法满足。
	WorkspaceRoot string
}

// writeOnlyVars 是**只影响写入位置**的变量（不参与代码/模块加载）。
//
// 它们可以指向工作区；一旦越出工作区就必须拒绝（否则等于允许写任意位置）。
var writeOnlyVars = map[string]bool{
	"PIP_CACHE_DIR":         true,
	"NPM_CONFIG_CACHE":      true,
	"UV_CACHE_DIR":          true,
	"NPM_CONFIG_PREFIX":     true,
	"UV_PYTHON_INSTALL_DIR": true,
}

// PreflightResult 是预检结果摘要（成功时用于回灌 R6）。
type PreflightResult struct {
	// Kinds 是按 PATH 顺序注入的 kind。
	Kinds []Kind
	// Shadowed 是同名冲突。
	Shadowed []ShadowEntry
}

// Preflight 检查 overlay 是否可安全注入。
//
// 检查项（每条对应规划里的一条不变量）：
//
//	R1 每个 PATH 目录与变量里的路径都在受信根内，且存在
//	R2 锁文件要求的 kind 都有对应运行时，且版本一致（不一致就拒绝，不自动换）
func Preflight(opt PreflightOptions) (PreflightResult, error) {
	result := PreflightResult{Shadowed: opt.Overlay.Shadowed}

	trusted := func(path string) bool {
		return IsWithin(opt.RuntimesRoot, path) || IsWithin(opt.EnvsRoot, path)
	}
	for _, dir := range opt.Overlay.PathDirs {
		if strings.TrimSpace(dir) == "" {
			return result, fmt.Errorf("overlay 含空 PATH 目录")
		}
		if !trusted(dir) {
			return result, fmt.Errorf("overlay PATH 目录不在受信根内：%s", dir)
		}
		if !dirExists(dir) {
			return result, fmt.Errorf("overlay PATH 目录不存在：%s", dir)
		}
	}
	for key, value := range opt.Overlay.Env {
		if !looksLikePath(value) {
			continue
		}
		if writeOnlyVars[key] {
			// 缓存/前缀目录：允许工作区（R3 的目标），但必须在工作区或受信根内。
			if !trusted(value) && !IsWithin(opt.WorkspaceRoot, value) {
				return result, fmt.Errorf("overlay 写入类变量 %s 指向了工作区之外：%s", key, value)
			}
			continue
		}
		// 其余路径型变量参与执行/加载，只能在受信根内（R1）。
		if !trusted(value) {
			return result, fmt.Errorf("overlay 变量 %s 的值不在受信根内：%s", key, value)
		}
	}

	actual := map[Kind]string{}
	for _, location := range opt.Actual {
		if location.Version == "" {
			return result, fmt.Errorf("注入的 %s 没有版本号", location.Kind)
		}
		actual[location.Kind] = location.Version
		result.Kinds = append(result.Kinds, location.Kind)
	}
	sort.Slice(result.Kinds, func(a, b int) bool {
		return result.Kinds[a] < result.Kinds[b]
	})

	if len(opt.Expected) > 0 {
		var problems []string
		for _, ref := range opt.Expected {
			version, ok := actual[ref.Kind]
			if !ok {
				problems = append(problems,
					fmt.Sprintf("%s 未注入（锁要求 %s）", ref.Kind, ref.Version))
				continue
			}
			if version != ref.Version {
				// **不自动换成锁要求的版本**：那会让"复现"变成"跑在别处"。
				problems = append(problems,
					fmt.Sprintf("%s 版本不符（锁要求 %s，实际 %s）", ref.Kind, ref.Version, version))
			}
		}
		if len(problems) > 0 {
			return result, fmt.Errorf("运行时与锁文件不一致：%s", strings.Join(problems, "；"))
		}
	}
	return result, nil
}

// EnvironmentSummary 是回灌给 agent 的环境摘要（R6）。
//
// 为什么必须回灌：agent 只拿到 stderr 时，"ModuleNotFoundError" 无法区分
// "包没装" / "装到了另一个 venv" / "用了系统 python"。摘要给出解释器绝对路径、
// profile 与各 kind 版本，它才能判断该修什么。
type EnvironmentSummary struct {
	// ProfileKey 是生效的 profile。
	ProfileKey string
	// Runtimes 是注入的 kind → 版本。
	Runtimes map[string]string
	// Interpreter 是主解释器/入口的绝对路径（按 kind 优先 Python→Node→JDK）。
	Interpreter string
	// EnvDir 是生效的派生环境目录（venv）。
	EnvDir string
	// Variables 是注入的关键变量（JAVA_HOME 等）。
	Variables map[string]string
	// Shadowed 是同名冲突（名字 → 被遮蔽的目录）。
	Shadowed map[string]string
}

// BuildSummary 由预检结果与注入对象生成摘要。
func BuildSummary(profileKey string, overlay Overlay, actual []RuntimeLocation, envDir string) EnvironmentSummary {
	summary := EnvironmentSummary{
		ProfileKey: profileKey,
		Runtimes:   map[string]string{},
		Variables:  map[string]string{},
		Shadowed:   map[string]string{},
		EnvDir:     envDir,
	}
	priority := []Kind{KindPython, KindNode, KindJDK, KindUV}
	byKind := map[Kind]RuntimeLocation{}
	for _, location := range actual {
		summary.Runtimes[string(location.Kind)] = location.Version
		byKind[location.Kind] = location
	}
	for _, kind := range priority {
		if location, ok := byKind[kind]; ok && location.Entry != "" {
			summary.Interpreter = location.Entry
			break
		}
	}
	for _, key := range []string{"JAVA_HOME", "VIRTUAL_ENV", "NODE_HOME", "NPM_CONFIG_PREFIX"} {
		if value, ok := overlay.Env[key]; ok {
			summary.Variables[key] = value
		}
	}
	for _, entry := range overlay.Shadowed {
		summary.Shadowed[entry.Name] = entry.Shadowed
	}
	return summary
}

// Dict 转成工具结果可直接合并的形状。
//
// 字段名与现有工具结果风格一致（snake_case）；空值不写，避免"看起来有但其实是空"。
func (s EnvironmentSummary) Dict() map[string]any {
	out := map[string]any{}
	if s.ProfileKey != "" {
		out["runtime_profile"] = s.ProfileKey
	}
	if len(s.Runtimes) > 0 {
		runtimes := make(map[string]any, len(s.Runtimes))
		for kind, version := range s.Runtimes {
			runtimes[kind] = version
		}
		out["runtimes"] = runtimes
	}
	if s.Interpreter != "" {
		out["interpreter"] = s.Interpreter
	}
	if s.EnvDir != "" {
		out["env_dir"] = s.EnvDir
	}
	if len(s.Variables) > 0 {
		variables := make(map[string]any, len(s.Variables))
		for key, value := range s.Variables {
			variables[key] = value
		}
		out["runtime_env"] = variables
	}
	if len(s.Shadowed) > 0 {
		// 只在真有冲突时出现：常态下不塞噪声。
		shadowed := make(map[string]any, len(s.Shadowed))
		for name, dir := range s.Shadowed {
			shadowed[name] = dir
		}
		out["runtime_shadowed"] = shadowed
	}
	return out
}

// osReadDirNames 读目录内的文件名（供 overlay 的冲突检测用）。
func osReadDirNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		names = append(names, entry.Name())
	}
	return names, nil
}
