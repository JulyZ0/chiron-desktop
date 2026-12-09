package ops

// defaults.go 迁移 defaults.cjs（63 行）。
//
// 这个模块没有 IPC 通道：它是本地栈编排（2b）与网关探活共享的常量表与
// 「端口被占用」判定。按 docs/plans/02-shell.md 的 2f 表落在这里，
// 供聚合层与 2b 复用；为了守住「组间不互相 import」，这里不改 2b 的既有代码，
// 两处取值必须保持一致（2b 的 stack 包已各自保留一份，重复但一致）。

import "strings"

const (
	// DefaultHost / DefaultCorePort 对应 defaults.cjs:2-3。
	DefaultHost     = "127.0.0.1"
	DefaultCorePort = 0
	// DefaultHealthPath / DefaultReadyPath 对应 defaults.cjs:4-5。
	DefaultHealthPath = "/healthz"
	DefaultReadyPath  = "/readyz"

	// CorePortAttempts 对应 CORE_PORT_ATTEMPTS。
	CorePortAttempts = 3
	// 各个超时（毫秒），对应 defaults.cjs:10-16。
	CoreHealthTimeoutMS  = 30000
	CoreReadyTimeoutMS   = 20000
	CoreHealthIntervalMS = 200
	CoreProbeTimeoutMS   = 1000
	CoreStopTimeoutMS    = 5000
	CoreKillTimeoutMS    = 2000
	CoreStderrTailBytes  = 2000

	// 组件接口与超时，对应 defaults.cjs:18-21。
	CoreComponentsPath   = "/v1/components"
	CoreListTimeoutMS    = 5000
	CoreInstallTimeoutMS = 120000
	CoreActionTimeoutMS  = 60000
)

// ComponentNames 对应 COMPONENT_NAMES（顺序即启动序）。
var ComponentNames = []string{"core", "pageindex", "langextract"}

// PortConflictPatterns 对应 PORT_CONFLICT_PATTERNS：逐条小写匹配。
var PortConflictPatterns = []string{
	"address already in use",
	"address in use",
	"eaddrinuse",
	"only one usage of each socket address",
	"port is already allocated",
	"could not bind",
	"failed to bind",
	"cannot bind",
	"bind failed",
	"another server might be running",
	"port already in use",
}

// IsPortConflict 对应 isPortConflict：空串直接 false，其余子串匹配。
func IsPortConflict(text string) bool {
	value := strings.ToLower(text)
	if value == "" {
		return false
	}
	for _, pattern := range PortConflictPatterns {
		if strings.Contains(value, pattern) {
			return true
		}
	}
	return false
}
