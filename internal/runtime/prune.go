package runtime

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// PruneOptions 控制回收范围。Apply=false 时只返回候选。
type PruneOptions struct {
	Apply bool
	Keep  int
	TTL   time.Duration
}

// PruneCandidate 是一条可回收的安装及原因（ttl / keep）。
type PruneCandidate struct {
	Install Install `json:"install"`
	Reason  string  `json:"reason"`
}

// Prune 按 TTL 与每 kind 保留数量回收安装。
//
// 只回收未被任何作用域绑定的安装；Keep 按 last_used_at（缺失时用
// installed_at）降序保留最新 N 个。Apply=true 时逐个 Uninstall。
func (s *Service) Prune(ctx context.Context, opts PruneOptions) ([]PruneCandidate, error) {
	if s.Store == nil {
		return nil, ErrNoStore
	}
	installs, err := s.Store.Installs(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	lastUsed := func(install Install) time.Time {
		if install.LastUsedAt != nil {
			return *install.LastUsedAt
		}
		return install.InstalledAt
	}
	ordered := append([]Install(nil), installs...)
	sort.Slice(ordered, func(i, j int) bool {
		return lastUsed(ordered[i]).After(lastUsed(ordered[j]))
	})

	kept := make(map[string]int)
	candidates := make([]PruneCandidate, 0)
	for _, install := range ordered {
		count, err := s.Store.BindingCount(ctx, install.Kind, install.Version)
		if err != nil {
			return nil, err
		}
		if count > 0 {
			kept[install.Kind]++
			continue
		}
		reason := ""
		if opts.TTL > 0 && now.Sub(lastUsed(install)) > opts.TTL {
			reason = "ttl"
		} else if opts.Keep > 0 && kept[install.Kind] >= opts.Keep {
			reason = "keep"
		}
		if reason == "" {
			kept[install.Kind]++
			continue
		}
		candidates = append(candidates, PruneCandidate{Install: install, Reason: reason})
		if opts.Apply {
			if err := s.Uninstall(ctx, install.ID); err != nil {
				return candidates, err
			}
		}
	}
	return candidates, nil
}

// Cleanup 处理安装中断残留：删除 installing/removing 行与目录、
// 清空下载中转、清掉 .staging-* 与 .old-* 残留。
func (s *Service) Cleanup(ctx context.Context) error {
	if s.Store == nil {
		return ErrNoStore
	}
	installs, err := s.Store.Installs(ctx)
	if err != nil {
		return err
	}
	for _, install := range installs {
		if install.Status != "installing" && install.Status != "removing" {
			continue
		}
		platform := install.Platform
		if platform == "" {
			platform = s.Platform
		}
		_ = os.RemoveAll(filepath.Join(s.runtimesDir(), install.Kind, install.Version, platform))
		if err := s.Store.DeleteInstall(ctx, install.ID); err != nil {
			return err
		}
	}
	_ = os.RemoveAll(s.downloadDir())
	return filepath.WalkDir(s.runtimesDir(), func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || !entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".staging-") || strings.Contains(name, ".old-") {
			_ = os.RemoveAll(path)
			return filepath.SkipDir
		}
		return nil
	})
}
