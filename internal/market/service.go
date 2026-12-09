package market

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
)

type SourceType string

const (
	SourceTypeBuiltin  SourceType = "builtin"
	SourceTypeOperator SourceType = "operator"
	SourceTypeUser     SourceType = "user"
)

type Source struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	URL       string     `json:"url,omitempty"`
	Type      SourceType `json:"type"`
	Enabled   bool       `json:"enabled"`
	LastOKAt  string     `json:"last_ok_at,omitempty"`
	LastError string     `json:"last_error,omitempty"`
	Stale     bool       `json:"stale,omitempty"`
	Count     int        `json:"count"`
}

type Warning struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
}

type FetchResult struct {
	Items       []Item
	Stale       bool
	StaleReason string
	Warnings    []Warning

	err error
}

type Fetcher interface {
	Fetch(ctx context.Context, src Source) (FetchResult, error)
}

type Service struct {
	fetcher Fetcher

	mu        sync.RWMutex
	externals []Source

	cfgMu      sync.RWMutex
	config     Config
	configured bool

	userStore SourceStore
}

func NewService(fetcher Fetcher) *Service {
	return &Service{fetcher: fetcher, config: Config{}.Normalized()}
}

func (s *Service) SetExternals(srcs []Source) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.externals = append([]Source(nil), srcs...)
}

func (s *Service) Externals() []Source {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Source(nil), s.externals...)
}

func (s *Service) Configure(cfg Config) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	s.config = cfg.Normalized()
	s.configured = true
}

func (s *Service) Config() Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	if !s.configured {
		return Config{RemoteEnabled: s.fetcher != nil}.Normalized()
	}
	return s.config.Normalized()
}

func (s *Service) SetUserStore(store SourceStore) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	s.userStore = store
}

func (s *Service) UserSources(userID string) []Source {
	store := s.store()
	if store == nil || strings.TrimSpace(userID) == "" {
		return nil
	}
	srcs, err := store.List(context.Background(), userID)
	if err != nil {
		slog.Warn("market: list user sources failed", "user", userID, "error", err)
		return nil
	}
	return srcs
}

func (s *Service) store() SourceStore {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.userStore
}

func (s *Service) ResolveSources(userID string) []Source {
	cfg := s.Config()
	max := cfg.MaxSourcesNormalized()

	out := []Source{{
		ID:      SourceBuiltin,
		Name:    "builtin",
		Type:    SourceTypeBuiltin,
		Enabled: true,
	}}

	externals := make([]Source, 0, len(cfg.OperatorSources)+len(s.Externals())+2)
	seen := make(map[string]bool, len(cfg.OperatorSources)+2)
	add := func(src Source, origin string) {
		key := strings.TrimSpace(src.ID)
		if key == "" {
			key = strings.TrimSpace(src.URL)
		}
		if key == "" {
			return
		}
		if seen[key] {
			return
		}
		if u := strings.TrimSpace(src.URL); u != "" {
			if seen[u] {
				return
			}
			seen[u] = true
		}
		if len(externals) >= max {
			slog.Warn("market: source limit reached, ignoring the rest",
				"max", max, "ignored", key, "origin", origin)
			return
		}
		seen[key] = true
		externals = append(externals, src)
	}

	for _, src := range cfg.OperatorSourceList() {
		add(src, "operator")
	}
	for _, src := range s.Externals() {
		add(src, "externals")
	}
	for _, src := range s.UserSources(userID) {
		add(src, "user")
	}

	if !cfg.RemoteEnabled {
		for i := range externals {
			externals[i].Enabled = false
		}
	}
	return sortedSources(append(out, externals...))
}

func (s *Service) AddUserSource(ctx context.Context, userID, rawURL, name string) (Source, error) {
	cfg := s.Config()
	if !cfg.AllowUserSources {
		return Source{}, ErrUserSourcesDisabled
	}
	store := s.store()
	if store == nil {
		return Source{}, ErrSourceStoreUnavailable
	}
	if strings.TrimSpace(userID) == "" {
		return Source{}, ErrUserSourcesDisabled
	}

	norm, err := ValidateSourceURL(rawURL)
	if err != nil {
		return Source{}, err
	}
	id := SourceIDFromURL(norm)

	count := 0
	max := cfg.MaxSourcesNormalized()
	for _, src := range s.ResolveSources(userID) {
		if src.Type == SourceTypeBuiltin {
			continue
		}
		count++
		if src.ID == id || (src.URL != "" && strings.EqualFold(strings.TrimSpace(src.URL), norm)) {
			return src, nil
		}
	}
	if count >= max {
		return Source{}, fmt.Errorf("%w: max %d sources (hard cap %d)",
			ErrTooManySources, max, DefaultMaxSources)
	}

	display := truncateRunes(strings.TrimSpace(name), maxSourceNameRunes)
	if display == "" {
		display = SourceNameFromURL(norm)
	}
	src := Source{
		ID:      id,
		Name:    display,
		URL:     norm,
		Type:    SourceTypeUser,
		Enabled: cfg.RemoteEnabled,
	}
	if err := store.Put(ctx, userID, src); err != nil {
		return Source{}, err
	}
	return src, nil
}

func (s *Service) RemoveUserSource(ctx context.Context, userID, id string) error {
	store := s.store()
	if store == nil {
		return ErrSourceStoreUnavailable
	}
	if strings.TrimSpace(userID) == "" {
		return ErrSourceStoreUnavailable
	}
	for _, src := range s.UserSources(userID) {
		if src.ID == id {
			return store.Delete(ctx, userID, id)
		}
	}
	for _, src := range s.ResolveSources(userID) {
		if src.ID == id {
			return fmt.Errorf("%w: %s source", ErrSourceNotRemovable, src.Type)
		}
	}
	return nil
}

type Snapshot struct {
	Sources  []Source
	Items    []Item
	Warnings []Warning
}

func (s *Service) Load(ctx context.Context) Snapshot {
	return s.LoadFor(ctx, "")
}

func (s *Service) LoadFor(ctx context.Context, userID string) Snapshot {
	builtin := BuiltinItems()
	out := Snapshot{Items: builtin}

	externals := make([]Source, 0, 4)
	for _, src := range s.ResolveSources(userID) {
		if src.Type == SourceTypeBuiltin {
			src.Count = len(builtin)
			out.Sources = append(out.Sources, src)
			continue
		}
		externals = append(externals, src)
	}
	if len(externals) == 0 {
		return out
	}
	if s.fetcher == nil || !s.Config().RemoteEnabled {
		for _, src := range externals {
			src.Count = 0
			src.Enabled = false
			out.Sources = append(out.Sources, src)
			out.Warnings = append(out.Warnings, Warning{
				Source: src.ID,
				Reason: "remote_disabled",
			})
		}
		return out
	}

	type result struct {
		idx int
		src Source
		res FetchResult
		err error
	}
	results := make([]result, len(externals))
	var wg sync.WaitGroup
	for i, src := range externals {
		results[i].idx = i
		results[i].src = src
		if !src.Enabled {
			continue
		}
		wg.Add(1)
		go func(i int, src Source) {
			defer wg.Done()
			res, err := s.fetcher.Fetch(ctx, src)
			results[i].res = res
			results[i].err = err
			if err == nil && res.Stale {
				results[i].err = nil
			}
		}(i, src)
	}
	wg.Wait()

	for _, r := range results {
		src := r.src
		if !src.Enabled {
			src.Count = 0
			out.Sources = append(out.Sources, src)
			continue
		}
		if r.err != nil {
			src.Count = 0
			src.LastError = errReason(r.err)
			out.Sources = append(out.Sources, src)
			out.Warnings = append(out.Warnings, Warning{
				Source: src.ID,
				Reason: r.err.Error(),
				Detail: errDetail(r.err),
			})
			continue
		}
		src.Count = len(r.res.Items)
		src.Stale = r.res.Stale
		if r.res.Stale {
			src.LastError = r.res.StaleReason
		}
		out.Sources = append(out.Sources, src)
		out.Items = append(out.Items, r.res.Items...)
		out.Warnings = append(out.Warnings, r.res.Warnings...)
	}

	sortItems(out.Items)
	return out
}

type errReasoner interface {
	Reason() string
	Detail() string
}

func errReason(err error) string {
	var r errReasoner
	if errors.As(err, &r) {
		return r.Reason()
	}
	return "source_unreachable"
}

func errDetail(err error) string {
	var r errReasoner
	if errors.As(err, &r) {
		return r.Detail()
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

type SourceError struct {
	Code       string
	DetailText string
}

func (e *SourceError) Error() string  { return e.Code }
func (e *SourceError) Reason() string { return e.Code }
func (e *SourceError) Detail() string { return e.DetailText }

func NewSourceError(code, detail string) *SourceError {
	return &SourceError{Code: code, DetailText: detail}
}

func sourceTypeRank(t SourceType) int {
	switch t {
	case SourceTypeBuiltin:
		return 0
	case SourceTypeOperator:
		return 1
	case SourceTypeUser:
		return 2
	}
	return 3
}

func sortedSources(srcs []Source) []Source {
	out := append([]Source(nil), srcs...)
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := sourceTypeRank(out[i].Type), sourceTypeRank(out[j].Type)
		if ri != rj {
			return ri < rj
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}
