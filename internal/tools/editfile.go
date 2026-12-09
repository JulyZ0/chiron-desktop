package tools

import (
	"fmt"
	"strings"
)

// 编辑文件的错误文案。对应 edit_file.py 里的各处 error。
const (
	// ErrOldStringNeedsNew 表示给了 old_string 但没给 new_string。
	ErrOldStringNeedsNew = "new_string is required when old_string is provided"
	// ErrOldStringNotFound 表示 old_string 不存在。
	ErrOldStringNotFound = "old_string not found in file"
	// ErrNewContentRequired 表示行范围编辑缺 new_content。
	ErrNewContentRequired = "new_content is required for line-range editing"
	// ErrEditModeRequired 表示两种编辑方式都没给。
	ErrEditModeRequired = "provide (old_string, new_string) or (start_line, end_line, new_content)"
	// ErrCredentialWriteDenied 是凭据文件写入被拒的错误码。
	ErrCredentialWriteDenied = "isolation_credential_denied"
)

// DiffContextLines 是 unified diff 的上下文行数。
//
// 3：与 git 默认一致。再多会让小改动看起来像大改动。
const DiffContextLines = 3

// SplitKeepEnds 按行切分并保留行尾换行符。
//
// 对应 `splitlines(keepends=True)`。**保留换行符是必需的**：
// 不保留的话拼接时会丢掉文件末尾的换行，或把 CRLF 变成 LF。
func SplitKeepEnds(text string) []string {
	if text == "" {
		return nil
	}

	lines := make([]string, 0, strings.Count(text, "\n")+1)
	start := 0
	for index := 0; index < len(text); index++ {
		if text[index] == '\n' {
			lines = append(lines, text[start:index+1])
			start = index + 1
		}
	}
	if start < len(text) {
		lines = append(lines, text[start:])
	}
	return lines
}

// ApplyOldStringEdit 按精确字符串替换。
//
// 对应 old_string 分支。**要求唯一匹配**：
//
//   - 0 次 → 「找不到」
//   - 多次 → 「必须唯一」
//
// 唯一性检查是防误改的核心：一个 `return nil` 可能在文件里
// 出现二十次，静默替换第一处会把代码改得面目全非。
func ApplyOldStringEdit(original, oldString, newString string) (string, string) {
	if newString == "" && oldString != "" {
		// 空 new_string 是合法的「删除」，但如果调用方完全没传
		// new_string，语义不同。这里用指针在 ValidateEditArgs 里区分，
		// 此处只做替换。
	}

	count := strings.Count(original, oldString)
	if count == 0 {
		return "", ErrOldStringNotFound
	}
	if count > 1 {
		return "", fmt.Sprintf("old_string occurs %d times; it must be unique", count)
	}

	index := strings.Index(original, oldString)
	return original[:index] + newString + original[index+len(oldString):], ""
}

// ApplyLineRangeEdit 按行范围替换（1-based，含两端）。
//
// 对应行范围分支。**三处边界**：
//
//  1. `start_line < 1` 或 `end_line < start_line` 或
//     `start_line > total` → 报错
//  2. **`end_line` 超过总行数时夹到总行数**（不报错）：
//     「替换到文件末尾」是常见意图，报错反而麻烦
//  3. **`new_content` 缺尾换行时自动补**：不补的话新内容会和
//     原来的下一行粘在一起
func ApplyLineRangeEdit(original string, startLine, endLine int, newContent string) (string, string) {
	lines := SplitKeepEnds(original)
	total := len(lines)

	if startLine < 1 || endLine < startLine || startLine > total {
		return "", fmt.Sprintf(
			"invalid range (%d, %d) for file with %d lines", startLine, endLine, total)
	}

	if endLine > total {
		endLine = total
	}

	before := lines[:startLine-1]
	after := lines[endLine:]

	content := newContent
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}

	var builder strings.Builder
	for _, line := range before {
		builder.WriteString(line)
	}
	builder.WriteString(content)
	for _, line := range after {
		builder.WriteString(line)
	}
	return builder.String(), ""
}

// EditMode 是这次编辑用哪种方式。
const (
	// EditModeNone 表示没给编辑参数。
	EditModeNone = "none"
	// EditModeString 表示精确字符串替换。
	EditModeString = "old_string"
	// EditModeLines 表示行范围替换。
	EditModeLines = "lines"
)

// DetectEditMode 判断使用哪种编辑方式。
//
// 对应 `if old_string is not None: ... elif start_line and end_line: ...`
// 的分支顺序。**old_string 优先**：两种都给了时按字符串替换走。
func DetectEditMode(oldString *string, startLine, endLine *int) string {
	if oldString != nil {
		return EditModeString
	}
	if startLine != nil && endLine != nil {
		return EditModeLines
	}
	return EditModeNone
}

// EditRequest 是一次编辑的参数。
type EditRequest struct {
	Path       string
	OldString  *string
	NewString  *string
	StartLine  *int
	EndLine    *int
	NewContent *string
}

// ResolveEdit 校验参数并算出修改后的内容。
//
// 对应 edit_file 的前半段。返回 (修改后内容, 错误消息)。
//
// **两种模式各自的三道校验**：
//   - 字符串模式：要 new_string、要唯一匹配
//   - 行范围模式：要 new_content、要合法范围
func ResolveEdit(original string, request EditRequest) (string, string) {
	mode := DetectEditMode(request.OldString, request.StartLine, request.EndLine)

	switch mode {
	case EditModeString:
		if request.NewString == nil {
			return "", ErrOldStringNeedsNew
		}
		return ApplyOldStringEdit(original, *request.OldString, *request.NewString)

	case EditModeLines:
		if request.NewContent == nil {
			return "", ErrNewContentRequired
		}
		return ApplyLineRangeEdit(original, *request.StartLine, *request.EndLine, *request.NewContent)

	default:
		return "", ErrEditModeRequired
	}
}

// ---------- unified diff ----------

// diffOp 是一次行级操作。
type diffOp struct {
	kind byte // ' ' 相同、'-' 删除、'+' 新增
	line string
}

// MaxDiffLines 是参与 LCS 计算的行数上限。
//
// 2000：DP 是 O(n·m)，2000×2000 = 400 万格，几十毫秒。
// 超过就用「整体替换」的退化输出——大文件的内容级 diff
// 对模型也没有阅读价值。
const MaxDiffLines = 2000

// UnifiedDiff 生成 unified diff。
//
// 对应 difflib.unified_diff。**退化策略**：任一侧超过
// MaxDiffLines 时整块输出为删除 + 新增，不做行级对齐。
func UnifiedDiff(original, modified, path string, contextLines int) string {
	if contextLines < 0 {
		contextLines = DiffContextLines
	}

	originalLines := SplitKeepEnds(original)
	modifiedLines := SplitKeepEnds(modified)

	if len(originalLines) == 0 && len(modifiedLines) == 0 {
		return ""
	}

	var ops []diffOp
	if len(originalLines) > MaxDiffLines || len(modifiedLines) > MaxDiffLines {
		// 退化：整块替换
		for _, line := range originalLines {
			ops = append(ops, diffOp{kind: '-', line: line})
		}
		for _, line := range modifiedLines {
			ops = append(ops, diffOp{kind: '+', line: line})
		}
	} else {
		ops = computeDiffOps(originalLines, modifiedLines)
	}

	if !hasChanges(ops) {
		return ""
	}

	return formatUnifiedDiff(ops, path, contextLines)
}

// computeDiffOps 用 LCS 计算行级差异。
func computeDiffOps(original, modified []string) []diffOp {
	n, m := len(original), len(modified)

	// LCS 长度表
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if original[i] == modified[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}

	ops := make([]diffOp, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		if original[i] == modified[j] {
			ops = append(ops, diffOp{kind: ' ', line: original[i]})
			i++
			j++
		} else if lcs[i+1][j] >= lcs[i][j+1] {
			ops = append(ops, diffOp{kind: '-', line: original[i]})
			i++
		} else {
			ops = append(ops, diffOp{kind: '+', line: modified[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, diffOp{kind: '-', line: original[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, diffOp{kind: '+', line: modified[j]})
	}
	return ops
}

// hasChanges 判断有没有实际差异。
func hasChanges(ops []diffOp) bool {
	for _, op := range ops {
		if op.kind != ' ' {
			return true
		}
	}
	return false
}

// formatUnifiedDiff 把操作序列格式化成 unified diff。
func formatUnifiedDiff(ops []diffOp, path string, contextLines int) string {
	var builder strings.Builder
	builder.WriteString("--- a/" + path + "\n")
	builder.WriteString("+++ b/" + path + "\n")

	// 找出所有变更位置
	changeIndexes := make([]int, 0)
	for index, op := range ops {
		if op.kind != ' ' {
			changeIndexes = append(changeIndexes, index)
		}
	}
	if len(changeIndexes) == 0 {
		return ""
	}

	// 按上下文分组
	type hunk struct{ start, end int }
	hunks := make([]hunk, 0)
	current := hunk{
		start: maxInt(0, changeIndexes[0]-contextLines),
		end:   minInt(len(ops), changeIndexes[0]+contextLines+1),
	}
	for _, index := range changeIndexes[1:] {
		start := maxInt(0, index-contextLines)
		end := minInt(len(ops), index+contextLines+1)
		if start <= current.end {
			// 与当前块重叠或相邻
			if end > current.end {
				current.end = end
			}
			continue
		}
		hunks = append(hunks, current)
		current = hunk{start: start, end: end}
	}
	hunks = append(hunks, current)

	for _, h := range hunks {
		// 计算行号范围
		oldStart, newStart := 1, 1
		for index := 0; index < h.start; index++ {
			if ops[index].kind != '+' {
				oldStart++
			}
			if ops[index].kind != '-' {
				newStart++
			}
		}

		oldCount, newCount := 0, 0
		for index := h.start; index < h.end; index++ {
			if ops[index].kind != '+' {
				oldCount++
			}
			if ops[index].kind != '-' {
				newCount++
			}
		}

		fmt.Fprintf(&builder, "@@ -%s +%s @@\n",
			formatRange(oldStart, oldCount), formatRange(newStart, newCount))

		for index := h.start; index < h.end; index++ {
			op := ops[index]
			builder.WriteByte(op.kind)
			builder.WriteString(op.line)
			// 保证每行都以换行结尾
			if !strings.HasSuffix(op.line, "\n") {
				builder.WriteString("\n\\ No newline at end of file\n")
			}
		}
	}

	return builder.String()
}

// formatRange 格式化 diff 的行号段。
//
// 单行时只写行号（`5`），多行写 `5,3`。
func formatRange(start, count int) string {
	if count == 1 {
		return fmt.Sprintf("%d", start)
	}
	return fmt.Sprintf("%d,%d", start, count)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ---------- 目录列表与删除 ----------

// ListDirResult 是目录列表的结果。
type ListDirResult struct {
	Path    string
	Count   int
	Entries []any
	ErrMsg  string
}

// Dict 转成对外字典。
func (r ListDirResult) Dict() map[string]any {
	if r.ErrMsg != "" {
		return map[string]any{"error": r.ErrMsg, "count": 0, "entries": []any{}}
	}
	entries := r.Entries
	if entries == nil {
		entries = []any{}
	}
	return map[string]any{
		"path":    r.Path,
		"count":   r.Count,
		"entries": entries,
	}
}

// BuildListDirResult 构造目录列表结果。
//
// 对应 list_dir。**空路径用 "."**：空字符串在各后端上含义不同。
func BuildListDirResult(path string, entries []any) ListDirResult {
	displayPath := NormalizeGlobRoot(path)
	if entries == nil {
		entries = []any{}
	}
	return ListDirResult{
		Path:    displayPath,
		Count:   len(entries),
		Entries: entries,
	}
}

// BuildListDirError 构造目录列表的错误。
func BuildListDirError(message string) ListDirResult {
	return ListDirResult{ErrMsg: message}
}

// 删除文件的结果文案。
const (
	// DeleteMessageDeleted 表示删掉了。
	DeleteMessageDeleted = "deleted"
	// DeleteMessageNotExist 表示文件本来就不存在。
	DeleteMessageNotExist = "file did not exist"
)

// DeleteFileResult 是删除文件的结果。
type DeleteFileResult struct {
	Path    string
	Deleted bool
	Message string
	// Undo 是撤销提示。
	Undo   string
	ErrMsg string
	// ErrCode 是机器可读的错误码（如凭据拒绝）。
	ErrCode string
}

// Dict 转成对外字典。
//
// **失败的两种形态**：有 ErrCode 时同时给出 code，
// 让调用方能区分「凭据拒绝」与普通错误。
func (r DeleteFileResult) Dict() map[string]any {
	if r.ErrMsg != "" {
		out := map[string]any{"error": r.ErrMsg, "deleted": false}
		if r.ErrCode != "" {
			out["error_code"] = r.ErrCode
		}
		return out
	}
	out := map[string]any{
		"path":    r.Path,
		"deleted": r.Deleted,
		"message": r.Message,
	}
	if r.Undo != "" {
		out["undo"] = r.Undo
	}
	return out
}

// BuildDeleteFileResult 构造删除结果。
//
// 对应 delete_file 的成功分支。**没删到也要成功返回**：
// 「文件本来就不存在」不是错误，是幂等语义。
func BuildDeleteFileResult(path string, deleted bool, undo string) DeleteFileResult {
	message := DeleteMessageNotExist
	if deleted {
		message = DeleteMessageDeleted
	}
	return DeleteFileResult{
		Path:    path,
		Deleted: deleted,
		Message: message,
		Undo:    undo,
	}
}

// BuildDeleteFileError 构造删除的错误结果。
func BuildDeleteFileError(message string) DeleteFileResult {
	return DeleteFileResult{ErrMsg: message}
}

// BuildCredentialDenial 构造凭据写入拒绝的结果。
//
// 对应 `{"error": secret_denial, "error_code": "isolation_credential_denied"}`。
func BuildCredentialDenial(denial string) DeleteFileResult {
	return DeleteFileResult{ErrMsg: denial, ErrCode: ErrCredentialWriteDenied}
}

// EditResult 是编辑成功的结果。
type EditResult struct {
	Path        string
	Diff        string
	UndoWarning string
}

// Dict 转成对外字典。
func (r EditResult) Dict() map[string]any {
	out := map[string]any{
		"path":    r.Path,
		"success": true,
		"diff":    r.Diff,
	}
	if r.UndoWarning != "" {
		out["undo_warning"] = r.UndoWarning
	}
	return out
}
