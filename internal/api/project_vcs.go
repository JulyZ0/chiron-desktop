package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

type ProjectVCS struct {
	Repo       bool   `json:"repo"`
	RepoRoot   string `json:"repo_root,omitempty"`
	OwnRoot    bool   `json:"own_root"`
	GitMissing bool   `json:"git_missing,omitempty"`
}

func projectVCS(ctx context.Context, root string) ProjectVCS {
	out, err := runProjectGit(ctx, root, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		if errors.Is(err, errGitMissing) {
			return ProjectVCS{GitMissing: true}
		}
		return ProjectVCS{}
	}
	if strings.TrimSpace(out) != "true" {
		return ProjectVCS{}
	}

	top, err := runProjectGit(ctx, root, "rev-parse", "--show-toplevel")
	topRoot := strings.TrimSpace(top)
	if err != nil {
		topRoot = ""
	}
	return ProjectVCS{
		Repo:     true,
		RepoRoot: topRoot,
		OwnRoot:  topRoot != "" && sameRootPath(root, topRoot),
	}
}

func initProjectRepo(ctx context.Context, root string) (ProjectVCS, error) {
	cur := projectVCS(ctx, root)
	if cur.GitMissing {
		return cur, errGitMissing
	}
	if cur.Repo {
		return cur, nil
	}
	if _, err := runProjectGit(ctx, root, "init", "-q"); err != nil {
		return cur, err
	}
	return projectVCS(ctx, root), nil
}

func runProjectGit(ctx context.Context, root string, args ...string) (string, error) {
	full := make([]string, 0, 8+len(args))
	full = append(full, staticGitFlags()...)
	full = append(full, args...)
	return gitRun(ctx, root, full...)
}

func (h *SessionMapHandler) GetProjectVCS(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.requireProject(w, r)
	if !ok {
		return
	}
	if loc.Provider == smProviderClient {
		state, err := clientProjectVCS(r, loc)
		if err != nil {
			respondClientGitError(w, err)
			return
		}
		OK(w, state)
		return
	}
	OK(w, projectVCS(r.Context(), loc.RootPath))
}

func (h *SessionMapHandler) InitProjectVCS(w http.ResponseWriter, r *http.Request) {
	loc, ok := h.requireProject(w, r)
	if !ok {
		return
	}
	if loc.Provider == smProviderClient {
		if !deviceWriteAllowed(r.Context(), loc.ID) {
			JSONWithCode(w, http.StatusForbidden, "device_write_required", nil,
				"grant write access to this project before enabling version control")
			return
		}
		state, err := clientInitProjectRepo(r, loc)
		if err != nil {
			if errors.Is(err, errGitMissing) {
				JSONWithCode(w, http.StatusConflict, CodeServiceUnavailable, nil, "git is not installed")
				return
			}
			if errors.Is(err, errGitFailed) {
				logAndRespond(w, err, http.StatusInternalServerError, "could not initialize version control")
				return
			}
			respondClientGitError(w, err)
			return
		}
		if !state.Repo {
			logAndRespond(w, errors.New("git init reported success but directory is still not a work tree"),
				http.StatusInternalServerError, "could not initialize version control")
			return
		}
		OK(w, state)
		return
	}
	root := loc.RootPath
	state, err := initProjectRepo(r.Context(), root)
	if err != nil {
		if errors.Is(err, errGitMissing) {
			JSONWithCode(w, http.StatusConflict, CodeServiceUnavailable, nil, "git is not installed")
			return
		}
		logAndRespond(w, err, http.StatusInternalServerError, "could not initialize version control")
		return
	}
	if !state.Repo {
		logAndRespond(w, errors.New("git init reported success but directory is still not a work tree"),
			http.StatusInternalServerError, "could not initialize version control")
		return
	}
	OK(w, state)
}
