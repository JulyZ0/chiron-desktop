package tools

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// grep_files：在工作区里按正则搜内容。
//
// 排序、分页、失败形状已经在 `corepaths.go` 里实现（`OrderHits` /
// `SlicePage` / `BuildGrepResult` / `GrepFailure`，与 Python 的
// `_order_hits` / `_slice_page` / `_grep_failure` 对应），这里只补
// **扫描**这一段：遍历文件、逐行匹配、收集命中、取 mtime。
//
// 与 Python 的已知差异（都在这一层，不在排序/分页层）：
//
//  1. 不做 over-cap 落盘（`over_cap` + `result_store` 引用）——
//     需要结果存储能力，属 P7-3；
//  2. 正则用 Go RE2：不支持反向引用与 lookaround（Python `re` 支持）；
//  3. 不读 `.gitignore`，只跳过 `.git`/`node_modules` 等明显该跳的目录，
//     外加二进制探测（前 8 KiB 含 NUL 即跳过）。
func (e *Executor) grepFiles(query, root, globFilter string, maxResults, offset int) (map[string]any, error) {
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("query is required")
	}
	compiled, err := regexp.Compile(query)
	if err != nil {
		return GrepFailure("invalid pattern: " + err.Error()), nil
	}
	policy, policyErr := ResolveGrepOverCapPolicy(os.Getenv(GrepOverCapEnv), "")
	if policyErr != "" {
		return GrepFailure(policyErr), nil
	}
	if offset < 0 {
		offset = 0
	}
	if maxResults <= 0 {
		maxResults = 200
	}

	base, resolveErr := e.Resolve(root)
	if resolveErr != nil {
		if resolveErr == ErrPathEscapes {
			return GrepFailure(ErrPathEscapes.Error()), nil
		}
		return nil, resolveErr
	}

	var fileMatcher *regexp.Regexp
	if strings.TrimSpace(globFilter) != "" {
		fileMatcher, err = globToRegexp("**/" + strings.TrimPrefix(globFilter, "/"))
		if err != nil {
			return GrepFailure("invalid glob: " + err.Error()), nil
		}
	}

	// 优先交给 ripgrep：大仓库下比逐文件 WalkDir + 全量读取快一个量级。
	// 任何一种失败（未安装、超时、输出不可解析、版本不兼容）都回退到下面的
	// 内置扫描，保证 grep_files 在没有 rg 的机器上行为不变。
	if hits, mtimes, rgErr := e.ripgrep(query, base, root, globFilter, GrepCollectMaxHits); rgErr == nil {
		ordered := OrderHits(hits, root, policy, mtimes)
		result := BuildGrepResult(ordered, offset, maxResults)
		if len(hits) >= GrepCollectMaxHits {
			result["scan_truncated"] = true
		}
		return result, nil
	}

	pool := make([]GrepHit, 0, 64)
	mtimes := map[string]float64{}
	scanTruncated := false

	walkErr := filepath.WalkDir(base, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if shouldSkipDir(entry.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if len(pool) >= GrepCollectMaxHits {
			scanTruncated = true
			return fs.SkipDir
		}
		rel, relErr := filepath.Rel(base, current)
		if relErr != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		if fileMatcher != nil && !fileMatcher.MatchString(slashRel) {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil || info.Size() > 2<<20 {
			// 超大文件不扫：grep 的用途是定位，不是全文分析。
			return nil
		}
		raw, readErr := os.ReadFile(current)
		if readErr != nil || looksBinary(raw) {
			return nil
		}
		displayPath := filepath.ToSlash(filepath.Join(root, slashRel))
		if strings.TrimSpace(root) == "" || root == "." {
			displayPath = slashRel
		}
		mtimes[displayPath] = float64(info.ModTime().UnixNano()) / 1e9
		for number, line := range splitLines(string(raw)) {
			if compiled.MatchString(line) {
				pool = append(pool, GrepHit{Path: displayPath, Line: number + 1, Text: line})
				if len(pool) >= GrepCollectMaxHits {
					scanTruncated = true
					break
				}
			}
		}
		return nil
	})
	if walkErr != nil {
		return GrepFailure(walkErr.Error()), nil
	}

	ordered := OrderHits(pool, root, policy, mtimes)
	result := BuildGrepResult(ordered, offset, maxResults)
	if scanTruncated {
		result["scan_truncated"] = true
	}
	return result, nil
}

// shouldSkipDir 判断是否跳过整个目录。
func shouldSkipDir(name string) bool {
	for _, dir := range grepSkipDirs {
		if name == dir {
			return true
		}
	}
	return false
}

// looksBinary 用「前 8 KiB 有 NUL 字节」做二进制探测。
func looksBinary(raw []byte) bool {
	limit := len(raw)
	if limit > 8192 {
		limit = 8192
	}
	for i := 0; i < limit; i++ {
		if raw[i] == 0 {
			return true
		}
	}
	return false
}
