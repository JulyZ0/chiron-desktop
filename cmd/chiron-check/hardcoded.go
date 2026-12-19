package main

// 硬编码棘轮门禁。
//
// 目标不是"立刻清零"，而是**只许下降**：外部地址与绝对路径一旦写进业务代码，
// 就会往后漂——本会话已经把 provider 目录与 OAuth 端点搬进数据文件、
// 把仓库身份与回环端口收进 internal/config，但仍有历史存量。
//
// 做法：按文件记录基线计数。任何文件超过基线、或出现基线里没有的新文件，
// 都会让门禁失败。清理一批就把基线调低，不能悄悄加回去。
//
// 豁免原则：只有"定义这些地址的地方"允许有 URL——
// internal/config/* 是唯一事实来源，数据文件（.toml）不在 Go 扫描范围内。

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// hardcodedSelfPath 是检测器自身：它必须写着识别用的模式串，因此跳过自己。
const hardcodedSelfPath = "cmd/chiron-check/hardcoded.go"

// hardcodedBaseline 是当前存量快照（file → 允许的 URL 字面量条数）。
//
// 只允许调低。新增条目需要在这里显式登记，并写明为什么它不能被配置化。
var hardcodedBaseline = map[string]int{
	"internal/config/endpoints/endpoints.go": 11,
	"internal/config/im/im.go":               6,
}

// checkHardcoded 校验硬编码 URL 与绝对路径没有增长。
func checkHardcoded() error {
	root, err := repositoryRoot()
	if err != nil {
		return err
	}

	actual, err := countHardcodedURLs(root)
	if err != nil {
		return err
	}

	// 维护用：CHIRON_HARDCODED_DUMP=1 时打印可粘贴的基线，便于清理后同步基线。
	if os.Getenv("CHIRON_HARDCODED_DUMP") == "1" {
		paths := make([]string, 0, len(actual))
		for path := range actual {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		for _, path := range paths {
			fmt.Printf("\t%q: %d,\n", path, actual[path])
		}
		return nil
	}

	var violations []string
	for path, count := range actual {
		allowed, known := hardcodedBaseline[path]
		if !known {
			violations = append(violations, fmt.Sprintf("%s：新增 %d 处 URL 字面量（基线里没有这个文件）", path, count))
			continue
		}
		if count > allowed {
			violations = append(violations, fmt.Sprintf("%s：%d 处，超过基线 %d（请改用 internal/config 的配置项）", path, count, allowed))
		}
	}

	// 基线里有、实际变少的：提示可以调低基线（不算失败）。
	var improved []string
	for path, allowed := range hardcodedBaseline {
		if actual[path] < allowed {
			improved = append(improved, fmt.Sprintf("%s：%d → %d", path, allowed, actual[path]))
		}
	}

	if absolute := findAbsolutePaths(root); len(absolute) > 0 {
		violations = append(violations, absolute...)
	}

	if len(improved) > 0 {
		sort.Strings(improved)
		fmt.Fprintf(os.Stderr, "提示：以下文件的硬编码已减少，可下调基线：\n  %s\n", strings.Join(improved, "\n  "))
	}

	if len(violations) > 0 {
		sort.Strings(violations)
		return fmt.Errorf("发现硬编码增长：\n  %s", strings.Join(violations, "\n  "))
	}
	return nil
}

// hasBareSchemeLiteral 判断行内是否存在"光杆协议前缀"字面量（`"https://"` / `"http://"`）。
//
// 这类字面量用于前缀判定（strings.HasPrefix）或与变量拼接，本身不含主机，
// 不是可以直接配置化的地址。
func hasBareSchemeLiteral(line string) bool {
	return strings.Contains(line, `"http://"`) || strings.Contains(line, `"https://"`)
}

// countHardcodedURLs 统计每个生产 Go 文件里的 URL 字面量条数。
func countHardcodedURLs(root string) (map[string]int, error) {
	counts := map[string]int{}
	err := walkGoFiles(root, func(relative string, lines []string) {
		if relative == hardcodedSelfPath {
			// 检测器自身含有用于识别的字面量，跳过自身。
			return
		}
		total := 0
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") {
				continue
			}
			if !strings.Contains(line, `"http://`) && !strings.Contains(line, `"https://`) {
				continue
			}
			// 跳过"拼装"地址：含格式化动词说明主机/端口来自配置，
			// 这里只剩协议前缀，不是硬编码端点（例如 http://%s:%d）。
			if strings.Contains(line, "%s") || strings.Contains(line, "%d") || strings.Contains(line, "%v") {
				continue
			}
			// 跳过**光杆协议前缀**：`"https://"` 这种只用于前缀判定或拼接，
			// 不含主机，改成配置项没有意义（真正的地址来自被拼接的变量）。
			if hasBareSchemeLiteral(line) {
				continue
			}
			// 按**行**计数：一行里写多个 URL 与写一个工程含义相同。
			total++
		}
		// 只在真的有时才登记：否则每个文件都会生成 0 条目，
		// 让门禁把"没写 URL 的文件"误报成新增。
		if total > 0 {
			counts[relative] = total
		}
	})
	return counts, err
}

// findAbsolutePaths 找出写死的绝对路径（盘符或常见 home 目录）。
func findAbsolutePaths(root string) []string {
	var violations []string
	_ = walkGoFiles(root, func(relative string, lines []string) {
		if relative == hardcodedSelfPath {
			// 检测器自身含有用于识别的模式串。
			return
		}
		for index, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") {
				continue
			}
			if strings.Contains(line, `":\\`) || strings.Contains(line, `"/Users/`) ||
				strings.Contains(line, `"/home/`) || strings.Contains(line, `"/var/`) {
				violations = append(violations, fmt.Sprintf("%s:%d：写死的绝对路径", relative, index+1))
			}
		}
	})
	return violations
}

// walkGoFiles 遍历 internal/ 与 cmd/ 下的生产 Go 文件（跳过测试与 _probe 之外的同级目录）。
func walkGoFiles(root string, visit func(relative string, lines []string)) error {
	for _, dir := range []string{"internal", "cmd"} {
		base := filepath.Join(root, dir)
		walkErr := filepath.WalkDir(base, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if entry.IsDir() {
				return nil
			}
			if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				return nil
			}
			content, readErr := os.ReadFile(path)
			if readErr != nil {
				return nil
			}
			relative, relErr := filepath.Rel(root, path)
			if relErr != nil {
				return nil
			}
			lines := strings.Split(string(content), "\n")
			visit(filepath.ToSlash(relative), lines)
			return nil
		})
		if walkErr != nil && !os.IsNotExist(walkErr) {
			return walkErr
		}
	}
	return nil
}

// repositoryRoot 向上找到含 go.mod 的目录。
func repositoryRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("找不到仓库根（没有 go.mod）")
		}
		dir = parent
	}
}
