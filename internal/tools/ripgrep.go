package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
)

// ripgrep 适配层：把 grep_files 的「扫描」一段外包给 rg，失败时由调用方
// 回退到内置 WalkDir 扫描。**排序、分页、失败形状仍由 corepaths.go 负责**，
// 这里只产出 []GrepHit 与 mtimes。
//
// 发现顺序（与设计一致）：
//
//  1. CHIRON_RIPGREP 指定的路径（显式关闭：off/0/false/none）
//  2. 可执行文件同目录的 resources/bin/rg.exe（桌面安装包内置）
//  3. PATH 里的 rg
//
// 为什么加 --hidden、又排除 .git/node_modules 等目录：内置扫描原本就会看
// 隐藏文件、跳过这些目录；直接交给 rg 默认值会改变 grep_files 的语义。
// 额外收益是 rg 会尊重 .gitignore，噪音比内置扫描更少。
const (
	// RipgrepEnvKey 是显式指定 / 关闭 rg 的环境变量。
	RipgrepEnvKey = "CHIRON_RIPGREP"
	// RipgrepTimeout 是单次 rg 扫描的上限；超时后回退内置扫描。
	RipgrepTimeout = 8 * time.Second
	// ripgrepMaxFileSize 与内置扫描的 2 MiB 上限对齐。
	ripgrepMaxFileSize = "2M"
)

// grepSkipDirs 与 shouldSkipDir 共用一份名单，避免两条扫描路径语义漂移。
var grepSkipDirs = []string{
	".git", "node_modules", "__pycache__", ".venv", "venv",
	".mypy_cache", ".pytest_cache", "dist", "build",
}

// ripgrepRunner 是可注入的执行函数（测试用）。参数与 runRipgrep 一致。
type ripgrepRunner func(ctx context.Context, exe, query, base, root, glob string, maxHits int) ([]GrepHit, map[string]float64, error)

// findRipgrep 按优先级探测 rg。返回空串表示不可用。
func findRipgrep() string {
	configured := strings.TrimSpace(os.Getenv(RipgrepEnvKey))
	switch strings.ToLower(configured) {
	case "off", "0", "false", "none":
		return ""
	case "":
		// 继续自动探测。
	default:
		if isRegularFile(configured) {
			return configured
		}
		// 显式配置了却找不到：不再回落到 PATH，避免"以为指了 A 实际用了 B"。
		return ""
	}

	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, rel := range []string{
			filepath.Join("resources", "bin", ripgrepExecutableName()),
			filepath.Join("bin", ripgrepExecutableName()),
		} {
			candidate := filepath.Join(dir, rel)
			if isRegularFile(candidate) {
				return candidate
			}
		}
	}
	if path, err := exec.LookPath("rg"); err == nil {
		return path
	}
	return ""
}

func ripgrepExecutableName() string {
	if runtime.GOOS == "windows" {
		return "rg.exe"
	}
	return "rg"
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// runRipgrep 启动 rg 并解析 --json 流。
func runRipgrep(ctx context.Context, exe, query, base, root, glob string, maxHits int) ([]GrepHit, map[string]float64, error) {
	args := []string{
		"--json",
		"--no-config",
		"--hidden",
		"--max-filesize", ripgrepMaxFileSize,
		"--color", "never",
	}
	for _, dir := range grepSkipDirs {
		args = append(args, "--glob", "!"+dir+"/**")
	}
	if trimmed := strings.TrimSpace(glob); trimmed != "" {
		args = append(args, "--glob", trimmed)
	}
	// `--` 之后一律当位置参数：pattern 以 `-` 开头也不会被当成选项。
	args = append(args, "--", query, ".")

	cmd := execwin.Hide(exec.CommandContext(ctx, exe, args...))
	cmd.Dir = base
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}

	hits, mtimes, truncated, parseErr := parseRipgrepStream(stdout, base, root, maxHits)
	if truncated || parseErr != nil {
		// 已达收集上限或输出不可解析：不再浪费进程时间。
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()

	if parseErr != nil {
		return nil, nil, parseErr
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		// rg 用退出码 1 表示"没有匹配"，不是失败。
		if errors.As(waitErr, &exitErr) && exitErr.ExitCode() == 1 {
			return hits, mtimes, nil
		}
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = waitErr.Error()
		}
		return nil, nil, errors.New("ripgrep: " + message)
	}
	return hits, mtimes, nil
}

// ripgrepEvent 是 rg --json 的一行。只关心 match 事件。
type ripgrepEvent struct {
	Type string `json:"type"`
	Data struct {
		Path       ripgrepField `json:"path"`
		Lines      ripgrepField `json:"lines"`
		LineNumber int          `json:"line_number"`
	} `json:"data"`
}

// ripgrepField 兼容 text / bytes 两种编码（非 UTF-8 路径走 bytes）。
type ripgrepField struct {
	Text  string `json:"text"`
	Bytes string `json:"bytes"`
}

func (f ripgrepField) value() string {
	if f.Text != "" {
		return f.Text
	}
	if f.Bytes == "" {
		return ""
	}
	decoded, err := base64.StdEncoding.DecodeString(f.Bytes)
	if err != nil {
		return ""
	}
	return string(decoded)
}

// parseRipgrepStream 解析 rg --json 输出。
//
// 返回 truncated=true 表示达到 maxHits；调用方负责结束进程。
func parseRipgrepStream(r io.Reader, base, root string, maxHits int) ([]GrepHit, map[string]float64, bool, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	hits := make([]GrepHit, 0, 128)
	mtimes := map[string]float64{}
	truncated := false

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var event ripgrepEvent
		if err := json.Unmarshal(line, &event); err != nil {
			return nil, nil, truncated, err
		}
		if event.Type != "match" {
			continue
		}

		rel := strings.TrimPrefix(filepath.ToSlash(event.Data.Path.value()), "./")
		if rel == "" {
			continue
		}
		display := grepDisplayPath(root, rel)
		hits = append(hits, GrepHit{
			Path: display,
			Line: event.Data.LineNumber,
			Text: strings.TrimRight(event.Data.Lines.value(), "\r\n"),
		})
		if _, seen := mtimes[display]; !seen {
			if info, err := os.Stat(filepath.Join(base, filepath.FromSlash(rel))); err == nil {
				mtimes[display] = float64(info.ModTime().UnixNano()) / 1e9
			} else {
				mtimes[display] = 0
			}
		}
		if len(hits) >= maxHits {
			truncated = true
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, truncated, err
	}
	return hits, mtimes, truncated, nil
}

// grepDisplayPath 与内置扫描保持同一套展示路径规则。
func grepDisplayPath(root, rel string) string {
	slashRel := filepath.ToSlash(strings.TrimPrefix(rel, "./"))
	if strings.TrimSpace(root) == "" || root == "." {
		return slashRel
	}
	return filepath.ToSlash(filepath.Join(root, slashRel))
}

// ripgrep 执行一次扫描；exe 为空时返回错误，由调用方回退。
func (e *Executor) ripgrep(query, base, root, glob string, maxHits int) ([]GrepHit, map[string]float64, error) {
	if strings.TrimSpace(e.ripgrepExe) == "" {
		return nil, nil, errors.New("ripgrep unavailable")
	}
	runner := e.ripgrepRun
	if runner == nil {
		runner = runRipgrep
	}
	ctx, cancel := context.WithTimeout(context.Background(), RipgrepTimeout)
	defer cancel()
	return runner(ctx, e.ripgrepExe, query, base, root, glob, maxHits)
}
