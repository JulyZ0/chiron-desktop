package scoop

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// CacheCandidate 是缓存清理的候选项。
type CacheCandidate struct {
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
}

// PruneCache 按 mtime LRU 把缓存压到上限以内。
//
// apply=false 时只返回候选（dry-run），不删除；调用方在管理页先预览。
func (s *Service) PruneCache(ctx context.Context, apply bool) ([]CacheCandidate, int64, error) {
	_ = ctx
	root := s.Config.CacheDir()
	type fileEntry struct {
		path    string
		size    int64
		modTime time.Time
	}
	var files []fileEntry
	var total int64
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		info, statErr := entry.Info()
		if statErr != nil || !info.Mode().IsRegular() {
			return nil
		}
		files = append(files, fileEntry{path: path, size: info.Size(), modTime: info.ModTime()})
		total += info.Size()
		return nil
	})
	limit := s.Config.CacheLimitBytes
	if limit <= 0 || total <= limit {
		return nil, total, nil
	}
	sort.Slice(files, func(i, j int) bool { return files[i].modTime.Before(files[j].modTime) })
	need := total - limit
	var candidates []CacheCandidate
	for _, file := range files {
		if need <= 0 {
			break
		}
		candidates = append(candidates, CacheCandidate{Path: file.path, Size: file.size, ModTime: file.modTime})
		need -= file.size
		if apply {
			if err := os.Remove(file.path); err != nil {
				return candidates, total, err
			}
			total -= file.size
		}
	}
	return candidates, total, nil
}
