package agent

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
)

// 拍一张 git 检查点（工作树快照，**不动用户的索引与 HEAD**）。
//
// 对应 Python `git_checkpoint.snapshot` 的关键手法：用**独立的索引文件**
// （`GIT_INDEX_FILE`）把工作树写成 tree，再 `commit-tree` 出一个提交对象。
//
// 为什么必须用临时索引：
//
//   - 直接用 `git add` 会**改动用户的暂存区**——用户正在挑要提交的文件，
//     被我们全 stage 一遍，等于破坏他的工作状态；
//   - `git stash create` 会连带处理 stash 引用，语义也不是快照；
//   - 临时索引 + `write-tree` + `commit-tree` 三个都是只读仓库对象，
//     不移动 HEAD、不动工作树、不动真实索引。
//
// 安全线：快照完成后检查 tree 里是否有受保护路径（`.env`、`*.pem` 等**被跟踪**的
// 敏感文件）。命中就**整张快照作废并报错**，而不是悄悄存进检查点——检查点会被
// 上传/导出/回放，把密钥写进去是不可逆的。

// GitSnapshot 是一次 git 快照的结果。
type GitSnapshot struct {
	CommitSHA string
	TreeSHA   string
	HeadSHA   string
	Branch    string
	FileCount int
	ByteSize  int64
	// TrackedBlacklisted 是 tree 里命中受保护模式的路径（非空表示快照已作废）。
	TrackedBlacklisted []string
}

// CreateGitSnapshot 生成工作树快照。
func CreateGitSnapshot(root, stateDir, sessionID string) (GitSnapshot, error) {
	snapshot := GitSnapshot{}
	if strings.TrimSpace(root) == "" {
		return snapshot, fmt.Errorf("empty root")
	}
	if !isGitWorkTree(root) {
		return snapshot, fmt.Errorf("not a git repository: %s", root)
	}

	// HEAD 与分支：提交时要接在 HEAD 后面，记录时也要带上。
	if head, err := runGitCaptured(root, "rev-parse", "HEAD"); err == nil {
		snapshot.HeadSHA = strings.TrimSpace(string(head))
	} else {
		// 空仓库（没有提交）不是错误：快照照样能拍，只是没有父提交。
		snapshot.HeadSHA = ""
	}
	if branch, err := runGitCaptured(root, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		name := strings.TrimSpace(string(branch))
		if name != "HEAD" {
			snapshot.Branch = name
		}
	}

	indexPath := shadowIndexPath(stateDir, sessionID)
	if err := os.MkdirAll(filepath.Dir(indexPath), 0o755); err != nil {
		return snapshot, fmt.Errorf("create index dir: %w", err)
	}
	// **每次都用全新的索引文件**：复用旧索引会把上次快照里的条目带进来，
	// 结果是"这次没改的文件也被记成已跟踪"。
	if err := os.Remove(indexPath); err != nil && !os.IsNotExist(err) {
		return snapshot, fmt.Errorf("reset shadow index: %w", err)
	}

	env := []string{"GIT_INDEX_FILE=" + indexPath}
	if _, err := runGitWithEnv(root, env, "add", "-A", "--", "."); err != nil {
		// 空工作区时 git 会抱怨 "did not match any file"，不是失败。
		if !strings.Contains(err.Error(), "did not match any file") {
			return snapshot, fmt.Errorf("git add failed: %w", err)
		}
	}

	treeOut, err := runGitWithEnv(root, env, "write-tree")
	if err != nil {
		return snapshot, fmt.Errorf("git write-tree failed: %w", err)
	}
	snapshot.TreeSHA = strings.TrimSpace(string(treeOut))
	if snapshot.TreeSHA == "" {
		return snapshot, fmt.Errorf("git write-tree returned empty tree")
	}

	// 敏感文件检查：tree 里有的路径必须过一遍受保护模式。
	pathsOut, err := runGitCaptured(root, "ls-tree", "-r", "--name-only", snapshot.TreeSHA)
	if err == nil {
		for _, line := range strings.Split(string(pathsOut), "\n") {
			path := strings.TrimSpace(line)
			if path == "" {
				continue
			}
			if IsCheckpointExcluded(path, ProtectedGlobs) {
				snapshot.TrackedBlacklisted = append(snapshot.TrackedBlacklisted, path)
			}
		}
	}
	if len(snapshot.TrackedBlacklisted) > 0 {
		return snapshot, fmt.Errorf(
			"checkpoint refused: tracked files match protected patterns (%s); "+
				"nothing was written",
			strings.Join(previewPaths(snapshot.TrackedBlacklisted, 5), ", "))
	}

	// 统计文件数与字节数（`-l` 会带 size 列）。
	if sized, sizeErr := runGitCaptured(root, "ls-tree", "-r", "-l", snapshot.TreeSHA); sizeErr == nil {
		for _, line := range strings.Split(string(sized), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 4 {
				continue
			}
			snapshot.FileCount++
			if size, parseErr := strconv.ParseInt(fields[3], 10, 64); parseErr == nil {
				snapshot.ByteSize += size
			}
		}
	}

	commitArgs := []string{"commit-tree", snapshot.TreeSHA, "-m", "chiron checkpoint"}
	if snapshot.HeadSHA != "" {
		commitArgs = append(commitArgs, "-p", snapshot.HeadSHA)
	}
	commitOut, commitErr := runGitCaptured(root, commitArgs...)
	if commitErr != nil {
		return snapshot, fmt.Errorf("git commit-tree failed: %w", commitErr)
	}
	snapshot.CommitSHA = strings.TrimSpace(string(commitOut))
	if snapshot.CommitSHA == "" {
		return snapshot, fmt.Errorf("git commit-tree returned empty commit")
	}
	return snapshot, nil
}

// shadowIndexPath 返回快照用的临时索引路径。
func shadowIndexPath(stateDir, sessionID string) string {
	session := strings.TrimSpace(sessionID)
	if session == "" {
		session = "manual"
	}
	safe := patchUnsafeChars.ReplaceAllString(session, "")
	if safe == "" {
		safe = "manual"
	}
	return filepath.Join(stateDir, "shadow-index", "snap-"+safe+".idx")
}

// isGitWorkTree 判断目录是不是 git 工作树。
func isGitWorkTree(root string) bool {
	if info, err := os.Stat(filepath.Join(root, ".git")); err == nil && info.IsDir() {
		return true
	}
	// 子目录/工作树（`.git` 是文件）也要认。
	if info, err := os.Stat(filepath.Join(root, ".git")); err == nil && info.Mode().IsRegular() {
		return true
	}
	_, err := runGitCaptured(root, "rev-parse", "--is-inside-work-tree")
	return err == nil
}

// runGitWithEnv 带额外环境变量跑 git。
func runGitWithEnv(root string, env []string, args ...string) ([]byte, error) {
	command := execwin.Hide(exec.Command("git", args...))
	command.Dir = root
	command.Env = append(os.Environ(), env...)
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

// previewPaths 取前 n 项做提示。
func previewPaths(paths []string, n int) []string {
	if len(paths) <= n {
		return paths
	}
	out := make([]string, 0, n+1)
	out = append(out, paths[:n]...)
	out = append(out, "...")
	return out
}
