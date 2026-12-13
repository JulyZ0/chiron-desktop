package runtime

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/id"
)

const maxArchiveBytes int64 = 2 << 30

// Service 是安装、解析与环境注入的入口。
type Service struct {
	Store    Store
	Index    Index
	DataDir  string
	Platform string
	TenantID string
	HTTP     *http.Client
	Now      func() time.Time
	// QuotaBytes / KindQuotaBytes 是磁盘配额；<=0 表示不限制。
	QuotaBytes     int64
	KindQuotaBytes int64
}

// NewService 构造运行时服务。DataDir 通常是用户数据目录。
func NewService(store Store, index Index, dataDir string) *Service {
	return &Service{
		Store:          store,
		Index:          index,
		DataDir:        dataDir,
		Platform:       DefaultPlatform,
		HTTP:           &http.Client{Timeout: 10 * time.Minute},
		QuotaBytes:     20 << 30,
		KindQuotaBytes: 5 << 30,
	}
}

// DefaultDataDir 与桌面壳的 UserDataDir 对齐：<UserConfigDir>/Chiron。
func DefaultDataDir() string {
	if explicit := strings.TrimSpace(os.Getenv("CHIRON_DESKTOP_USER_DATA")); explicit != "" {
		return explicit
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "chiron")
	}
	return filepath.Join(dir, "Chiron")
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) newID() string {
	if value, err := id.UUID(); err == nil {
		return value
	}
	return fmt.Sprintf("rt-%d", time.Now().UnixNano())
}

func (s *Service) newToken() string {
	var buffer [8]byte
	if _, err := rand.Read(buffer[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buffer[:])
}

func (s *Service) httpClient() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return http.DefaultClient
}

func (s *Service) runtimesDir() string {
	return filepath.Join(s.DataDir, "runtimes")
}

func (s *Service) downloadDir() string {
	return filepath.Join(s.runtimesDir(), ".download")
}

func (s *Service) targetDir(record Record) string {
	platform := record.Platform
	if platform == "" {
		platform = s.Platform
	}
	return filepath.Join(s.runtimesDir(), record.Kind, record.Version, platform)
}

// Install 是 fail-closed 的四步：策略判定 → 下载 → 校验 → 解包/原子落盘。
func (s *Service) Install(ctx context.Context, kind, version string) (Install, error) {
	if s.Store == nil {
		return Install{}, ErrNoStore
	}
	record, ok := s.Index.Find(kind, version)
	if !ok {
		return Install{}, fmt.Errorf("%w: %s@%s", ErrNotInManifest, kind, version)
	}
	state, err := s.Store.PolicyState(ctx, s.TenantID, kind, version)
	if err != nil {
		return Install{}, err
	}
	if state == "denied" {
		return Install{}, fmt.Errorf("%w: %s@%s", ErrPolicyDenied, kind, version)
	}
	if err := s.checkQuota(ctx, record); err != nil {
		return Install{}, err
	}

	target := s.targetDir(record)
	platform := record.Platform
	if platform == "" {
		platform = s.Platform
	}
	if existing, found, lookupErr := s.Store.InstallByKey(ctx, kind, version, platform); lookupErr != nil {
		return Install{}, lookupErr
	} else if found && (existing.Status == "installed" || existing.Status == "verified") {
		if info, statErr := os.Stat(existing.EntryPath); statErr == nil && !info.IsDir() {
			_ = s.Store.TouchInstall(ctx, existing.ID, s.now())
			return existing, nil
		}
	}

	sourceURL, err := s.Index.DownloadURL(record)
	if err != nil {
		return Install{}, err
	}
	installID := s.newID()
	row := Install{
		ID:          installID,
		Kind:        kind,
		Version:     version,
		Platform:    platform,
		RootPath:    record.RootDir(target),
		EntryPath:   record.EntryPath(target),
		SHA256:      record.SHA256,
		SourceURL:   sourceURL,
		SizeBytes:   record.SizeBytes,
		Status:      "installing",
		InstalledAt: s.now(),
	}
	if err := s.Store.InsertInstall(ctx, row); err != nil {
		return Install{}, err
	}

	fail := func(cause error) (Install, error) {
		_ = s.Store.UpdateInstallStatus(ctx, installID, "broken", cause.Error())
		return Install{}, cause
	}

	archive, actualSHA, size, err := s.download(ctx, record)
	if err != nil {
		return fail(err)
	}
	if !strings.EqualFold(actualSHA, record.SHA256) {
		return fail(fmt.Errorf("%w: 预期 %s，实际 %s", ErrChecksumMismatch, record.SHA256, actualSHA))
	}

	staging := filepath.Join(filepath.Dir(target), ".staging-"+s.newToken())
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return fail(err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(staging)
		}
	}()

	if err := extractZip(archive, staging); err != nil {
		return fail(err)
	}
	entry := record.EntryPath(staging)
	if info, statErr := os.Stat(entry); statErr != nil || info.IsDir() {
		return fail(fmt.Errorf("%w: %s", ErrEntryMissing, filepath.Join(record.Root, record.Entry)))
	}
	if err := replaceDir(staging, target, s.newToken()); err != nil {
		return fail(err)
	}
	cleanup = false

	row.RootPath = record.RootDir(target)
	row.EntryPath = record.EntryPath(target)
	row.SizeBytes = size
	row.SizeOnDiskBytes = dirSize(target)
	row.Status = "installed"
	row.InstalledAt = s.now()
	if err := s.Store.InsertInstall(ctx, row); err != nil {
		return Install{}, err
	}
	return row, nil
}

// checkQuota 在下载前做磁盘配额判定：全局与单 kind 两条线。
func (s *Service) checkQuota(ctx context.Context, record Record) error {
	if s.QuotaBytes <= 0 && s.KindQuotaBytes <= 0 {
		return nil
	}
	installs, err := s.Store.Installs(ctx)
	if err != nil {
		return err
	}
	var total, kindTotal int64
	for _, install := range installs {
		if install.Kind == record.Kind && install.Version == record.Version {
			continue
		}
		total += install.SizeOnDiskBytes
		if install.Kind == record.Kind {
			kindTotal += install.SizeOnDiskBytes
		}
	}
	need := record.SizeBytes
	if need < 0 {
		need = 0
	}
	if s.QuotaBytes > 0 && total+need > s.QuotaBytes {
		return fmt.Errorf("%w: 全局 %d + %d > %d", ErrDiskQuotaExceeded, total, need, s.QuotaBytes)
	}
	if s.KindQuotaBytes > 0 && kindTotal+need > s.KindQuotaBytes {
		return fmt.Errorf("%w: %s %d + %d > %d", ErrDiskQuotaExceeded, record.Kind, kindTotal, need, s.KindQuotaBytes)
	}
	return nil
}

func (s *Service) download(ctx context.Context, record Record) (string, string, int64, error) {
	if err := os.MkdirAll(s.downloadDir(), 0o700); err != nil {
		return "", "", 0, err
	}
	local := filepath.Join(s.downloadDir(), record.ArchiveName())
	if info, err := os.Stat(local); err == nil && info.Mode().IsRegular() {
		if record.SizeBytes == 0 || info.Size() == record.SizeBytes {
			if digest, hashErr := hashFile(local); hashErr == nil {
				return local, digest, info.Size(), nil
			}
		}
		_ = os.Remove(local)
	}

	url, err := s.Index.DownloadURL(record)
	if err != nil {
		return "", "", 0, err
	}
	part := local + ".part"
	out, err := os.Create(part)
	if err != nil {
		return "", "", 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		_ = out.Close()
		_ = os.Remove(part)
		return "", "", 0, err
	}
	response, err := s.httpClient().Do(request)
	if err != nil {
		_ = out.Close()
		_ = os.Remove(part)
		return "", "", 0, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		_ = out.Close()
		_ = os.Remove(part)
		return "", "", 0, fmt.Errorf("下载运行时失败：HTTP %d", response.StatusCode)
	}
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(out, hasher), io.LimitReader(response.Body, maxArchiveBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(part)
		return "", "", 0, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(part)
		return "", "", 0, closeErr
	}
	if written > maxArchiveBytes {
		_ = os.Remove(part)
		return "", "", 0, fmt.Errorf("%w: 压缩包超过 %d 字节", ErrDiskQuotaExceeded, maxArchiveBytes)
	}
	if err := os.Rename(part, local); err != nil {
		_ = os.Remove(part)
		return "", "", 0, err
	}
	return local, hex.EncodeToString(hasher.Sum(nil)), written, nil
}

// Uninstall 删除一个安装；仍被绑定时拒绝。
func (s *Service) Uninstall(ctx context.Context, installID string) error {
	if s.Store == nil {
		return ErrNoStore
	}
	installs, err := s.Store.Installs(ctx)
	if err != nil {
		return err
	}
	install, ok := findInstall(installs, installID)
	if !ok {
		return fmt.Errorf("%w: %s", ErrInstallNotFound, installID)
	}
	count, err := s.Store.BindingCount(ctx, install.Kind, install.Version)
	if err != nil {
		return err
	}
	if count > 0 {
		return fmt.Errorf("%w: %s@%s 仍被 %d 个作用域使用", ErrInUse, install.Kind, install.Version, count)
	}
	if err := s.checkVenvReferences(ctx, install.Kind, install.Version); err != nil {
		return err
	}
	platform := install.Platform
	if platform == "" {
		platform = s.Platform
	}
	if err := os.RemoveAll(filepath.Join(s.runtimesDir(), install.Kind, install.Version, platform)); err != nil {
		return err
	}
	return s.Store.DeleteInstall(ctx, installID)
}

// Verify 校验 entry 与下载缓存；不通过则标记 broken。
func (s *Service) Verify(ctx context.Context, installID string) (Install, error) {
	if s.Store == nil {
		return Install{}, ErrNoStore
	}
	installs, err := s.Store.Installs(ctx)
	if err != nil {
		return Install{}, err
	}
	install, ok := findInstall(installs, installID)
	if !ok {
		return Install{}, fmt.Errorf("%w: %s", ErrInstallNotFound, installID)
	}
	if info, statErr := os.Stat(install.EntryPath); statErr != nil || info.IsDir() {
		_ = s.Store.UpdateInstallStatus(ctx, installID, "broken", "entry missing")
		return Install{}, fmt.Errorf("%w: %s", ErrEntryMissing, install.EntryPath)
	}
	if record, found := s.Index.Find(install.Kind, install.Version); found {
		cached := filepath.Join(s.downloadDir(), record.ArchiveName())
		if _, statErr := os.Stat(cached); statErr == nil {
			digest, hashErr := hashFile(cached)
			if hashErr != nil || !strings.EqualFold(digest, install.SHA256) {
				_ = s.Store.UpdateInstallStatus(ctx, installID, "broken", "checksum mismatch")
				return Install{}, fmt.Errorf("%w: 缓存压缩包校验失败", ErrChecksumMismatch)
			}
		}
	}
	at := s.now()
	if err := s.Store.MarkVerified(ctx, installID, at); err != nil {
		return Install{}, err
	}
	install.Status = "verified"
	install.VerifiedAt = &at
	return install, nil
}

// List 返回全部安装。
func (s *Service) List(ctx context.Context) ([]Install, error) {
	if s.Store == nil {
		return nil, ErrNoStore
	}
	return s.Store.Installs(ctx)
}

func findInstall(installs []Install, installID string) (Install, bool) {
	for _, install := range installs {
		if install.ID == installID {
			return install, true
		}
	}
	return Install{}, false
}

func hashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func dirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		if info, statErr := entry.Info(); statErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

func extractZip(archive, dest string) error {
	reader, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("打开压缩包失败：%w", err)
	}
	defer func() { _ = reader.Close() }()
	root := filepath.Clean(dest)
	for _, file := range reader.File {
		target := filepath.Join(root, filepath.FromSlash(file.Name))
		relative, err := filepath.Rel(root, target)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("压缩包路径越界：%s", file.Name)
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		source, err := file.Open()
		if err != nil {
			return err
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			_ = source.Close()
			return err
		}
		_, copyErr := io.Copy(output, source)
		_ = source.Close()
		closeErr := output.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

// replaceDir 用 staging 替换 target；target 先移到备份再删，
// 失败时把备份移回来，避免留下半个运行时。
func replaceDir(staging, target, token string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	backup := ""
	if _, err := os.Stat(target); err == nil {
		backup = target + ".old-" + token
		if err := os.Rename(target, backup); err != nil {
			return err
		}
	}
	if err := os.Rename(staging, target); err != nil {
		if backup != "" {
			_ = os.Rename(backup, target)
		}
		return err
	}
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	return nil
}

// ErrNoDownload 预留给离线模式缺少压缩包的场景。
var ErrNoDownload = errors.New("runtime.download_missing")
