package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/auth"
	"github.com/JulyZ0/chiron-desktop/internal/db"
	"github.com/redis/go-redis/v9"
)

var errGitWriteBusy = errors.New("another git write is in progress for this project")

const gitWriteLockTTL = 45 * time.Second

var (
	localGitLocksMu sync.Mutex
	localGitLocks   = make(map[string]*localGitLock)
)

type localGitLock struct {
	mu   sync.Mutex
	refs int
}

func acquireLocalGitLock(projectID string) (func(), error) {
	localGitLocksMu.Lock()
	entry, ok := localGitLocks[projectID]
	if !ok {
		entry = &localGitLock{}
		localGitLocks[projectID] = entry
	}
	entry.refs++
	localGitLocksMu.Unlock()

	if !entry.mu.TryLock() {
		dropLocalGitLockRef(projectID, entry)
		return nil, errGitWriteBusy
	}
	return func() {
		entry.mu.Unlock()
		dropLocalGitLockRef(projectID, entry)
	}, nil
}

func dropLocalGitLockRef(projectID string, entry *localGitLock) {
	localGitLocksMu.Lock()
	defer localGitLocksMu.Unlock()
	entry.refs--
	if entry.refs <= 0 && localGitLocks[projectID] == entry {
		delete(localGitLocks, projectID)
	}
}

const releaseGitLockLua = `if redis.call("get", KEYS[1]) == ARGV[1] then
  return redis.call("del", KEYS[1])
end
return 0`

func acquireProjectGitLock(ctx context.Context, projectID string) (func(), error) {
	return acquireProjectGitLockTTL(ctx, projectID, gitWriteLockTTL)
}

func acquireProjectGitLockTTL(ctx context.Context, projectID string, ttl time.Duration) (func(), error) {
	if ttl <= 0 {
		ttl = gitWriteLockTTL
	}
	if db.Redis == nil {
		return acquireLocalGitLock(projectID)
	}
	key := db.RedisKey("git:write:lock:" + projectID)
	token := newUUID()
	res := db.Redis.Do(ctx, "SET", key, token, "NX", "PX",
		int64(ttl/time.Millisecond))
	if err := res.Err(); err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, errGitWriteBusy
		}
		return nil, err
	}
	return func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = db.Redis.Eval(releaseCtx, releaseGitLockLua, []string{key}, token).Err()
	}, nil
}

func projectHasActiveRuns(ctx context.Context, projectID string) (bool, error) {
	if db.GlobalDBManager == nil {
		return false, nil
	}
	row, err := db.GlobalDBManager.FetchOne(ctx,
		`SELECT 1 AS active
		   FROM agent_runs r
		   JOIN session_map_nodes n ON n.session_id = r.session_id
		  WHERE n.workspace_id = $1 AND n.edge_kind = 'project'
		    AND r.status IN ('running', 'checkpointed', 'resuming')
		  LIMIT 1`, projectID)
	if err != nil {
		return false, err
	}
	return row != nil, nil
}

type gitPathsRequest struct {
	Paths []string `json:"paths"`
	All   bool     `json:"all"`
}

func (h *SessionMapHandler) StageProjectGit(w http.ResponseWriter, r *http.Request) {
	h.projectGitIndexAction(w, r, true)
}

func (h *SessionMapHandler) UnstageProjectGit(w http.ResponseWriter, r *http.Request) {
	h.projectGitIndexAction(w, r, false)
}

func (h *SessionMapHandler) beginProjectGitWrite(w http.ResponseWriter, r *http.Request) (projectLocator, func(), bool) {
	return h.beginProjectGitWriteTTL(w, r, gitWriteLockTTL)
}

func (h *SessionMapHandler) beginProjectGitWriteTTL(
	w http.ResponseWriter, r *http.Request, ttl time.Duration,
) (projectLocator, func(), bool) {
	loc, ok := h.requireProject(w, r)
	if !ok {
		return projectLocator{}, nil, false
	}
	if loc.Provider == smProviderClient {
		JSONWithCode(w, http.StatusConflict, CodeGitClientUnsupported, nil,
			"git write operations are not supported for device projects")
		return projectLocator{}, nil, false
	}
	if !projectVCS(r.Context(), loc.RootPath).Repo {
		JSONWithCode(w, http.StatusConflict, CodeGitNotRepo, nil,
			"project is not a git work tree")
		return projectLocator{}, nil, false
	}
	active, err := projectHasActiveRuns(r.Context(), loc.ID)
	if err != nil {
		logAndRespond(w, err, http.StatusServiceUnavailable, ErrDBUnavailable)
		return projectLocator{}, nil, false
	}
	if active {
		JSONWithRetryable(w, http.StatusConflict, CodeGitBusy, nil,
			"an agent run is still active for this project", true)
		return projectLocator{}, nil, false
	}
	release, err := acquireProjectGitLockTTL(r.Context(), loc.ID, ttl)
	if err != nil {
		if errors.Is(err, errGitWriteBusy) {
			JSONWithRetryable(w, http.StatusConflict, CodeGitBusy, nil,
				"another git write is in progress for this project", true)
			return projectLocator{}, nil, false
		}
		logAndRespond(w, err, http.StatusServiceUnavailable, ErrDBUnavailable)
		return projectLocator{}, nil, false
	}
	return loc, release, true
}

func (h *SessionMapHandler) projectGitIndexAction(w http.ResponseWriter, r *http.Request, stage bool) {
	loc, release, ok := h.beginProjectGitWrite(w, r)
	if !ok {
		return
	}
	defer release()

	var body gitPathsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
		BadRequest(w, "invalid request body")
		return
	}
	if !body.All && len(body.Paths) == 0 {
		JSONWithCode(w, http.StatusBadRequest, CodeInvalidRequest, nil,
			"paths or all is required")
		return
	}

	before, err := collectProjectChanges(r.Context(), loc.RootPath)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "could not read git changes")
		return
	}

	paths, err := gitIndexPaths(body, before, stage)
	if err != nil {
		JSONWithCode(w, http.StatusBadRequest, CodeInvalidRequest, nil, err.Error())
		return
	}

	if stage {
		err = stageGitPaths(r.Context(), loc.RootPath, paths)
	} else {
		err = unstageGitPaths(r.Context(), loc.RootPath, paths)
	}
	if err != nil {
		switch {
		case errors.Is(err, errGitMissing):
			JSONWithCode(w, http.StatusConflict, CodeServiceUnavailable, nil, "git is not installed")
		case errors.Is(err, errGitFailed):
			logAndRespond(w, err, http.StatusInternalServerError, "git index operation failed")
		default:
			logAndRespond(w, err, http.StatusInternalServerError, "git index operation failed")
		}
		return
	}

	after, err := collectProjectChanges(r.Context(), loc.RootPath)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "could not read git changes")
		return
	}

	if claims := auth.GetClaims(r.Context()); claims != nil {
		action := "project.git.stage"
		if !stage {
			action = "project.git.unstage"
		}
		db.AuditLog(r.Context(), claims.UserID, smTenantID(claims), action,
			"session_map_workspaces:"+loc.ID,
			fmt.Sprintf("files=%d", len(paths)), r.RemoteAddr,
			map[string]interface{}{"project_id": loc.ID, "file_count": len(paths)})
	}
	OK(w, after)
}

func gitIndexPaths(body gitPathsRequest, changes ProjectChanges, stage bool) ([]string, error) {
	if body.All {
		paths := make([]string, 0, len(changes.Changes))
		for _, change := range changes.Changes {
			if !stage && !change.Staged {
				continue
			}
			if change.Path != "" {
				paths = append(paths, change.Path)
			}
		}
		if len(paths) == 0 {
			return nil, errors.New("nothing to stage")
		}
		return paths, nil
	}
	if stage {
		return allowedGitPaths(body.Paths, changes)
	}
	staged := ProjectChanges{Changes: make([]ProjectChange, 0, len(changes.Changes))}
	for _, change := range changes.Changes {
		if change.Staged {
			staged.Changes = append(staged.Changes, change)
		}
	}
	return allowedGitPaths(body.Paths, staged)
}

func stageGitPaths(ctx context.Context, root string, paths []string) error {
	args := append([]string{"add", "-A"}, gitPathsArgs(paths)...)
	_, err := gitWrite(ctx, root, args...)
	return err
}

func unstageGitPaths(ctx context.Context, root string, paths []string) error {
	args := append([]string{"reset", "-q"}, gitPathsArgs(paths)...)
	_, err := gitWrite(ctx, root, args...)
	return err
}

type gitCommitRequest struct {
	Message string `json:"message"`
}

type GitCommitResult struct {
	CommitSHA string         `json:"commit_sha"`
	Changes   ProjectChanges `json:"changes"`
}

func (h *SessionMapHandler) CommitProjectGit(w http.ResponseWriter, r *http.Request) {
	loc, release, ok := h.beginProjectGitWrite(w, r)
	if !ok {
		return
	}
	defer release()

	var body gitCommitRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&body); err != nil {
		BadRequest(w, "invalid request body")
		return
	}
	message := strings.TrimSpace(body.Message)
	if message == "" {
		JSONWithCode(w, http.StatusBadRequest, CodeInvalidRequest, nil,
			"commit message is required")
		return
	}
	if len(message) > 5000 {
		JSONWithCode(w, http.StatusBadRequest, CodeInvalidRequest, nil,
			"commit message is too long")
		return
	}

	before, err := collectProjectChanges(r.Context(), loc.RootPath)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "could not read git changes")
		return
	}
	staged := 0
	for _, change := range before.Changes {
		if change.Staged {
			staged++
		}
	}
	if staged == 0 {
		JSONWithCode(w, http.StatusBadRequest, CodeInvalidRequest, nil,
			"nothing is staged; stage files before committing")
		return
	}

	sha, err := commitStagedPaths(r.Context(), loc.RootPath, message)
	if err != nil {
		switch {
		case errors.Is(err, errGitMissing):
			JSONWithCode(w, http.StatusConflict, CodeServiceUnavailable, nil, "git is not installed")
		case errors.Is(err, errGitFailed):
			logAndRespond(w, err, http.StatusInternalServerError, "git commit failed")
		default:
			logAndRespond(w, err, http.StatusInternalServerError, "git commit failed")
		}
		return
	}

	after, err := collectProjectChanges(r.Context(), loc.RootPath)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "could not read git changes")
		return
	}
	if claims := auth.GetClaims(r.Context()); claims != nil {
		db.AuditLog(r.Context(), claims.UserID, smTenantID(claims), "project.git.commit",
			"session_map_workspaces:"+loc.ID,
			fmt.Sprintf("sha=%s files=%d", sha, staged), r.RemoteAddr,
			map[string]interface{}{"project_id": loc.ID, "file_count": staged, "commit_sha": sha})
	}
	OK(w, GitCommitResult{CommitSHA: sha, Changes: after})
}

func commitStagedPaths(ctx context.Context, root, message string) (string, error) {
	if strings.TrimSpace(message) == "" {
		return "", errors.New("commit message is required")
	}
	if _, err := gitWrite(ctx, root, "commit", "-m", message); err != nil {
		return "", err
	}
	sha, err := gitRead(ctx, root, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(sha), nil
}

type gitDiscardRequest struct {
	Paths []string `json:"paths"`
}

func (h *SessionMapHandler) DiscardProjectGit(w http.ResponseWriter, r *http.Request) {
	loc, release, ok := h.beginProjectGitWrite(w, r)
	if !ok {
		return
	}
	defer release()

	var body gitDiscardRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
		BadRequest(w, "invalid request body")
		return
	}
	if len(body.Paths) == 0 {
		JSONWithCode(w, http.StatusBadRequest, CodeInvalidRequest, nil, "paths is required")
		return
	}

	before, err := collectProjectChanges(r.Context(), loc.RootPath)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "could not read git changes")
		return
	}
	discardable := ProjectChanges{}
	for _, change := range before.Changes {
		if change.Unstaged && change.Status != "?" {
			discardable.Changes = append(discardable.Changes, change)
		}
	}
	paths, err := allowedGitPaths(body.Paths, discardable)
	if err != nil {
		JSONWithCode(w, http.StatusBadRequest, CodeInvalidRequest, nil,
			"only unstaged tracked files can be discarded")
		return
	}

	if err := discardUnstagedPaths(r.Context(), loc.RootPath, paths); err != nil {
		switch {
		case errors.Is(err, errGitMissing):
			JSONWithCode(w, http.StatusConflict, CodeServiceUnavailable, nil, "git is not installed")
		default:
			logAndRespond(w, err, http.StatusInternalServerError, "git discard failed")
		}
		return
	}

	after, err := collectProjectChanges(r.Context(), loc.RootPath)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "could not read git changes")
		return
	}
	if claims := auth.GetClaims(r.Context()); claims != nil {
		db.AuditLog(r.Context(), claims.UserID, smTenantID(claims), "project.git.discard",
			"session_map_workspaces:"+loc.ID,
			fmt.Sprintf("files=%d", len(paths)), r.RemoteAddr,
			map[string]interface{}{"project_id": loc.ID, "file_count": len(paths)})
	}
	OK(w, after)
}

func discardUnstagedPaths(ctx context.Context, root string, paths []string) error {
	args := []string{
		"stash", "push", "--keep-index",
		"-m", fmt.Sprintf("chiron-discard:%d", time.Now().Unix()),
	}
	args = append(args, gitPathsArgs(paths)...)
	_, err := gitWrite(ctx, root, args...)
	return err
}

type GitBranches struct {
	Branches []string `json:"branches"`
	Current  string   `json:"current"`
}

func (h *SessionMapHandler) ListProjectGitBranches(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.requireProject(w, r)
	if !ok {
		return
	}
	if loc.Provider == smProviderClient {
		JSONWithCode(w, http.StatusConflict, CodeGitClientUnsupported, nil,
			"git branches are not supported for device projects")
		return
	}
	if !projectVCS(r.Context(), loc.RootPath).Repo {
		JSONWithCode(w, http.StatusConflict, CodeGitNotRepo, nil, "project is not a git work tree")
		return
	}
	branches, err := listGitBranches(r.Context(), loc.RootPath)
	if err != nil {
		if errors.Is(err, errGitMissing) {
			JSONWithCode(w, http.StatusConflict, CodeServiceUnavailable, nil, "git is not installed")
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "could not list branches")
		return
	}
	OK(w, branches)
}

func listGitBranches(ctx context.Context, root string) (GitBranches, error) {
	out, err := gitRead(ctx, root, "for-each-ref", "--format=%(refname:short)", "refs/heads")
	if err != nil {
		return GitBranches{}, err
	}
	branches := make([]string, 0, 8)
	for _, line := range strings.Split(out, "\n") {
		if name := strings.TrimSpace(line); name != "" {
			branches = append(branches, name)
		}
	}
	current, _ := gitRead(ctx, root, "symbolic-ref", "--short", "-q", "HEAD")
	return GitBranches{Branches: branches, Current: strings.TrimSpace(current)}, nil
}

type gitBranchRequest struct {
	Action string `json:"action"`
	Name   string `json:"name"`
	From   string `json:"from"`
}

func (h *SessionMapHandler) BranchProjectGit(w http.ResponseWriter, r *http.Request) {
	loc, release, ok := h.beginProjectGitWrite(w, r)
	if !ok {
		return
	}
	defer release()

	var body gitBranchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body); err != nil {
		BadRequest(w, "invalid request body")
		return
	}
	action := strings.TrimSpace(body.Action)
	name := strings.TrimSpace(body.Name)
	if name == "" || (action != "create" && action != "switch") {
		JSONWithCode(w, http.StatusBadRequest, CodeInvalidRequest, nil,
			"action (create|switch) and name are required")
		return
	}
	if _, err := gitRead(r.Context(), loc.RootPath, "check-ref-format", "--branch", name); err != nil {
		JSONWithCode(w, http.StatusBadRequest, CodeInvalidRequest, nil, "invalid branch name")
		return
	}

	if action == "switch" {
		changes, err := collectProjectChanges(r.Context(), loc.RootPath)
		if err != nil {
			logAndRespond(w, err, http.StatusInternalServerError, "could not read git changes")
			return
		}
		if len(changes.Changes) > 0 {
			JSONWithCode(w, http.StatusConflict, CodeGitDirty, nil,
				"working tree is not clean; commit or discard changes before switching branches")
			return
		}
	}

	var err error
	if action == "switch" {
		_, err = gitWrite(r.Context(), loc.RootPath, "switch", name)
	} else {
		args := []string{"branch", name}
		if from := strings.TrimSpace(body.From); from != "" {
			args = append(args, from)
		}
		_, err = gitWrite(r.Context(), loc.RootPath, args...)
	}
	if err != nil {
		if errors.Is(err, errGitMissing) {
			JSONWithCode(w, http.StatusConflict, CodeServiceUnavailable, nil, "git is not installed")
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "git branch operation failed")
		return
	}

	branches, err := listGitBranches(r.Context(), loc.RootPath)
	if err != nil {
		logAndRespond(w, err, http.StatusInternalServerError, "could not list branches")
		return
	}
	if claims := auth.GetClaims(r.Context()); claims != nil {
		db.AuditLog(r.Context(), claims.UserID, smTenantID(claims), "project.git.branch",
			"session_map_workspaces:"+loc.ID,
			action+"="+name, r.RemoteAddr,
			map[string]interface{}{"project_id": loc.ID, "action": action, "branch": name})
	}
	OK(w, branches)
}
