package storage

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type FileStore interface {
	Read(ctx context.Context, path string) ([]byte, error)
	Write(ctx context.Context, path string, data []byte) error
	WriteStream(ctx context.Context, path string, r io.Reader, size int64, perm os.FileMode) error
	OpenStream(ctx context.Context, path string) (io.ReadCloser, error)
	Delete(ctx context.Context, path string) error
	List(ctx context.Context, prefix string) ([]FileInfo, error)
}

type FileInfo struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	IsDir    bool   `json:"is_dir"`
	Modified string `json:"modified"`
}

type LocalStore struct {
	Root string
}

func NewLocalStore(root string) *LocalStore {
	return &LocalStore{Root: root}
}

func (s *LocalStore) Read(ctx context.Context, path string) ([]byte, error) {
	fullPath, err := s.safePath(path)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(fullPath)
}

func (s *LocalStore) Write(ctx context.Context, path string, data []byte) error {
	fullPath, err := s.safePath(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(fullPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}

func (s *LocalStore) Delete(ctx context.Context, path string) error {
	fullPath, err := s.safePath(path)
	if err != nil {
		return err
	}
	return os.Remove(fullPath)
}

func (s *LocalStore) WriteStream(ctx context.Context, path string, r io.Reader, size int64, perm os.FileMode) error {
	fullPath, err := s.safePath(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
		return err
	}
	if perm == 0 {
		perm = 0644
	}
	f, err := os.OpenFile(fullPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if _, err := io.Copy(f, r); err != nil {
		return err
	}
	return f.Sync()
}

func (s *LocalStore) OpenStream(ctx context.Context, path string) (io.ReadCloser, error) {
	fullPath, err := s.safePath(path)
	if err != nil {
		return nil, err
	}
	return os.Open(fullPath)
}

func (s *LocalStore) List(ctx context.Context, prefix string) ([]FileInfo, error) {
	fullPath, err := s.safePath(prefix)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(fullPath)
	if err != nil {
		return nil, err
	}

	var files []FileInfo
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, FileInfo{
			Path:     filepath.Join(prefix, e.Name()),
			Size:     info.Size(),
			IsDir:    e.IsDir(),
			Modified: info.ModTime().Format("2006-01-02T15:04:05Z"),
		})
	}
	return files, nil
}

func (s *LocalStore) safePath(path string) (string, error) {
	fullPath := filepath.Join(s.Root, path)
	cleaned := filepath.Clean(fullPath)
	root := filepath.Clean(s.Root)
	rel, err := filepath.Rel(root, cleaned)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("path traversal blocked: %s", path)
	}
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		resolved, err = filepath.EvalSymlinks(filepath.Dir(cleaned))
		if err != nil {
			return cleaned, nil
		}
	}
	resRoot := root
	if r, err := filepath.EvalSymlinks(root); err == nil {
		resRoot = r
	}
	rel2, err := filepath.Rel(resRoot, resolved)
	if err != nil || strings.HasPrefix(rel2, "..") {
		return "", fmt.Errorf("symlink escape blocked: %s", path)
	}
	return cleaned, nil
}

func NewStore(backend, root, endpoint, bucket, accessKey, secretKey string, useSSL bool) (FileStore, error) {
	switch backend {
	case "local", "":
		if err := os.MkdirAll(root, 0755); err != nil {
			return nil, fmt.Errorf("create storage root: %w", err)
		}
		return NewLocalStore(root), nil
	case "s3":
		store, err := NewS3Store(endpoint, bucket, "", accessKey, secretKey, "", useSSL)
		if err != nil {
			return nil, fmt.Errorf("s3 init: %w", err)
		}
		return store, nil
	default:
		return nil, fmt.Errorf("unknown storage backend: %s", backend)
	}
}
