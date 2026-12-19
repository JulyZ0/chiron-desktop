package scoop

// Capability 描述一项操作在后端是否真的可用。
//
// 管理页据此决定按钮是"能点"还是"置灰 + 原因"，避免出现点了没反应的按钮：
// 未实现的操作用 supported=false + 缺失端点原文说明，UI 不需要自己猜。
type Capability struct {
	Supported bool   `json:"supported"`
	Endpoint  string `json:"endpoint,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// Capabilities 返回当前后端支持的 Scoop 操作清单。
//
// 已接线的一律给出真实端点；没实现的一律写清缺哪个端点，供 UI 置灰并
// 展示原因（三套 locale 的文案在 admin.scoop.capability_* 里）。
func (s *Service) Capabilities() map[string]Capability {
	return map[string]Capability{
		"list_apps": {Supported: true, Endpoint: "GET /v1/system/scoop/apps"},
		"search": {
			Supported: true,
			Endpoint:  "GET /v1/system/scoop/search",
			Reason:    "只在已克隆的本地 bucket manifest 里按名称匹配",
		},
		"install": {
			Supported: true,
			Endpoint:  "POST /v1/system/scoop/install",
			Reason:    "异步任务；含 installer.script 的 manifest 需要显式确认",
		},
		"uninstall": {Supported: true, Endpoint: "DELETE /v1/system/scoop/apps/{app}"},
		"update":    {Supported: true, Endpoint: "POST /v1/system/scoop/apps/{app}/update"},
		"buckets":   {Supported: true, Endpoint: "GET|PUT /v1/system/scoop/buckets"},
		"prune_cache": {
			Supported: true,
			Endpoint:  "POST /v1/system/scoop/prune",
			Reason:    "只清理下载缓存，不动已安装版本",
		},
		"rescan": {
			Supported: true,
			Endpoint:  "POST /v1/system/scoop/rescan",
			Reason:    "以磁盘为准重建 runtime_installs 登记",
		},
		"jobs": {Supported: true, Endpoint: "GET /v1/system/scoop/jobs/{id}"},
		"bind_scope": {
			Supported: true,
			Endpoint:  "PUT /v1/system/runtimes/bindings",
			Reason:    "绑定在「运行时管理 → 绑定」里完成（kind = 应用名）",
		},
		"hold_version": {
			Supported: true,
			Endpoint:  "POST /v1/system/scoop/apps/{app}/hold",
			Reason:    "同步执行 scoop hold/unhold，并回读 .hold 标记确认真的生效",
		},
		"cleanup_old_versions": {
			Supported: true,
			Endpoint:  "POST /v1/system/scoop/cleanup",
			Reason:    "默认 dry-run 预览；apply=true 走异步任务，-k 保留当前版本，被 workspace 绑定的旧版本整应用跳过",
		},
		"install_log_stream": {
			Supported: true,
			Endpoint:  "GET /v1/system/scoop/jobs/{id}/log",
			Reason:    "SSE 增量日志；low_il 沙箱路径的输出由隔离层排空，只能在结束时整段到达",
		},
		"remote_search": {
			Supported: true,
			Endpoint:  "GET /v1/system/scoop/search/remote",
			Reason:    "查白名单 bucket 的 GitHub 远端索引（10 分钟缓存）；安装前仍需克隆该 bucket",
		},
	}
}
