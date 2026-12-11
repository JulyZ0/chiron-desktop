package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	ResourcesDirEnv  = "CHIRON_RESOURCES_DIR"
	MigrationsDirEnv = "MIGRATIONS_DIR"

	// repoMarkerRelPath 用来判断"某个目录是不是仓库根"。
	//
	// 判据用 `migrations/sql`（静态 SQL，Go 侧建库的唯一来源），
	// **不能再用 `migrations/versions`**：Alembic 那套已随 python-engine 一起删除，
	// 用它当判据会让 `findRepoRoot` 永远找不到仓库根，从仓库跑 dev 就找不到 sql。
	repoMarkerRelPath = "migrations/sql"
)

func ResourceRoots() []string {
	return resourceRootsFor(exeDir(), cwd())
}

func ResourcesRoot() string {
	return resourcesRootIn(ResourceRoots())
}

func resourcesRootIn(roots []string) string {
	for _, root := range roots {
		if isDir(root) {
			return root
		}
	}
	return ""
}

func ResourcePath(rel string) string {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return ""
	}
	if filepath.IsAbs(rel) {
		return filepath.Clean(rel)
	}
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == ".." {
			return ""
		}
	}
	return resolveIn(ResourceRoots(), rel)
}

func WebRoot() string {
	return webRootIn(ResourceRoots())
}

func webRootIn(roots []string) string {
	for _, root := range roots {
		for _, rel := range []string{"web", filepath.Join("frontend-vue", "dist")} {
			dir := filepath.Join(root, rel)
			if isFile(filepath.Join(dir, "index.html")) {
				return dir
			}
		}
	}
	return ""
}

func UVBin() string {
	return uvBinIn(ResourceRoots())
}

func uvBinIn(roots []string) string {
	exe := uvExecutableName()
	key := uvPlatformKey()
	rels := []string{
		filepath.Join("uv", key, exe),
		filepath.Join("uv", exe),
		filepath.Join("frontend-vue", "assets", "uv", key, exe),
	}
	for _, root := range roots {
		for _, rel := range rels {
			if p := filepath.Join(root, rel); isFile(p) {
				return p
			}
		}
		entries, err := os.ReadDir(filepath.Join(root, "uv"))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			if p := filepath.Join(root, "uv", entry.Name(), exe); isFile(p) {
				return p
			}
		}
	}
	return ""
}

func resourceRootsFor(exe, wd string) []string {
	var roots []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return
		}
		abs = filepath.Clean(abs)
		key := strings.ToLower(abs)
		if seen[key] {
			return
		}
		seen[key] = true
		roots = append(roots, abs)
	}

	add(os.Getenv(ResourcesDirEnv))
	if exe != "" {
		add(filepath.Join(exe, "resources"))
		add(exe)
	}
	if root := findRepoRoot(wd, exe); root != "" {
		add(root)
	}
	return roots
}

func resolveIn(roots []string, rel string) string {
	for _, root := range roots {
		candidate := filepath.Join(root, rel)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func findRepoRoot(starts ...string) string {
	for _, start := range starts {
		start = strings.TrimSpace(start)
		if start == "" {
			continue
		}
		dir, err := filepath.Abs(start)
		if err != nil {
			continue
		}
		for {
			if isDir(filepath.Join(dir, repoMarkerRelPath)) {
				return dir
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return ""
}

func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return filepath.Dir(exe)
}

func cwd() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return wd
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func uvExecutableName() string {
	if runtime.GOOS == "windows" {
		return "uv.exe"
	}
	return "uv"
}

func uvPlatformKey() string {
	var platform string
	switch runtime.GOOS {
	case "windows":
		platform = "win32"
	case "darwin":
		platform = "darwin"
	default:
		platform = "linux"
	}
	var arch string
	switch runtime.GOARCH {
	case "amd64":
		arch = "x64"
	case "arm64":
		arch = "arm64"
	case "386":
		arch = "x86"
	default:
		arch = runtime.GOARCH
	}
	return platform + "-" + arch
}
