package api


import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type ProjectContentHit struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

const (
	contentSearchMaxFiles = 3000
	contentSearchMaxBytes = 16 << 20
	contentSearchFileMax  = 1 << 20
	contentSearchLineMax  = 240
	contentSearchHitsMax  = 200
)

var contentSearchSkipDirs = map[string]bool{
	".git": true, ".svn": true, ".hg": true, "node_modules": true,
	"dist": true, "build": true, "out": true, "target": true,
	".venv": true, "venv": true, "__pycache__": true, ".mypy_cache": true,
	".pytest_cache": true, ".next": true, ".nuxt": true, "vendor": true,
	"coverage": true, ".idea": true, ".vscode": true,
}

func searchProjectContent(
	ctx context.Context, root, query string, limit int,
) ([]ProjectContentHit, bool, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	hits := make([]ProjectContentHit, 0)
	if q == "" {
		return hits, false, nil
	}
	if limit <= 0 || limit > contentSearchHitsMax {
		limit = 50
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, false, errRootUnavailable
	}

	files := 0
	readBytes := 0
	truncated := false
	err = filepath.WalkDir(realRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			truncated = true
			return ctx.Err()
		default:
		}
		name := d.Name()
		if d.IsDir() {
			if path != realRoot && contentSearchSkipDirs[name] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		files++
		if files > contentSearchMaxFiles || readBytes >= contentSearchMaxBytes {
			truncated = true
			return filepath.SkipAll
		}
		rel, err := filepath.Rel(realRoot, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		buf, err := io.ReadAll(io.LimitReader(f, contentSearchFileMax))
		_ = f.Close()
		if err != nil {
			return nil
		}
		readBytes += len(buf)
		if isBinaryContent(buf) {
			return nil
		}
		lines := strings.Split(string(buf), "\n")
		for i, line := range lines {
			line = strings.TrimRight(line, "\r")
			if !strings.Contains(strings.ToLower(line), q) {
				continue
			}
			text := strings.TrimSpace(line)
			if len(text) > contentSearchLineMax {
				text = text[:contentSearchLineMax] + "…"
			}
			hits = append(hits, ProjectContentHit{Path: rel, Line: i + 1, Text: text})
			if len(hits) >= limit {
				truncated = true
				return filepath.SkipAll
			}
		}
		return nil
	})
	if err != nil && err != context.Canceled && err != context.DeadlineExceeded {
		return hits, truncated, err
	}
	return hits, truncated, nil
}

func isBinaryContent(b []byte) bool {
	n := len(b)
	if n > 512 {
		n = 512
	}
	for i := 0; i < n; i++ {
		if b[i] == 0 {
			return true
		}
	}
	return false
}
