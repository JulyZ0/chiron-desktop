package scoop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
)

// BootstrapState 是 .bootstrap.json 的内容。
type BootstrapState struct {
	ScoopVersion   string    `json:"scoop_version"`
	BootstrappedAt time.Time `json:"bootstrapped_at"`
	Source         string    `json:"source"`
	GitPath        string    `json:"git_path,omitempty"`
	SevenZipPath   string    `json:"seven_zip_path,omitempty"`
}

// LoadBootstrapState 读取 .bootstrap.json；文件不存在返回 os.ErrNotExist。
func LoadBootstrapState(path string) (BootstrapState, error) {
	var state BootstrapState
	data, err := os.ReadFile(path)
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, fmt.Errorf("解析 %s 失败：%w", path, err)
	}
	return state, nil
}

// EnsureBootstrap 幂等初始化私有 Scoop 根。
//
// 顺序：解包 vendor → 探测 git/7z → bucket add → 写状态 → 自检。
// 每一步失败都返回可执行的原因（缺哪个文件、哪个 bucket 失败）。
func (s *Service) EnsureBootstrap(ctx context.Context) (BootstrapState, error) {
	if err := os.MkdirAll(s.Config.Root(), 0o700); err != nil {
		return BootstrapState{}, fmt.Errorf("创建 Scoop 根失败：%w", err)
	}
	for _, dir := range []string{
		s.Config.AppsDir(),
		s.Config.BucketsDir(),
		s.Config.CacheDir(),
		s.Config.TempDir(),
		// scoop 新布局要求根目录下已有 shims 与 persist；
		// 缺任何一个，`scoop bucket add` 都会直接报“找不到路径”退出。
		s.Config.ShimsDir(),
		s.Config.PersistDir(),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return BootstrapState{}, fmt.Errorf("创建目录 %s 失败：%w", dir, err)
		}
	}
	source := "existing"
	installed := fileExists(s.Config.ScoopPS1()) &&
		fileExists(filepath.Join(s.Config.ScoopDir(), "libexec", "scoop-bucket.ps1"))
	if !installed {
		// 旧版 vendor 只有 scoop.ps1/lib，没有 libexec；直接复用会让
		// `scoop bucket add` 在“找不到 libexec”处失败，所以强制重装。
		if err := os.RemoveAll(s.Config.ScoopDir()); err != nil {
			return BootstrapState{}, fmt.Errorf("清理旧 Scoop 本体失败：%w", err)
		}
		installedSource, err := s.installVendoredScoop(ctx)
		if err != nil {
			return BootstrapState{}, err
		}
		source = installedSource
	}

	gitPath, err := s.ensureGit(ctx)
	if err != nil {
		return BootstrapState{}, err
	}
	sevenZip, sevenZipErr := s.ensureSevenZip()
	if sevenZipErr != nil {
		// 不阻断 bootstrap：部分 bucket 的包可用 tar/Expand-Archive 解。
		// 但把原因留在状态里，管理页能直接看到缺的是哪一样。
		if found, findErr := findSevenZip(s.Config); findErr == nil {
			sevenZip = found
		} else {
			sevenZip = ""
		}
	}

	if err := s.ensureBuckets(ctx, gitPath); err != nil {
		return BootstrapState{}, err
	}

	version := ""
	if s.Runner != nil {
		result, runErr := s.Runner.Exec(ctx, scoopScript(s.Config.ScoopPS1(), "--version"), s.runnerEnv(gitPath))
		if runErr != nil {
			return BootstrapState{}, fmt.Errorf("scoop 自检失败：%w", runErr)
		}
		version = strings.TrimSpace(result.Stdout)
	}

	state := BootstrapState{
		ScoopVersion:   version,
		BootstrappedAt: s.now(),
		Source:         source,
		GitPath:        gitPath,
		SevenZipPath:   sevenZip,
	}
	payload, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		// 包一层小写上下文：直接用 encoding/json 的错误会触发 ST1005
		// （错误串首字母大写），而且调用方看不出是哪份状态写不出去。
		return BootstrapState{}, fmt.Errorf("marshal bootstrap state: %w", err)
	}
	if err := os.WriteFile(s.Config.StatePath(), payload, 0o600); err != nil {
		return BootstrapState{}, fmt.Errorf("写 bootstrap 状态失败：%w", err)
	}
	return state, nil
}

func (s *Service) installVendoredScoop(ctx context.Context) (string, error) {
	_ = ctx
	vendor, err := locateVendor(s.Config)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.Config.ScoopDir(), 0o700); err != nil {
		return "", err
	}
	info, err := os.Stat(vendor)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrVendorMissing, vendor)
	}
	if info.IsDir() {
		source, err := scoopSourceIn(vendor)
		if err != nil {
			return "", err
		}
		if err := copyTree(source, s.Config.ScoopDir()); err != nil {
			return "", fmt.Errorf("复制 scoop vendor 失败：%w", err)
		}
		if err := s.validateScoopInstall(vendor); err != nil {
			return "", err
		}
		return "vendor-dir:" + vendor, nil
	}

	staging := filepath.Join(s.Config.Root(), fmt.Sprintf(".vendor-%d", time.Now().UnixNano()))
	defer func() { _ = os.RemoveAll(staging) }()
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return "", err
	}
	if err := extractZip(vendor, staging); err != nil {
		return "", err
	}
	source, err := scoopSourceIn(staging)
	if err != nil {
		return "", fmt.Errorf("%w: %s 中没有 scoop.ps1", ErrVendorMissing, vendor)
	}
	if err := copyTree(source, s.Config.ScoopDir()); err != nil {
		return "", fmt.Errorf("解包 scoop vendor 失败：%w", err)
	}
	if err := s.validateScoopInstall(vendor); err != nil {
		return "", err
	}
	return "vendor-zip:" + vendor, nil
}

// validateScoopInstall 确认解包后的本体包含新布局运行 bucket 命令所需的入口。
func (s *Service) validateScoopInstall(origin string) error {
	if !fileExists(s.Config.ScoopPS1()) {
		return fmt.Errorf("%w: %s 中没有 scoop.ps1", ErrVendorMissing, origin)
	}
	if !fileExists(filepath.Join(s.Config.ScoopDir(), "libexec", "scoop-bucket.ps1")) {
		return fmt.Errorf("%w: %s 缺少 libexec/scoop-bucket.ps1；请重新运行 fetch-web-deps.ps1 生成新版 scoop-vendor.zip", ErrVendorMissing, origin)
	}
	return nil
}

func locateVendor(cfg Config) (string, error) {
	candidates := []string{
		strings.TrimSpace(os.Getenv("CHIRON_SCOOP_VENDOR")),
		cfg.VendorPath,
		filepath.Join(cfg.Root(), "vendor", "scoop-vendor.zip"),
		filepath.Join(cfg.Root(), "scoop-vendor.zip"),
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%w: 未找到 scoop-vendor.zip（查找 CHIRON_SCOOP_VENDOR、<root>\\vendor\\）", ErrVendorMissing)
}

// scoopSourceIn 在解包目录里定位 scoop.ps1 所在目录，兼容三种 zip 布局：
//
//	scoop.ps1              在顶层
//	scoop\scoop.ps1        带一层固定目录
//	Scoop-master\scoop.ps1 GitHub archive 自动生成的一层目录
func scoopSourceIn(root string) (string, error) {
	if fileExists(filepath.Join(root, "scoop.ps1")) {
		return root, nil
	}
	if fileExists(filepath.Join(root, "scoop", "scoop.ps1")) {
		return filepath.Join(root, "scoop"), nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		candidate := filepath.Join(root, entry.Name())
		if fileExists(filepath.Join(candidate, "scoop.ps1")) {
			return candidate, nil
		}
	}
	return "", errors.New("没有 scoop.ps1")
}

func (s *Service) ensureGit(ctx context.Context) (string, error) {
	_ = ctx
	if git, err := findGit(s.Config); err == nil {
		return git, nil
	}
	if strings.TrimSpace(s.Config.MinGitPath) == "" {
		return "", errors.New("未找到 git；请安装 git 或提供 MinGit（CHIRON_SCOOP_MINGIT）")
	}
	git, err := s.installMinGit()
	if err != nil {
		return "", fmt.Errorf("安装 MinGit 失败：%w", err)
	}
	return git, nil
}

// ensureSevenZip 把随包的 7zr.exe 落到 <SCOOP>\support\7zip\7zr.exe。
//
// Scoop 解压 zip 依赖它；安装包里随 resources/scoop/7zr.exe 分发，
// 启动时由 scoop_service_local 把路径填进 Config.SevenZipPath。
// 已安装的文件优先，重复 bootstrap 不会覆盖（幂等）。
func (s *Service) ensureSevenZip() (string, error) {
	installed := filepath.Join(s.Config.ScoopDir(), "support", "7zip", "7zr.exe")
	if fileExists(installed) {
		return installed, nil
	}
	configured := strings.TrimSpace(s.Config.SevenZipPath)
	if configured == "" {
		return "", fmt.Errorf("%w: 未提供 7zr.exe（设置 CHIRON_SCOOP_7ZR，或随包 resources/scoop/7zr.exe）", ErrVendorMissing)
	}
	info, err := os.Stat(configured)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrVendorMissing, configured)
	}
	source := configured
	if info.IsDir() {
		source = filepath.Join(configured, "7zr.exe")
	}
	if !fileExists(source) {
		return "", fmt.Errorf("%w: %s 中没有 7zr.exe", ErrVendorMissing, configured)
	}
	if err := os.MkdirAll(filepath.Dir(installed), 0o700); err != nil {
		return "", err
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return "", fmt.Errorf("读取 7zr.exe 失败：%w", err)
	}
	if err := os.WriteFile(installed, data, 0o700); err != nil {
		return "", fmt.Errorf("写入 %s 失败：%w", installed, err)
	}
	return installed, nil
}

func (s *Service) installMinGit() (string, error) {
	vendor := filepath.Clean(s.Config.MinGitPath)
	info, err := os.Stat(vendor)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrVendorMissing, vendor)
	}
	target := filepath.Join(s.Config.ScoopDir(), "support", "git")
	if info.IsDir() {
		source := vendor
		if fileExists(filepath.Join(vendor, "cmd", "git.exe")) || fileExists(filepath.Join(vendor, "bin", "git.exe")) {
			source = vendor
		} else if fileExists(filepath.Join(vendor, "git", "cmd", "git.exe")) {
			source = filepath.Join(vendor, "git")
		}
		if err := copyTree(source, target); err != nil {
			return "", err
		}
	} else {
		if err := os.MkdirAll(target, 0o700); err != nil {
			return "", err
		}
		if err := extractZip(vendor, target); err != nil {
			return "", err
		}
	}
	for _, candidate := range []string{
		filepath.Join(target, "cmd", "git.exe"),
		filepath.Join(target, "bin", "git.exe"),
	} {
		if fileExists(candidate) {
			return candidate, nil
		}
	}
	return "", errors.New("MinGit 解包后找不到 git.exe")
}

func (s *Service) ensureBuckets(ctx context.Context, gitPath string) error {
	for _, bucket := range s.Config.Buckets {
		if !s.Config.BucketAllowed(bucket.Name) {
			continue
		}
		dir := filepath.Join(s.Config.BucketsDir(), bucket.Name)
		if !fileExists(filepath.Join(dir, "bucket")) {
			if s.Runner == nil {
				return fmt.Errorf("bucket %s 不存在，且没有 Runner 可以执行 bucket add", bucket.Name)
			}
			if _, err := s.Runner.Exec(ctx,
				scoopScript(s.Config.ScoopPS1(), "bucket", "add", bucket.Name, bucket.URL),
				s.runnerEnv(gitPath)); err != nil {
				return fmt.Errorf("bucket %s 添加失败（%s）：%w", bucket.Name, bucket.URL, err)
			}
		}
		commit, _ := gitCommit(ctx, gitPath, dir)
		if s.BucketStore != nil {
			_ = s.BucketStore.UpsertBucket(ctx, Bucket{
				Name:      bucket.Name,
				URL:       bucket.URL,
				CommitSHA: commit,
				Pinned:    true,
				Enabled:   true,
				UpdatedAt: s.now(),
			})
		}
	}
	return nil
}

// Buckets 合并磁盘与 scoop_buckets：磁盘是存在性权威，DB 保存 pin 状态。
func (s *Service) Buckets(ctx context.Context) ([]Bucket, error) {
	stored := map[string]Bucket{}
	if s.BucketStore != nil {
		list, err := s.BucketStore.Buckets(ctx)
		if err != nil {
			return nil, err
		}
		for _, bucket := range list {
			stored[bucket.Name] = bucket
		}
	}
	names, _ := readDirNames(s.Config.BucketsDir())
	seen := map[string]bool{}
	var out []Bucket
	for _, name := range names {
		if strings.HasPrefix(name, ".") {
			continue
		}
		seen[name] = true
		bucket := stored[name]
		bucket.Name = name
		if bucket.URL == "" {
			bucket.URL = s.Config.BucketURL(name)
		}
		if commit, err := gitCommit(ctx, "", filepath.Join(s.Config.BucketsDir(), name)); err == nil {
			bucket.CommitSHA = commit
		}
		if bucket.UpdatedAt.IsZero() {
			bucket.UpdatedAt = s.now()
		}
		if !bucket.Enabled && bucket.ID == "" {
			bucket.Enabled = true
		}
		if !bucket.Pinned && bucket.ID == "" {
			bucket.Pinned = true
		}
		out = append(out, bucket)
	}
	for name, bucket := range stored {
		if seen[name] {
			continue
		}
		out = append(out, bucket)
	}
	return out, nil
}

// BucketPinned 判断 bucket 是否处于 pin 状态；没有记录时按默认（pin）处理。
func (s *Service) BucketPinned(ctx context.Context, name string) (bool, error) {
	if s.BucketStore == nil {
		return true, nil
	}
	list, err := s.BucketStore.Buckets(ctx)
	if err != nil {
		return false, err
	}
	for _, bucket := range list {
		if strings.EqualFold(bucket.Name, name) {
			return bucket.Pinned, nil
		}
	}
	return true, nil
}

// SetBucketPinned 更新 pin 开关。
func (s *Service) SetBucketPinned(ctx context.Context, name string, pinned bool) error {
	if s.BucketStore == nil {
		return ErrNoStore
	}
	buckets, err := s.BucketStore.Buckets(ctx)
	if err != nil {
		return err
	}
	for _, bucket := range buckets {
		if strings.EqualFold(bucket.Name, name) {
			bucket.Pinned = pinned
			bucket.UpdatedAt = s.now()
			return s.BucketStore.UpsertBucket(ctx, bucket)
		}
	}
	return fmt.Errorf("%w: %s", ErrAppNotFound, name)
}

// AddBucket 添加一个白名单内的 bucket。
func (s *Service) AddBucket(ctx context.Context, name, url string) error {
	if !s.Config.BucketAllowed(name) {
		return fmt.Errorf("%w: %s", ErrBucketNotAllowed, name)
	}
	if strings.TrimSpace(url) == "" {
		url = s.Config.BucketURL(name)
	}
	if strings.TrimSpace(url) == "" {
		return fmt.Errorf("bucket %s 缺少 url", name)
	}
	gitPath, err := findGit(s.Config)
	if err != nil {
		return err
	}
	if _, err := s.Runner.Exec(ctx,
		scoopScript(s.Config.ScoopPS1(), "bucket", "add", name, url), s.runnerEnv(gitPath)); err != nil {
		return err
	}
	if s.BucketStore != nil {
		commit, _ := gitCommit(ctx, gitPath, filepath.Join(s.Config.BucketsDir(), name))
		return s.BucketStore.UpsertBucket(ctx, Bucket{
			Name: name, URL: url, CommitSHA: commit, Pinned: true, Enabled: true, UpdatedAt: s.now(),
		})
	}
	return nil
}

// RemoveBucket 删除 bucket 目录并清理记录。
func (s *Service) RemoveBucket(ctx context.Context, name string) error {
	if !s.Config.BucketAllowed(name) {
		return fmt.Errorf("%w: %s", ErrBucketNotAllowed, name)
	}
	if err := os.RemoveAll(filepath.Join(s.Config.BucketsDir(), name)); err != nil {
		return err
	}
	if s.BucketStore != nil {
		return s.BucketStore.DeleteBucket(ctx, name)
	}
	return nil
}

// UpdateBucket 拉取 bucket 最新提交；未取消 pin 时拒绝。
func (s *Service) UpdateBucket(ctx context.Context, name string, force bool) (Bucket, error) {
	if !s.Config.BucketAllowed(name) {
		return Bucket{}, fmt.Errorf("%w: %s", ErrBucketNotAllowed, name)
	}
	pinned, err := s.BucketPinned(ctx, name)
	if err != nil {
		return Bucket{}, err
	}
	if pinned && !force {
		return Bucket{}, fmt.Errorf("%w: bucket %s 处于 pin 状态，先取消 pin 或显式 force", ErrManifestUntrusted, name)
	}
	dir := filepath.Join(s.Config.BucketsDir(), name)
	gitPath, err := findGit(s.Config)
	if err != nil {
		return Bucket{}, err
	}
	if _, err := gitRun(ctx, gitPath, "-C", dir, "pull", "--ff-only"); err != nil {
		return Bucket{}, err
	}
	commit, err := gitCommit(ctx, gitPath, dir)
	if err != nil {
		return Bucket{}, err
	}
	bucket := Bucket{Name: name, URL: s.Config.BucketURL(name), CommitSHA: commit, Pinned: pinned, Enabled: true, UpdatedAt: s.now()}
	if s.BucketStore != nil {
		if err := s.BucketStore.UpsertBucket(ctx, bucket); err != nil {
			return Bucket{}, err
		}
	}
	return bucket, nil
}

// runnerEnv 是 scoop 子进程的完整环境：私有 SCOOP 根 + git 在 PATH 前面。
func (s *Service) runnerEnv(gitPath string) map[string]string {
	path := os.Getenv("PATH")
	if gitPath != "" {
		path = filepath.Dir(gitPath) + string(os.PathListSeparator) + path
	}
	return map[string]string{
		"SCOOP":               s.Config.Root(),
		"SCOOP_CACHE":         s.Config.CacheDir(),
		"SCOOP_CONFIG_HOME":   filepath.Join(s.Config.Root(), ".config"),
		"TEMP":                s.Config.TempDir(),
		"TMP":                 s.Config.TempDir(),
		"PATH":                path,
		"GIT_TERMINAL_PROMPT": "0",
	}
}

func findGit(cfg Config) (string, error) {
	for _, candidate := range []string{"git.exe", "git"} {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	for _, candidate := range []string{
		filepath.Join(cfg.ScoopDir(), "support", "git", "cmd", "git.exe"),
		filepath.Join(cfg.ScoopDir(), "support", "git", "bin", "git.exe"),
	} {
		if fileExists(candidate) {
			return candidate, nil
		}
	}
	return "", errors.New("未找到 git")
}

func findSevenZip(cfg Config) (string, error) {
	if candidate := filepath.Join(cfg.ScoopDir(), "support", "7zip", "7zr.exe"); fileExists(candidate) {
		return candidate, nil
	}
	// 随包资源（resources\scoop\7zr.exe）在 bootstrap 前也应可见，
	// 否则状态页会把"有资源、只是还没复制"误报成缺失。
	if configured := strings.TrimSpace(cfg.SevenZipPath); configured != "" {
		if info, err := os.Stat(configured); err == nil {
			candidate := configured
			if info.IsDir() {
				candidate = filepath.Join(configured, "7zr.exe")
			}
			if fileExists(candidate) {
				return candidate, nil
			}
		}
	}
	for _, name := range []string{"7zr.exe", "7z.exe", "7zr", "7z"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", errors.New("未找到 7zr/7z")
}

func gitCommit(ctx context.Context, gitPath, dir string) (string, error) {
	if gitPath == "" {
		resolved, err := findGit(Config{})
		if err != nil {
			return "", err
		}
		gitPath = resolved
	}
	out, err := gitRun(ctx, gitPath, "-C", dir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func gitRun(ctx context.Context, gitPath string, args ...string) ([]byte, error) {
	runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := execwin.Hide(exec.CommandContext(runCtx, gitPath, args...))
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("git %s 失败：%w：%s", strings.Join(args, " "), err, tail(string(output), 2048))
	}
	return output, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func readDirNames(path string) ([]string, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names, nil
}
