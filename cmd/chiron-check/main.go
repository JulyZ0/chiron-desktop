// chiron-check 是仓库的轻量质量门禁集合。
//
// 取代原先的 scripts/*.py：CI 与本地只需要 Go 工具链，不再依赖 Python。
// 用法：
//
//	go run ./cmd/chiron-check gofmt
//	go run ./cmd/chiron-check encoding
//	go run ./cmd/chiron-check doclinks
//	go run ./cmd/chiron-check pyrefs
package main

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "用法：chiron-check <gofmt|encoding|doclinks|pyrefs>")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "gofmt":
		err = checkGofmt()
	case "encoding":
		err = checkEncoding()
	case "doclinks":
		err = checkDocLinks()
	case "pyrefs":
		err = checkPythonRefs()
	case "hardcoded":
		// 棘轮门禁：硬编码 URL / 绝对路径只许减少，不许增长。
		err = checkHardcoded()
	case "version":
		// 供 Taskfile 注入 -X：打印可读版本号（tag 优先，退化为提交号，
		// 脏工作区带 -dirty）。跨平台一致，不依赖 shell 的 git 可用性。
		fmt.Println(buildVersion())
		return
	default:
		fmt.Fprintf(os.Stderr, "未知检查：%s\n", os.Args[1])
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "失败："+err.Error())
		os.Exit(1)
	}
}

// buildVersion 用 git describe 推导构建版本号。
//
// 优先级：`CHIRON_VERSION` 环境变量 → 最近的 tag（含提交数与短哈希）→ 短哈希 → dev。
//
// `CHIRON_VERSION` 排第一是为了发布流水线：release 构建会先把 tag 版本写进
// `frontend-vue/package.json`（见 scripts/set-package-version.mjs），工作区因此
// 不再干净，`git describe` 会追加 `-dirty`。用环境变量把版本固定住，
// 二进制的版本号才不会变成 `vX.Y.Z-dirty`（那会让更新器比不出新旧）。
//
// `--dirty` 让工作区有未提交改动时带上 -dirty 后缀：CI 据此拒绝发布，
// 避免"已发布的版本"对应某个未知中间状态。
func buildVersion() string {
	if version := strings.TrimSpace(os.Getenv("CHIRON_VERSION")); version != "" {
		return version
	}
	if out, err := exec.Command("git", "describe", "--tags", "--always", "--dirty").Output(); err == nil {
		if tag := strings.TrimSpace(string(out)); tag != "" {
			return tag
		}
	}
	if out, err := exec.Command("git", "rev-parse", "--short=12", "HEAD").Output(); err == nil {
		if revision := strings.TrimSpace(string(out)); revision != "" {
			return "0.0.0-" + revision
		}
	}
	return "dev"
}

// trackedFiles 返回 git 跟踪的文件（相对仓库根，斜杠分隔）。
func trackedFiles() ([]string, error) {
	cmd := exec.Command("git", "ls-files", "-z")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files：%w", err)
	}
	parts := strings.Split(string(out), "\x00")
	files := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		path := filepath.ToSlash(part)
		// 已删除但尚未暂存的路径仍会出现在 index 里，跳过即可。
		if _, err := os.Stat(path); err != nil {
			continue
		}
		files = append(files, path)
	}
	return files, nil
}

// checkGofmt 检查 Go 源码格式。
//
// 读取工作区内容并先把 CRLF 归一化为 LF：Windows 检出（core.autocrlf）不应
// 被误报为格式错误——这正是不再使用 `gofmt -l` 全量扫描的原因。
func checkGofmt() error {
	files, err := trackedFiles()
	if err != nil {
		return err
	}
	var bad []string
	for _, path := range files {
		if !strings.HasSuffix(path, ".go") {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		src := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		formatted, err := format.Source(src)
		if err != nil {
			bad = append(bad, path+"（解析失败："+err.Error()+"）")
			continue
		}
		if !bytes.Equal(formatted, src) {
			bad = append(bad, path)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("以下 Go 文件未格式化，运行 gofmt -w：\n  %s", strings.Join(bad, "\n  "))
	}
	fmt.Println("gofmt：通过")
	return nil
}

// textExtensions 是需要做 UTF-8/行尾检查的文本文件类型。
var textExtensions = map[string]bool{
	".go": true, ".md": true, ".yml": true, ".yaml": true, ".json": true,
	".ts": true, ".js": true, ".vue": true, ".css": true, ".html": true,
	".ps1": true, ".sh": true, ".toml": true, ".sql": true, ".nsi": true,
	".txt": true, ".mod": true,
}

// skippedPrefixes 是第三方/生成物，不参与仓库文本规范检查。
var skippedPrefixes = []string{
	"bundled/", "frontend-vue/node_modules/", "docs/.vitepress/dist/",
	"cmd/chiron-desktop/bin/", "frontend-vue/dist/",
}

func skipped(path string) bool {
	for _, prefix := range skippedPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// utf8BOM 是 UTF-8 字节序标记。
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// bomNeeded 表示该扩展名的文件读取中文时必须带 BOM：
// Windows PowerShell 5.1 按系统 ANSI 代码页解释无 BOM 脚本（CI 用的是
// `powershell -File`，即 5.1），makensis 无 BOM 时同样按 ANSI 读源码。
func bomNeeded(ext string) bool {
	return ext == ".ps1" || ext == ".nsi"
}

func hasNonASCII(raw []byte) bool {
	for _, b := range raw {
		if b > 0x7F {
			return true
		}
	}
	return false
}

// bomVerdict 判定 BOM 是否符合仓库规则，返回问题描述（空串即合规）与去掉 BOM 后的正文。
//
// 规则（docs/contributing.md）：`.ps1` / `.nsi` 需要 BOM，其它类型不允许。
// 含非 ASCII 却无 BOM 的脚本必须报错——否则本地 pwsh 7 能跑、CI 的 5.1 直接解析失败，
// 表现为一堆看不懂的乱码 token 错误。
func bomVerdict(path string, raw []byte) (string, []byte) {
	ext := strings.ToLower(filepath.Ext(path))
	body := raw
	hasBOM := bytes.HasPrefix(raw, utf8BOM)
	if hasBOM {
		body = raw[len(utf8BOM):]
	}
	switch {
	case hasBOM && !bomNeeded(ext):
		return path + "：含 UTF-8 BOM（只有 .ps1 / .nsi 允许）", body
	case !hasBOM && bomNeeded(ext) && hasNonASCII(raw):
		return path + "：含非 ASCII 字符但缺少 UTF-8 BOM——" +
			"Windows PowerShell 5.1 与 makensis 会按 ANSI 解码，导致乱码乃至解析失败", body
	}
	return "", body
}

// checkEncoding 要求受跟踪文本是 UTF-8、无 NUL，且 .ps1/.nsi 的 BOM 符合规则。
func checkEncoding() error {
	files, err := trackedFiles()
	if err != nil {
		return err
	}
	var problems []string
	for _, path := range files {
		if skipped(path) || !textExtensions[strings.ToLower(filepath.Ext(path))] {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		problem, body := bomVerdict(path, raw)
		if problem != "" {
			problems = append(problems, problem)
		}
		if bytes.IndexByte(body, 0) >= 0 {
			problems = append(problems, path+"：含 NUL 字节")
			continue
		}
		if !utf8.Valid(body) {
			problems = append(problems, path+"：不是合法 UTF-8")
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("文本编码问题：\n  %s", strings.Join(problems, "\n  "))
	}
	fmt.Println("encoding：通过")
	return nil
}

// markdownLink 匹配 ](target)，排除图片语法之外的普通链接。
var markdownLink = regexp.MustCompile(`\[[^\]]*\]\(([^)\s]+)\)`)

// checkDocLinks 检查 docs 下 Markdown 的相对文件链接是否有效。
func checkDocLinks() error {
	files, err := trackedFiles()
	if err != nil {
		return err
	}
	var missing []string
	for _, path := range files {
		if !strings.HasPrefix(path, "docs/") || !strings.HasSuffix(path, ".md") || skipped(path) {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, match := range markdownLink.FindAllStringSubmatch(string(raw), -1) {
			target := match[1]
			if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") ||
				strings.HasPrefix(target, "mailto:") || strings.HasPrefix(target, "#") ||
				strings.HasPrefix(target, "data:") {
				continue
			}
			target = strings.SplitN(target, "#", 2)[0]
			if target == "" {
				continue
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(path), filepath.FromSlash(target)))
			if _, err := os.Stat(resolved); err != nil {
				missing = append(missing, path+" -> "+target)
			}
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("失效的文档链接：\n  %s", strings.Join(missing, "\n  "))
	}
	fmt.Println("doclinks：通过")
	return nil
}

// removedPythonMarkers 是不得再出现的 Python 运行时路径。
var removedPythonMarkers = []string{
	"python-engine", "python-runtime", "desktop-local", "assets/uv",
}

// checkPythonRefs 阻止已经删除的 Python 运行时路径回流到可执行配置。
//
// 文档与历史注释允许提及这些名字（解释迁移原因），但 CI、Docker、打包、
// 前端脚本与构建入口不得再引用它们。pageindex-service 是**可选外部服务**，
// 允许继续在仓库与文档中出现。
func checkPythonRefs() error {
	files, err := trackedFiles()
	if err != nil {
		return err
	}
	var hits []string
	for _, path := range files {
		if !pythonRefRelevant(path) {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(raw)
		for _, marker := range removedPythonMarkers {
			if strings.Contains(text, marker) {
				hits = append(hits, path+"：包含 "+marker)
			}
		}
	}
	if len(hits) > 0 {
		return fmt.Errorf("仍有已删除的 Python 运行时引用：\\n  %s", strings.Join(hits, "\\n  "))
	}
	fmt.Println("pyrefs：通过")
	return nil
}

// pythonRefRelevant 限定检查范围：可执行配置，而不是文档/注释。
func pythonRefRelevant(path string) bool {
	if strings.HasPrefix(path, ".github/workflows/") {
		return true
	}
	if strings.HasPrefix(path, "config/") || strings.HasPrefix(path, "deploy/") {
		return true
	}
	if strings.HasPrefix(path, "cmd/chiron-desktop/scripts/") {
		// 打包脚本必须显式列出这些目录名来排除它们，契约由 Go 测试覆盖。
		return !strings.HasSuffix(path, "package-windows.ps1")
	}
	switch path {
	case "Taskfile.yml", "Makefile", "frontend-vue/package.json",
		"docker-compose.integration.yml", ".gitleaks.toml":
		return true
	}
	return false
}
