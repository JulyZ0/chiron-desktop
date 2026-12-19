package capabilities

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ManifestEnv 指向外部能力清单，供内网部署替换下载源。
const ManifestEnv = "CHIRON_CAPABILITIES_MANIFEST"

// Capability 描述一个可选能力（重依赖或工具链）。
//
// Bundled=true 表示它随安装包分发（例如 ripgrep / tree-sitter）；
// 否则需要按需安装，URLs 至少给一个（可含国内镜像，按顺序尝试）。
type Capability struct {
	Name      string   `json:"name"`
	Version   string   `json:"version"`
	SizeBytes int64    `json:"size_bytes,omitempty"`
	SHA256    string   `json:"sha256,omitempty"`
	URLs      []string `json:"urls,omitempty"`
	Requires  []string `json:"requires,omitempty"`
	Bundled   bool     `json:"bundled,omitempty"`
	// Binary 是安装后可执行文件相对 Root 的路径，用于接线（rg / tree-sitter 等）。
	Binary string `json:"binary,omitempty"`
	// Hint 在没有下载源时告诉用户该怎么办（而不是给一句"不可用"）。
	Hint string `json:"hint,omitempty"`
	// Release 指向"从 GitHub 最新稳定版 release 附件取包"。
	// 地址里带 tag，写死就会过期；交给安装时解析，清单才能长期有效。
	Release *ReleaseSource `json:"release,omitempty"`
}

// Manifest 是能力清单。
type Manifest struct {
	Capabilities []Capability `json:"capabilities"`
}

// Find 按名字查一个能力。
func (m *Manifest) Find(name string) (Capability, bool) {
	if m == nil {
		return Capability{}, false
	}
	for _, capability := range m.Capabilities {
		if capability.Name == name {
			return capability, true
		}
	}
	return Capability{}, false
}

// Validate 检查一条能力记录是否自洽。
//
// 刻意**不要求**按需能力必须有下载源：随包清单里那些还没定下载地址的能力
// 应当如实暴露为"暂不可安装 + 给用户改造路径"，而不是逼着代码编造 URL
// 或者让整份清单在加载期就失败。校验只保证"写了的东西是对的"。
func (c Capability) Validate() error {
	name := strings.TrimSpace(c.Name)
	if name == "" {
		return fmt.Errorf("capabilities: 能力缺少 name")
	}
	if strings.TrimSpace(c.Version) == "" {
		return fmt.Errorf("capabilities: %s 缺少 version", name)
	}
	if c.Bundled {
		return nil
	}
	for _, url := range c.URLs {
		trimmed := strings.TrimSpace(url)
		if trimmed == "" {
			return fmt.Errorf("capabilities: %s 的下载源为空字符串", name)
		}
		if !strings.HasPrefix(trimmed, "https://") && !strings.HasPrefix(trimmed, "http://") &&
			!strings.HasPrefix(trimmed, "file://") {
			return fmt.Errorf("capabilities: %s 的下载源不受支持：%s", name, trimmed)
		}
	}
	if c.Release != nil {
		if strings.TrimSpace(c.Release.Repo) == "" {
			return fmt.Errorf("capabilities: %s 的 release 源缺少 repo", name)
		}
	}
	return nil
}

// LoadManifest 读取能力清单：默认用编译进二进制的内嵌版本，
// 环境变量 ManifestEnv 存在时改读外部文件（内网部署可整份替换）。
func LoadManifest() (*Manifest, error) {
	if path := strings.TrimSpace(os.Getenv(ManifestEnv)); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("capabilities: 读取清单 %s 失败：%w", path, err)
		}
		return ParseManifest(raw)
	}
	return ParseManifest(embeddedManifest)
}

// ParseManifest 解析并校验清单。
func ParseManifest(raw []byte) (*Manifest, error) {
	var manifest Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("capabilities: 清单不是合法 JSON：%w", err)
	}
	if len(manifest.Capabilities) == 0 {
		return nil, fmt.Errorf("capabilities: 清单为空")
	}
	seen := make(map[string]struct{}, len(manifest.Capabilities))
	for i, capability := range manifest.Capabilities {
		if err := capability.Validate(); err != nil {
			return nil, err
		}
		if _, dup := seen[capability.Name]; dup {
			return nil, fmt.Errorf("capabilities: 能力重复：%s", capability.Name)
		}
		seen[capability.Name] = struct{}{}
		manifest.Capabilities[i].Name = strings.TrimSpace(capability.Name)
	}
	return &manifest, nil
}

// installedMarker 是安装完成标记的名字。
const installedMarker = "installed.json"

// InstallDir 返回某能力某个版本的安装目录。
func InstallDir(root, name, version string) string {
	return filepath.Join(root, name, version)
}
