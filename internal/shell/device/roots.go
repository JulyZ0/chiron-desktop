// roots.go 迁移 approved-roots.cjs：项目根白名单的规范化、筛选与落地存储。
//
// 这是本组唯一一处「决定哪些目录可以被读写」的地方，因此实现上比源文件更保守：
//
//   - 所有比较先规范化（verbatim 前缀、分隔符、大小写、8.3 短名、符号链接），
//     Windows 上大小写不敏感 —— 见 compareKey / canonicalizeDir；
//   - 筛选（screenRootCandidate）与加载（load）两道关都跑结构检查：手工改
//     approved-roots.json 塞进去的盘根不会被当成合法白名单（源实现只在 grant
//     时筛选，load 时只查「绝对且非 UNC」）；
//   - 任何一步失败都返回拒绝，没有「路径不存在就放行」「解析失败退回默认根」的分支。
package device

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// 与源实现一致的两个常量。
const (
	approvedRootsFileName = "approved-roots.json"
	maxApprovedRoots      = 64
)

// RootScreen 是 screenRootCandidate 的返回面。
//
// Reason 取值与 approved-roots.cjs 逐字一致，前端与 main.cjs 的映射表按它分派文案：
// empty-root / unc-root / root-not-absolute / root-missing / root-not-dir / root-too-broad。
type RootScreen struct {
	OK      bool   `json:"ok"`
	Root    string `json:"root,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// rootScreenError 让 grant 抛出带 reason 的错误（对应源实现 err.reason）。
type rootScreenError struct {
	Reason  string
	Message string
}

func (e *rootScreenError) Error() string { return e.Message }

// ── 路径规范化 ──────────────────────────────────────────────────────────────

// stripWindowsVerbatim 对应 approved-roots.cjs stripWindowsVerbatim：
// 去掉 \\?\ 与 \\.\ 前缀，UNC 的 verbatim 形式还原成 \\server\share。
func stripWindowsVerbatim(p string) string {
	value := p
	switch {
	case strings.HasPrefix(value, `\\?\UNC\`):
		return `\\` + value[len(`\\?\UNC\`):]
	case strings.HasPrefix(value, `\\?\`), strings.HasPrefix(value, `\\.\`):
		return value[4:]
	}
	return value
}

// canonicalizeDir 对应 approved-roots.cjs canonicalizeDir。
//
// realpath 那一半用 filepath.EvalSymlinks：实测在 Windows 上它同时解决
// 8.3 短名（C:\PROGRA~1 → C:\Program Files）、大小写与符号链接，
// 与 fs.realpathSync.native 的语义对齐。
//
// 失败时（路径不存在）**逐级解析已存在的前缀**，而不是直接退回 Abs。
//
// 这个区别是安全关键：一个不存在的 `base/link/newdir` 里 `link` 是
// 指向根外的符号链接时，纯字符串的 Abs 会让 isWithin 判为「在根内」，
// 而后续按这个路径**创建目录**会落到根外。
//
// 本修法在本仓已是第四份独立实现（skill/store.go 的
// resolveForContainment、isolation/shadowlazy.go 的 shadowResolve、
// subagent/scheduler.go 的 resolveExistingPrefix）——第五份出现时
// 该提取成共享函数。
func canonicalizeDir(input string) string {
	raw := stripWindowsVerbatim(strings.TrimSpace(input))
	if raw == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(raw); err == nil {
		return stripWindowsVerbatim(resolved)
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return ""
	}
	return stripWindowsVerbatim(resolveExistingDirPrefix(abs))
}

// resolveExistingDirPrefix 解析路径里已存在的部分。
//
// **从最深一级向上找第一个能解析的祖先**，解析它，再把剩余部分拼回。
// 一条路径的末几段不存在时，它的符号链接风险全部集中在**已存在的那段**
// ——那正是要解析的地方。
func resolveExistingDirPrefix(absolute string) string {
	remaining := make([]string, 0, 8)
	current := absolute
	for {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			for i := len(remaining) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, remaining[i])
			}
			return resolved
		}
		parent := filepath.Dir(current)
		if parent == current {
			// **一路到根都解析不了**：退回原值
			return absolute
		}
		remaining = append(remaining, filepath.Base(current))
		current = parent
	}
}

// compareKey 对应 approved-roots.cjs compareKey：分隔符统一成 /、去尾斜杠、按平台折叠大小写。
func compareKey(p string) string {
	value := strings.ReplaceAll(stripWindowsVerbatim(p), `\`, "/")
	value = strings.TrimRight(value, "/")
	if value == "" {
		return ""
	}
	if caseInsensitiveFS() {
		value = strings.ToLower(value)
	}
	return value
}

// caseInsensitiveFS 对应源实现的 `process.platform === 'win32' || 'darwin'`。
func caseInsensitiveFS() bool { return runtime.GOOS == "windows" || runtime.GOOS == "darwin" }

// isWithin 对应 approved-roots.cjs isWithin：root 自身算「在内」，子路径必须带分隔符前缀。
//
// 键为空时返回 false（失败即拒绝）；root 与 target 都先过 compareKey，
// 所以 `C:\a\b` 与 `c:/A/B/` 是同一个键，而 `C:\a` 不会误匹配 `C:\ab`。
func isWithin(root, target string) bool {
	r := compareKey(root)
	t := compareKey(target)
	if r == "" || t == "" {
		return false
	}
	if t == r {
		return true
	}
	return strings.HasPrefix(t, r+"/")
}

// isUncPath 对应 approved-roots.cjs isUncPath：verbatim 剥离后再判，统一斜杠前判一次。
func isUncPath(p string) bool {
	value := stripWindowsVerbatim(strings.TrimSpace(p))
	return strings.HasPrefix(value, `\\`) || strings.HasPrefix(value, "//")
}

// isVolumeRoot 判断 p 是不是盘根或文件系统根（`C:\`、`/`）。
//
// 源实现用 `path.parse(canonical).root === canonical` 加 `length <= 3` 两条判定，
// 这里用 VolumeName 表达同一件事，且不依赖运行时平台分支。
func isVolumeRoot(canonical string) bool {
	if canonical == "" {
		return false
	}
	volume := filepath.VolumeName(canonical)
	if volume == "" {
		return canonical == string(filepath.Separator) || canonical == "/"
	}
	rest := strings.TrimPrefix(canonical, volume)
	return rest == "" || rest == `\` || rest == "/"
}

// ── 筛选 ────────────────────────────────────────────────────────────────────

// screenRootCandidate 对应 approved-roots.cjs screenRootCandidate。
//
// 顺序与源实现一致：空 → UNC → 非绝对 → 规范化 → 存在性 → 目录 → 盘根。
// 每一步失败都返回 ok:false，没有隐式放行。
func screenRootCandidate(input string) RootScreen {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return RootScreen{Reason: "empty-root", Message: "项目根为空"}
	}
	if isUncPath(raw) {
		return RootScreen{Reason: "unc-root", Message: "不接受 UNC / 网络共享作为项目根"}
	}
	if !filepath.IsAbs(raw) {
		return RootScreen{Reason: "root-not-absolute", Message: "项目根必须是绝对路径"}
	}
	canonical := canonicalizeDir(raw)
	if canonical == "" {
		return RootScreen{Reason: "empty-root", Message: "项目根为空"}
	}
	info, err := os.Stat(canonical)
	if err != nil {
		return RootScreen{Reason: "root-missing", Message: "项目根不存在"}
	}
	if !info.IsDir() {
		return RootScreen{Reason: "root-not-dir", Message: "项目根不是目录"}
	}
	if isVolumeRoot(canonical) {
		return RootScreen{Reason: "root-too-broad", Message: "项目根不能是盘根或文件系统根"}
	}
	return RootScreen{OK: true, Root: canonical}
}

// isSaneStoredRoot 是 load 阶段的第二道关（源实现没有这一道）。
//
// grant 时的筛选依赖目录真实存在，因此这里只否掉「结构上就不该出现在白名单里」
// 的值：非绝对、UNC、盘根。这样既不会因为 U 盘临时离线而悄悄丢弃授权，
// 也不会让手工写入的 `C:\` 变成覆盖全盘的根。
func isSaneStoredRoot(root string) bool {
	if root == "" || !filepath.IsAbs(root) || isUncPath(root) {
		return false
	}
	return !isVolumeRoot(canonicalizeDir(root))
}

// ── 白名单存储 ──────────────────────────────────────────────────────────────

// approvedRootEntry 是 approved-roots.json 里的单条记录（字段名不能改：改了等于丢授权）。
type approvedRootEntry struct {
	Root    string `json:"root"`
	AddedAt int64  `json:"addedAt"`
}

// approvedRootsPayload 对应持久化文件的 {version, roots} 形状。
type approvedRootsPayload struct {
	Version int                 `json:"version"`
	Roots   []approvedRootEntry `json:"roots"`
}

// rootStore 是 createApprovedRoots 的 Go 形态。
//
// 与源实现的差别只有一处：persist 失败时 grant 返回错误，而不是「内存里记上、
// 盘上没写、调用方却拿到 ok:true」。那是 approved-roots.cjs 的真实缺陷，
// 见 2d 报告的缺陷清单（grant 忽略 persist 的返回值）。
type rootStore struct {
	mu     sync.Mutex
	dir    string
	file   string
	roots  []approvedRootEntry
	loaded bool
	log    logFn
}

// logFn 对应源实现注入的 log(level, message)。
type logFn func(level, message string)

func newRootStore(dir string, log logFn) *rootStore {
	if log == nil {
		log = func(string, string) {}
	}
	store := &rootStore{dir: strings.TrimSpace(dir), log: log}
	if store.dir != "" {
		store.file = filepath.Join(store.dir, approvedRootsFileName)
	}
	return store
}

// load 对应 approved-roots.cjs load：读不出来就是空列表，不保留成「未初始化」。
func (s *rootStore) load() []approvedRootEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

func (s *rootStore) loadLocked() []approvedRootEntry {
	if s.loaded {
		return s.roots
	}
	s.loaded = true
	s.roots = nil
	if s.file == "" {
		return s.roots
	}
	raw, err := os.ReadFile(s.file)
	if err != nil {
		return s.roots
	}
	var payload approvedRootsPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		s.log("warn", "批准根文件解析失败，按空列表处理："+err.Error())
		return s.roots
	}
	for _, item := range payload.Roots {
		if len(s.roots) >= maxApprovedRoots {
			break
		}
		if item.Root == "" {
			continue
		}
		if !isSaneStoredRoot(item.Root) {
			s.log("warn", "批准根文件里有非法条目，已忽略："+item.Root)
			continue
		}
		s.roots = append(s.roots, approvedRootEntry{Root: item.Root, AddedAt: item.AddedAt})
	}
	return s.roots
}

// persist 对应 approved-roots.cjs persist：先写临时文件再 rename，权限 0600。
func (s *rootStore) persistLocked() error {
	if s.dir == "" {
		return nil
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		s.log("warn", "批准根持久化失败："+err.Error())
		return err
	}
	payload := approvedRootsPayload{Version: 1, Roots: s.roots}
	if payload.Roots == nil {
		payload.Roots = []approvedRootEntry{}
	}
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		s.log("warn", "批准根持久化失败："+err.Error())
		return err
	}
	tmp := s.file + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		s.log("warn", "批准根持久化失败："+err.Error())
		return err
	}
	if err := os.Rename(tmp, s.file); err != nil {
		_ = os.Remove(tmp)
		s.log("warn", "批准根持久化失败："+err.Error())
		return err
	}
	return nil
}

// list 对应 approvedRoots.list：只回根字符串，顺序与文件一致。
func (s *rootStore) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.loadLocked()
	out := make([]string, 0, len(entries))
	for _, item := range entries {
		out = append(out, item.Root)
	}
	return out
}

// grant 对应 approvedRoots.grant：先筛选，再去重，再落盘。
func (s *rootStore) grant(candidate string) (string, error) {
	screened := screenRootCandidate(candidate)
	if !screened.OK {
		return "", &rootScreenError{Reason: screened.Reason, Message: screened.Message}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.loadLocked()
	key := compareKey(screened.Root)
	for _, item := range entries {
		if compareKey(item.Root) == key {
			return screened.Root, nil
		}
	}
	if len(entries) >= maxApprovedRoots {
		return "", &rootScreenError{Reason: "too-many-roots", Message: "批准的项目根过多"}
	}
	s.roots = append(entries, approvedRootEntry{Root: screened.Root, AddedAt: nowMillis()})
	if err := s.persistLocked(); err != nil {
		// 回滚内存，避免「本次运行能用、重启后消失」的假授权。
		s.roots = entries
		return "", &rootScreenError{Reason: "persist-failed", Message: "批准的项目根保存失败"}
	}
	return screened.Root, nil
}

// revoke 对应 approvedRoots.revoke：命中才落盘，未命中返回 false。
func (s *rootStore) revoke(candidate string) bool {
	key := compareKey(canonicalizeDir(candidate))
	if key == "" {
		key = compareKey(candidate)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.loadLocked()
	next := make([]approvedRootEntry, 0, len(entries))
	for _, item := range entries {
		if compareKey(item.Root) == key {
			continue
		}
		next = append(next, item)
	}
	if len(next) == len(entries) {
		return false
	}
	s.roots = next
	if err := s.persistLocked(); err != nil {
		s.roots = entries
		return false
	}
	return true
}

// covers 对应 approvedRoots.covers：目标必须在某个批准根内部（含根本身）。
func (s *rootStore) covers(target string) bool { return s.rootFor(target) != "" }

// rootFor 对应 approvedRoots.rootFor：返回命中的批准根，未命中返回空串。
func (s *rootStore) rootFor(target string) string {
	canonical := canonicalizeDir(target)
	if canonical == "" {
		return ""
	}
	for _, item := range s.load() {
		if isWithin(item.Root, canonical) {
			return item.Root
		}
	}
	return ""
}
