package api

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	gitWriteTimeout  = 30 * time.Second
	gitWriteMaxPaths = 500
)

var errGitPathInvalid = errors.New("invalid git path")

var (
	noHooksDirOnce sync.Once
	noHooksDir     string
	noHooksDirErr  error
)

func gitNoHooksDir() (string, error) {
	noHooksDirOnce.Do(func() {
		dir, err := os.MkdirTemp("", "chiron-git-nohooks-")
		if err != nil {
			noHooksDirErr = err
			return
		}
		_ = os.Chmod(dir, 0o700)
		noHooksDir = dir
	})
	return noHooksDir, noHooksDirErr
}

var filterKeyRe = regexp.MustCompile(`^filter\.(.+)\.(clean|smudge|process)$`)

var driverNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func localFilterDrivers(ctx context.Context, root string) []string {
	out, err := gitRead(ctx, root, "config", "--local", "--get-regexp", `^filter\.`)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var drivers []string
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) == 0 {
			continue
		}
		match := filterKeyRe.FindStringSubmatch(fields[0])
		if match == nil {
			continue
		}
		name := match[1]
		if !driverNameRe.MatchString(name) || seen[name] {
			continue
		}
		seen[name] = true
		drivers = append(drivers, name)
	}
	return drivers
}

func gitWriteOverrides(ctx context.Context, root string) ([]string, error) {
	hooks, err := gitNoHooksDir()
	if err != nil {
		return nil, fmt.Errorf("prepare empty hooks dir: %w", err)
	}
	flags := []string{
		"-c", "core.quotepath=false",
		"-c", "core.fsmonitor=false",
		"-c", "core.pager=cat",
		"-c", "core.hooksPath=" + hooks,
		"-c", "commit.gpgsign=false",
		"-c", "tag.gpgsign=false",
	}
	for _, name := range localFilterDrivers(ctx, root) {
		flags = append(flags,
			"-c", "filter."+name+".clean=cat",
			"-c", "filter."+name+".smudge=cat",
			"-c", "filter."+name+".process=",
			"-c", "filter."+name+".required=false",
		)
	}
	return flags, nil
}

func gitWrite(ctx context.Context, root string, args ...string) (string, error) {
	overrides, err := gitWriteOverrides(ctx, root)
	if err != nil {
		return "", err
	}
	full := make([]string, 0, len(overrides)+len(args)+1)
	full = append(full, overrides...)
	full = append(full, args...)
	return gitRunTimeout(ctx, root, gitWriteTimeout, full...)
}

func validateGitPath(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" || strings.HasPrefix(value, "-") {
		return "", errGitPathInvalid
	}
	if strings.ContainsRune(value, '\x00') || strings.Contains(value, "\\") {
		return "", errGitPathInvalid
	}
	if path.IsAbs(value) {
		return "", errGitPathInvalid
	}
	if len(value) >= 2 && value[1] == ':' {
		return "", errGitPathInvalid
	}
	clean := path.Clean(value)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errGitPathInvalid
	}
	return clean, nil
}

func allowedGitPaths(requested []string, changes ProjectChanges) ([]string, error) {
	if len(requested) == 0 {
		return nil, errGitPathInvalid
	}
	if len(requested) > gitWriteMaxPaths {
		return nil, fmt.Errorf("%w: too many paths", errGitPathInvalid)
	}
	allowed := make(map[string]bool, len(changes.Changes))
	for _, change := range changes.Changes {
		if change.Path != "" {
			allowed[change.Path] = true
		}
	}
	seen := make(map[string]bool, len(requested))
	out := make([]string, 0, len(requested))
	for _, raw := range requested {
		clean, err := validateGitPath(raw)
		if err != nil {
			return nil, err
		}
		if !allowed[clean] {
			return nil, fmt.Errorf("%w: %s is not a current change", errGitPathInvalid, clean)
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil, errGitPathInvalid
	}
	return out, nil
}

func gitPathsArgs(paths []string) []string {
	args := make([]string, 0, len(paths)+1)
	args = append(args, "--")
	args = append(args, paths...)
	return args
}
