package api


import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const clientGitTimeout = 30 * time.Second

func clientGit(r *http.Request, loc projectLocator, args ...string) (deviceOpResponse, error) {
	if len(args) == 0 {
		return deviceOpResponse{}, errors.New("missing git args")
	}
	full := make([]string, 0, 8+len(args))
	full = append(full, staticGitFlags()...)
	full = append(full, args...)
	resp, err := clientCall(r, loc, deviceOpRequest{
		Op:        "git",
		Path:      loc.RootPath,
		Args:      full,
		TimeoutMS: int(clientGitTimeout / time.Millisecond),
	})
	if err != nil {
		return resp, err
	}
	if resp.Truncated {
		return resp, errors.New("git output truncated")
	}
	return resp, nil
}

func clientGitMissing(resp deviceOpResponse) bool {
	return resp.Code == 127 || strings.Contains(strings.ToLower(resp.Stderr), "git not found")
}

func clientProjectVCS(r *http.Request, loc projectLocator) (ProjectVCS, error) {
	resp, err := clientGit(r, loc, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return ProjectVCS{}, err
	}
	if clientGitMissing(resp) {
		return ProjectVCS{GitMissing: true}, nil
	}
	if resp.Code != 0 || strings.TrimSpace(resp.Stdout) != "true" {
		return ProjectVCS{}, nil
	}

	top, err := clientGit(r, loc, "rev-parse", "--show-toplevel")
	topRoot := ""
	if err == nil && top.Code == 0 {
		topRoot = strings.TrimSpace(top.Stdout)
	}
	return ProjectVCS{
		Repo:     true,
		RepoRoot: topRoot,
		OwnRoot:  topRoot != "" && sameRootPath(loc.RootPath, topRoot),
	}, nil
}

func clientInitProjectRepo(r *http.Request, loc projectLocator) (ProjectVCS, error) {
	cur, err := clientProjectVCS(r, loc)
	if err != nil {
		return ProjectVCS{}, err
	}
	if cur.GitMissing {
		return cur, errGitMissing
	}
	if cur.Repo {
		return cur, nil
	}
	resp, err := clientGit(r, loc, "init", "-q")
	if err != nil {
		return cur, err
	}
	if resp.Code == 127 {
		return cur, errGitMissing
	}
	if resp.Code != 0 {
		return cur, fmt.Errorf("%w: exit %d", errGitFailed, resp.Code)
	}
	return clientProjectVCS(r, loc)
}

func clientProjectChanges(r *http.Request, loc projectLocator) (ProjectChanges, error) {
	result := ProjectChanges{Changes: []ProjectChange{}}
	resp, err := clientGit(r, loc, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return result, err
	}
	if clientGitMissing(resp) {
		result.GitMissing = true
		return result, nil
	}
	if resp.Code != 0 || strings.TrimSpace(resp.Stdout) != "true" {
		return result, nil
	}
	result.Repo = true

	status, err := clientGit(r, loc, "status", "--porcelain=v1", "-z")
	if err != nil {
		return result, err
	}
	if status.Code != 0 {
		return result, fmt.Errorf("%w: status exit %d", errGitFailed, status.Code)
	}
	result.Changes = parseGitStatusZ(status.Stdout)
	if len(result.Changes) >= maxProjectChanges {
		result.Truncated = true
	}

	if br, err := clientGit(r, loc, "symbolic-ref", "--short", "-q", "HEAD"); err == nil && br.Code == 0 {
		result.Branch = strings.TrimSpace(br.Stdout)
	}
	if head, err := clientGit(r, loc, "rev-parse", "--short", "HEAD"); err == nil && head.Code == 0 {
		result.Head = strings.TrimSpace(head.Stdout)
	}
	return result, nil
}

func clientProjectDiff(r *http.Request, loc projectLocator, rel string) (ProjectDiff, error) {
	result := ProjectDiff{Path: rel, Diff: ""}
	rel = clientRelPath(rel)
	if _, ok := joinClientPath(loc.RootPath, rel); !ok {
		return result, errPathEscapes
	}

	resp, err := clientGit(r, loc, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return result, err
	}
	if clientGitMissing(resp) {
		result.GitMissing = true
		return result, nil
	}
	if resp.Code != 0 || strings.TrimSpace(resp.Stdout) != "true" {
		return result, nil
	}
	result.Repo = true

	others, err := clientGit(r, loc, "ls-files", "--others", "--exclude-standard", "-z", "--", rel)
	if err != nil {
		return result, err
	}
	if others.Code == 0 && strings.TrimSpace(others.Stdout) != "" {
		result.Untracked = true
		return result, nil
	}

	diff, err := clientGit(r, loc, "diff", "--no-ext-diff", "--unified="+gitDiffContextLines, "HEAD", "--", rel)
	if err != nil {
		return result, err
	}
	if diff.Code != 0 {
		diff, err = clientGit(r, loc, "diff", "--no-ext-diff", "--unified="+gitDiffContextLines, "--", rel)
		if err != nil {
			return result, err
		}
	}
	if diff.Code != 0 {
		return result, fmt.Errorf("%w: diff exit %d", errGitFailed, diff.Code)
	}
	if strings.Contains(diff.Stdout, "Binary files ") {
		result.Binary = true
	}
	result.Diff, result.Truncated = cappedDiff(diff.Stdout)
	return result, nil
}

func respondClientGitError(w http.ResponseWriter, err error) {
	JSONWithCode(w, http.StatusBadGateway, CodeRequestFailed,
		map[string]interface{}{"reason": err.Error()}, "device git failed")
}

func clientProjectLog(r *http.Request, loc projectLocator, limit int) (ProjectLog, error) {
	result := ProjectLog{Commits: []ProjectCommit{}}
	if limit <= 0 || limit > maxProjectCommits {
		limit = 30
	}
	resp, err := clientGit(r, loc, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return result, err
	}
	if clientGitMissing(resp) {
		result.GitMissing = true
		return result, nil
	}
	if resp.Code != 0 || strings.TrimSpace(resp.Stdout) != "true" {
		return result, nil
	}
	result.Repo = true
	if br, err := clientGit(r, loc, "symbolic-ref", "--short", "-q", "HEAD"); err == nil && br.Code == 0 {
		result.Branch = strings.TrimSpace(br.Stdout)
	}
	if up, err := clientGit(r, loc, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"); err == nil && up.Code == 0 {
		result.Upstream = strings.TrimSpace(up.Stdout)
	}
	if result.Upstream != "" {
		if counts, err := clientGit(r, loc, "rev-list", "--left-right", "--count", "@{upstream}...HEAD"); err == nil && counts.Code == 0 {
			parts := strings.Fields(counts.Stdout)
			if len(parts) == 2 {
				result.Behind, _ = strconv.Atoi(parts[0])
				result.Ahead, _ = strconv.Atoi(parts[1])
			}
		}
	}
	logResp, err := clientGit(r, loc, "log", "--no-show-signature",
		fmt.Sprintf("-n%d", limit), "--format=%H%x00%h%x00%an%x00%aI%x00%s")
	if err != nil {
		return result, err
	}
	if logResp.Code == 0 {
		result.Commits = parseGitLog(logResp.Stdout)
	}
	return result, nil
}

func clientCommitDiff(r *http.Request, loc projectLocator, sha string) (ProjectDiff, error) {
	result := ProjectDiff{Diff: ""}
	if !validCommitSHA(sha) {
		return result, errPathNotRelative
	}
	resp, err := clientGit(r, loc, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return result, err
	}
	if clientGitMissing(resp) {
		result.GitMissing = true
		return result, nil
	}
	if resp.Code != 0 || strings.TrimSpace(resp.Stdout) != "true" {
		return result, nil
	}
	result.Repo = true
	diff, err := clientGit(r, loc, "show", "--no-ext-diff",
		"--unified="+gitDiffContextLines, "--format=", sha, "--")
	if err != nil {
		return result, err
	}
	if diff.Code != 0 {
		return result, fmt.Errorf("%w: show exit %d", errGitFailed, diff.Code)
	}
	if strings.Contains(diff.Stdout, "Binary files ") {
		result.Binary = true
	}
	result.Diff, result.Truncated = cappedDiff(diff.Stdout)
	return result, nil
}
