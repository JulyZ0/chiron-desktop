package isolation

// 这些类型放在跨平台文件里：助手服务端（helper_server.go）在两端都要编译，
// 它引用 LaunchResult / LaunchOptions。把它们留在 launch_windows.go 会让
// 非 Windows 构建缺类型——哪怕那些路径在非 Windows 上永远不会被执行。
// LaunchResult 是一次受限启动的结果。对应 win_launch.py:69 的 LaunchResult。
type LaunchResult struct {
	PID           int    `json:"pid"`
	ExitCode      *int   `json:"exit_code"`
	Stdout        string `json:"stdout"`
	Stderr        string `json:"stderr"`
	SpawnError    string `json:"spawn_error"`
	TokenTarget   string `json:"token_target"`
	TokenUserSID  string `json:"token_user_sid"`
	TokenElevated bool   `json:"token_elevated"`
	DegradeReason string `json:"degrade_reason"`
}

// Started 表示进程真的起来了（区别于「命令行执行完但进程没起来」）。
func (r LaunchResult) Started() bool { return r.SpawnError == "" }

// LaunchOptions 是受限启动的参数。
type LaunchOptions struct {
	Argv               []string
	Cwd                string
	Env                map[string]string
	TimeoutSeconds     float64
	MaxOutput          int
	TargetPID          int
	ExpectCreationTime uint64
	// JobLimits 非空时把子进程树挂进 Job Object：超时或正常结束都会杀掉
	// 整个进程树，并把内存/CPU/进程数限制交给内核执行。
	JobLimits *ResourceLimits
	// Suspended 先以 CREATE_SUSPENDED 启动，挂完 Job 再 ResumeThread，
	// 消除「进程已经跑起来、还没进 Job」的竞态窗口。
	Suspended bool
	// AllowWrite 是 extra 可写目录；low-IL 下授权给受限令牌的用户 SID。
	AllowWrite []string
}
