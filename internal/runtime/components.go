package runtime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FindComponent 在清单里按父 kind + 组件名 + 版本查找。
//
// 组件与运行时共用 index.json 的 runtimes 数组，靠 Name 区分；
// name 为空时必须拒绝，否则会把主运行时误当组件安装。
func (i Index) FindComponent(kind, name, version string) (Record, bool) {
	if strings.TrimSpace(name) == "" {
		return Record{}, false
	}
	for _, record := range i.Runtimes {
		if record.Name == name && record.Kind == kind && record.Version == version {
			return record, true
		}
	}
	return Record{}, false
}

// InstallComponent 安装一个子组件（pnpm/npm/pip…）。
//
// 目录与运行时分开：<dataDir>/runtimes/components/<kind>/<name>/<version>，
// 同一组件的多个版本可以并存，绑定用 components 选择版本。
func (s *Service) InstallComponent(ctx context.Context, kind, name, version string) (Component, error) {
	if s.Store == nil {
		return Component{}, ErrNoStore
	}
	record, ok := s.Index.FindComponent(kind, name, version)
	if !ok {
		return Component{}, fmt.Errorf("%w: %s/%s@%s", ErrNotInManifest, kind, name, version)
	}
	target := filepath.Join(s.runtimesDir(), "components", kind, name, version)
	if existing, found, err := s.Store.ComponentByKey(ctx, kind, name, version); err != nil {
		return Component{}, err
	} else if found {
		if info, statErr := os.Stat(existing.EntryPath); statErr == nil && !info.IsDir() {
			return existing, nil
		}
	}

	archive, actualSHA, size, _, err := s.download(ctx, record)
	if err != nil {
		return Component{}, err
	}
	if !strings.EqualFold(actualSHA, record.SHA256) {
		return Component{}, fmt.Errorf("%w: 预期 %s，实际 %s", ErrChecksumMismatch, record.SHA256, actualSHA)
	}

	staging := filepath.Join(filepath.Dir(target), ".staging-"+s.newToken())
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return Component{}, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(staging)
		}
	}()
	if err := extractZip(archive, staging); err != nil {
		return Component{}, err
	}
	entry := record.EntryPath(staging)
	if info, statErr := os.Stat(entry); statErr != nil || info.IsDir() {
		return Component{}, fmt.Errorf("%w: %s", ErrEntryMissing, filepath.Join(record.Root, record.Entry))
	}
	if err := replaceDir(staging, target, s.newToken()); err != nil {
		return Component{}, err
	}
	cleanup = false

	component := Component{
		ID:          s.newID(),
		Kind:        kind,
		Name:        name,
		Version:     version,
		RootPath:    record.RootDir(target),
		EntryPath:   record.EntryPath(target),
		SHA256:      record.SHA256,
		SizeBytes:   size,
		InstalledAt: s.now(),
	}
	if err := s.Store.UpsertComponent(ctx, component); err != nil {
		return Component{}, err
	}
	return component, nil
}
