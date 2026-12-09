// Package api 收拢注册进 Wails application.Options.Services 的服务。
//
// P1 只有探针服务：它不是业务代码，职责只有一个——证明「前端 → Wails 绑定 →
// Go 方法」这条链路是通的。P2 起各组（window/stack/secure/device/webview/ops）
// 的服务都从这里注册进 application.Options.Services。
package api

// Probe 是骨架阶段的最小探针服务。
//
// 注意两点：方法必须挂在命名类型的指针上（Wails 只绑定「命名结构体的指针」的
// 导出方法），因此 main.go 里必须写 application.NewService(&api.Probe{})，
// 值类型或匿名类型都会在 getMethods 里被拒绝。
type Probe struct{}

// ServiceName 覆盖 Wails 日志/调试用的服务名（默认取类型名 "Probe"）。
// 该方法被 Wails 内部登记在 internalServiceMethods 中，不会暴露为绑定方法。
func (p *Probe) ServiceName() string { return "Probe" }

// Ping 返回固定字符串，前端据此确认绑定链路可用。
func (p *Probe) Ping() string { return "pong" }

// Config 返回桌面壳的运行时视图。P1 只给 mock 值：真正的配置在 P4 网关合并
// 之后才由 Go 侧持有，当前前端拿配置仍走 assets 注入的 window.chironDesktop。
func (p *Probe) Config() map[string]any { return map[string]any{"mode": "local"} }
