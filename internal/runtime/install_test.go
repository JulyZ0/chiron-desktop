package runtime

import (
	"archive/zip"
	"context"
	"errors"
	"github.com/JulyZ0/chiron-desktop/internal/filehash"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type memStore struct {
	installs   map[string]Install
	bindings   map[string][]Binding
	policy     map[string]string
	components []Component
	snapshots  []Snapshot
	venvs      []Venv
}

func newMemStore() *memStore {
	return &memStore{
		installs: map[string]Install{},
		bindings: map[string][]Binding{},
		policy:   map[string]string{},
	}
}

func (m *memStore) Installs(context.Context) ([]Install, error) {
	out := make([]Install, 0, len(m.installs))
	for _, install := range m.installs {
		out = append(out, install)
	}
	return out, nil
}

func (m *memStore) InstallByKey(_ context.Context, kind, version, platform string) (Install, bool, error) {
	for _, install := range m.installs {
		if install.Kind == kind && install.Version == version && install.Platform == platform {
			return install, true, nil
		}
	}
	return Install{}, false, nil
}

func (m *memStore) InsertInstall(_ context.Context, install Install) error {
	m.installs[install.ID] = install
	return nil
}

func (m *memStore) UpdateInstallStatus(_ context.Context, installID, status, errText string) error {
	install := m.installs[installID]
	install.Status = status
	install.Error = errText
	m.installs[installID] = install
	return nil
}

func (m *memStore) MarkVerified(_ context.Context, installID string, at time.Time) error {
	install := m.installs[installID]
	install.Status = "verified"
	install.Error = ""
	install.VerifiedAt = &at
	m.installs[installID] = install
	return nil
}

func (m *memStore) TouchInstall(_ context.Context, installID string, at time.Time) error {
	install := m.installs[installID]
	install.LastUsedAt = &at
	m.installs[installID] = install
	return nil
}

func (m *memStore) DeleteInstall(_ context.Context, installID string) error {
	delete(m.installs, installID)
	return nil
}

func (m *memStore) Bindings(_ context.Context, scope Scope) ([]Binding, error) {
	return m.bindings[scope.Kind+":"+scope.ID], nil
}

func (m *memStore) ReplaceBindings(_ context.Context, scope Scope, bindings []Binding) error {
	m.bindings[scope.Kind+":"+scope.ID] = bindings
	return nil
}

func (m *memStore) BindingCount(_ context.Context, kind, version string) (int, error) {
	count := 0
	for _, list := range m.bindings {
		for _, binding := range list {
			if binding.Kind == kind && binding.Version == version {
				count++
			}
		}
	}
	return count, nil
}

func (m *memStore) BindingScopes(_ context.Context, kind, version string) ([]Scope, error) {
	var out []Scope
	for key, list := range m.bindings {
		for _, binding := range list {
			if binding.Kind != kind || binding.Version != version {
				continue
			}
			scopeKind, scopeID, _ := strings.Cut(key, ":")
			out = append(out, Scope{Kind: scopeKind, ID: scopeID})
		}
	}
	return out, nil
}

func (m *memStore) PolicyState(_ context.Context, _, kind, version string) (string, error) {
	return m.policy[kind+"@"+version], nil
}

func (m *memStore) Components(context.Context, string, string) ([]Component, error) {
	return m.components, nil
}

func (m *memStore) ComponentByKey(_ context.Context, kind, name, version string) (Component, bool, error) {
	for _, component := range m.components {
		if component.Kind == kind && component.Name == name && component.Version == version {
			return component, true, nil
		}
	}
	return Component{}, false, nil
}

func (m *memStore) UpsertComponent(_ context.Context, component Component) error {
	m.components = append(m.components, component)
	return nil
}

func (m *memStore) Snapshots(context.Context) ([]Snapshot, error) {
	return m.snapshots, nil
}

func (m *memStore) SaveSnapshot(_ context.Context, snapshot Snapshot) error {
	for index, existing := range m.snapshots {
		if existing.ScopeKind == snapshot.ScopeKind && existing.ScopeID == snapshot.ScopeID {
			m.snapshots[index] = snapshot
			return nil
		}
	}
	m.snapshots = append(m.snapshots, snapshot)
	return nil
}

func (m *memStore) VenvByScope(_ context.Context, scope Scope) (Venv, bool, error) {
	for _, venv := range m.venvs {
		if venv.ScopeKind == scope.Kind && venv.ScopeID == scope.ID {
			return venv, true, nil
		}
	}
	return Venv{}, false, nil
}

func (m *memStore) VenvsByBase(_ context.Context, kind, version string) ([]Venv, error) {
	var out []Venv
	for _, venv := range m.venvs {
		if venv.BaseKind == kind && (version == "" || venv.BaseVersion == version) {
			out = append(out, venv)
		}
	}
	return out, nil
}

func (m *memStore) UpsertVenv(_ context.Context, venv Venv) error {
	for index, existing := range m.venvs {
		if existing.ScopeKind == venv.ScopeKind && existing.ScopeID == venv.ScopeID {
			m.venvs[index] = venv
			return nil
		}
	}
	m.venvs = append(m.venvs, venv)
	return nil
}

func (m *memStore) DeleteVenv(_ context.Context, scope Scope) error {
	kept := m.venvs[:0]
	for _, venv := range m.venvs {
		if venv.ScopeKind == scope.Kind && venv.ScopeID == scope.ID {
			continue
		}
		kept = append(kept, venv)
	}
	m.venvs = kept
	return nil
}

func writeZip(t *testing.T, path string, files map[string]string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	for name, content := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	digest, err := filehash.SHA256File(path)
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

func testIndex(digest string) Index {
	return Index{
		BaseURL: "http://127.0.0.1:1",
		Runtimes: []Record{{
			Kind:     "node",
			Version:  "1.0.0",
			Platform: DefaultPlatform,
			File:     "node.zip",
			SHA256:   digest,
			Root:     "pkg",
			Entry:    "bin/tool.exe",
			PathDirs: []string{"bin"},
		}},
	}
}

func installTestRuntime(t *testing.T) (*Service, *memStore, Install) {
	t.Helper()
	dataDir := t.TempDir()
	archive := filepath.Join(dataDir, "runtimes", ".download", "node.zip")
	digest := writeZip(t, archive, map[string]string{
		"pkg/bin/tool.exe": "fake",
		"pkg/README.md":    "x",
	})
	store := newMemStore()
	service := NewService(store, testIndex(digest), dataDir)
	install, err := service.Install(context.Background(), "node", "1.0.0")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	return service, store, install
}

func TestInstallOfflineAndResolve(t *testing.T) {
	service, store, install := installTestRuntime(t)
	if install.Status != "installed" {
		t.Fatalf("status = %q", install.Status)
	}
	if _, err := os.Stat(install.EntryPath); err != nil {
		t.Fatalf("entry 不存在：%v", err)
	}
	if install.SizeOnDiskBytes == 0 {
		t.Fatal("size_on_disk_bytes 不应为 0")
	}

	store.bindings["workspace:ws-1"] = []Binding{{Kind: "node", Version: "1.0.0", Position: 0}}
	resolved, err := service.Resolve(context.Background(), Scope{Kind: ScopeWorkspace, ID: "ws-1"})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(resolved.Sources) != 1 || resolved.Sources[0] != "node@1.0.0" {
		t.Fatalf("sources = %+v", resolved.Sources)
	}
	wantDir := filepath.Join(install.RootPath, "bin")
	if !strings.Contains(resolved.Env["PATH"], wantDir) {
		t.Fatalf("PATH = %q，缺 %q", resolved.Env["PATH"], wantDir)
	}

	env, summary, err := service.EnvProvider(map[string]string{"PATH": `C:\Windows`}, "ws-1")
	if err != nil {
		t.Fatalf("EnvProvider: %v", err)
	}
	if !strings.HasPrefix(env["PATH"], resolved.Env["PATH"]) {
		t.Fatalf("注入后 PATH = %q", env["PATH"])
	}
	if summary["runtime_sources"] == nil {
		t.Fatalf("summary = %+v", summary)
	}

	entry, source, ok := service.ResolveInterpreter(context.Background(), "ws-1", "node")
	if !ok || entry != install.EntryPath || source != "managed:1.0.0" {
		t.Fatalf("ResolveInterpreter = %q, %q, %v", entry, source, ok)
	}
}

func TestInstallFromHTTP(t *testing.T) {
	dataDir := t.TempDir()
	archive := filepath.Join(t.TempDir(), "node.zip")
	digest := writeZip(t, archive, map[string]string{"pkg/bin/tool.exe": "fake"})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, archive)
	}))
	defer server.Close()

	index := testIndex(digest)
	index.BaseURL = server.URL
	service := NewService(newMemStore(), index, dataDir)
	install, err := service.Install(context.Background(), "node", "1.0.0")
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if install.SourceURL != server.URL+"/node.zip" {
		t.Fatalf("SourceURL = %q", install.SourceURL)
	}
	if _, err := os.Stat(install.EntryPath); err != nil {
		t.Fatalf("entry 不存在：%v", err)
	}
}

func TestInstallChecksumMismatch(t *testing.T) {
	dataDir := t.TempDir()
	archive := filepath.Join(dataDir, "runtimes", ".download", "node.zip")
	writeZip(t, archive, map[string]string{"pkg/bin/tool.exe": "fake"})
	store := newMemStore()
	service := NewService(store, testIndex(strings.Repeat("a", 64)), dataDir)
	_, err := service.Install(context.Background(), "node", "1.0.0")
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("err = %v", err)
	}
	for _, install := range store.installs {
		if install.Status != "broken" {
			t.Fatalf("status = %q", install.Status)
		}
	}
}

func TestInstallPolicyDenied(t *testing.T) {
	store := newMemStore()
	store.policy["node@1.0.0"] = "denied"
	service := NewService(store, testIndex(testSHA), t.TempDir())
	_, err := service.Install(context.Background(), "node", "1.0.0")
	if !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallEntryMissing(t *testing.T) {
	dataDir := t.TempDir()
	archive := filepath.Join(dataDir, "runtimes", ".download", "node.zip")
	digest := writeZip(t, archive, map[string]string{"pkg/README.md": "x"})
	service := NewService(newMemStore(), testIndex(digest), dataDir)
	_, err := service.Install(context.Background(), "node", "1.0.0")
	if !errors.Is(err, ErrEntryMissing) {
		t.Fatalf("err = %v", err)
	}
}

func TestUninstallRejectsInUse(t *testing.T) {
	service, store, install := installTestRuntime(t)
	store.bindings["workspace:ws-1"] = []Binding{{Kind: "node", Version: "1.0.0"}}
	if err := service.Uninstall(context.Background(), install.ID); !errors.Is(err, ErrInUse) {
		t.Fatalf("err = %v", err)
	}
	delete(store.bindings, "workspace:ws-1")
	if err := service.Uninstall(context.Background(), install.ID); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if len(store.installs) != 0 {
		t.Fatalf("installs = %+v", store.installs)
	}
}

func TestVerifyMarksBroken(t *testing.T) {
	service, store, install := installTestRuntime(t)
	if err := os.Remove(install.EntryPath); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Verify(context.Background(), install.ID); !errors.Is(err, ErrEntryMissing) {
		t.Fatalf("err = %v", err)
	}
	if got := store.installs[install.ID].Status; got != "broken" {
		t.Fatalf("status = %q", got)
	}
}

func TestResolveFallsBackToGlobal(t *testing.T) {
	service, store, _ := installTestRuntime(t)
	store.bindings["global:"] = []Binding{{Kind: "node", Version: "1.0.0"}}
	resolved, err := service.Resolve(context.Background(), Scope{Kind: ScopeWorkspace, ID: "ws-unknown"})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(resolved.Sources) != 1 {
		t.Fatalf("sources = %+v", resolved.Sources)
	}
}

func TestResolveMissingBindingDoesNotFail(t *testing.T) {
	service, store, _ := installTestRuntime(t)
	store.bindings["workspace:ws-1"] = []Binding{{Kind: "python", Version: "9.9.9"}}
	resolved, err := service.Resolve(context.Background(), Scope{Kind: ScopeWorkspace, ID: "ws-1"})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(resolved.Missing) != 1 || resolved.Missing[0] != "python@9.9.9" {
		t.Fatalf("missing = %+v", resolved.Missing)
	}
}
