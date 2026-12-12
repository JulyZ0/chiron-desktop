package backends

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// 本地后端的常量。对应 backends/local.py:25 / 90-91 / 107。
const (
	// LocalInternalDir 是工作区内部的元数据目录名。
	//
	// 对应 `.chiron`。**遍历时要跳过它**：里面是引擎自己的
	// 检查点与快照，混进 grep/glob 结果会让模型看到内部数据。
	LocalInternalDir = ".chiron"
	// BinaryPeekBytes 是判断二进制时查看的头部字节数。
	BinaryPeekBytes = 8 * 1024
	// TotalLinesCacheMax 是行数缓存的上限。
	//
	// 256：满时**整体清空**而不是 LRU 淘汰——行数缓存只是
	// 省一次遍历，丢光重算的代价远小于维护 LRU 的复杂度。
	TotalLinesCacheMax = 256
	// GrepTruncatedReasonBudget 是 grep 截断的原因标签。
	GrepTruncatedReasonBudget = "budget"
	// LocalDefaultExecuteTimeout 是执行命令的默认超时秒数。
	LocalDefaultExecuteTimeout = 120
)

// UTF16BOMs 是 UTF-16 的字节序标记。
//
// **有 BOM 就不算二进制**：UTF-16 文本天然含 NUL 字节，
// 但它显然是文本。不例外的话所有 UTF-16 文件都会被拒读。
var UTF16BOMs = [][]byte{{0xff, 0xfe}, {0xfe, 0xff}}

// IsInternalPath 判断路径是否在内部目录里。
//
// 对应 _is_internal。**相对路径的第一段是 `.chiron` 才算**：
// 只看「有没有出现 .chiron」会把 `docs/.chiron.md` 也误判。
func IsInternalPath(base, candidate string) bool {
	relative, err := filepath.Rel(base, candidate)
	if err != nil {
		return false
	}
	if relative == "." || relative == "" {
		return false
	}
	parts := strings.Split(filepath.ToSlash(relative), "/")
	if len(parts) == 0 {
		return false
	}
	return parts[0] == LocalInternalDir
}

// LooksBinary 判断文件是否像二进制。
//
// 对应 _looks_binary。**两级判断**：
//
//  1. 有 UTF-16 BOM → 不是二进制（提前返回）
//  2. 头部含 NUL 字节 → 是二进制
//
// 读不到文件时返回 false（当成文本）：读不了不等于二进制，
// 后续读取会给出真正的错误。
func LooksBinary(filePath string) bool {
	handle, err := os.Open(filePath)
	if err != nil {
		return false
	}
	defer func() { _ = handle.Close() }()

	head := make([]byte, BinaryPeekBytes)
	read, err := handle.Read(head)
	if err != nil && read == 0 {
		return false
	}
	head = head[:read]

	for _, bom := range UTF16BOMs {
		if len(head) >= len(bom) && bytesEqual(head[:len(bom)], bom) {
			return false
		}
	}

	for _, value := range head {
		if value == 0x00 {
			return true
		}
	}
	return false
}

// bytesEqual 比较两个字节切片。
func bytesEqual(left, right []byte) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// StripLineEnding 去掉行尾的换行与回车。
//
// 对应 `raw.rstrip("\n").rstrip("\r")`。**两段而不是一次**：
// 先剥 `\n` 再剥 `\r`，对 `\r\n` 与单独的 `\r` 都正确。
func StripLineEnding(line string) string {
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
}

// totalLinesEntry 是行数缓存的一条。
type totalLinesEntry struct {
	mtimeNS int64
	size    int64
	total   int
}

// TotalLinesCache 缓存文件的总行数。
//
// 对应的 `_TOTAL_CACHE`。**用 (mtime, size) 做戳**：任一变化
// 就让缓存失效，所以永远不会返回过期的行数。
type TotalLinesCache struct {
	mu      sync.Mutex
	entries map[string]totalLinesEntry
}

// NewTotalLinesCache 返回一个空缓存。
func NewTotalLinesCache() *TotalLinesCache {
	return &TotalLinesCache{entries: map[string]totalLinesEntry{}}
}

// Lookup 查缓存。
func (c *TotalLinesCache) Lookup(target string, mtimeNS, size int64) (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	entry, exists := c.entries[target]
	if !exists {
		return 0, false
	}
	if entry.mtimeNS != mtimeNS || entry.size != size {
		return 0, false
	}
	return entry.total, true
}

// Remember 记入缓存。
//
// **满时整体清空**而不是淘汰单条。
func (c *TotalLinesCache) Remember(target string, mtimeNS, size int64, total int) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.entries) >= TotalLinesCacheMax {
		c.entries = map[string]totalLinesEntry{}
	}
	c.entries[target] = totalLinesEntry{mtimeNS: mtimeNS, size: size, total: total}
}

// Size 返回缓存条数。
func (c *TotalLinesCache) Size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// DefaultTotalLinesCache 是包级共享的缓存。
var DefaultTotalLinesCache = NewTotalLinesCache()

// ReadWindow 读取文件的第 offset 行起的 limit 行。
//
// 对应 _read_window。返回 (行内容, 总行数)。
//
// **缓存的作用是提前停**：已知总行数时，读到 `offset+limit`
// 就可以停，不必扫完整个文件。但要保证中途文件没变——
// 只有 (mtime, size) 前后一致才写回缓存。
func ReadWindow(target string, offset, limit int, cache *TotalLinesCache) ([]string, int, error) {
	if cache == nil {
		cache = DefaultTotalLinesCache
	}

	beforeMTime, beforeSize, beforeOK := fileStamp(target)

	var known int
	hasKnown := false
	if beforeOK {
		if value, hit := cache.Lookup(target, beforeMTime, beforeSize); hit {
			known, hasKnown = value, true
		}
	}

	data, err := os.ReadFile(target)
	if err != nil {
		return nil, 0, err
	}
	// **非法字节替换而不是报错**（对应 errors="replace"）
	text := strings.ToValidUTF8(string(data), "\uFFFD")

	lines := splitLinesKeepEmpty(text)

	page := make([]string, 0, limit)
	total := 0
	stopAt := offset + limit

	for index, line := range lines {
		total = index + 1
		if total <= offset {
			continue
		}
		if len(page) < limit {
			page = append(page, StripLineEnding(line))
		}
		if hasKnown && total >= stopAt {
			// 提前停：总行数已知
			return page, known, nil
		}
	}

	afterMTime, afterSize, afterOK := fileStamp(target)
	if beforeOK && afterOK && beforeMTime == afterMTime && beforeSize == afterSize {
		cache.Remember(target, beforeMTime, beforeSize, total)
	}
	return page, total, nil
}

// fileStamp 返回 (mtime 纳秒, 大小, 是否有效)。
func fileStamp(target string) (int64, int64, bool) {
	info, err := os.Stat(target)
	if err != nil {
		return 0, 0, false
	}
	return info.ModTime().UnixNano(), info.Size(), true
}

// splitLinesKeepEmpty 按 `\n` 切分并保留空行。
//
// **不能用 strings.Split(text, "\n") 后丢最后一个空串**：
// 末尾换行会产生一个多余的空元素，但不该被当成一行。
func splitLinesKeepEmpty(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// GrepSync 在一个目录里搜索。
//
// 对应 _grep_sync。**四处跳过**：
//
//  1. 不是文件
//  2. **内部目录**
//  3. 读失败（继续下一个）
//  4. **某行含 NUL 就停止读这个文件**（说明它是二进制，
//     后续行不可靠）
//
// 第 4 条是 `break` 而不是 `continue`：一个文件读到二进制段
// 之后的行没有意义。
func GrepSync(base string, pattern *regexp.Regexp, maxResults int) GrepResult {
	if maxResults <= 0 {
		maxResults = DefaultGrepMaxResults
	}

	candidates := collectCandidates(base)

	matches := make([]GrepMatch, 0, maxResults)
	truncated := false

	for _, file := range candidates {
		if IsInternalPath(base, file) {
			continue
		}
		info, err := os.Stat(file)
		if err != nil || info.IsDir() {
			continue
		}

		data, readErr := os.ReadFile(file)
		if readErr != nil {
			continue
		}
		text := strings.ToValidUTF8(string(data), "\uFFFD")

		for number, raw := range splitLinesKeepEmpty(text) {
			if strings.ContainsRune(raw, 0x00) {
				break
			}
			line := StripLineEnding(raw)
			if !pattern.MatchString(line) {
				continue
			}
			if len(matches) >= maxResults {
				truncated = true
				break
			}
			matches = append(matches, GrepMatch{
				Path:       file,
				LineNumber: number + 1,
				Line:       line,
			})
		}
		if truncated {
			break
		}
	}

	reason := ""
	if truncated {
		reason = GrepTruncatedReasonBudget
	}
	return GrepResult{Matches: matches, Truncated: truncated, Reason: reason}
}

// collectCandidates 收集候选文件（排序后）。
func collectCandidates(base string) []string {
	info, err := os.Stat(base)
	if err != nil {
		// 不存在：返回空
		return nil
	}
	if !info.IsDir() {
		return []string{base}
	}

	out := make([]string, 0, 64)
	_ = filepath.WalkDir(base, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		out = append(out, path)
		return nil
	})
	sort.Strings(out)
	return out
}

// MergeGrepResults 合并两个搜索结果（按路径去重）。
//
// 对应 `_grep_both`。**按路径去重而不是按 (路径, 行号)**：
// 同一个文件在两处都存在时，只保留主结果里的那些。
//
// 合并后超过预算要标记截断。
func MergeGrepResults(primary, secondary GrepResult, maxResults int) GrepResult {
	if maxResults <= 0 {
		maxResults = DefaultGrepMaxResults
	}

	merged := make([]GrepMatch, 0, len(primary.Matches)+len(secondary.Matches))
	seen := make(map[string]struct{}, len(primary.Matches))

	for _, match := range primary.Matches {
		merged = append(merged, match)
		seen[match.Path] = struct{}{}
	}
	for _, match := range secondary.Matches {
		if _, exists := seen[match.Path]; exists {
			continue
		}
		merged = append(merged, match)
		if len(merged) >= maxResults {
			return GrepResult{
				Matches:   merged,
				Truncated: true,
				Reason:    GrepTruncatedReasonBudget,
			}
		}
	}

	return GrepResult{
		Matches:   merged,
		Truncated: primary.Truncated,
		Reason:    primary.Reason,
	}
}

// MergeSortedUnique 合并两组路径，去重并排序。
//
// 对应 ls/glob 里的 `sorted(seen)`。
func MergeSortedUnique(groups ...[]string) []string {
	seen := map[string]struct{}{}
	for _, group := range groups {
		for _, item := range group {
			seen[item] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for item := range seen {
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}

// LocalOptions 是本地后端的注入点。
type LocalOptions struct {
	// SafeJoin 把相对路径解析成工作区内的绝对路径。
	SafeJoin func(path string) (string, error)
	// ReadRoots 返回 (影子工作树根, 回退根)。
	//
	// 回退根为空表示没有影子，读取直接用主根。
	ReadRoots func() (string, string)
	// Cache 是行数缓存。
	Cache *TotalLinesCache
}

// LocalBackend 是工作区本地文件系统后端。
//
// 对应 LocalWorkspaceBackend。**安全边界靠注入的 SafeJoin**：
// 这个类型不做路径越界检查，它信任 SafeJoin 已经做过。
type LocalBackend struct {
	options LocalOptions
}

// NewLocalBackend 返回一个本地后端。
func NewLocalBackend(options LocalOptions) *LocalBackend {
	if options.Cache == nil {
		options.Cache = DefaultTotalLinesCache
	}
	return &LocalBackend{options: options}
}

// resolve 解析路径并返回主目标。
func (b *LocalBackend) resolve(path string) (string, error) {
	if b.options.SafeJoin == nil {
		return "", fmt.Errorf("backend has no SafeJoin configured")
	}
	return b.options.SafeJoin(path)
}

// shadowRoots 返回影子读根。
func (b *LocalBackend) shadowRoots() (string, string) {
	if b.options.ReadRoots == nil {
		return "", ""
	}
	return b.options.ReadRoots()
}

// mirrorPath 把主根下的路径映射到影子根。
//
// 对应 _mirror_path。**映射失败返回空**：路径不在主根下时
// 没有对应位置，不该硬凑一个。
func (b *LocalBackend) mirrorPath(target string) string {
	root, fallback := b.shadowRoots()
	if root == "" || fallback == "" {
		return ""
	}
	resolvedRoot, err := filepath.Abs(root)
	if err != nil {
		return ""
	}
	resolvedTarget, err := filepath.Abs(target)
	if err != nil {
		return ""
	}
	relative, err := filepath.Rel(resolvedRoot, resolvedTarget)
	if err != nil {
		return ""
	}
	if strings.HasPrefix(relative, "..") {
		return ""
	}
	return filepath.Join(fallback, relative)
}

// Read 读取文本。
//
// 对应 `read`。**三条分支**：
//
//  1. `limit <= 0` → 读全部文本，不算二进制
//  2. 像二进制 → 明确报错而不是返回乱码
//  3. 否则读窗口
//
// 第 1 条不查二进制是刻意的：调用方要全文时（edit/append）
// 它自己知道在做什么，多余的文件类型检查只会挡住正当用法。
func (b *LocalBackend) Read(path string, offset, limit int) ReadResult {
	target, err := b.resolve(path)
	if err != nil {
		return ErrorResult(path, err.Error())
	}

	info, statErr := os.Stat(target)
	if statErr != nil || info.IsDir() {
		return ReadResult{Path: target, Error: "file not found: " + path}
	}

	if limit <= 0 {
		data, readErr := os.ReadFile(target)
		if readErr != nil {
			return ReadResult{Path: target, Error: readErr.Error()}
		}
		text := strings.ToValidUTF8(string(data), "\uFFFD")
		return ReadResult{
			Path:       target,
			Content:    text,
			TotalLines: len(splitLinesKeepEmpty(text)),
			Offset:     0,
			Limit:      0,
		}
	}

	if LooksBinary(target) {
		return ReadResult{
			Path: target,
			Error: fmt.Sprintf(
				"%s looks like a binary file (NUL byte in its first %d bytes); read_file reads text",
				path, BinaryPeekBytes),
		}
	}

	page, totalLines, windowErr := ReadWindow(target, offset, limit, b.options.Cache)
	if windowErr != nil {
		return ReadResult{Path: target, Error: windowErr.Error()}
	}

	return ReadResult{
		Path:       target,
		Content:    strings.Join(page, "\n"),
		TotalLines: totalLines,
		Offset:     offset,
		Limit:      limit,
		// **用实际读到的行数算，不是 offset+limit**
		Truncated: (offset + len(page)) < totalLines,
	}
}

// ReadBytes 读取二进制。
func (b *LocalBackend) ReadBytes(path string) ReadBytesResult {
	target, err := b.resolve(path)
	if err != nil {
		return ReadBytesResult{Path: path, Error: err.Error()}
	}
	info, statErr := os.Stat(target)
	if statErr != nil || info.IsDir() {
		return ReadBytesResult{Path: target, Error: "file not found: " + path}
	}
	data, readErr := os.ReadFile(target)
	if readErr != nil {
		return ReadBytesResult{Path: target, Error: readErr.Error()}
	}
	return ReadBytesResult{Path: target, Data: data}
}

// Stat 读取元信息。
func (b *LocalBackend) Stat(path string) *FileStat {
	target, err := b.resolve(path)
	if err != nil {
		return nil
	}
	info, statErr := os.Stat(target)
	if statErr != nil {
		return nil
	}
	return &FileStat{
		Path:   target,
		Size:   info.Size(),
		IsFile: !info.IsDir(),
		MTime:  float64(info.ModTime().UnixNano()) / 1e9,
	}
}

// Write 原子写入。
//
// 对应 `write`。**原子性靠「临时文件 + 重命名」**：
// 直接覆盖写在中途崩溃时会留下半个文件，那比没有文件更糟。
func (b *LocalBackend) Write(path, content string) WriteResult {
	target, err := b.resolve(path)
	if err != nil {
		return WriteResult{Path: path, Error: err.Error()}
	}
	if mkErr := os.MkdirAll(filepath.Dir(target), 0o755); mkErr != nil {
		return WriteResult{Path: target, Error: mkErr.Error()}
	}
	data := []byte(content)
	if writeErr := atomicWriteBytes(target, data); writeErr != nil {
		return WriteResult{Path: target, Error: writeErr.Error()}
	}
	return WriteResult{Path: target, BytesWritten: len(data)}
}

// atomicWriteBytes 原子写文件。
func atomicWriteBytes(target string, data []byte) error {
	directory := filepath.Dir(target)
	handle, err := os.CreateTemp(directory, "."+filepath.Base(target)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := handle.Name()

	cleanup := func() {
		_ = handle.Close()
		_ = os.Remove(tmpName)
	}

	if _, writeErr := handle.Write(data); writeErr != nil {
		cleanup()
		return writeErr
	}
	if syncErr := handle.Sync(); syncErr != nil {
		cleanup()
		return syncErr
	}
	if closeErr := handle.Close(); closeErr != nil {
		_ = os.Remove(tmpName)
		return closeErr
	}
	if renameErr := os.Rename(tmpName, target); renameErr != nil {
		_ = os.Remove(tmpName)
		return renameErr
	}
	return nil
}

// Append 追加写入。
func (b *LocalBackend) Append(path, content string) WriteResult {
	target, err := b.resolve(path)
	if err != nil {
		return WriteResult{Path: path, Error: err.Error()}
	}
	if mkErr := os.MkdirAll(filepath.Dir(target), 0o755); mkErr != nil {
		return WriteResult{Path: target, Error: mkErr.Error()}
	}
	handle, openErr := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if openErr != nil {
		return WriteResult{Path: target, Error: openErr.Error()}
	}
	defer func() { _ = handle.Close() }()

	data := []byte(content)
	if _, writeErr := handle.Write(data); writeErr != nil {
		return WriteResult{Path: target, Error: writeErr.Error()}
	}
	return WriteResult{Path: target, BytesWritten: len(data)}
}

// Edit 精确替换。
//
// 对应 `edit`。**全部替换**并返回替换次数。
//
// 找不到时报错而不是静默成功：「没找到」是调用方要处理的
// 真实情况，不是「已经改好了」。
func (b *LocalBackend) Edit(path, oldText, newText string) EditResult {
	target, err := b.resolve(path)
	if err != nil {
		return EditResult{Path: path, Error: err.Error()}
	}

	info, statErr := os.Stat(target)
	if statErr != nil || info.IsDir() {
		return EditResult{Path: target, Error: "file not found: " + path}
	}

	data, readErr := os.ReadFile(target)
	if readErr != nil {
		return EditResult{Path: target, Error: readErr.Error()}
	}
	text := strings.ToValidUTF8(string(data), "\uFFFD")

	occurrences := strings.Count(text, oldText)
	if occurrences == 0 {
		return EditResult{Path: target, Error: "old text not found"}
	}

	replaced := strings.ReplaceAll(text, oldText, newText)
	if writeErr := atomicWriteBytes(target, []byte(replaced)); writeErr != nil {
		return EditResult{Path: target, Error: writeErr.Error()}
	}
	return EditResult{Path: target, Occurrences: occurrences}
}

// Delete 删除文件。
//
// 对应 `delete`。**三种结果**：
//
//  1. 不存在 → 成功但 `Deleted=false`（**不是错误**）
//  2. 是目录 → 报错（只删文件）
//  3. 删除失败 → 报错
//
// 第 1 条是幂等语义：重复删除不该失败。
func (b *LocalBackend) Delete(path string) DeleteResult {
	target, err := b.resolve(path)
	if err != nil {
		return DeleteResult{Path: path, Error: err.Error()}
	}

	info, statErr := os.Stat(target)
	if statErr != nil {
		return DeleteResult{Path: target, Deleted: false}
	}
	if info.IsDir() {
		return DeleteResult{
			Path:  target,
			Error: "path is a directory; delete_file only removes files",
		}
	}
	if removeErr := os.Remove(target); removeErr != nil {
		return DeleteResult{Path: target, Error: removeErr.Error()}
	}
	return DeleteResult{Path: target, Deleted: true}
}

// Ls 列举目录。
//
// 对应 `ls`。**合并主根与影子根**：影子工作区里改动过的文件
// 与真实项目里未改动的文件都要能看到。
func (b *LocalBackend) Ls(path string) LsResult {
	target, err := b.resolve(path)
	if err != nil {
		return LsResult{Error: err.Error()}
	}

	mirror := b.mirrorPath(target)

	mainInfo, mainErr := os.Stat(target)
	mirrorInfo, mirrorErr := os.Stat(mirror)
	hasMirror := mirror != "" && mirrorErr == nil

	if (mainErr != nil) && !hasMirror {
		return LsResult{Error: "path not found: " + path}
	}

	// **文件返回单条**
	if mainErr == nil && !mainInfo.IsDir() {
		return LsResult{Entries: []string{target}}
	}
	if hasMirror && !mirrorInfo.IsDir() {
		return LsResult{Entries: []string{mirror}}
	}

	groups := make([][]string, 0, 2)
	for _, candidate := range []string{target, mirror} {
		if candidate == "" {
			continue
		}
		info, statErr := os.Stat(candidate)
		if statErr != nil || !info.IsDir() {
			continue
		}
		names := make([]string, 0, 16)
		entries, readErr := os.ReadDir(candidate)
		if readErr != nil {
			continue
		}
		for _, entry := range entries {
			names = append(names, filepath.Join(candidate, entry.Name()))
		}
		groups = append(groups, names)
	}

	return LsResult{Entries: MergeSortedUnique(groups...)}
}

// Glob 模式匹配。
//
// 对应 `glob`。同样合并主根与影子根。
func (b *LocalBackend) Glob(pattern, searchPath string) GlobResult {
	base, err := b.resolve(searchPath)
	if err != nil {
		return GlobResult{Error: err.Error()}
	}

	mirror := b.mirrorPath(base)
	groups := make([][]string, 0, 2)

	for _, candidate := range []string{base, mirror} {
		if candidate == "" {
			continue
		}
		if _, statErr := os.Stat(candidate); statErr != nil {
			continue
		}
		joined := filepath.Join(candidate, pattern)
		found, globErr := filepath.Glob(joined)
		if globErr != nil {
			return GlobResult{Error: globErr.Error()}
		}
		groups = append(groups, found)
	}

	return GlobResult{Paths: MergeSortedUnique(groups...)}
}

// Grep 内容搜索。
//
// 对应 `grep`。**编译失败要报错**：非法正则不是「没匹配到」。
func (b *LocalBackend) Grep(pattern, searchPath string, maxResults int) GrepResult {
	base, err := b.resolve(searchPath)
	if err != nil {
		return GrepResult{Error: err.Error()}
	}

	compiled, compileErr := regexp.Compile(pattern)
	if compileErr != nil {
		return GrepResult{Error: "invalid pattern: " + compileErr.Error()}
	}

	mirror := b.mirrorPath(base)
	if mirror == "" {
		return GrepSync(base, compiled, maxResults)
	}

	primary := GrepResult{}
	if _, statErr := os.Stat(base); statErr == nil {
		primary = GrepSync(base, compiled, maxResults)
	}
	secondary := GrepSync(mirror, compiled, maxResults)

	return MergeGrepResults(primary, secondary, maxResults)
}

// SupportsExecution 报告能否执行命令。本后端可以。
func (b *LocalBackend) SupportsExecution() bool { return true }

// LocalExecutor 执行一条命令。
//
// 注入而不是内嵌沙箱调用：执行属于隔离层，不是后端层。
type LocalExecutor func(command string, timeoutSeconds int) ExecuteResult

// localExecutor 是本后端的执行器。
var localExecutor struct {
	mu sync.RWMutex
	fn LocalExecutor
}

// SetLocalExecutor 安装执行器。
func SetLocalExecutor(executor LocalExecutor) {
	localExecutor.mu.Lock()
	defer localExecutor.mu.Unlock()
	localExecutor.fn = executor
}

// Execute 执行命令。
//
// 对应 `execute`。**超时归一**：非正值用默认 120 秒。
func (b *LocalBackend) Execute(command string, timeoutSeconds float64) ExecuteResult {
	localExecutor.mu.RLock()
	executor := localExecutor.fn
	localExecutor.mu.RUnlock()

	if executor == nil {
		return ExecuteResult{Error: "local execution is not configured"}
	}

	timeout := int(timeoutSeconds)
	if timeout <= 0 {
		timeout = LocalDefaultExecuteTimeout
	}
	return executor(command, timeout)
}
