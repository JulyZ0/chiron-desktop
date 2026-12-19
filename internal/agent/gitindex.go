package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
)

// git 索引操作（`/v1/checkpoints/index`）。
//
// 对应 Python `git_checkpoint.index_patch` / `apply_index_action` 与
// `checkpoint_maintenance.put_patch`：
//
//	stage  → `git add -- <paths>`（把工作区改动放进索引）
//	reset  → `git reset -q -- <paths>`（把索引里的改动撤出）
//	patch  → `git diff --cached --binary` 的快照，存进补丁库
//
// 补丁是**索引状态的可下载副本**：用户在 UI 上核对"这次还原/暂存到底动了什么"。
// 超过上限就截断——补丁是给人看的，不是数据源，不能因为它把内存吃爆。
const (
	// MaxIndexPatchBytes 是补丁文本上限（与 Python `MAX_INDEX_PATCH_BYTES` 同量级）。
	MaxIndexPatchBytes = 2 * 1024 * 1024
	// IndexModeStage 表示暂存。
	IndexModeStage = "stage"
	// IndexModeReset 表示撤出索引。
	IndexModeReset = "reset"
)

// patchSHARegex 校验补丁摘要形状。
var patchSHARegex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// patchUnsafeChars 对应 Python `patch_dir` 的清洗规则。
var patchUnsafeChars = regexp.MustCompile(`[^0-9a-zA-Z_-]`)

// IndexActionFailure 是单个路径的失败。
type IndexActionFailure struct {
	Path  string
	Error string
}

// IndexResult 是一次索引操作的结果。
type IndexResult struct {
	Mode           string
	Done           []string
	Failed         []IndexActionFailure
	Patch          []byte
	PatchTruncated bool
	PatchSHA       string
}

// Dict 转成对外映射。
func (r IndexResult) Dict() map[string]any {
	failed := make([]map[string]any, 0, len(r.Failed))
	for _, item := range r.Failed {
		failed = append(failed, map[string]any{"path": item.Path, "error": item.Error})
	}
	done := append([]string{}, r.Done...)
	text := ""
	if !r.PatchTruncated {
		text = string(r.Patch)
	}
	return map[string]any{
		"ok":              len(r.Failed) == 0,
		"mode":            r.Mode,
		"done":            done,
		"failed":          failed,
		"patch_bytes":     len(r.Patch),
		"patch_truncated": r.PatchTruncated,
		"patch_sha":       r.PatchSHA,
		"patch_text":      text,
	}
}

// IsValidIndexMode 判断模式取值。
func IsValidIndexMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case IndexModeStage, IndexModeReset:
		return true
	}
	return false
}

// GitIndexPatch 取索引补丁。
//
// 参数与 Python 一致：`--cached --binary --no-color --relative --no-ext-diff --no-textconv`。
// `--no-ext-diff / --no-textconv` 不是可有可无的：用户仓库里配的外部 diff 驱动
// 可能执行任意命令，也会把二进制内容转换得看不懂。
func GitIndexPatch(root string, paths []string) ([]byte, error) {
	cleaned := cleanIndexPaths(paths)
	if len(cleaned) == 0 {
		return nil, nil
	}
	args := []string{
		"diff", "--cached", "--binary", "--no-color", "--relative",
		"--no-ext-diff", "--no-textconv", "--",
	}
	args = append(args, cleaned...)
	out, err := runGitCaptured(root, args...)
	if err != nil {
		return nil, fmt.Errorf("index patch failed: %w", err)
	}
	return out, nil
}

// ApplyIndexAction 执行 stage / reset。
func ApplyIndexAction(root, mode string, paths []string) ([]string, []IndexActionFailure) {
	cleaned := cleanIndexPaths(paths)
	if len(cleaned) == 0 {
		return nil, nil
	}
	normalized := strings.ToLower(strings.TrimSpace(mode))
	switch normalized {
	case IndexModeReset:
		args := append([]string{"reset", "-q", "--"}, cleaned...)
		if _, err := runGitCaptured(root, args...); err != nil {
			failures := make([]IndexActionFailure, 0, len(cleaned))
			for _, path := range cleaned {
				failures = append(failures, IndexActionFailure{Path: path, Error: err.Error()})
			}
			return nil, failures
		}
		return cleaned, nil

	case IndexModeStage:
		args := append([]string{"add", "--"}, cleaned...)
		if _, err := runGitCaptured(root, args...); err != nil {
			failures := make([]IndexActionFailure, 0, len(cleaned))
			for _, path := range cleaned {
				failures = append(failures, IndexActionFailure{Path: path, Error: "git add failed"})
			}
			return nil, failures
		}
		return cleaned, nil
	}
	// 调用方应当先用 IsValidIndexMode 校验；走到这里说明漏了。
	return nil, []IndexActionFailure{{Path: "", Error: "unknown index mode: " + mode}}
}

// PutIndexPatch 把补丁存进补丁库并返回摘要（空补丁返回空串）。
//
// 布局 `<patch_root>/<safe checkpoint id>/<sha256>`，与 Python `put_patch` 一致——
// `/v1/checkpoints/patch` 按同样的规则取回，两边不一致就下载不到。
func PutIndexPatch(patchRoot, checkpointID string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", nil
	}
	folder := filepath.Join(patchRoot, safePatchDirName(checkpointID))
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	dest := filepath.Join(folder, digest)
	if _, err := os.Stat(dest); err == nil {
		return digest, nil
	}
	temp := dest + ".tmp"
	if err := os.WriteFile(temp, data, 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(temp, dest); err != nil {
		_ = os.Remove(temp)
		return "", err
	}
	return digest, nil
}

// GetIndexPatch 按摘要读补丁；不存在或参数非法返回 nil。
func GetIndexPatch(patchRoot, checkpointID, sha string) []byte {
	digest := strings.ToLower(strings.TrimSpace(sha))
	if !patchSHARegex.MatchString(digest) {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(patchRoot, safePatchDirName(checkpointID), digest))
	if err != nil {
		return nil
	}
	return data
}

// safePatchDirName 清洗检查点 id 作为目录名。
func safePatchDirName(checkpointID string) string {
	safe := patchUnsafeChars.ReplaceAllString(strings.TrimSpace(checkpointID), "")
	if len(safe) > 64 {
		safe = safe[:64]
	}
	return safe
}

// cleanIndexPaths 去掉空路径并去重（保序）。
func cleanIndexPaths(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		trimmed := strings.TrimSpace(path)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	// 全空时返回 nil（不是空切片）：调用方用 `len(...) == 0` 判断"没路径"，
	// 但 nil 更利于区分"没传"与"传了空串"。
	if len(out) == 0 {
		return nil
	}
	return out
}

// runGitCaptured 在 root 里跑一条 git 命令并返回 stdout。
func runGitCaptured(root string, args ...string) ([]byte, error) {
	command := execwin.Hide(exec.Command("git", args...))
	command.Dir = root
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return nil, fmt.Errorf("%s", message)
	}
	return stdout.Bytes(), nil
}
