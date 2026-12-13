package runtime

import (
	"context"
	"errors"
	"time"
)

// 结构化错误码：API 层直接映射，不拼字符串。
var (
	ErrNotInManifest     = errors.New("runtime.not_in_manifest")
	ErrPolicyDenied      = errors.New("runtime.policy_denied")
	ErrChecksumMismatch  = errors.New("runtime.checksum_mismatch")
	ErrEntryMissing      = errors.New("runtime.entry_missing")
	ErrInUse             = errors.New("runtime.in_use")
	ErrDiskQuotaExceeded = errors.New("runtime.disk_quota_exceeded")
	ErrNoStore           = errors.New("runtime.store_unavailable")
	ErrInstallNotFound   = errors.New("runtime.install_not_found")
)

// DefaultPlatform 是本实现支持的目标平台。
const DefaultPlatform = "windows-x86_64"

// 作用域常量，与 runtime_bindings.scope_kind 对应。
const (
	ScopeWorkspace   = "workspace"
	ScopeProjectRoot = "project-root"
	ScopeGlobal      = "global"
)

// Install 对应 runtime_installs 一行。
type Install struct {
	ID              string     `json:"id"`
	Kind            string     `json:"kind"`
	Version         string     `json:"version"`
	Platform        string     `json:"platform"`
	RootPath        string     `json:"root_path"`
	EntryPath       string     `json:"entry_path"`
	SHA256          string     `json:"sha256"`
	SourceURL       string     `json:"source_url"`
	SizeBytes       int64      `json:"size_bytes"`
	SizeOnDiskBytes int64      `json:"size_on_disk_bytes"`
	Status          string     `json:"status"`
	Error           string     `json:"error,omitempty"`
	InstalledAt     time.Time  `json:"installed_at"`
	LastUsedAt      *time.Time `json:"last_used_at,omitempty"`
	VerifiedAt      *time.Time `json:"verified_at,omitempty"`

	// Backend 区分受管运行时（managed）与 Scoop 应用（scoop）。
	// 旧数据（列默认值）一律视为 managed。
	Backend string `json:"backend,omitempty"`
	// Bucket / ManifestRef 只对 scoop 安装有意义；ManifestRef 形如
	// <bucket>@<commit>:<app>，用于审计与复现。
	Bucket      string `json:"bucket,omitempty"`
	ManifestRef string `json:"manifest_ref,omitempty"`
	// BinDirs 是 manifest 的 bin 解析出来的、相对 RootPath 的目录。
	// 为空时回落到 Index 里的 path_dirs（managed）或 "."（scoop）。
	BinDirs []string `json:"bin_dirs,omitempty"`
	// Notes 是本次安装/更新完成后的一次性提示（例如 scoop app 写入了
	// 所有 workspace 共享的 persist 目录）。不落库，仅随响应返回。
	Notes []string `json:"notes,omitempty"`
}

// IsScoop 判断一个安装是否由 Scoop 后端管理。
func (i Install) IsScoop() bool { return i.Backend == "scoop" }

// Venv 对应 runtime_venvs 一行：某个作用域当前使用的 Python venv。
type Venv struct {
	ID          string    `json:"id"`
	ScopeKind   string    `json:"scope_kind"`
	ScopeID     string    `json:"scope_id"`
	BaseKind    string    `json:"base_kind"`
	BaseVersion string    `json:"base_version"`
	VenvPath    string    `json:"venv_path"`
	CreatedAt   time.Time `json:"created_at"`
}

// Binding 对应 runtime_bindings 一行。
type Binding struct {
	Kind       string         `json:"kind"`
	Version    string         `json:"version"`
	Components map[string]any `json:"components,omitempty"`
	Position   int            `json:"position"`
}

// Scope 是绑定/解析的作用域键。
type Scope struct {
	Kind string `json:"scope_kind"`
	ID   string `json:"scope_id"`
}

// Component 对应 runtime_components 一行。
type Component struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	RootPath    string    `json:"root_path"`
	EntryPath   string    `json:"entry_path"`
	SHA256      string    `json:"sha256"`
	SizeBytes   int64     `json:"size_bytes"`
	InstalledAt time.Time `json:"installed_at"`
}

// Snapshot 对应 environment_manifests 一行。
type Snapshot struct {
	ID        string         `json:"id"`
	ScopeKind string         `json:"scope_kind"`
	ScopeID   string         `json:"scope_id"`
	Manifest  map[string]any `json:"manifest"`
	Hash      string         `json:"manifest_hash"`
	CreatedAt time.Time      `json:"created_at"`
}

// Store 是运行时持久层的抽象，便于测试与离线模式。
type Store interface {
	Installs(ctx context.Context) ([]Install, error)
	InstallByKey(ctx context.Context, kind, version, platform string) (Install, bool, error)
	InsertInstall(ctx context.Context, in Install) error
	UpdateInstallStatus(ctx context.Context, id, status, errText string) error
	MarkVerified(ctx context.Context, id string, at time.Time) error
	TouchInstall(ctx context.Context, id string, at time.Time) error
	DeleteInstall(ctx context.Context, id string) error

	Bindings(ctx context.Context, scope Scope) ([]Binding, error)
	ReplaceBindings(ctx context.Context, scope Scope, bindings []Binding) error
	BindingCount(ctx context.Context, kind, version string) (int, error)
	// BindingScopes 返回引用某个 kind@version 的作用域，卸载时给影响列表。
	BindingScopes(ctx context.Context, kind, version string) ([]Scope, error)

	PolicyState(ctx context.Context, tenantID, kind, version string) (string, error)

	Components(ctx context.Context, kind, version string) ([]Component, error)
	ComponentByKey(ctx context.Context, kind, name, version string) (Component, bool, error)
	UpsertComponent(ctx context.Context, c Component) error

	Snapshots(ctx context.Context) ([]Snapshot, error)
	SaveSnapshot(ctx context.Context, snap Snapshot) error

	// venv 索引：Python 依赖按作用域隔离，卸载 base 前用它判断引用。
	// VenvsByBase 的 version 为空时返回该 kind 的全部版本——卸载整个应用
	// 时必须用这个语义，否则会漏掉已不在 runtime_installs / apps 里的残留 venv。
	VenvByScope(ctx context.Context, scope Scope) (Venv, bool, error)
	VenvsByBase(ctx context.Context, kind, version string) ([]Venv, error)
	UpsertVenv(ctx context.Context, venv Venv) error
	DeleteVenv(ctx context.Context, scope Scope) error
}
