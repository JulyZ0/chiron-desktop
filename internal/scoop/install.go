package scoop

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/id"
	runtimepkg "github.com/JulyZ0/chiron-desktop/internal/runtime"
)

var (
	appNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	versionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
)

// Preview 是安装前的 manifest 摘要；API 用它做二次确认。
type Preview struct {
	App          string     `json:"app"`
	Version      string     `json:"version"`
	Bucket       string     `json:"bucket"`
	Pinned       bool       `json:"pinned"`
	ManifestRef  string     `json:"manifest_ref"`
	ManifestPath string     `json:"manifest_path"`
	ManifestHash string     `json:"manifest_hash"`
	Description  string     `json:"description,omitempty"`
	URLs         []string   `json:"urls,omitempty"`
	Hashes       []string   `json:"hashes,omitempty"`
	Bin          []BinEntry `json:"bin,omitempty"`
	BinDirs      []string   `json:"bin_dirs,omitempty"`
	HasScript    bool       `json:"has_script"`
	Notes        []string   `json:"notes,omitempty"`
}

// InstallRequest 是 POST /v1/system/scoop/install 的入参。
type InstallRequest struct {
	App           string `json:"app"`
	Version       string `json:"version"`
	Bucket        string `json:"bucket"`
	ConfirmScript bool   `json:"confirm_script"`
}

// Preview 读取 bucket manifest 并生成安装预览，不下载、不执行。
func (s *Service) Preview(ctx context.Context, app, version, bucket string) (Preview, error) {
	if err := validateAppName(app); err != nil {
		return Preview{}, err
	}
	path, bucketName, manifest, raw, err := s.findManifest(app, bucket)
	if err != nil {
		return Preview{}, err
	}
	if !s.Config.BucketAllowed(bucketName) {
		return Preview{}, fmt.Errorf("%w: bucket %s 不在白名单", ErrManifestUntrusted, bucketName)
	}
	pinned, err := s.BucketPinned(ctx, bucketName)
	if err != nil {
		return Preview{}, err
	}
	effective := manifest.PreferArch()
	binDirs, err := BinDirs(effective)
	if err != nil {
		return Preview{}, err
	}
	entries, err := effective.BinEntries()
	if err != nil {
		return Preview{}, err
	}
	if strings.TrimSpace(version) == "" {
		version = effective.Version
	} else if err := validateVersion(version); err != nil {
		return Preview{}, err
	}
	commit, _ := gitCommit(ctx, "", filepath.Join(s.Config.BucketsDir(), bucketName))
	ref := bucketName + "@" + commit + ":" + app
	preview := Preview{
		App:          app,
		Version:      version,
		Bucket:       bucketName,
		Pinned:       pinned,
		ManifestRef:  ref,
		ManifestPath: path,
		ManifestHash: ManifestHash(raw),
		Description:  effective.Description,
		URLs:         effective.URLs(),
		Hashes:       effective.Hashes(),
		Bin:          entries,
		BinDirs:      binDirs,
		HasScript:    effective.HasScript(),
	}
	if !pinned {
		preview.Notes = append(preview.Notes, "bucket 未 pin：安装会被拒绝，先取消/设置 pin 或升级 bucket")
	}
	if preview.HasScript {
		preview.Notes = append(preview.Notes, "manifest 含 installer.script，需要显式确认后才能执行")
	}
	return preview, nil
}

// Install 串行执行 scoop install，成功后按磁盘 manifest 写 runtime_installs。
func (s *Service) Install(ctx context.Context, req InstallRequest) (runtimepkg.Install, error) {
	if s.Runtime == nil {
		return runtimepkg.Install{}, ErrNoStore
	}
	if !fileExists(s.Config.ScoopPS1()) {
		return runtimepkg.Install{}, fmt.Errorf("%w: 先调用 bootstrap", ErrNotBootstrapped)
	}
	if err := validateAppName(req.App); err != nil {
		return runtimepkg.Install{}, err
	}
	release, ok := s.Locks.TryLock(globalLockKey)
	if !ok {
		return runtimepkg.Install{}, fmt.Errorf("%w: 另一个 scoop 操作正在进行", ErrLocked)
	}
	defer release()

	preview, err := s.Preview(ctx, req.App, req.Version, req.Bucket)
	if err != nil {
		return runtimepkg.Install{}, err
	}
	if !preview.Pinned {
		return runtimepkg.Install{}, fmt.Errorf("%w: bucket %s 未 pin", ErrManifestUntrusted, preview.Bucket)
	}
	if preview.HasScript && !req.ConfirmScript {
		return runtimepkg.Install{}, &ScriptRequiresError{Preview: preview}
	}
	gitPath, err := findGit(s.Config)
	if err != nil {
		return runtimepkg.Install{}, err
	}

	target := preview.App
	if preview.Version != "" {
		target += "@" + preview.Version
	}
	if _, err := s.Runner.Exec(ctx,
		scoopScript(s.Config.ScoopPS1(), "install", target), s.runnerEnv(gitPath)); err != nil {
		return runtimepkg.Install{}, err
	}
	install, err := s.syncInstalled(ctx, preview, req.Version)
	if err != nil {
		return runtimepkg.Install{}, err
	}
	if s.Config.CompactEnabled {
		root := install.RootPath
		go func() {
			compactCtx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()
			_ = Compact(compactCtx, root)
		}()
	}
	return install, nil
}

// syncInstalled 以磁盘为准重建 runtime_installs 一行。
func (s *Service) syncInstalled(ctx context.Context, preview Preview, requestedVersion string) (runtimepkg.Install, error) {
	versionDir, version, err := s.resolveInstalledDir(preview.App, requestedVersion)
	if err != nil {
		return runtimepkg.Install{}, err
	}
	manifestPath := filepath.Join(versionDir, "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return runtimepkg.Install{}, fmt.Errorf("读取安装后的 manifest 失败：%w", err)
	}
	manifest, err := ParseManifest(raw)
	if err != nil {
		return runtimepkg.Install{}, err
	}
	binDirs, err := BinDirs(manifest)
	if err != nil {
		return runtimepkg.Install{}, err
	}
	root := versionDir
	entry := ""
	if relative := EntryPath(manifest); relative != "" {
		entry = filepath.Join(versionDir, filepath.FromSlash(relative))
	}
	rowID, err := id.UUID()
	if err != nil {
		rowID = fmt.Sprintf("scoop-%d", s.now().UnixNano())
	}
	row := runtimepkg.Install{
		ID:              rowID,
		Kind:            preview.App,
		Version:         version,
		Platform:        runtimepkg.DefaultPlatform,
		RootPath:        root,
		EntryPath:       entry,
		SHA256:          ManifestHash(raw),
		SourceURL:       s.Config.BucketURL(preview.Bucket),
		SizeOnDiskBytes: dirSize(root),
		Status:          "installed",
		InstalledAt:     s.now(),
		Backend:         "scoop",
		Bucket:          preview.Bucket,
		ManifestRef:     preview.ManifestRef,
		BinDirs:         binDirs,
	}
	if existing, found, lookupErr := s.Runtime.InstallByKey(ctx, row.Kind, row.Version, row.Platform); lookupErr != nil {
		return runtimepkg.Install{}, lookupErr
	} else if found {
		row.ID = existing.ID
	}
	if err := s.Runtime.InsertInstall(ctx, row); err != nil {
		return runtimepkg.Install{}, err
	}
	return row, nil
}

// resolveInstalledDir 优先用请求的版本目录；否则取 mtime 最新的版本目录。
func (s *Service) resolveInstalledDir(app, requestedVersion string) (string, string, error) {
	base := filepath.Join(s.Config.AppsDir(), app)
	if requestedVersion != "" {
		dir := filepath.Join(base, requestedVersion)
		if fileExists(filepath.Join(dir, "manifest.json")) {
			return dir, requestedVersion, nil
		}
	}
	names, err := readDirNames(base)
	if err != nil {
		return "", "", fmt.Errorf("%w: %s", ErrAppNotFound, app)
	}
	type candidate struct {
		name    string
		modTime time.Time
	}
	var candidates []candidate
	for _, name := range names {
		if strings.EqualFold(name, "current") || strings.HasPrefix(name, ".") {
			continue
		}
		info, err := os.Stat(filepath.Join(base, name))
		if err != nil || !info.IsDir() {
			continue
		}
		if !fileExists(filepath.Join(base, name, "manifest.json")) {
			continue
		}
		candidates = append(candidates, candidate{name: name, modTime: info.ModTime()})
	}
	if len(candidates) == 0 {
		return "", "", fmt.Errorf("%w: %s（安装后未找到 apps\\%s\\<version>\\manifest.json）", ErrAppNotFound, app, app)
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].modTime.After(candidates[j].modTime) })
	name := candidates[0].name
	return filepath.Join(base, name), name, nil
}

// Uninstall 卸载应用；仍被 binding 引用时返回 ErrInUse。
func (s *Service) Uninstall(ctx context.Context, app, version string) error {
	if err := validateAppName(app); err != nil {
		return err
	}
	scopes, err := s.boundScopes(ctx, app, version)
	if err != nil {
		return err
	}
	if len(scopes) > 0 {
		return &InUseError{App: app, Version: version, Scopes: scopes}
	}
	release, ok := s.Locks.TryLock(globalLockKey)
	if !ok {
		return fmt.Errorf("%w: 另一个 scoop 操作正在进行", ErrLocked)
	}
	defer release()

	gitPath, err := findGit(s.Config)
	if err != nil {
		return err
	}
	target := app
	if version != "" {
		target += "@" + version
	}
	if _, err := s.Runner.Exec(ctx,
		scoopScript(s.Config.ScoopPS1(), "uninstall", target), s.runnerEnv(gitPath)); err != nil {
		return err
	}
	return s.deleteInstallRows(ctx, app, version)
}

// Update 更新单个应用并同步磁盘状态。
func (s *Service) Update(ctx context.Context, app string) (runtimepkg.Install, error) {
	if err := validateAppName(app); err != nil {
		return runtimepkg.Install{}, err
	}
	release, ok := s.Locks.TryLock(globalLockKey)
	if !ok {
		return runtimepkg.Install{}, fmt.Errorf("%w: 另一个 scoop 操作正在进行", ErrLocked)
	}
	defer release()

	preview, err := s.Preview(ctx, app, "", "")
	if err != nil {
		return runtimepkg.Install{}, err
	}
	gitPath, err := findGit(s.Config)
	if err != nil {
		return runtimepkg.Install{}, err
	}
	if _, err := s.Runner.Exec(ctx,
		scoopScript(s.Config.ScoopPS1(), "update", app), s.runnerEnv(gitPath)); err != nil {
		return runtimepkg.Install{}, err
	}
	return s.syncInstalled(ctx, preview, "")
}

// boundScopes 收集引用 app（可限定版本）的作用域；version 为空时覆盖所有已装版本。
func (s *Service) boundScopes(ctx context.Context, app, version string) ([]runtimepkg.Scope, error) {
	if s.Runtime == nil {
		return nil, nil
	}
	versions := []string{version}
	if version == "" {
		installs, err := s.Runtime.Installs(ctx)
		if err != nil {
			return nil, err
		}
		for _, install := range installs {
			if install.Kind == app {
				versions = append(versions, install.Version)
			}
		}
	}
	seen := map[string]bool{}
	var out []runtimepkg.Scope
	for _, candidate := range versions {
		if candidate == "" {
			continue
		}
		scopes, err := s.Runtime.BindingScopes(ctx, app, candidate)
		if err != nil {
			return nil, err
		}
		for _, scope := range scopes {
			key := scope.Kind + ":" + scope.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, scope)
		}
	}
	return out, nil
}

func (s *Service) deleteInstallRows(ctx context.Context, app, version string) error {
	if s.Runtime == nil {
		return nil
	}
	installs, err := s.Runtime.Installs(ctx)
	if err != nil {
		return err
	}
	for _, install := range installs {
		if install.Kind != app || !install.IsScoop() {
			continue
		}
		if version != "" && install.Version != version {
			continue
		}
		if err := s.Runtime.DeleteInstall(ctx, install.ID); err != nil {
			return err
		}
	}
	return nil
}

// findManifest 按 bucket 顺序找 <bucket>\bucket\<app>.json。
func (s *Service) findManifest(app, bucket string) (string, string, Manifest, []byte, error) {
	candidates := make([]string, 0, len(s.Config.Buckets))
	if strings.TrimSpace(bucket) != "" {
		if !s.Config.BucketAllowed(bucket) {
			return "", "", Manifest{}, nil, fmt.Errorf("%w: %s", ErrBucketNotAllowed, bucket)
		}
		candidates = append(candidates, bucket)
	} else {
		for _, spec := range s.Config.Buckets {
			candidates = append(candidates, spec.Name)
		}
	}
	for _, bucketName := range candidates {
		path := filepath.Join(s.Config.BucketsDir(), bucketName, "bucket", app+".json")
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		manifest, err := ParseManifest(raw)
		if err != nil {
			return "", "", Manifest{}, nil, fmt.Errorf("bucket %s 的 %s manifest 无效：%w", bucketName, app, err)
		}
		return path, bucketName, manifest, raw, nil
	}
	return "", "", Manifest{}, nil, fmt.Errorf("%w: %s（bucket=%s）", ErrAppNotFound, app, bucket)
}

func validateAppName(name string) error {
	if !appNamePattern.MatchString(strings.TrimSpace(name)) {
		return fmt.Errorf("非法的 app 名：%q（只允许字母数字与 ._+-，最长 64）", name)
	}
	return nil
}

func validateVersion(version string) error {
	if !versionPattern.MatchString(strings.TrimSpace(version)) {
		return fmt.Errorf("非法的版本：%q（只允许字母数字与 ._+-，最长 64）", version)
	}
	return nil
}
