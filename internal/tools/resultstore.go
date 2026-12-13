package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// 工具结果的落盘读写（read_tool_result / read_archive 的 Go 实现）。
//
// 存储布局刻意放在工作区的 `.chiron/` 下：
//
//	<root>/.chiron/tool-results/<session>/<ref>.txt
//	<root>/.chiron/archives/<ref>.txt
//
// 不放系统临时目录：结果要跨进程/跨轮次可读，而临时目录会被清理；
// 也不放 DB：大段日志不适合进库，且 read_tool_result 是纯读路径。

const (
	// ReadToolResultDefaultLimit 是 read_tool_result 默认返回字符数。
	ReadToolResultDefaultLimit = 8000
	// ReadToolResultMaxLimit 是单次返回上限（32KB）。
	ReadToolResultMaxLimit = 32 * 1024
)

// resultRefPattern 限制 ref 形态，挡住 `../` 之类的路径穿越。
var resultRefPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// toolResultDir 返回某个会话的结果目录。
func toolResultDir(root, sessionID string) string {
	if sessionID == "" {
		sessionID = "default"
	}
	return filepath.Join(root, ".chiron", "tool-results", sessionID)
}

// FileResultStore 返回一个把工具结果写入工作区的 ResultStore。
//
// 返回 false 表示写入失败；调用方（SpillText）会原样保留文本，
// 不会因为落盘失败把结果弄丢。
func FileResultStore(root, sessionID string) ResultStore {
	return func(_ string, ref, text string) bool {
		if !resultRefPattern.MatchString(ref) {
			return false
		}
		dir := toolResultDir(root, sessionID)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return false
		}
		return os.WriteFile(filepath.Join(dir, ref+".txt"), []byte(text), 0o600) == nil
	}
}

// clampToolResultSpan 把读取长度夹到 1..32KB。
func clampToolResultSpan(span int) int {
	if span <= 0 {
		return ReadToolResultDefaultLimit
	}
	if span > ReadToolResultMaxLimit {
		return ReadToolResultMaxLimit
	}
	return span
}

// readTextSpan 按 rune 截取一段文本并生成翻页信息。
func readTextSpan(ref string, offset, span int, text string) map[string]any {
	runes := []rune(text)
	total := len(runes)
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	span = clampToolResultSpan(span)
	end := offset + span
	if end > total {
		end = total
	}
	chunk := string(runes[offset:end])
	returned := len([]rune(chunk))
	return map[string]any{
		"result_ref":     ref,
		"offset":         offset,
		"limit":          span,
		"returned_chars": returned,
		"total_chars":    total,
		"has_more":       offset+returned < total,
		"content":        chunk,
		"note":           fmt.Sprintf("还有后续内容时把 offset 设为 %d 继续取。", offset+returned),
	}
}

// ReadStoredResult 读取 spilled 的工具结果。
func ReadStoredResult(root, sessionID, ref string, offset, limit int) (map[string]any, error) {
	if !resultRefPattern.MatchString(ref) {
		return map[string]any{"error": "invalid result_ref: " + ref}, nil
	}
	path := filepath.Join(toolResultDir(root, sessionID), ref+".txt")
	raw, err := os.ReadFile(path)
	if err != nil {
		return map[string]any{
			"error":      "result not found or not accessible: " + ref,
			"result_ref": ref,
		}, nil
	}
	return readTextSpan(ref, offset, limit, string(raw)), nil
}

// ReadArchivedMessage 读取归档原文。
//
// 先找工作区内 `.chiron/archives`，再找根下 `archives`（历史布局）。
func ReadArchivedMessage(root, ref string, offset, limit int) (map[string]any, error) {
	if !resultRefPattern.MatchString(ref) {
		return map[string]any{"error": ArchiveMissingMessage(ref)}, nil
	}
	candidates := []string{
		filepath.Join(root, ".chiron", "archives", ref+".txt"),
		filepath.Join(root, "archives", ref+".txt"),
	}
	for _, path := range candidates {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		span := ClampArchiveSpan(limit)
		runes := []rune(string(raw))
		total := len(runes)
		if offset < 0 {
			offset = 0
		}
		if offset > total {
			offset = total
		}
		end := offset + span
		if end > total {
			end = total
		}
		return BuildArchiveRead(ref, offset, span, string(runes[offset:end]), total).Dict(), nil
	}
	return BuildArchiveMissing(ref).Dict(), nil
}

// WriteArchiveText 把原文写入工作区归档目录（供上层持久化调用）。
func WriteArchiveText(root, ref, text string) error {
	if !resultRefPattern.MatchString(ref) {
		return fmt.Errorf("invalid archive ref: %s", ref)
	}
	if strings.TrimSpace(root) == "" {
		return fmt.Errorf("workspace root is empty")
	}
	dir := filepath.Join(root, ".chiron", "archives")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ref+".txt"), []byte(text), 0o600)
}
