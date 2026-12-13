package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
)

const (
	maxProjectChanges = 2000
	gitTimeout        = 5 * time.Second
)

var (
	errGitMissing = errors.New("git is not installed")
	errGitFailed  = errors.New("git command failed")
)

type ProjectChange struct {
	Path       string `json:"path"`
	OldPath    string `json:"old_path,omitempty"`
	Status     string `json:"status"`
	Staged     bool   `json:"staged"`
	Unstaged   bool   `json:"unstaged"`
	Insertions *int   `json:"insertions,omitempty"`
	Deletions  *int   `json:"deletions,omitempty"`
}

type ProjectChanges struct {
	Repo       bool            `json:"repo"`
	GitMissing bool            `json:"git_missing,omitempty"`
	Branch     string          `json:"branch,omitempty"`
	Head       string          `json:"head,omitempty"`
	Changes    []ProjectChange `json:"changes"`
	Truncated  bool            `json:"truncated"`
}

const gitOutputCap = 8 << 20

type cappedBuffer struct {
	buf       bytes.Buffer
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := gitOutputCap - c.buf.Len(); len(p) > room {
		if room > 0 {
			c.buf.Write(p[:room])
		}
		c.truncated = true
		return len(p), nil
	}
	c.buf.Write(p)
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	s := c.buf.String()
	if !c.truncated {
		return s
	}
	cut := strings.LastIndexAny(s, "\x00\n")
	if cut < 0 {
		return ""
	}
	return s[:cut+1]
}

var gitRun = func(ctx context.Context, dir string, args ...string) (string, error) {
	return gitRunTimeout(ctx, dir, gitTimeout, args...)
}

// gitCmd 造一个 git 子进程（不启动）。
//
// 所有 git spawn 都必须经过这里：桌面壳是 GUI 子系统进程，没有控制台，
// 不隐藏窗口的话每跑一趟 git 就在屏幕上闪一个终端窗口。
// stdout/stderr 由调用方用 cappedBuffer 收走，不继承控制台。
func gitCmd(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	cmd := execwin.Hide(exec.CommandContext(ctx, "git", args...))
	cmd.Dir = dir
	cmd.Env = env
	return cmd
}

func gitRunTimeout(ctx context.Context, dir string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := gitCmd(ctx, dir, gitEnv(), args...)

	var out, errOut cappedBuffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut

	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", errGitMissing
		}
		var execErr *exec.Error
		if errors.As(err, &execErr) && errors.Is(execErr.Err, exec.ErrNotFound) {
			return "", errGitMissing
		}
		if ctx.Err() != nil {
			return out.String(), fmt.Errorf("%w: timed out after %s", errGitFailed, timeout)
		}
		return out.String(), fmt.Errorf("%w: %s", errGitFailed, strings.TrimSpace(errOut.String()))
	}
	return out.String(), nil
}

func gitRunTimeoutEnv(
	ctx context.Context, dir string, timeout time.Duration, extraEnv map[string]string, args ...string,
) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := gitCmd(ctx, dir, gitEnvWith(extraEnv), args...)

	var out, errOut cappedBuffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut

	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return out.String(), errOut.String(), errGitMissing
		}
		var execErr *exec.Error
		if errors.As(err, &execErr) && errors.Is(execErr.Err, exec.ErrNotFound) {
			return out.String(), errOut.String(), errGitMissing
		}
		if ctx.Err() != nil {
			return out.String(), errOut.String(), fmt.Errorf("%w: timed out after %s", errGitFailed, timeout)
		}
		return out.String(), errOut.String(), fmt.Errorf("%w: %s", errGitFailed, strings.TrimSpace(errOut.String()))
	}
	return out.String(), errOut.String(), nil
}

func gitEnvWith(extra map[string]string) []string {
	base := gitEnv()
	if len(extra) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if _, overridden := extra[strings.ToUpper(name)]; overridden {
			continue
		}
		out = append(out, kv)
	}
	for key, value := range extra {
		out = append(out, strings.ToUpper(key)+"="+value)
	}
	return out
}

func gitEnv() []string {
	allowed := map[string]bool{
		"PATH": true, "PATHEXT": true,
		"SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true, "COMSPEC": true,
		"TEMP": true, "TMP": true, "TMPDIR": true,
		"HOME": true, "USERPROFILE": true, "HOMEDRIVE": true, "HOMEPATH": true,
		"XDG_CONFIG_HOME": true, "APPDATA": true, "LOCALAPPDATA": true, "PROGRAMDATA": true,
		"LANG": true, "LC_CTYPE": true, "TERM": true,
	}
	env := make([]string, 0, 24)
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if allowed[strings.ToUpper(name)] {
			env = append(env, kv)
		}
	}
	return append(env,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_PAGER=cat",
		"LC_ALL=C",
	)
}

func gitRead(ctx context.Context, root string, args ...string) (string, error) {
	return gitReadWith(ctx, root, repoFilterOverrides(ctx, root), args...)
}

func gitReadWith(ctx context.Context, root string, overrides []string, args ...string) (string, error) {
	full := make([]string, 0, 16+len(overrides)+len(args))
	full = append(full, staticGitFlags()...)
	full = append(full, overrides...)
	full = append(full, args...)
	return gitRun(ctx, root, full...)
}

func staticGitFlags() []string {
	return []string{
		"--no-optional-locks",
		"-c", "core.quotepath=false",
		"-c", "core.fsmonitor=false",
		"-c", "core.alternateRefsCommand=",
		"-c", "diff.external=",
		"-c", "core.pager=cat",
	}
}

func repoFilterOverrides(ctx context.Context, root string) []string {
	out, err := gitRun(ctx, root, "config", "--local", "--list")
	if err != nil {
		return nil
	}
	names := filterDriverNames(out)
	if len(names) == 0 {
		return nil
	}
	overrides := make([]string, 0, len(names)*6)
	for _, name := range names {
		overrides = append(overrides,
			"-c", "filter."+name+".clean=cat",
			"-c", "filter."+name+".smudge=cat",
			"-c", "filter."+name+".process=",
		)
	}
	return overrides
}

func filterDriverNames(out string) []string {
	seen := map[string]struct{}{}
	names := make([]string, 0, 4)
	for _, line := range strings.Split(out, "\n") {
		key, _, _ := strings.Cut(line, "=")
		rest, ok := strings.CutPrefix(strings.TrimSpace(key), "filter.")
		if !ok {
			continue
		}
		dot := strings.LastIndex(rest, ".")
		if dot <= 0 {
			continue
		}
		name := rest[:dot]
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	return names
}

func parseGitStatusZ(out string) []ProjectChange {
	changes := []ProjectChange{}
	if out == "" {
		return changes
	}
	parts := strings.Split(out, "\x00")
	for i := 0; i < len(parts); i++ {
		entry := parts[i]
		if len(entry) < 4 {
			continue
		}
		x, y := entry[0], entry[1]
		change := ProjectChange{
			Path:     entry[3:],
			Status:   changeLetter(x, y),
			Staged:   x != ' ' && x != '?',
			Unstaged: y != ' ',
		}
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++
			if i < len(parts) {
				change.OldPath = parts[i]
			}
		}
		changes = append(changes, change)
		if len(changes) >= maxProjectChanges {
			return changes
		}
	}
	return changes
}

func changeLetter(x, y byte) string {
	switch {
	case x == '?':
		return "?"
	case x == 'R' || y == 'R':
		return "R"
	case x == 'C' || y == 'C':
		return "C"
	case y != ' ':
		return string(y)
	default:
		return string(x)
	}
}

func addNumstat(changes []ProjectChange, out string) {
	if len(changes) == 0 || out == "" {
		return
	}
	byPath := make(map[string]int, len(changes))
	for i := range changes {
		byPath[changes[i].Path] = i
	}
	for _, line := range strings.Split(out, "\n") {
		first := strings.IndexByte(line, '\t')
		if first < 0 {
			continue
		}
		rest := line[first+1:]
		second := strings.IndexByte(rest, '\t')
		if second < 0 {
			continue
		}
		ins, del, path := line[:first], rest[:second], rest[second+1:]
		at, ok := byPath[path]
		if !ok {
			continue
		}
		if ins == "-" || del == "-" {
			continue
		}
		n, err1 := strconv.Atoi(ins)
		m, err2 := strconv.Atoi(del)
		if err1 != nil || err2 != nil {
			continue
		}
		if changes[at].Insertions == nil {
			changes[at].Insertions = new(int)
			changes[at].Deletions = new(int)
		}
		*changes[at].Insertions += n
		*changes[at].Deletions += m
	}
}

func collectProjectChanges(ctx context.Context, root string) (ProjectChanges, error) {
	empty := ProjectChanges{Repo: false, Changes: []ProjectChange{}}

	overrides := repoFilterOverrides(ctx, root)

	out, err := gitReadWith(ctx, root, overrides, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		if errors.Is(err, errGitMissing) {
			return ProjectChanges{Repo: false, GitMissing: true, Changes: []ProjectChange{}}, nil
		}
		return empty, nil
	}
	if strings.TrimSpace(out) != "true" {
		return empty, nil
	}

	var (
		statusOut, branchOut, headOut string
		statusErr                     error
		wg                            sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		statusOut, statusErr = gitReadWith(ctx, root, overrides, "status", "--porcelain=v1", "-z", "--untracked-files=normal")
	}()
	go func() {
		defer wg.Done()
		branchOut, _ = gitReadWith(ctx, root, overrides, "rev-parse", "--abbrev-ref", "HEAD")
	}()
	go func() {
		defer wg.Done()
		headOut, _ = gitReadWith(ctx, root, overrides, "rev-parse", "--short=8", "HEAD")
	}()
	wg.Wait()

	if statusErr != nil {
		return ProjectChanges{}, statusErr
	}
	changes := parseGitStatusZ(statusOut)

	result := ProjectChanges{Repo: true, Changes: changes}
	result.Truncated = strings.Count(statusOut, "\x00") > len(changes)
	result.Branch = strings.TrimSpace(branchOut)
	result.Head = strings.TrimSpace(headOut)

	if len(changes) == 0 {
		return result, nil
	}

	var worktree, index string
	wg.Add(2)
	go func() {
		defer wg.Done()
		worktree, _ = gitReadWith(ctx, root, overrides, "diff", "--numstat")
	}()
	go func() {
		defer wg.Done()
		index, _ = gitReadWith(ctx, root, overrides, "diff", "--cached", "--numstat")
	}()
	wg.Wait()

	addNumstat(result.Changes, worktree)
	addNumstat(result.Changes, index)
	return result, nil
}

type ProjectDiff struct {
	Repo       bool   `json:"repo"`
	GitMissing bool   `json:"git_missing,omitempty"`
	Path       string `json:"path"`
	Untracked  bool   `json:"untracked,omitempty"`
	Binary     bool   `json:"binary,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	Diff       string `json:"diff"`
}

const (
	maxProjectDiffBytes = 512 << 10
	gitDiffContextLines = "3"
)

func cappedDiff(diff string) (string, bool) {
	if len(diff) <= maxProjectDiffBytes {
		return diff, false
	}
	cut := diff[:maxProjectDiffBytes]
	if at := strings.LastIndexByte(cut, '\n'); at > 0 {
		cut = cut[:at+1]
	}
	return cut, true
}

func collectProjectDiff(ctx context.Context, root, rel string) (ProjectDiff, error) {
	result := ProjectDiff{Path: rel, Diff: ""}

	abs, err := resolveProjectPath(root, rel)
	if err != nil {
		return result, err
	}
	if abs == filepath.Clean(root) {
		return result, errPathNotRelative
	}

	overrides := repoFilterOverrides(ctx, root)
	out, err := gitReadWith(ctx, root, overrides, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		if errors.Is(err, errGitMissing) {
			result.GitMissing = true
		}
		return result, nil
	}
	if strings.TrimSpace(out) != "true" {
		return result, nil
	}
	result.Repo = true

	others, err := gitReadWith(ctx, root, overrides,
		"ls-files", "--others", "--exclude-standard", "-z", "--", rel)
	if err == nil && strings.TrimSpace(others) != "" {
		result.Untracked = true
		return result, nil
	}

	diff, err := gitReadWith(ctx, root, overrides,
		"diff", "--no-ext-diff", "--unified="+gitDiffContextLines, "HEAD", "--", rel)
	if err != nil {
		diff, err = gitReadWith(ctx, root, overrides,
			"diff", "--no-ext-diff", "--unified="+gitDiffContextLines, "--", rel)
		if err != nil {
			return result, err
		}
	}
	if strings.Contains(diff, "Binary files ") {
		result.Binary = true
	}
	result.Diff, result.Truncated = cappedDiff(diff)
	return result, nil
}

func (h *SessionMapHandler) ListProjectDiff(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.requireProject(w, r)
	if !ok {
		return
	}
	rel := clientRelPath(r.URL.Query().Get("path"))
	if rel == "" || rel == "." {
		BadRequest(w, "path is required")
		return
	}
	if loc.Provider == smProviderClient {
		result, err := clientProjectDiff(r, loc, rel)
		if err != nil {
			if errors.Is(err, errPathEscapes) || errors.Is(err, errPathNotRelative) {
				BadRequest(w, "invalid path")
				return
			}
			respondClientGitError(w, err)
			return
		}
		OK(w, result)
		return
	}
	result, err := collectProjectDiff(r.Context(), loc.RootPath, rel)
	if err != nil {
		if errors.Is(err, errPathNotRelative) || errors.Is(err, errPathEscapes) ||
			errors.Is(err, errPathEscapesLink) || errors.Is(err, errPathCannotResolve) {
			BadRequest(w, "invalid path")
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "could not read git diff")
		return
	}
	OK(w, result)
}

func (h *SessionMapHandler) ListProjectChanges(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.requireProject(w, r)
	if !ok {
		return
	}
	if loc.Provider == smProviderClient {
		result, err := clientProjectChanges(r, loc)
		if err != nil {
			respondClientGitError(w, err)
			return
		}
		OK(w, result)
		return
	}
	root := loc.RootPath
	result, err := collectProjectChanges(r.Context(), root)
	if err != nil {
		if errors.Is(err, errGitMissing) {
			OK(w, ProjectChanges{Repo: false, GitMissing: true, Changes: []ProjectChange{}})
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "could not read git changes")
		return
	}
	if result.Changes == nil {
		result.Changes = []ProjectChange{}
	}
	OK(w, result)
}

type ProjectCommit struct {
	SHA     string `json:"sha"`
	Short   string `json:"short"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	Date    string `json:"date"`
}

type ProjectLog struct {
	Repo       bool            `json:"repo"`
	GitMissing bool            `json:"git_missing,omitempty"`
	Branch     string          `json:"branch,omitempty"`
	Upstream   string          `json:"upstream,omitempty"`
	Ahead      int             `json:"ahead"`
	Behind     int             `json:"behind"`
	Commits    []ProjectCommit `json:"commits"`
}

const maxProjectCommits = 100

func collectProjectLog(ctx context.Context, root string, limit int) (ProjectLog, error) {
	result := ProjectLog{Commits: []ProjectCommit{}}
	if limit <= 0 || limit > maxProjectCommits {
		limit = 30
	}
	overrides := repoFilterOverrides(ctx, root)
	out, err := gitReadWith(ctx, root, overrides, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		if errors.Is(err, errGitMissing) {
			result.GitMissing = true
		}
		return result, nil
	}
	if strings.TrimSpace(out) != "true" {
		return result, nil
	}
	result.Repo = true

	if branch, err := gitReadWith(ctx, root, overrides, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		result.Branch = strings.TrimSpace(branch)
	}
	if upstream, err := gitReadWith(ctx, root, overrides,
		"rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"); err == nil {
		result.Upstream = strings.TrimSpace(upstream)
	}
	if result.Upstream != "" {
		if counts, err := gitReadWith(ctx, root, overrides,
			"rev-list", "--left-right", "--count", "@{upstream}...HEAD"); err == nil {
			parts := strings.Fields(counts)
			if len(parts) == 2 {
				result.Behind, _ = strconv.Atoi(parts[0])
				result.Ahead, _ = strconv.Atoi(parts[1])
			}
		}
	}

	logOut, err := gitReadWith(ctx, root, overrides,
		"log", "--no-show-signature", fmt.Sprintf("-n%d", limit),
		"--format=%H%x00%h%x00%an%x00%aI%x00%s")
	if err != nil {
		return result, nil
	}
	result.Commits = parseGitLog(logOut)
	return result, nil
}

// gitLogFormat 是「一次取完提交」用的字段格式：字段之间用 NUL 隔开，
// 提交信息里出现空格/换行都不会把解析搞坏。
const gitLogFormat = "%H%x00%h%x00%an%x00%aI%x00%s"

// notARepoMarker 是 git 对「不是仓库」的判定串。gitEnv() 固定了 LC_ALL=C，
// 所以这句英文是稳定的。
const notARepoMarker = "not a git repository"

// collectProjectCommits 只取「时间线要用的那部分」：仓库标志 + 提交列表。
//
// 与 collectProjectLog 的差别：后者为了 changes/history 还要 branch、upstream、
// ahead/behind，一趟下来是 5～6 条 git 命令（filter 覆盖 + rev-parse ×3 +
// rev-list + log）。时间线（`ProjectTimeline`）的响应体只用到
// repo / git_missing / commits，所以在 GUI 宿主里这 5～6 个控制台进程完全是浪费：
// 这里压成**一次** `git log`，与时间线条目数无关（100 条提交也只跑一次）。
//
// 失败时的判定（保持和旧行为一致，不把仓库当空气）：
//   - git 不存在        → git_missing=true，repo=false；
//   - 不是 git 仓库     → repo=false；
//   - 空仓库/其它失败   → repo=true，提交为空（空仓库 git log 会 fatal，但它确实是仓库）。
//
// 不跑 repoFilterOverrides：`git log` 只读对象库，不触发 clean/smudge 过滤器，
// 也没有 pager/diff.external（staticGitFlags 已清）。
func collectProjectCommits(ctx context.Context, root string, limit int) (ProjectLog, error) {
	result := ProjectLog{Commits: []ProjectCommit{}}
	if limit <= 0 || limit > maxProjectCommits {
		limit = 30
	}
	args := append(staticGitFlags(), "log", "--no-show-signature",
		fmt.Sprintf("-n%d", limit), "--format="+gitLogFormat)
	out, err := gitRun(ctx, root, args...)
	if err != nil {
		switch {
		case errors.Is(err, errGitMissing):
			result.GitMissing = true
		case isNotARepo(err):
			result.Repo = false
		default:
			result.Repo = true
		}
		return result, nil
	}
	result.Repo = true
	result.Commits = parseGitLog(out)
	return result, nil
}

// isNotARepo 判断 git 的失败是不是「这个目录不是仓库」。
func isNotARepo(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), notARepoMarker)
}

func parseGitLog(out string) []ProjectCommit {
	commits := make([]ProjectCommit, 0)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\x00")
		if len(parts) < 5 {
			continue
		}
		commits = append(commits, ProjectCommit{
			SHA: parts[0], Short: parts[1], Author: parts[2], Date: parts[3], Subject: parts[4],
		})
	}
	return commits
}

func (h *SessionMapHandler) ListProjectLog(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.requireProject(w, r)
	if !ok {
		return
	}
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = n
		}
	}
	if loc.Provider == smProviderClient {
		result, err := clientProjectLog(r, loc, limit)
		if err != nil {
			respondClientGitError(w, err)
			return
		}
		OK(w, result)
		return
	}
	result, err := collectProjectLog(r.Context(), loc.RootPath, limit)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "could not read git log")
		return
	}
	OK(w, result)
}

func collectCommitDiff(ctx context.Context, root, sha string) (ProjectDiff, error) {
	result := ProjectDiff{Diff: ""}
	if !validCommitSHA(sha) {
		return result, errPathNotRelative
	}
	overrides := repoFilterOverrides(ctx, root)
	out, err := gitReadWith(ctx, root, overrides, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		if errors.Is(err, errGitMissing) {
			result.GitMissing = true
		}
		return result, nil
	}
	if strings.TrimSpace(out) != "true" {
		return result, nil
	}
	result.Repo = true
	diff, err := gitReadWith(ctx, root, overrides,
		"show", "--no-ext-diff", "--unified="+gitDiffContextLines,
		"--format=", sha, "--")
	if err != nil {
		return result, err
	}
	if strings.Contains(diff, "Binary files ") {
		result.Binary = true
	}
	result.Diff, result.Truncated = cappedDiff(diff)
	return result, nil
}

func validCommitSHA(sha string) bool {
	if len(sha) < 7 || len(sha) > 40 {
		return false
	}
	for _, c := range sha {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func (h *SessionMapHandler) ShowProjectCommit(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.requireProject(w, r)
	if !ok {
		return
	}
	sha := strings.TrimSpace(r.URL.Query().Get("sha"))
	if !validCommitSHA(sha) {
		BadRequest(w, "invalid sha")
		return
	}
	if loc.Provider == smProviderClient {
		result, err := clientCommitDiff(r, loc, sha)
		if err != nil {
			respondClientGitError(w, err)
			return
		}
		OK(w, result)
		return
	}
	result, err := collectCommitDiff(r.Context(), loc.RootPath, sha)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "could not read commit diff")
		return
	}
	OK(w, result)
}
