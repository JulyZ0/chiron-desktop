package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// 拍一张 plain（非 git）检查点快照。
//
// 对应 Python `checkpoint_service.attempt_checkpoint` 的 `plain` 分支：
// 扫工作区 → 每个文件算 sha256 并存进 CAS（`<state_dir>/untracked`）→ 返回清单。
//
// **与 Python 的两处刻意差异**（都写在这里，避免以后当成 bug）：
//
//  1. Python 会建一个影子 git 仓库来拿 `tree_sha`。Go 侧不建：
//     plain 检查点的还原走 `checkpoint_untracked` 清单，**不需要 tree**。
//     因此 Go 创建的 plain 检查点 `tree_sha` 为空串——调用方要按"可空"处理。
//  2. Python 的 `_plain_manifest` 有额外的黑名单与 metadata tier。Go 侧先用
//     `IsCheckpointExcluded`（受保护路径 + 版本库内部）与体积上限，其余留后续。
//
// 跳过策略：
//   - 受保护路径（`.git`、`.chiron`、`.env*`、`*.pem`、`*.key`）→ 既不入库也不报错
//   - 超过 `MaxFileBytes` → 记进 `SkippedOversized`
//   - 符号链接/设备文件 → 不处理（不跟随，避免把外部路径吸进快照）

// CheckpointEntry 是清单里的一项。
type CheckpointEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// PlainSnapshot 是一次 plain 快照的结果。
type PlainSnapshot struct {
	Entries          []CheckpointEntry
	SkippedSecrets   []string
	SkippedOversized []string
	ByteSize         int64
	FileCount        int
}

// CreatePlainSnapshot 扫描工作区并落 CAS。
func CreatePlainSnapshot(root, storeRoot string, limits CheckpointLimits) (PlainSnapshot, error) {
	snapshot := PlainSnapshot{}
	root = strings.TrimSpace(root)
	if root == "" {
		return snapshot, fmt.Errorf("empty root")
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return snapshot, fmt.Errorf("root is not a directory: %s", root)
	}
	if storeRoot == "" {
		return snapshot, fmt.Errorf("empty store root")
	}

	walkErr := filepath.WalkDir(root, func(current string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, relErr := filepath.Rel(root, current)
		if relErr != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		if slashRel == "." {
			return nil
		}
		if IsCheckpointExcluded(slashRel, ProtectedGlobs) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			snapshot.SkippedSecrets = append(snapshot.SkippedSecrets, slashRel)
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil
		}
		if limits.MaxFileBytes > 0 && info.Size() > limits.MaxFileBytes {
			snapshot.SkippedOversized = append(snapshot.SkippedOversized, slashRel)
			return nil
		}
		content, readErr := os.ReadFile(current)
		if readErr != nil {
			return nil
		}
		digest, storeErr := StoreUntrackedBlob(storeRoot, content)
		if storeErr != nil {
			return nil
		}
		snapshot.Entries = append(snapshot.Entries, CheckpointEntry{
			Path: slashRel, SHA256: digest, Size: int64(len(content)),
		})
		snapshot.ByteSize += int64(len(content))
		return nil
	})
	if walkErr != nil {
		return snapshot, walkErr
	}

	sort.Slice(snapshot.Entries, func(i, j int) bool {
		return snapshot.Entries[i].Path < snapshot.Entries[j].Path
	})
	sort.Strings(snapshot.SkippedSecrets)
	sort.Strings(snapshot.SkippedOversized)
	snapshot.FileCount = len(snapshot.Entries)
	return snapshot, nil
}

// StoreUntrackedBlob 把内容写进 CAS 并返回 sha256。
//
// 布局 `<store_root>/<digest[:2]>/<digest[2:]>`，与
// `readBlobFromStore` / `IterCheckpointStoreFiles` 一致——三处必须同步。
// 内容相同就不重复写（CAS 天然去重）。
func StoreUntrackedBlob(storeRoot string, content []byte) (string, error) {
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	shardDir := filepath.Join(storeRoot, digest[:2])
	if err := os.MkdirAll(shardDir, 0o755); err != nil {
		return "", fmt.Errorf("create store shard: %w", err)
	}
	finalPath := filepath.Join(shardDir, digest[2:])
	if _, err := os.Stat(finalPath); err == nil {
		return digest, nil
	}
	// 原子写：别的进程可能同时在存同一个摘要。
	temp, err := os.CreateTemp(shardDir, ".blob-*")
	if err != nil {
		return "", err
	}
	tempName := temp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tempName)
		}
	}()
	if _, err := temp.Write(content); err != nil {
		_ = temp.Close()
		return "", err
	}
	if err := temp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tempName, finalPath); err != nil {
		// 并发下 rename 到已存在文件在 POSIX 上是覆盖，不会失败；
		// 真失败就报出来，不静默丢失内容。
		return "", err
	}
	cleanup = false
	return digest, nil
}
