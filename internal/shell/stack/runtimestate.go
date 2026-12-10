package stack

// runtime-state.json 的写入载荷。
//
// 这个文件是**跨进程契约**：Go 壳、网关、前端、以及（迁移期的）Python
// 引导器都读它。字段名与 `runtime-state.cjs` 一致，大小写也要一致。
//
// P7-1 之前这份载荷由 Python 引导器写；现在由 Go 写，所以把「写什么」
// 抽成一个可测函数——字段少一个，前端读到的 PG/Redis 端口就是 0。

// RuntimeStateInput 是组装载荷所需的输入。
type RuntimeStateInput struct {
	InstanceID    string
	DataDirKey    string
	GatewayPort   int
	EnginePort    int
	EnginePorts   []int
	EngineAddress string
	Launcher      LauncherInfo
}

// RuntimeStatePayload 组装 runtime-state.json 的内容。
//
// `launcher` 子对象保留：旧读取方（Python 侧与前端）按这个层级取值，
// 而顶层重复一份 pgPort/pgRedisPort 是 Go 侧历史行为，两边都留。
func RuntimeStatePayload(in RuntimeStateInput) map[string]any {
	ports := in.EnginePorts
	if len(ports) == 0 && in.EnginePort > 0 {
		ports = []int{in.EnginePort}
	}
	return map[string]any{
		"instanceId":       in.InstanceID,
		"instanceProtocol": InstanceProtocol,
		"dataDirKey":       in.DataDirKey,
		"gatewayPort":      in.GatewayPort,
		"enginePort":       in.EnginePort,
		"enginePorts":      ports,
		"pgPort":           in.Launcher.PgPort,
		"redisPort":        in.Launcher.RedisPort,
		"pgBackend":        in.Launcher.PgBackend,
		"redisBackend":     in.Launcher.RedisBackend,
		"launcher": map[string]any{
			"pgPort":       in.Launcher.PgPort,
			"redisPort":    in.Launcher.RedisPort,
			"pgBackend":    in.Launcher.PgBackend,
			"redisBackend": in.Launcher.RedisBackend,
		},
		"engine": map[string]any{
			"ok":      true,
			"address": in.EngineAddress,
			"port":    in.EnginePort,
		},
	}
}
