// Package runtime 管理与分发"影子工作区的配套运行时"（CPython / Node / JDK / uv）。
//
// 设计前提（见 docs/plans.md §5）：
//
//	runtime 目录**不可变**：只存放解释器/编译器本体，不装任何依赖；
//	依赖一律装在 env（venv / npm-global）里，按作用域隔离。
//
// 这条前提是"共享 runtime 也安全"的全部依据——所以本包只做三件事：
// 下载、校验、原子落盘。它**不**负责注入 PATH、不负责装依赖、不负责策略判断。
package runtime

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// Kind 是运行时种类。
type Kind string

// 支持的种类。
const (
	KindPython Kind = "python"
	KindNode   Kind = "node"
	KindJDK    Kind = "jdk"
	KindUV     Kind = "uv"
)

// AllKinds 返回全部合法种类（顺序即 PATH 拼装的默认次序）。
func AllKinds() []Kind {
	return []Kind{KindJDK, KindPython, KindNode, KindUV}
}

// ParseKind 解析种类名。
func ParseKind(value string) (Kind, error) {
	switch Kind(strings.ToLower(strings.TrimSpace(value))) {
	case KindPython:
		return KindPython, nil
	case KindNode:
		return KindNode, nil
	case KindJDK:
		return KindJDK, nil
	case KindUV:
		return KindUV, nil
	}
	return "", fmt.Errorf("未知运行时种类：%q（可选：python / node / jdk / uv）", value)
}

// Spec 是一份"可安装的运行时"描述。
//
// **json tag 必须与 `scripts/build_runtime_index.py` 产出的 index.json 对齐**
// （snake_case）。没有 tag 时 Go 的 JSON 解码只做大小写不敏感匹配，
// `path_dirs` / `size_bytes` 这类带下划线的字段会被**静默丢弃**——
// 那会让"清单里写了 PATH 目录但注入时没有"这种问题极难查。有测试钉住这条契约。
type Spec struct {
	Kind Kind `json:"kind"`
	// Name 非空表示这是**子组件**（pnpm / npm / corepack …），
	// 装到 `<prefix>/runtimes/components/<name>/<version>/`，与运行时分开登记。
	//
	// 为什么要单独一层：同一个 node 22 可能挂 pnpm 9.12，也可能挂 9.13。
	// 把组件塞进 runtime 目录会让"同一 runtime 两种环境"无法共存（§5.11）。
	Name      string `json:"name,omitempty"`
	Version   string `json:"version"`
	Platform  string `json:"platform,omitempty"`
	URL       string `json:"url,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	// File 是相对 `base_url` 的附件路径（发布清单用）。
	// `url` 为空时由 `base_url + file` 拼出真实地址。
	File string `json:"file,omitempty"`
	// Root 是解包后的**真实根**（zip 常常多一层目录，如 cpython-3.12.9-windows-x86_64-none）。
	// 空表示 zip 根就是运行时根。
	Root string `json:"root,omitempty"`
	// Entry 是**相对 Root** 的可执行文件路径："python.exe" / "bin/java.exe" / "node.exe"。
	Entry string `json:"entry"`
	// Env 是该运行时要求的环境变量（如 JAVA_HOME）。
	Env map[string]string `json:"env,omitempty"`
	// PathDirs 是**相对 Root** 需要前置到 PATH 的目录："." / "bin" / "Scripts"。
	PathDirs []string `json:"path_dirs,omitempty"`
	// Components 是该 kind 下绑定的子组件版本（见 docs/plans.md §5.11）。
	Components map[string]string `json:"components,omitempty"`
}

// Validate 做安装前的基本校验。
//
// 校验放在这里而不是下载时：**错误配置应当在动手之前失败**，
// 否则会先下几十 MB 再报"URL 为空"。
func (s Spec) Validate() error {
	if _, err := ParseKind(string(s.Kind)); err != nil {
		return err
	}
	if strings.TrimSpace(s.Version) == "" {
		return fmt.Errorf("%s: version 为空", s.Kind)
	}
	if strings.TrimSpace(s.URL) == "" {
		return fmt.Errorf("%s %s: url 为空", s.Kind, s.Version)
	}
	if !strings.HasPrefix(strings.ToLower(s.URL), "https://") &&
		!strings.HasPrefix(strings.ToLower(s.URL), "http://") {
		return fmt.Errorf("%s %s: url 必须是 http(s)：%s", s.Kind, s.Version, s.URL)
	}
	if len(strings.TrimSpace(s.SHA256)) != 64 {
		return fmt.Errorf("%s %s: sha256 必须是 64 位十六进制（实际 %d 位）",
			s.Kind, s.Version, len(strings.TrimSpace(s.SHA256)))
	}
	if name := strings.TrimSpace(s.Name); name != "" {
		if err := checkRelative(name); err != nil {
			return fmt.Errorf("组件名 %w", err)
		}
		if strings.ContainsAny(name, "/\\") {
			return fmt.Errorf("组件名不能含路径分隔符：%q", name)
		}
	}
	if strings.TrimSpace(s.Entry) == "" {
		return fmt.Errorf("%s %s: entry 为空", s.Kind, s.Version)
	}
	if err := checkRelative(s.Entry); err != nil {
		return fmt.Errorf("%s %s: entry %w", s.Kind, s.Version, err)
	}
	if err := checkRelative(s.Root); err != nil {
		return fmt.Errorf("%s %s: root %w", s.Kind, s.Version, err)
	}
	for _, dir := range s.PathDirs {
		if err := checkRelative(dir); err != nil {
			return fmt.Errorf("%s %s: path_dirs %q %w", s.Kind, s.Version, dir, err)
		}
	}
	return nil
}

// EntryPath 返回入口可执行文件相对**解包根**的路径。
//
// Root 为空时就是 Entry；否则拼成 `Root/Entry`。这是"语义清晰"与
// "兼容旧清单（entry 自带目录层）"两件事的连接点。
func (s Spec) EntryPath() string {
	root := strings.Trim(strings.TrimSpace(s.Root), "/")
	entry := strings.Trim(strings.TrimSpace(s.Entry), "/")
	if root == "" {
		return filepath.FromSlash(entry)
	}
	return filepath.FromSlash(root + "/" + entry)
}

// PathDirsFromRoot 返回需要前置到 PATH 的绝对目录（基于 targetDir 与 Root）。
func (s Spec) PathDirsFromRoot(targetDir string) []string {
	root := filepath.Join(targetDir, filepath.FromSlash(strings.Trim(strings.TrimSpace(s.Root), "/")))
	dirs := make([]string, 0, len(s.PathDirs))
	for _, dir := range s.PathDirs {
		cleaned := strings.Trim(strings.TrimSpace(dir), "/")
		if cleaned == "" || cleaned == "." {
			dirs = append(dirs, root)
			continue
		}
		dirs = append(dirs, filepath.Join(root, filepath.FromSlash(cleaned)))
	}
	if len(dirs) == 0 {
		dirs = append(dirs, root)
	}
	return dirs
}

// checkRelative 拒绝绝对路径与上跳路径。
func checkRelative(value string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	if filepath.IsAbs(trimmed) || path.IsAbs(strings.ReplaceAll(trimmed, `\`, "/")) {
		return fmt.Errorf("不允许绝对路径")
	}
	cleaned := path.Clean(strings.ReplaceAll(trimmed, `\`, "/"))
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return fmt.Errorf("不允许上跳路径")
	}
	return nil
}

// Manifest 是发布时生成的 index.json（随 Release 上传）。
//
// 它是"这个产品版本提供哪些运行时"的**能力快照**——所以要带
// `generated_at` 与 `base_url`：换镜像时只改 base_url，换产品版本时整份替换。
type Manifest struct {
	Schema      int    `json:"schema"`
	GeneratedAt string `json:"generated_at"`
	BaseURL     string `json:"base_url"`
	Runtimes    []Spec `json:"runtimes"`
}

// ManifestSchema 是当前支持的清单版本。
const ManifestSchema = 1

// ParseManifest 解析清单。
//
// 严格校验：schema 不符直接拒绝（宁可报错，也不要按错的字段名静默读到空值）。
func ParseManifest(raw []byte) (Manifest, error) {
	var manifest Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return Manifest{}, fmt.Errorf("清单不是合法 JSON：%w", err)
	}
	if manifest.Schema != ManifestSchema {
		return Manifest{}, fmt.Errorf("清单 schema=%d，本构建只支持 %d", manifest.Schema, ManifestSchema)
	}
	if len(manifest.Runtimes) == 0 {
		return Manifest{}, fmt.Errorf("清单里没有任何运行时")
	}
	for index := range manifest.Runtimes {
		spec := &manifest.Runtimes[index]
		if spec.URL == "" && manifest.BaseURL != "" {
			spec.URL = joinBaseURL(manifest.BaseURL, spec)
		}
		if err := spec.Validate(); err != nil {
			return Manifest{}, fmt.Errorf("清单第 %d 项：%w", index+1, err)
		}
	}
	return manifest, nil
}

// joinBaseURL 用 `base_url + file` 拼出下载地址。
//
// 发布清单（`runtimes/index.json`）里每条只写相对路径 `file`，
// 真实地址由 `base_url`（通常是 Release 下载前缀）拼出——
// 换镜像时只改 base_url 一处，不用逐条改 URL。
// 清单里显式给了 `url` 时以 `url` 为准（允许某条指向别的镜像）。
func joinBaseURL(baseURL string, spec *Spec) string {
	base := strings.TrimSuffix(strings.TrimSpace(baseURL), "/")
	file := strings.TrimPrefix(strings.TrimSpace(spec.File), "/")
	if base == "" || file == "" {
		return ""
	}
	return base + "/" + file
}

// Lookup 在清单里找指定 kind + version + platform 的规格。
//
// platform 为空时忽略平台匹配（用于"只有一份清单"的单平台发布）。
func (m Manifest) Lookup(kind Kind, version, platform string) (Spec, bool) {
	want := strings.TrimSpace(platform)
	for _, spec := range m.Runtimes {
		// 组件不是运行时：跳过，否则 "node 9.12.3" 会被 pnpm 的版本号误命中。
		if spec.Name != "" {
			continue
		}
		if spec.Kind != kind || spec.Version != version {
			continue
		}
		if want != "" && spec.Platform != "" && spec.Platform != want {
			continue
		}
		return spec, true
	}
	return Spec{}, false
}

// LookupComponent 在清单里找指定名字 + 版本的子组件。
//
// 组件与运行时共用 `Runtimes` 列表，靠 `Name` 非空区分——
// 这样发布时只有一份清单，不需要两套解析逻辑。
func (m Manifest) LookupComponent(name, version, platform string) (Spec, bool) {
	want := strings.TrimSpace(platform)
	for _, spec := range m.Runtimes {
		if spec.Name != name || spec.Version != version {
			continue
		}
		if want != "" && spec.Platform != "" && spec.Platform != want {
			continue
		}
		return spec, true
	}
	return Spec{}, false
}

// Components 返回清单里的全部子组件（按名字 + 版本排序）。
func (m Manifest) Components() []Spec {
	var out []Spec
	for _, spec := range m.Runtimes {
		if spec.Name != "" {
			out = append(out, spec)
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Name != out[b].Name {
			return out[a].Name < out[b].Name
		}
		return CompareVersions(out[a].Version, out[b].Version) < 0
	})
	return out
}

// Versions 返回某 kind 的全部可用版本（升序）。
func (m Manifest) Versions(kind Kind) []string {
	seen := map[string]struct{}{}
	for _, spec := range m.Runtimes {
		if spec.Name != "" {
			continue
		}
		if spec.Kind == kind {
			seen[spec.Version] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for version := range seen {
		out = append(out, version)
	}
	sort.Strings(out)
	return out
}

// SplitLegacyEntry 兼容旧清单：`entry` 自带一层目录（`cpython-3.14.4-.../python.exe`）。
//
// 新语义是「Root + 相对 Root 的 Entry」，旧清单把两者揉在 entry 里。
// 这里把它拆开，**而不是要求所有存量清单重写**——删除迁移期遗留的清单文件
// 比改语义更麻烦，且旧清单还能用就说明兼容没白做。
func SplitLegacyEntry(entry string) (root, name string) {
	trimmed := strings.Trim(strings.TrimSpace(entry), "/")
	if !strings.Contains(trimmed, "/") {
		return "", trimmed
	}
	parts := strings.SplitN(trimmed, "/", 2)
	return parts[0], parts[1]
}
