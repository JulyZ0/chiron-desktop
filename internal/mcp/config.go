package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ProjectConfigName 是项目根目录下的 MCP 配置文件名。
const ProjectConfigName = ".mcp.json"

// ConfigLoad 是一次配置加载的结果。
//
// Warnings 不阻断加载：一个服务器写错（缺 command、用了未实现的 SSE）
// 不应让同一文件里其它可用服务器一起失效。
type ConfigLoad struct {
	Servers  []ServerDef
	Warnings []string
}

type rawConfigFile struct {
	MCPServers map[string]rawServerConfig `json:"mcpServers"`
}

type rawServerConfig struct {
	Command   string            `json:"command"`
	Args      []string          `json:"args"`
	Env       map[string]string `json:"env"`
	Transport string            `json:"transport"`
	Type      string            `json:"type"`
	URL       string            `json:"url"`
	ReadOnly  bool              `json:"readOnly"`
	DenyTools []string          `json:"denyTools"`
}

// LoadProjectConfig 读取 <root>/.mcp.json；文件不存在返回空结果。
func LoadProjectConfig(root string) (ConfigLoad, error) {
	if strings.TrimSpace(root) == "" {
		return ConfigLoad{}, nil
	}
	path := filepath.Join(root, ProjectConfigName)
	payload, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ConfigLoad{}, nil
		}
		return ConfigLoad{}, fmt.Errorf("read %s: %w", path, err)
	}
	return ParseConfig(payload)
}

// ParseConfig 解析 .mcp.json 内容。
//
// 字段兼容常见写法：`transport` 或 `type`、`sse` 或 `https-sse`。
// 当前只实现 stdio；SSE/HTTP 服务器保留为 warning，而不是静默丢掉
// 或让整份配置失败。
func ParseConfig(payload []byte) (ConfigLoad, error) {
	var file rawConfigFile
	if err := json.Unmarshal(payload, &file); err != nil {
		return ConfigLoad{}, fmt.Errorf("parse %s: %w", ProjectConfigName, err)
	}
	if len(file.MCPServers) == 0 {
		return ConfigLoad{}, nil
	}

	names := make([]string, 0, len(file.MCPServers))
	for name := range file.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)

	result := ConfigLoad{}
	for _, name := range names {
		entry := file.MCPServers[name]
		if strings.TrimSpace(name) == "" {
			result.Warnings = append(result.Warnings, "忽略空名称的 MCP 服务器")
			continue
		}

		transport := strings.TrimSpace(entry.Transport)
		if transport == "" {
			transport = normalizeTransport(entry.Type)
		}
		if transport == "" {
			transport = MCPTransportStdio
		}
		switch transport {
		case MCPTransportStdio:
		case MCPTransportHTTPSSE, "http", "sse", "streamable-http":
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"MCP 服务器 %q 使用 %s 传输，当前仅支持 stdio，已跳过", name, transport))
			continue
		default:
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"MCP 服务器 %q 的传输 %q 未知，已跳过", name, transport))
			continue
		}
		if strings.TrimSpace(entry.Command) == "" {
			result.Warnings = append(result.Warnings, fmt.Sprintf(
				"MCP 服务器 %q 缺少 command，已跳过", name))
			continue
		}

		deny := make(map[string]struct{}, len(entry.DenyTools))
		for _, tool := range entry.DenyTools {
			tool = strings.TrimSpace(tool)
			if tool != "" {
				deny[tool] = struct{}{}
			}
		}
		result.Servers = append(result.Servers, ServerDef{
			Name:      name,
			Command:   entry.Command,
			Args:      append([]string(nil), entry.Args...),
			Env:       cloneStringMap(entry.Env),
			Transport: transport,
			URL:       entry.URL,
			ReadOnly:  entry.ReadOnly,
			DenyTools: deny,
		})
	}
	return result, nil
}

func normalizeTransport(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "stdio":
		return MCPTransportStdio
	case "sse", "https-sse":
		return MCPTransportHTTPSSE
	case "http", "streamable-http":
		return "http"
	default:
		return ""
	}
}

func cloneStringMap(source map[string]string) map[string]string {
	if len(source) == 0 {
		return nil
	}
	out := make(map[string]string, len(source))
	for key, value := range source {
		out[key] = value
	}
	return out
}
