package scoop

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	runtimepkg "github.com/JulyZ0/chiron-desktop/internal/runtime"
)

// BucketSpec 是一个受信 bucket 的名字与仓库地址。
type BucketSpec struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// DefaultBuckets 是默认白名单：只接受这四个官方 bucket。
func DefaultBuckets() []BucketSpec {
	return []BucketSpec{
		{Name: "main", URL: "https://github.com/ScoopInstaller/Main"},
		{Name: "versions", URL: "https://github.com/ScoopInstaller/Versions"},
		{Name: "java", URL: "https://github.com/ScoopInstaller/Java"},
		{Name: "extras", URL: "https://github.com/ScoopInstaller/Extras"},
	}
}

// Config 是私有 Scoop 根的布局与策略。
type Config struct {
	// DataDir 通常是 <UserConfigDir>\Chiron，与受管运行时共用。
	DataDir string
	// VendorPath 是 scoop-vendor.zip 或已解包的目录；为空时按
	// <root>\vendor\scoop-vendor.zip → <root>\scoop-vendor.zip 顺序探测。
	VendorPath string
	// MinGitPath 是系统没有 git 时使用的 MinGit 压缩包/目录。
	MinGitPath string
	// SevenZipPath 是随包的 7zr.exe（文件）或其所在目录；
	// 为空时只探测 <scoop>\support\7zip\7zr.exe 与 PATH。
	SevenZipPath string
	// Whitelist 是允许安装的 bucket 名；为空时取 Buckets 的名字。
	Whitelist []string
	// Buckets 是 bootstrap 时要确保存在的 bucket。
	Buckets []BucketSpec
	// CacheLimitBytes 是下载缓存上限；<=0 表示用 5 GiB。
	CacheLimitBytes int64
	// DisableCompact 设为 true 可关闭安装后的异步 NTFS 压缩。
	// 零值表示开启（compact 只是磁盘优化，失败不阻断安装）。
	DisableCompact bool
}

// WithDefaults 补齐空值，保证服务可以直接使用。
func (c Config) WithDefaults() Config {
	if len(c.Buckets) == 0 {
		c.Buckets = DefaultBuckets()
	}
	if len(c.Whitelist) == 0 {
		c.Whitelist = make([]string, 0, len(c.Buckets))
		for _, bucket := range c.Buckets {
			c.Whitelist = append(c.Whitelist, bucket.Name)
		}
	}
	if c.CacheLimitBytes <= 0 {
		c.CacheLimitBytes = 5 << 30
	}
	return c
}

// Root 是私有 Scoop 根：<dataDir>\scoop。
func (c Config) Root() string { return filepath.Join(c.DataDir, "scoop") }

// ScoopDir 是 vendored scoop 本体目录。
func (c Config) ScoopDir() string { return filepath.Join(c.Root(), "scoop") }

// ScoopPS1 是 scoop.ps1 的路径。
func (c Config) ScoopPS1() string { return filepath.Join(c.ScoopDir(), "scoop.ps1") }

// AppsDir 是解包后的应用目录（多版本并存）。
func (c Config) AppsDir() string { return filepath.Join(c.Root(), "apps") }

// BucketsDir 是 bucket 的 git 仓库目录。
func (c Config) BucketsDir() string { return filepath.Join(c.Root(), "buckets") }

// CacheDir 是下载缓存。
func (c Config) CacheDir() string { return filepath.Join(c.Root(), "cache") }

// TempDir 是 scoop 子进程的 TEMP/TMP。
func (c Config) TempDir() string { return filepath.Join(c.Root(), "tmp") }

// ShimsDir 是 scoop 的全局 shim 目录；bucket add 等命令启动时会检查它。
func (c Config) ShimsDir() string { return filepath.Join(c.Root(), "shims") }

// PersistDir 是 scoop 的 persist 根；默认禁用，但目录必须存在，否则首次安装会报错。
func (c Config) PersistDir() string { return filepath.Join(c.Root(), "persist") }

// StatePath 是 bootstrap 状态文件。
func (c Config) StatePath() string { return filepath.Join(c.Root(), ".bootstrap.json") }

// BucketAllowed 判断 bucket 是否在白名单里。
func (c Config) BucketAllowed(name string) bool {
	for _, allowed := range c.Whitelist {
		if strings.EqualFold(allowed, name) {
			return true
		}
	}
	return false
}

// BucketURL 返回白名单里的仓库地址。
func (c Config) BucketURL(name string) string {
	for _, bucket := range c.Buckets {
		if strings.EqualFold(bucket.Name, name) {
			return bucket.URL
		}
	}
	return ""
}

// Bucket 对应 scoop_buckets 一行。
type Bucket struct {
	ID        string    `json:"id,omitempty"`
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	CommitSHA string    `json:"commit_sha"`
	Pinned    bool      `json:"pinned"`
	Enabled   bool      `json:"enabled"`
	UpdatedAt time.Time `json:"updated_at"`
}

// BucketStore 持久化 bucket 的 pin 状态；API 层与 bootstrap 共用。
type BucketStore interface {
	Buckets(ctx context.Context) ([]Bucket, error)
	UpsertBucket(ctx context.Context, bucket Bucket) error
	DeleteBucket(ctx context.Context, name string) error
}

// Service 是 Scoop 后端的入口。
type Service struct {
	Config      Config
	Runner      *Runner
	Runtime     runtimepkg.Store
	BucketStore BucketStore
	Locks       *Locks
	// Now 便于测试注入固定时间。
	Now func() time.Time
}

// NewService 构造 Scoop 服务。Runtime 为 nil 时只支持 bootstrap/搜索。
func NewService(cfg Config, runner *Runner, store runtimepkg.Store, buckets BucketStore) *Service {
	cfg = cfg.WithDefaults()
	if runner == nil {
		runner = &Runner{}
	}
	return &Service{
		Config:      cfg,
		Runner:      runner,
		Runtime:     store,
		BucketStore: buckets,
		Locks:       NewLocks(),
	}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Status 是 /v1/system/scoop/status 的返回体。
type Status struct {
	Bootstrapped    bool            `json:"bootstrapped"`
	Root            string          `json:"root"`
	ScoopVersion    string          `json:"scoop_version,omitempty"`
	GitPath         string          `json:"git_path,omitempty"`
	SevenZipPath    string          `json:"seven_zip_path,omitempty"`
	CacheBytes      int64           `json:"cache_bytes"`
	CacheLimitBytes int64           `json:"cache_limit_bytes"`
	Buckets         []Bucket        `json:"buckets"`
	Apps            int             `json:"apps"`
	Notes           []string        `json:"notes,omitempty"`
	State           *BootstrapState `json:"state,omitempty"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

// Status 汇总 bootstrap 状态、工具探测与缓存占用。
func (s *Service) Status(ctx context.Context) (Status, error) {
	state, stateErr := LoadBootstrapState(s.Config.StatePath())
	status := Status{
		Root:            s.Config.Root(),
		CacheLimitBytes: s.Config.CacheLimitBytes,
		UpdatedAt:       s.now(),
	}
	if stateErr == nil {
		status.State = &state
		status.ScoopVersion = state.ScoopVersion
		status.GitPath = state.GitPath
		status.SevenZipPath = state.SevenZipPath
	}
	status.Bootstrapped = fileExists(s.Config.ScoopPS1())
	if !status.Bootstrapped {
		status.Notes = append(status.Notes, "未初始化：先调用 POST /v1/system/scoop/bootstrap")
	}
	if _, err := locateVendor(s.Config); err != nil {
		status.Notes = append(status.Notes,
			"缺少 Scoop 本体："+err.Error()+"；请设置 CHIRON_SCOOP_VENDOR 或随包 resources/scoop/scoop-vendor.zip")
	}
	if !s.Runner.LowIntegrity {
		status.Notes = append(status.Notes, "sandbox=medium：low_il 执行尚未启用（P5）")
	}
	if git, err := findGit(s.Config); err == nil {
		status.GitPath = git
	} else {
		status.Notes = append(status.Notes,
			"未找到 git："+err.Error()+"；请安装 git 或随包 resources/scoop/mingit.zip（CHIRON_SCOOP_MINGIT）")
	}
	if sevenZip, err := findSevenZip(s.Config); err == nil {
		status.SevenZipPath = sevenZip
	} else {
		status.Notes = append(status.Notes,
			"未找到 7zr/7z："+err.Error()+"；请随包 resources/scoop/7zr.exe（CHIRON_SCOOP_7ZR）")
	}
	buckets, err := s.Buckets(ctx)
	if err != nil {
		status.Notes = append(status.Notes, "读取 bucket 失败："+err.Error())
	}
	status.Buckets = buckets
	status.CacheBytes = dirSize(s.Config.CacheDir())
	apps, appErr := s.Apps(ctx)
	if appErr != nil {
		status.Notes = append(status.Notes, "读取已安装应用失败："+appErr.Error())
	}
	status.Apps = len(apps)
	return status, nil
}

// App 是磁盘上的一个已安装 Scoop 应用（不依赖 DB）。
type App struct {
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	RootPath     string   `json:"root_path"`
	SizeBytes    int64    `json:"size_bytes"`
	BinDirs      []string `json:"bin_dirs"`
	BinPaths     []string `json:"bin_paths,omitempty"`
	Bucket       string   `json:"bucket,omitempty"`
	ManifestRef  string   `json:"manifest_ref,omitempty"`
	PersistFiles int      `json:"persist_files,omitempty"`
	PersistBytes int64    `json:"persist_bytes,omitempty"`
}

// AppSummary 是 API/UI 看到的一行：磁盘状态 + DB 绑定信息。
type AppSummary struct {
	App
	ID            string `json:"id,omitempty"`
	Status        string `json:"status"`
	BoundScopes   int    `json:"bound_scopes"`
	HasScriptRisk bool   `json:"has_script_risk,omitempty"`
}

// App 返回单个应用（磁盘为准）。
func (s *Service) App(ctx context.Context, name string) (App, error) {
	_ = ctx
	if err := validateAppName(name); err != nil {
		return App{}, err
	}
	version, err := s.currentVersion(name)
	if err != nil {
		return App{}, err
	}
	return s.readInstalled(name, version)
}

// Apps 列出 apps\<app>\<version> 下的全部安装（排除 current 链接）。
func (s *Service) Apps(ctx context.Context) ([]App, error) {
	entries, err := readDirNames(s.Config.AppsDir())
	if err != nil {
		return nil, err
	}
	var apps []App
	for _, name := range entries {
		if strings.HasPrefix(name, ".") {
			continue
		}
		versions, err := readDirNames(filepath.Join(s.Config.AppsDir(), name))
		if err != nil {
			continue
		}
		for _, version := range versions {
			if strings.EqualFold(version, "current") || strings.HasPrefix(version, ".") {
				continue
			}
			app, err := s.readInstalled(name, version)
			if err != nil {
				continue
			}
			apps = append(apps, app)
		}
	}
	return apps, nil
}

// Search 在本地 bucket 的 manifest 里按名称/描述搜索。
func (s *Service) Search(ctx context.Context, query string) ([]AppSummary, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil, nil
	}
	var out []AppSummary
	for _, bucket := range s.Config.Buckets {
		dir := filepath.Join(s.Config.BucketsDir(), bucket.Name, "bucket")
		files, err := readDirNames(dir)
		if err != nil {
			continue
		}
		for _, file := range files {
			if !strings.HasSuffix(strings.ToLower(file), ".json") {
				continue
			}
			name := strings.TrimSuffix(file, filepath.Ext(file))
			if !strings.Contains(strings.ToLower(name), query) {
				continue
			}
			manifest, err := LoadManifest(filepath.Join(dir, file))
			if err != nil {
				continue
			}
			summary := AppSummary{
				App:    App{Name: name, Version: manifest.Version, Bucket: bucket.Name},
				Status: "available",
			}
			summary.HasScriptRisk = manifest.HasScript()
			if app, err := s.App(ctx, name); err == nil {
				summary.App = app
				summary.Status = "installed"
			}
			out = append(out, summary)
			if len(out) >= 200 {
				return out, nil
			}
		}
	}
	return out, nil
}

// Summaries 合并磁盘状态与 runtime_installs，供 /admin/scoop 列表使用。
func (s *Service) Summaries(ctx context.Context) ([]AppSummary, error) {
	apps, err := s.Apps(ctx)
	if err != nil {
		return nil, err
	}
	rows := map[string]runtimepkg.Install{}
	if s.Runtime != nil {
		installs, err := s.Runtime.Installs(ctx)
		if err != nil {
			return nil, err
		}
		for _, install := range installs {
			if install.IsScoop() {
				rows[install.Kind+"@"+install.Version] = install
			}
		}
	}
	out := make([]AppSummary, 0, len(apps))
	for _, app := range apps {
		summary := AppSummary{App: app, Status: "disk"}
		if row, ok := rows[app.Name+"@"+app.Version]; ok {
			summary.ID = row.ID
			summary.Status = row.Status
			summary.Bucket = row.Bucket
			summary.ManifestRef = row.ManifestRef
			if s.Runtime != nil {
				count, countErr := s.Runtime.BindingCount(ctx, app.Name, app.Version)
				if countErr != nil {
					return nil, countErr
				}
				summary.BoundScopes = count
			}
		}
		out = append(out, summary)
	}
	return out, nil
}

func (s *Service) readInstalled(name, version string) (App, error) {
	root := filepath.Join(s.Config.AppsDir(), name, version)
	manifestPath := filepath.Join(root, "manifest.json")
	if !fileExists(manifestPath) {
		return App{}, fmt.Errorf("%w: %s@%s", ErrAppNotFound, name, version)
	}
	manifest, err := LoadManifest(manifestPath)
	if err != nil {
		return App{}, err
	}
	binDirs, err := BinDirs(manifest)
	if err != nil {
		return App{}, err
	}
	app := App{
		Name:      name,
		Version:   version,
		RootPath:  root,
		SizeBytes: dirSize(root),
		BinDirs:   binDirs,
	}
	// persist\<app> 是所有 workspace 共享的；非空时管理页要显式告警，
	// 否则用户会看到"配置被别的项目改了"这类无法归因的现象。
	app.PersistFiles, app.PersistBytes = dirStats(filepath.Join(s.Config.Root(), "persist", name))
	if entry := EntryPath(manifest); entry != "" {
		app.BinPaths = append(app.BinPaths, filepath.Join(root, filepath.FromSlash(entry)))
	}
	return app, nil
}

// currentVersion 在未指定版本时取 manifest 版本，否则取目录名最新。
func (s *Service) currentVersion(name string) (string, error) {
	versions, err := readDirNames(filepath.Join(s.Config.AppsDir(), name))
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrAppNotFound, name)
	}
	best := ""
	for _, version := range versions {
		if strings.EqualFold(version, "current") || strings.HasPrefix(version, ".") {
			continue
		}
		if best == "" || version > best {
			best = version
		}
	}
	if best == "" {
		return "", fmt.Errorf("%w: %s", ErrAppNotFound, name)
	}
	return best, nil
}
