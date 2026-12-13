package api

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/mcp"
)

// mcpRegistryCache 按工作区缓存 MCP 连接。
//
// 连接生命周期跨请求：每次 buildToolDeps 都重启子进程会让 MCP 不可用。
// 配置修改需要重启应用（或改 CHIRON_MCP_CONFIG 后重开）才生效。
var mcpRegistryCache sync.Map

// sharedMCPRegistry 返回工作区对应的 MCP 注册表；没有配置时返回 nil。
func sharedMCPRegistry(ctx context.Context, root string) *mcp.Registry {
	if value, ok := mcpRegistryCache.Load(root); ok {
		registry, _ := value.(*mcp.Registry)
		return registry
	}

	loaded, err := loadMCPConfig(root)
	if err != nil {
		slog.Warn("MCP 配置读取失败", "root", root, "error", err)
		return nil
	}
	for _, warning := range loaded.Warnings {
		slog.Warn("MCP 配置项被跳过", "root", root, "warning", warning)
	}
	if len(loaded.Servers) == 0 {
		return nil
	}

	registry := mcp.ConnectServers(ctx, loaded.Servers, mcp.ConnectOptions{
		Role:    mcp.MCPRoleEngine,
		Policy:  mcpPolicyFromEnv(),
		Timeout: 30 * time.Second,
	})
	for _, issue := range registry.Errors() {
		slog.Warn("MCP 服务器不可用", "root", root, "error", issue)
	}

	actual, loadedAlready := mcpRegistryCache.LoadOrStore(root, registry)
	if loadedAlready {
		_ = registry.Close()
		return actual.(*mcp.Registry)
	}
	return registry
}

// loadMCPConfig 决定从哪里读 MCP 配置。
//
// **项目内 .mcp.json 默认不自动信任**：它随仓库分发，等于「打开仓库
// 就执行其中的 command」。显式设 CHIRON_MCP_PROJECT_CONFIG=1 才加载；
// CHIRON_MCP_CONFIG 可指向用户自己确认过的配置文件。
func loadMCPConfig(root string) (mcp.ConfigLoad, error) {
	if path := strings.TrimSpace(os.Getenv("CHIRON_MCP_CONFIG")); path != "" {
		payload, err := os.ReadFile(path)
		if err != nil {
			return mcp.ConfigLoad{}, err
		}
		return mcp.ParseConfig(payload)
	}
	if os.Getenv("CHIRON_MCP_PROJECT_CONFIG") != "1" {
		return mcp.ConfigLoad{}, nil
	}
	return mcp.LoadProjectConfig(root)
}

// mcpPolicyFromEnv 构造会话级 MCP 策略。
//
// IsolatedCredentials 固定为 true：只有声明 readOnly 的服务器能被
// engine 角色连接，凭据不会进入 Agent 可及的写工具。
func mcpPolicyFromEnv() mcp.MCPPolicy {
	return mcp.MCPPolicy{
		Offline:             os.Getenv("CHIRON_MCP_OFFLINE") == "1",
		IsolatedCredentials: true,
	}
}
