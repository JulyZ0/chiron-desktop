package scoop

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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
	return s.install(ctx, req, nil)
}

// InstallLogged 与 Install 相同，额外把子进程输出回调给 tap（用于安装日志流）。
func (s *Service) InstallLogged(ctx context.Context, req InstallRequest, tap TapFunc) (runtimepkg.Install, error) {
	return s.install(ctx, req, tap)
}

func (s *Service) install(ctx context.Context, req InstallRequest, tap TapFunc) (runtimepkg.Install, error) {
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
	if _, err := s.Runner.ExecTapped(ctx,
		scoopScript(s.Config.ScoopPS1(), "install", target), s.runnerEnv(gitPath), tap); err != nil {
		return runtimepkg.Install{}, err
	}
	install, err := s.syncInstalled(ctx, preview, req.Version)
	if err != nil {
		return runtimepkg.Install{}, &PartialInstallError{App: preview.App, Version: req.Version, Err: err}
	}
	install.Notes = append(install.Notes, s.persistNotes(preview.App)...)
	if !s.Config.DisableCompact {
		s.compactAsync(install.RootPath)
	}
	return install, nil
}

// compactAsync 在后台压缩安装目录；失败只影响磁盘占用，不影响安装结果。
func (s *Service) compactAsync(dir string) {
	if s.Config.DisableCompact || strings.TrimSpace(dir) == "" {
		return
	}
	go func() {
		compactCtx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		_ = Compact(compactCtx, dir)
	}()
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

// Uninstall 卸载应用；仍被 binding 或 venv 引用时返回 ErrInUse。
//
// 检查顺序不能反：先拦 binding（运行时绑定），再拦 venv（Python base
// 被 workspace 的 venv 引用）。后者不拦会直接删掉 base 目录，让所有
// venv 的 pyvenv.cfg 指向不存在的解释器，用户只会看到 init_fs_encoding
// 一类底层错误——那时已经很难归因到"刚才卸载了 python"。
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
	venvScopes, venvs, err := s.venvScopes(ctx, app, version)
	if err != nil {
		return err
	}
	if len(venvs) > 0 {
		return &InUseError{App: app, Version: version, Scopes: venvScopes, Venvs: venvs}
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
	return s.update(ctx, app, nil)
}

// UpdateLogged 与 Update 相同，额外把子进程输出回调给 tap（用于安装日志流）。
func (s *Service) UpdateLogged(ctx context.Context, app string, tap TapFunc) (runtimepkg.Install, error) {
	return s.update(ctx, app, tap)
}

func (s *Service) update(ctx context.Context, app string, tap TapFunc) (runtimepkg.Install, error) {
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
	if _, err := s.Runner.ExecTapped(ctx,
		scoopScript(s.Config.ScoopPS1(), "update", app), s.runnerEnv(gitPath), tap); err != nil {
		return runtimepkg.Install{}, err
	}
	install, err := s.syncInstalled(ctx, preview, "")
	if err != nil {
		return runtimepkg.Install{}, &PartialInstallError{App: preview.App, Version: preview.Version, Err: err}
	}
	install.Notes = append(install.Notes, s.persistNotes(preview.App)...)
	s.compactAsync(install.RootPath)
	return install, nil
}

// SyncResult 是 SyncAll 对单个磁盘应用的重建结果。
type SyncResult struct {
	App     string `json:"app"`
	Version string `json:"version"`
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
}

// SyncAll 以磁盘为准，把 apps\<app>\<version> 重新写回 runtime_installs。
// 用于安装后登记失败（PartialInstallError）或数据库丢行后的自愈；
// 只重建登记，不安装、不删除任何文件。
func (s *Service) SyncAll(ctx context.Context) ([]SyncResult, error) {
	if s.Runtime == nil {
		return nil, ErrNoStore
	}
	release, ok := s.Locks.TryLock(globalLockKey)
	if !ok {
		return nil, fmt.Errorf("%w: 另一个 scoop 操作正在进行", ErrLocked)
	}
	defer release()

	apps, err := s.Apps(ctx)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	results := make([]SyncResult, 0, len(apps))
	for _, app := range apps {
		result := SyncResult{App: app.Name, Version: app.Version, Status: "synced"}
		preview, previewErr := s.Preview(ctx, app.Name, app.Version, "")
		if previewErr != nil {
			// bucket 可能已升级或移除；仍按磁盘 manifest 重建最小登记，
			// 至少让绑定/策略能看到这个安装。
			preview = Preview{App: app.Name, Version: app.Version}
		}
		if _, syncErr := s.syncInstalled(ctx, preview, app.Version); syncErr != nil {
			result.Status = "failed"
			result.Error = syncErr.Error()
		}
		results = append(results, result)
	}
	return results, nil
}

// persistNotes 检查 app 的共享 persist 目录，非空时返回安装后的显式告警。
// persist 不属于任何 workspace，多个项目会互相覆盖配置，因此不能静默通过。
func (s *Service) persistNotes(app string) []string {
	files, bytes := dirStats(filepath.Join(s.Config.Root(), "persist", app))
	if files == 0 {
		return nil
	}
	return []string{fmt.Sprintf(
		"persist 目录非空（%d 个文件 / %s）：该 app 的配置与全部 workspace 共享，需要按 workspace 隔离时请改用项目内配置或环境变量注入。",
		files, formatSize(bytes))}
}

func formatSize(bytes int64) string {
	const unit = int64(1024)
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := unit, 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

// appVersions 返回 app 需要检查的版本集合；version 为空时合并 DB 记录与磁盘目录。
func (s *Service) appVersions(ctx context.Context, app, version string) ([]string, error) {
	if version != "" {
		return []string{version}, nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(candidate string) {
		if candidate == "" || seen[candidate] {
			return
		}
		seen[candidate] = true
		out = append(out, candidate)
	}
	if s.Runtime != nil {
		installs, err := s.Runtime.Installs(ctx)
		if err != nil {
			return nil, err
		}
		for _, install := range installs {
			if install.Kind == app {
				add(install.Version)
			}
		}
	}
	// DB 行可能缺失（手工放置/旧数据），磁盘目录是兜底来源。
	if apps, err := s.Apps(ctx); err == nil {
		for _, item := range apps {
			if item.Name == app {
				add(item.Version)
			}
		}
	}
	return out, nil
}

// boundScopes 收集引用 app（可限定版本）的作用域；version 为空时覆盖所有已装版本。
func (s *Service) boundScopes(ctx context.Context, app, version string) ([]runtimepkg.Scope, error) {
	if s.Runtime == nil {
		return nil, nil
	}
	versions, err := s.appVersions(ctx, app, version)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []runtimepkg.Scope
	for _, candidate := range versions {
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

// venvScopes 收集引用 app（可限定版本）的 venv 与其作用域。
//
// 卸载 Python base 前必须调用：runtime_venvs 里的 venv 都靠
// pyvenv.cfg 的 home 指向这个 base，删掉后它们全部变成悬空环境。
func (s *Service) venvScopes(ctx context.Context, app, version string) ([]runtimepkg.Scope, []runtimepkg.Venv, error) {
	if s.Runtime == nil {
		return nil, nil, nil
	}
	// version 为空时 Store 返回该 kind 的全部版本，避免漏掉 DB/磁盘
	// 记录之外的残留 venv。
	list, err := s.Runtime.VenvsByBase(ctx, app, version)
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	var scopes []runtimepkg.Scope
	var venvs []runtimepkg.Venv
	for _, venv := range list {
		key := venv.ScopeKind + ":" + venv.ScopeID
		if seen[key] {
			continue
		}
		seen[key] = true
		venvs = append(venvs, venv)
		scopes = append(scopes, runtimepkg.Scope{Kind: venv.ScopeKind, ID: venv.ScopeID})
	}
	return scopes, venvs, nil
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
