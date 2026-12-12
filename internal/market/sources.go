package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	DefaultMaxSources = 20

	maxSourceURLBytes = 2048

	maxSourceNameRunes = 64

	sourceFileName = "market_sources.json"
)

type Config struct {
	RemoteEnabled    bool
	OperatorSources  []string
	AllowUserSources bool
	AllowRemoteMCP   bool
	MaxSources       int
	TrustedKeys      map[string]string
}

func (c Config) MaxSourcesNormalized() int {
	switch {
	case c.MaxSources <= 0:
		return DefaultMaxSources
	case c.MaxSources > DefaultMaxSources:
		return DefaultMaxSources
	}
	return c.MaxSources
}

func (c Config) Normalized() Config {
	out := c
	out.MaxSources = c.MaxSourcesNormalized()
	out.OperatorSources = append([]string(nil), c.OperatorSources...)
	if c.TrustedKeys != nil {
		out.TrustedKeys = make(map[string]string, len(c.TrustedKeys))
		for k, v := range c.TrustedKeys {
			out.TrustedKeys[k] = v
		}
	}
	return out
}

func (c Config) OperatorSourceList() []Source {
	cfg := c.Normalized()
	out := make([]Source, 0, len(cfg.OperatorSources))
	seen := make(map[string]bool, len(cfg.OperatorSources))
	for _, raw := range cfg.OperatorSources {
		norm, err := ValidateSourceURL(raw)
		if err != nil {
			slog.Warn("market: skip invalid operator source", "url", raw, "reason", err.Error())
			continue
		}
		if seen[norm] {
			continue
		}
		if len(out) >= cfg.MaxSources {
			slog.Warn("market: operator source limit reached, ignoring the rest",
				"max", cfg.MaxSources, "ignored", norm)
			break
		}
		seen[norm] = true
		out = append(out, Source{
			ID:      SourceIDFromURL(norm),
			Name:    SourceNameFromURL(norm),
			URL:     norm,
			Type:    SourceTypeOperator,
			Enabled: true,
		})
	}
	return out
}

func ValidateSourceURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", NewSourceError("invalid_source_url", "url is required")
	}
	if len(trimmed) > maxSourceURLBytes {
		return "", NewSourceError("invalid_source_url",
			fmt.Sprintf("url exceeds %d bytes", maxSourceURLBytes))
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", NewSourceError("invalid_source_url", err.Error())
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", NewSourceError("source_url_not_https",
			fmt.Sprintf("scheme must be https, got %q", u.Scheme))
	}
	if u.Host == "" {
		return "", NewSourceError("invalid_source_url", "url has no host")
	}
	if u.User != nil {
		return "", NewSourceError("invalid_source_url", "url must not embed credentials")
	}
	u.Fragment = ""
	return u.String(), nil
}

type SourceStore interface {
	List(ctx context.Context, userID string) ([]Source, error)
	Put(ctx context.Context, userID string, src Source) error
	Delete(ctx context.Context, userID string, id string) error
}

var ErrUserSourcesDisabled = errors.New("user sources are disabled")

var ErrTooManySources = errors.New("market source limit reached")

var ErrSourceStoreUnavailable = errors.New("market source store unavailable")

var ErrSourceNotRemovable = errors.New("only user sources can be removed")

type FileSourceStore struct {
	dir string
	mu  sync.Mutex
}

func NewFileSourceStore(dir string) *FileSourceStore {
	if strings.TrimSpace(dir) == "" {
		dir = filepath.Join("data", "market")
	}
	return &FileSourceStore{dir: dir}
}

type sourceRecord struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	AddedAt string `json:"added_at,omitempty"`
}

type sourceFile struct {
	Sources []sourceRecord `json:"sources"`
}

func safeUserID(userID string) string {
	safe := filepath.Base(filepath.Clean(strings.ReplaceAll(userID, `\`, "/")))
	if safe == "." || safe == "" || safe == ".." || safe == string(filepath.Separator) {
		return "unknown"
	}
	return safe
}

func (s *FileSourceStore) path(userID string) string {
	return filepath.Join(s.dir, safeUserID(userID), sourceFileName)
}

func (s *FileSourceStore) readFile(userID string) sourceFile {
	var sf sourceFile
	data, err := os.ReadFile(s.path(userID))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("market: read user sources failed", "user", safeUserID(userID), "error", err)
		}
		return sf
	}
	if err := json.Unmarshal(data, &sf); err != nil {
		slog.Warn("market: user sources file is corrupt, ignoring it",
			"user", safeUserID(userID), "error", err)
		return sourceFile{}
	}
	return sf
}

func (s *FileSourceStore) writeFile(userID string, sf sourceFile) error {
	if sf.Sources == nil {
		sf.Sources = []sourceRecord{}
	}
	data, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal market sources: %w", err)
	}
	path := s.path(userID)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("mkdir market sources dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, sourceFileName+".tmp*")
	if err != nil {
		return fmt.Errorf("create temp market sources: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp market sources: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		slog.Debug("market: chmod user sources failed", "error", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp market sources: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("commit market sources: %w", err)
	}
	return nil
}

func (s *FileSourceStore) List(_ context.Context, userID string) ([]Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sf := s.readFile(userID)
	out := make([]Source, 0, len(sf.Sources))
	for _, rec := range sf.Sources {
		if strings.TrimSpace(rec.URL) == "" || strings.TrimSpace(rec.ID) == "" {
			continue
		}
		name := rec.Name
		if strings.TrimSpace(name) == "" {
			name = SourceNameFromURL(rec.URL)
		}
		out = append(out, Source{
			ID:      rec.ID,
			Name:    name,
			URL:     rec.URL,
			Type:    SourceTypeUser,
			Enabled: true,
		})
	}
	return out, nil
}

func (s *FileSourceStore) Put(_ context.Context, userID string, src Source) error {
	if strings.TrimSpace(src.ID) == "" || strings.TrimSpace(src.URL) == "" {
		return fmt.Errorf("market source requires id and url")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	sf := s.readFile(userID)
	rec := sourceRecord{
		ID:      src.ID,
		Name:    src.Name,
		URL:     src.URL,
		AddedAt: time.Now().UTC().Format(time.RFC3339),
	}
	replaced := false
	for i := range sf.Sources {
		if sf.Sources[i].ID == src.ID {
			if sf.Sources[i].AddedAt != "" {
				rec.AddedAt = sf.Sources[i].AddedAt
			}
			sf.Sources[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		sf.Sources = append(sf.Sources, rec)
	}
	return s.writeFile(userID, sf)
}

func (s *FileSourceStore) Delete(_ context.Context, userID string, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	sf := s.readFile(userID)
	kept := make([]sourceRecord, 0, len(sf.Sources))
	removed := false
	for _, rec := range sf.Sources {
		if rec.ID == id {
			removed = true
			continue
		}
		kept = append(kept, rec)
	}
	if !removed {
		return nil
	}
	sf.Sources = kept
	return s.writeFile(userID, sf)
}

func truncateRunes(s string, max int) string {
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max])
}
