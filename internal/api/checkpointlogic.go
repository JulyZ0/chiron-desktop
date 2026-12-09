package api

import (
	"encoding/json"
	"fmt"
	"strings"
)

// 检查点接口的常量。对应 api/checkpoints.py:22-24。
const (
	// CheckpointMaxRestorePaths 是一次恢复可指定的路径数上限。
	//
	// **2000**：部分恢复是给「只还原这几个文件」的场景用的。
	// 2000 个已经远超「几个文件」的量级，再多说明调用方该
	// 做全量恢复。
	CheckpointMaxRestorePaths = 2000
	// CheckpointMaxIndexPatchBytes 是索引补丁的大小上限。
	//
	// **2 MiB**：补丁是文本 diff，2 MiB 能容纳几千行的改动。
	// 更大的补丁通常意味着该做一次全量快照而不是增量。
	CheckpointMaxIndexPatchBytes = 2 * 1024 * 1024
)

// 检查点的类型。
const (
	// CheckpointKindFile 是普通文件。
	CheckpointKindFile = "file"
	// CheckpointKindDir 是目录。
	CheckpointKindDir = "dir"
	// CheckpointKindLink 是符号链接。
	CheckpointKindLink = "link"
)

// ---------- 数值归一 ----------

// CheckpointAsInt 把值归一成整数。
//
// 对应 `_as_int`。**失败返回 0**，不报错——检查点的元信息里
// 一个坏字段不该让整个恢复请求失败。
//
// **bool 要在整数之前排掉**：Python 的 `int(True)` 是 1，
// 而 Go 里 `bool` 与整数无子类型关系。一个 `mode: true` 说明
// 数据坏了，把它当 `mode=1`（只读位）会让恢复出来的文件权限
// 莫名其妙。
func CheckpointAsInt(value any) int {
	switch typed := value.(type) {
	case nil:
		return 0
	case bool:
		// **布尔不是整数**
		return 0
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case string:
		var parsed int
		if _, err := fmt.Sscanf(strings.TrimSpace(typed), "%d", &parsed); err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

// ---------- git 配置 ----------

// ParseCheckpointGitConfig 归一一份 git 配置。
//
// 对应 `_git_config`。**两个来源、两处过滤**：
//
//	map 直接读
//	字符串 / 字节 → JSON 解析，失败返回空
//
// 过滤：**键非空** 且 **值非 nil**。
//
// 注意「值非 nil」不等于「值非空」：一个 `{"core.eol": ""}`
// 的条目是**保留的**——空串在 git 配置里是有效的「取消设置」。
// 把它丢掉会让恢复出来的仓库带着错误的换行策略。
func ParseCheckpointGitConfig(raw any) map[string]string {
	out := map[string]string{}

	switch typed := raw.(type) {
	case map[string]any:
		copyCheckpointGitConfig(out, typed)
		return out
	case string:
		return parseCheckpointGitConfigText([]byte(typed))
	case []byte:
		return parseCheckpointGitConfigText(typed)
	default:
		return out
	}
}

// parseCheckpointGitConfigText 从 JSON 文本解析配置。
func parseCheckpointGitConfigText(raw []byte) map[string]string {
	out := map[string]string{}
	if len(raw) == 0 {
		return out
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return out
	}
	dict, ok := decoded.(map[string]any)
	if !ok {
		return out
	}
	copyCheckpointGitConfig(out, dict)
	return out
}

// copyCheckpointGitConfig 拷贝配置条目。
func copyCheckpointGitConfig(out map[string]string, source map[string]any) {
	for key, value := range source {
		if key == "" || value == nil {
			continue
		}
		out[key] = checkpointText(value)
	}
}

// checkpointText 把值转成字符串。
//
// **nil 必须返回空串**：`fmt.Sprint(nil)` 会得到
// `"<nil>"`——一个看起来像路径的字符串。那会让
// `{"path": null}` 的行被当成一条有效元信息。
func checkpointText(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// ---------- 文件系统元信息 ----------

// CheckpointADSEntry 是一条备用数据流（Windows 特有）。
type CheckpointADSEntry struct {
	Name   string
	SHA256 string
	Size   int
}

// CheckpointFsMetadata 是一个文件系统的元信息。
type CheckpointFsMetadata struct {
	Path string
	Kind string
	Mode int
	Size int
	// MtimeNS 为 nil 表示未知（**不是 0**）。
	MtimeNS   *int
	LinkGroup string
	ACLSHA256 string
	ADS       []CheckpointADSEntry
}

// Dict 转成对外字典。
func (m CheckpointFsMetadata) Dict() map[string]any {
	ads := make([]any, 0, len(m.ADS))
	for _, entry := range m.ADS {
		ads = append(ads, map[string]any{
			"name": entry.Name, "sha256": entry.SHA256, "size": entry.Size,
		})
	}
	out := map[string]any{
		"path":       m.Path,
		"kind":       m.Kind,
		"mode":       m.Mode,
		"size":       m.Size,
		"link_group": m.LinkGroup,
		"acl_sha256": m.ACLSHA256,
		"ads":        ads,
	}
	if m.MtimeNS != nil {
		out["mtime_ns"] = *m.MtimeNS
	}
	return out
}

// ParseCheckpointFsMetadata 从数据库行提取文件系统元信息。
//
// 对应 `_fs_metadata_of`。**三处关键**：
//
//  1. **path 为空的行整条跳过**——没有路径的元信息无法应用
//  2. `mtime_ns` 为 nil 时**保持 nil**，不是 0
//  3. **ADS 的条目要 name 与 sha256 都存在**
//
// 第 2 条最重要：`mtime_ns = 0` 是「1970 年 1 月 1 日」而 nil
// 是「不知道」。恢复时设成 0 会把文件时间改成 1970 年——
// 一个能被构建系统察觉的荒谬时间。源实现用
// `None if ... is None else _as_int(...)` 正是为了保住这个区别。
//
// 第 3 条：一条只有 name 没有 sha256 的 ADS 记录无法验证内容，
// 应用它等于盲目写入。
func ParseCheckpointFsMetadata(rows []map[string]any) []CheckpointFsMetadata {
	out := make([]CheckpointFsMetadata, 0, len(rows))

	for _, row := range rows {
		if row == nil {
			continue
		}
		path := checkpointText(row["path"])
		if path == "" {
			continue
		}

		kind := checkpointText(row["kind"])
		if kind == "" {
			kind = CheckpointKindFile
		}

		// **mtime_ns 保持 nil**
		var mtime *int
		if raw, exists := row["mtime_ns"]; exists && raw != nil {
			parsed := CheckpointAsInt(raw)
			mtime = &parsed
		}

		out = append(out, CheckpointFsMetadata{
			Path:      path,
			Kind:      kind,
			Mode:      CheckpointAsInt(row["mode"]),
			Size:      CheckpointAsInt(row["size"]),
			MtimeNS:   mtime,
			LinkGroup: checkpointText(row["link_group"]),
			ACLSHA256: checkpointText(row["acl_sha256"]),
			ADS:       parseCheckpointADS(row["ads_manifest"]),
		})
	}
	return out
}

// parseCheckpointADS 解析 ADS 清单。
//
// 对应 `_fs_metadata_of` 里解析 `ads_manifest` 的那一段。
// **非字符串、坏 JSON、非数组都返回空**——这些都不是致命错误，
// 只是这条记录没有（或读不出）备用数据流。
func parseCheckpointADS(raw any) []CheckpointADSEntry {
	text, isString := raw.(string)
	if !isString || text == "" {
		return nil
	}

	var decoded any
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		return nil
	}
	list, isList := decoded.([]any)
	if !isList {
		return nil
	}

	out := make([]CheckpointADSEntry, 0, len(list))
	for _, item := range list {
		dict, isDict := item.(map[string]any)
		if !isDict {
			continue
		}
		name := checkpointText(dict["name"])
		digest := checkpointText(dict["sha256"])
		// **两者都必须存在**
		if name == "" || digest == "" {
			continue
		}
		out = append(out, CheckpointADSEntry{
			Name:   name,
			SHA256: digest,
			Size:   CheckpointAsInt(dict["size"]),
		})
	}
	return out
}

// ---------- 路径校验 ----------

// CheckpointPathError 是一条路径校验失败的原因。
type CheckpointPathError struct {
	// Index 是出错的下标（超量时为 -1）。
	Index  int
	Reason string
	// Raw 是原始输入（超量时为空）。
	Raw string
}

// Error 实现 error。
func (e CheckpointPathError) Error() string {
	if e.Index < 0 {
		return e.Reason
	}
	return fmt.Sprintf("%s: %s", e.Reason, e.Raw)
}

// SplitCheckpointPaths 校验并归一恢复路径列表。
//
// 对应 `_split_paths`。**两段，四道**：
//
//   - `nil` → `nil`（表示不筛选，做全量恢复）
//   - 超过 2000 条 → 拒绝
//   - 每条：
//     1. 反斜杠转正斜杠 + 去空白
//     2. **空 → 拒绝**
//     3. **以 `/` 开头 → 拒绝**（绝对路径）
//     4. **第二字符是 `:` → 拒绝**（Windows 盘符）
//     5. **任一段是 `..` → 拒绝**（路径穿越）
//
// 第 4 道用 `len > 1 && p[1] == ':'` 而不是平台相关的
// `filepath.IsAbs`：**检查点在跨平台部署之间共享**，Linux 上的
// `filepath.IsAbs("C:/x")` 是 false，但那条路径在 Windows 上
// 是绝对的——它会写到目标机器的 C 盘根目录。
//
// 第 5 道按**段**判而不是子串判：`a..b.txt` 是合法的文件名，
// 而 `strings.Contains(p, "..")` 会误拒它。
func SplitCheckpointPaths(paths []string) ([]string, *CheckpointPathError) {
	if paths == nil {
		return nil, nil
	}

	if len(paths) > CheckpointMaxRestorePaths {
		return nil, &CheckpointPathError{
			Index:  -1,
			Reason: fmt.Sprintf("too many paths (max %d)", CheckpointMaxRestorePaths),
		}
	}

	out := make([]string, 0, len(paths))
	for index, raw := range paths {
		candidate := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))

		// **空**
		if candidate == "" {
			return nil, &CheckpointPathError{
				Index: index, Reason: "invalid path", Raw: raw,
			}
		}
		// **绝对路径**
		if strings.HasPrefix(candidate, "/") {
			return nil, &CheckpointPathError{
				Index: index, Reason: "invalid path", Raw: raw,
			}
		}
		// **Windows 盘符**
		if len(candidate) > 1 && candidate[1] == ':' {
			return nil, &CheckpointPathError{
				Index: index, Reason: "invalid path", Raw: raw,
			}
		}
		// **按段判 `..`**
		for _, segment := range strings.Split(candidate, "/") {
			if segment != ".." {
				continue
			}
			return nil, &CheckpointPathError{
				Index: index, Reason: "invalid path", Raw: raw,
			}
		}

		out = append(out, candidate)
	}
	return out, nil
}

// IsCheckpointPatchWithinLimit 判断补丁大小是否在限内。
func IsCheckpointPatchWithinLimit(sizeBytes int) bool {
	return sizeBytes <= CheckpointMaxIndexPatchBytes
}

// ---------- 描述 ----------

// DescribeCheckpointFsMetadata 返回元信息的一行描述。
//
// **不含路径内容里的敏感部分**：只报类型与大小。
func DescribeCheckpointFsMetadata(metadata CheckpointFsMetadata) string {
	mtime := "unknown"
	if metadata.MtimeNS != nil {
		mtime = fmt.Sprint(*metadata.MtimeNS)
	}
	return fmt.Sprintf("checkpoint fs: %s kind=%s size=%d mtime=%s ads=%d",
		metadata.Path, metadata.Kind, metadata.Size, mtime, len(metadata.ADS))
}

// DescribeCheckpointPaths 返回路径校验结果的一行描述。
func DescribeCheckpointPaths(paths []string) string {
	if paths == nil {
		return "checkpoint paths: all (no filter)"
	}
	return fmt.Sprintf("checkpoint paths: %d selected", len(paths))
}
