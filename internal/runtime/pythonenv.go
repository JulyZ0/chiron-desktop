package runtime

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Python 多环境（P8-5，见 docs/plans.md §5.7）。
//
// 两条路径都必须存在：
//
//	uv 优先   —— 快、能锁定、能自己取 CPython
//	python 回落 —— 内网/受限环境里 uv 可能拿不到，但 python 本体已经在 runtime 里
//
// 为什么"跑命令"要可注入：测试不该依赖机器上有没有 uv 或 python。
// 把 Run 抽象出来后，测试可以断言**参数**（这才是我们真正决定的），
// 而不需要真的创建 venv。

// RunFunc 执行一个子进程。
type RunFunc func(ctx context.Context, dir string, env map[string]string, name string, args ...string) (stdout, stderr string, err error)

// UvOptions 是 Python 环境管理的输入。
type UvOptions struct {
	// Layout 决定 env 目录位置。
	Layout Layout
	// Workspace 是工作区标识（env 目录的一段）。
	Workspace string
	// ProfileKey 是 profile 键（env 目录的最后一段）。
	ProfileKey string
	// PythonEntry 是 runtime 里的 python.exe（venv 的解释器来源）。
	PythonEntry string
	// UvPath 显式指定 uv.exe；空则自动查找。
	UvPath string
	// BundledUvDir 是随包 uv 目录（`<resources>/uv/<platform>`）。
	BundledUvDir string
	// Run 覆盖子进程执行（测试用）。
	Run RunFunc
	// Timeout 是单条命令超时（默认 5 分钟）。
	Timeout time.Duration
	// Logf 是可选日志。
	Logf func(format string, args ...any)
}

// VenvResult 是一次环境的创建结果。
type VenvResult struct {
	// Dir 是 venv 目录。
	Dir string
	// PythonPath 是 venv 里的解释器。
	PythonPath string
	// Created 表示本次真的创建了（false = 复用已存在）。
	Created bool
	// UsedUv 表示用了 uv 而不是 `python -m venv`。
	UsedUv bool
}

// VenvDir 返回某个 profile 的 venv 目录。
//
// 路径形状：`<prefix>/envs/python/<workspace>/<key>/venv`
func VenvDir(layout Layout, workspace, profileKey string) string {
	return filepath.Join(layout.EnvDir(KindPython, workspace, profileKey), "venv")
}

// ResolveUv 查找 uv.exe，返回路径与是否找到。
//
// 顺序：显式指定 → 随包 → 已下载（runtimes 里）。
// 找不到不是错误：调用方回落到 `python -m venv`。
func ResolveUv(opt UvOptions) (string, bool) {
	if explicit := strings.TrimSpace(opt.UvPath); explicit != "" {
		if fileExists(explicit) {
			return explicit, true
		}
	}
	if bundled := strings.TrimSpace(opt.BundledUvDir); bundled != "" {
		candidate := filepath.Join(bundled, uvExecutableName())
		if fileExists(candidate) {
			return candidate, true
		}
	}
	// 已下载的 uv：`runtimes/uv/<version>/...`
	uvKindDir := filepath.Join(opt.Layout.Root(), string(KindUV))
	entries, err := os.ReadDir(uvKindDir)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		versionDir := filepath.Join(uvKindDir, entry.Name())
		// 允许两种布局：目录直接含 uv.exe，或含一层解包目录
		if candidate := filepath.Join(versionDir, uvExecutableName()); fileExists(candidate) {
			return candidate, true
		}
		nested, readErr := os.ReadDir(versionDir)
		if readErr != nil {
			continue
		}
		for _, child := range nested {
			if !child.IsDir() {
				continue
			}
			if candidate := filepath.Join(versionDir, child.Name(), uvExecutableName()); fileExists(candidate) {
				return candidate, true
			}
		}
	}
	return "", false
}

// EnsureVenv 保证某个 profile 的 venv 存在。
//
// 已存在（`pyvenv.cfg` 可读）时直接复用——venv 是"能力"，重建会丢掉已装依赖。
func EnsureVenv(ctx context.Context, opt UvOptions) (VenvResult, error) {
	if strings.TrimSpace(opt.PythonEntry) == "" {
		return VenvResult{}, fmt.Errorf("python 解释器为空（不知道用哪个 runtime 建 venv）")
	}
	if !fileExists(opt.PythonEntry) {
		return VenvResult{}, fmt.Errorf("python 解释器不存在：%s", opt.PythonEntry)
	}
	dir := VenvDir(opt.Layout, opt.Workspace, opt.ProfileKey)
	pythonPath := venvPythonPath(dir)
	if fileExists(pythonPath) {
		return VenvResult{Dir: dir, PythonPath: pythonPath}, nil
	}

	run := opt.Run
	if run == nil {
		run = defaultRun(opt.Timeout)
	}
	env := venvBuildEnv(opt.Layout, dir)

	// 目标目录存在但解释器缺失 = 半成品，先清掉（否则 venv 工具会报"目录已存在"）
	if dirExists(dir) {
		if err := os.RemoveAll(dir); err != nil {
			return VenvResult{}, fmt.Errorf("清理残留 venv 失败：%w", err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return VenvResult{}, fmt.Errorf("建 env 目录失败：%w", err)
	}

	usedUv := false
	if uvPath, ok := ResolveUv(opt); ok {
		// uv venv --python <python> <dir>
		_, stderr, err := run(ctx, filepath.Dir(dir), env, uvPath,
			"venv", "--python", opt.PythonEntry, dir)
		if err == nil {
			usedUv = true
		} else {
			// uv 失败不该直接放弃：可能是版本太旧不认识参数。
			// 记日志后回落到 python -m venv，让用户至少能继续。
			uvLogf(opt, "uv venv 失败，回落到 python -m venv：%v（%s）", err, strings.TrimSpace(stderr))
			_ = os.RemoveAll(dir)
			_ = os.MkdirAll(filepath.Dir(dir), 0o755)
		}
	}
	if !usedUv {
		_, stderr, err := run(ctx, filepath.Dir(dir), env, opt.PythonEntry,
			"-m", "venv", dir)
		if err != nil {
			_ = os.RemoveAll(dir)
			return VenvResult{}, fmt.Errorf("创建 venv 失败：%w（%s）", err, strings.TrimSpace(stderr))
		}
	}

	if !fileExists(pythonPath) {
		_ = os.RemoveAll(dir)
		return VenvResult{}, fmt.Errorf("venv 创建后仍找不到解释器：%s", pythonPath)
	}
	return VenvResult{Dir: dir, PythonPath: pythonPath, Created: true, UsedUv: usedUv}, nil
}

// InstallRequirements 把依赖装进某个 venv。
//
// 优先 `uv pip install --python <venv python> -r <file>`；
// 没有 uv 时回落 `python -m pip install -r <file>`。
// **安装目标永远是 venv**：装到 runtime 里会污染所有共享它的 profile（S1）。
func InstallRequirements(ctx context.Context, opt UvOptions, requirementsPath string) error {
	if !fileExists(requirementsPath) {
		return fmt.Errorf("依赖文件不存在：%s", requirementsPath)
	}
	venv, err := EnsureVenv(ctx, opt)
	if err != nil {
		return err
	}
	run := opt.Run
	if run == nil {
		run = defaultRun(opt.Timeout)
	}
	env := venvBuildEnv(opt.Layout, venv.Dir)
	workDir := filepath.Dir(venv.Dir)

	if uvPath, ok := ResolveUv(opt); ok {
		_, stderr, runErr := run(ctx, workDir, env, uvPath,
			"pip", "install", "--python", venv.PythonPath, "-r", requirementsPath)
		if runErr == nil {
			return nil
		}
		uvLogf(opt, "uv pip install 失败，回落到 python -m pip：%v（%s）",
			runErr, strings.TrimSpace(stderr))
	}
	_, stderr, runErr := run(ctx, workDir, env, venv.PythonPath,
		"-m", "pip", "install", "-r", requirementsPath)
	if runErr != nil {
		return fmt.Errorf("安装依赖失败：%w（%s）", runErr, strings.TrimSpace(stderr))
	}
	return nil
}

// EnvLocationFor 返回 venv 对应的注入位置（bin 目录 + VIRTUAL_ENV）。
func EnvLocationFor(venvDir string) EnvLocation {
	return EnvLocation{
		Kind:    KindPython,
		Dir:     venvDir,
		BinDirs: []string{venvBinDir(venvDir)},
		Variables: map[string]string{
			"VIRTUAL_ENV":            "{env}",
			"UV_PROJECT_ENVIRONMENT": "{env}",
		},
	}
}

// venvBuildEnv 是创建 venv 时的环境：**不继承宿主 PYTHONPATH**，
// 并把 uv 的安装目录指到 envs 下（否则 uv 会往 runtime 或用户主目录写）。
func venvBuildEnv(layout Layout, venvDir string) map[string]string {
	env := map[string]string{}
	for _, key := range []string{"SYSTEMROOT", "WINDIR", "COMSPEC", "TEMP", "TMP", "PATH"} {
		if value, ok := os.LookupEnv(key); ok {
			env[key] = value
		}
	}
	env["UV_PYTHON_INSTALL_DIR"] = filepath.Join(layout.Root(), string(KindPython))
	env["UV_CACHE_DIR"] = filepath.Join(filepath.Dir(venvDir), "uv-cache")
	env["VIRTUAL_ENV"] = venvDir
	env["PIP_DISABLE_PIP_VERSION_CHECK"] = "1"
	return env
}

// venvPythonPath 返回 venv 里的解释器路径。
func venvPythonPath(venvDir string) string {
	if isWindows() {
		return filepath.Join(venvDir, "Scripts", "python.exe")
	}
	return filepath.Join(venvDir, "bin", "python")
}

// venvBinDir 返回 venv 的可执行目录。
func venvBinDir(venvDir string) string {
	if isWindows() {
		return filepath.Join(venvDir, "Scripts")
	}
	return filepath.Join(venvDir, "bin")
}

// uvExecutableName 返回 uv 的可执行文件名。
func uvExecutableName() string {
	if isWindows() {
		return "uv.exe"
	}
	return "uv"
}

// isWindows 判断平台。
func isWindows() bool { return os.PathSeparator == '\\' }

// uvLogf 是 opt.Logf 的容错封装。
func uvLogf(opt UvOptions, format string, args ...any) {
	if opt.Logf != nil {
		opt.Logf(format, args...)
	}
}

// defaultRun 用 os/exec 实现 RunFunc。
func defaultRun(timeout time.Duration) RunFunc {
	return func(ctx context.Context, dir string, env map[string]string, name string, args ...string) (string, string, error) {
		if timeout <= 0 {
			timeout = 5 * time.Minute
		}
		runCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		command := exec.CommandContext(runCtx, name, args...)
		if dir != "" {
			command.Dir = dir
		}
		if len(env) > 0 {
			pairs := make([]string, 0, len(env))
			for key, value := range env {
				pairs = append(pairs, key+"="+value)
			}
			command.Env = pairs
		}
		var stdout, stderr strings.Builder
		command.Stdout = &stdout
		command.Stderr = &stderr
		err := command.Run()
		return stdout.String(), stderr.String(), err
	}
}
