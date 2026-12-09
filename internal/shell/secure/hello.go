// hello.go 迁移 Windows Hello 的两条决策路径与一条通道。
//
//   - `desktop:get-hello-availability`（通道 #43）→ HelloService.Availability
//   - confirmUnlockWithHello（main.cjs:1502）→ helloGuard.ConfirmStartup
//     探测失败 / Hello 不可用 / 调用抛错都「跳过确认」，只有明确拿到非 Verified
//     的结果才拒绝启动。这就是源实现的降级路径，逐条照搬，不改成「失败放行」，
//     也不改成「一律拒绝」。
//   - confirmSensitiveAction（main.cjs:1539）→ helloGuard.ConfirmSensitive
//     这条是失败即拒绝：非 Windows、被取消、重试耗尽、口令不过都返回 ok=false。
//
// 信任边界说明：Hello 只是「加强确认」。真正守门的是 Windows 账户口令校验
// （identity.go），所以 Hello 不可用不等于跳过校验，而是退回口令校验。
//
// 为什么 Confirm* 不在绑定面上：Wails 会把注册服务的所有导出方法暴露给渲染端，
// 而这两个方法决定「启动是否放行」与「敏感操作是否放行」。绑上去等于让被守的一方
// 自己调用守卫。它们留给聚合层（2a 的启动门禁、2f 的擦除确认）通过包级函数使用。
package secure

// helloAvailabilityAvailable 是 UserConsentVerifierAvailability 的可用值。
const helloAvailabilityAvailable = "Available"

// helloVerified 是 UserConsentVerificationResult 的通过值。
const helloVerified = "Verified"

// HelloAvailability 对应 `desktop:get-hello-availability` 的返回面。
type HelloAvailability struct {
	Available    bool   `json:"available"`
	Availability string `json:"availability,omitempty"`
	Platform     string `json:"platform"`
}

// HelloVerifyResult 是直接调用系统确认的返回面（诊断用）。
type HelloVerifyResult struct {
	OK     bool   `json:"ok"`
	Result string `json:"result,omitempty"`
}

// HelloConfirmResult 是「确认身份」的统一返回面。
//
// Title/Body 只在需要弹错误框时由调用方（2a 原生对话框）使用；
// Skipped 表示走了「不可用即跳过」的降级分支，Reason 说明原因。
type HelloConfirmResult struct {
	OK           bool   `json:"ok"`
	Reason       string `json:"reason,omitempty"`
	Message      string `json:"message,omitempty"`
	Skipped      bool   `json:"skipped,omitempty"`
	Verified     bool   `json:"verified,omitempty"`
	Availability string `json:"availability,omitempty"`
	Title        string `json:"title,omitempty"`
	Body         string `json:"body,omitempty"`
}

// HelloService 迁移 `desktop:get-hello-availability`（通道 #43）。
//
// 只导出 Availability：这是 2c 组唯一一条 Hello 相关通道，其余能力走包级函数。
type HelloService struct {
	env *secureEnv
}

// NewHelloService 构造 Hello 服务。
func NewHelloService(env *secureEnv) *HelloService { return &HelloService{env: env} }

// ServiceName 覆盖 Wails 服务名。
func (s *HelloService) ServiceName() string { return "Hello" }

// Availability 对应 `desktop:get-hello-availability`（main.cjs:2795）。
func (s *HelloService) Availability() HelloAvailability {
	if s.env.platform() != "windows" {
		return HelloAvailability{Available: false, Platform: s.env.platform()}
	}
	availability, err := s.env.hello.CheckAvailability()
	if err != nil {
		s.env.log.Warn("Windows Hello 可用性探测失败", "err", err.Error())
		return HelloAvailability{Available: false, Availability: "unknown", Platform: s.env.platform()}
	}
	if availability == "" {
		availability = "unknown"
	}
	return HelloAvailability{
		Available:    availability == helloAvailabilityAvailable,
		Availability: availability,
		Platform:     s.env.platform(),
	}
}

// helloGuard 是身份确认守卫（不进 Wails 绑定面）。
type helloGuard struct {
	env *secureEnv
}

func newHelloGuard(env *secureEnv) *helloGuard { return &helloGuard{env: env} }

// Verify 直接请求一次系统确认，返回原始结果字符串。
func (g *helloGuard) Verify(message string) HelloVerifyResult {
	if g.env.platform() != "windows" {
		return HelloVerifyResult{OK: false, Result: "Unsupported"}
	}
	result, err := g.env.hello.RequestVerification(message)
	if err != nil {
		g.env.log.Warn("Windows Hello 确认调用失败", "err", err.Error())
		return HelloVerifyResult{OK: false, Result: "Error"}
	}
	return HelloVerifyResult{OK: result == helloVerified, Result: result}
}

// ConfirmStartup 对应 confirmUnlockWithHello。
//
// 返回 OK=false 时调用方必须停下（源实现弹错误框后退出应用）。
// 这条路径里「跳过」是源实现就有的既有行为，因此 Skipped 会显式回报，
// 让上层能记录「这次没有真正验证」，而不是把它当成验证通过。
func (g *helloGuard) ConfirmStartup(message string) HelloConfirmResult {
	if message == "" {
		message = "确认是您本人正在打开 Chiron"
	}
	if g.env.platform() != "windows" {
		return HelloConfirmResult{OK: true, Skipped: true, Reason: "not-windows"}
	}
	availability, err := g.env.hello.CheckAvailability()
	if err != nil {
		g.env.log.Warn("Windows Hello 可用性探测失败，跳过确认", "err", err.Error())
		return HelloConfirmResult{OK: true, Skipped: true, Reason: "probe-failed"}
	}
	if availability != helloAvailabilityAvailable {
		g.env.log.Info("Windows Hello 不可用，跳过二次确认", "availability", availabilityOrUnknown(availability))
		return HelloConfirmResult{
			OK:           true,
			Skipped:      true,
			Reason:       "unavailable",
			Availability: availabilityOrUnknown(availability),
		}
	}
	result, err := g.env.hello.RequestVerification(message)
	if err != nil {
		g.env.log.Warn("Windows Hello 确认调用失败，跳过", "err", err.Error())
		return HelloConfirmResult{OK: true, Skipped: true, Reason: "request-failed"}
	}
	if result == helloVerified {
		g.env.log.Info("Windows Hello 二次确认通过")
		return HelloConfirmResult{OK: true, Verified: true, Reason: "verified"}
	}
	g.env.log.Warn("Windows Hello 二次确认未通过，需要中止启动", "result", result)
	return HelloConfirmResult{
		OK:      false,
		Reason:  "denied",
		Message: "未通过身份确认",
		Title:   "未通过身份确认",
		Body: "Chiron 需要先确认是您本人才能打开。" +
			"请重新启动应用并完成 Windows Hello 验证。",
	}
}

// ConfirmSensitive 对应 confirmSensitiveAction：敏感操作前的身份确认。
//
// Hello 通过即放行；Hello 被取消或重试耗尽即拒绝；其余情况退回账户口令，
// 口令没有就返回 needs-password。没有「Hello 不可用就放行」的分支。
func (g *helloGuard) ConfirmSensitive(message, password string) HelloConfirmResult {
	if message == "" {
		message = "确认执行此操作"
	}
	if g.env.platform() != "windows" {
		return HelloConfirmResult{
			OK:     false,
			Reason: "verification-unavailable",
			Message: "当前平台没有可用的原生身份验证，已拒绝执行该操作" +
				"（请改用设置页的显式确认）",
		}
	}
	availability, err := g.env.hello.CheckAvailability()
	if err != nil {
		g.env.log.Warn("Windows Hello 探测失败，转密码验证", "err", err.Error())
		availability = ""
	}
	if availability == helloAvailabilityAvailable {
		result, requestErr := g.env.hello.RequestVerification(message)
		if requestErr != nil {
			g.env.log.Warn("Windows Hello 调用失败，转密码验证", "err", requestErr.Error())
			result = ""
		}
		if result == helloVerified {
			return HelloConfirmResult{OK: true, Verified: true, Reason: "verified"}
		}
		if result == "Canceled" || result == "RetriesExhausted" {
			return HelloConfirmResult{OK: false, Reason: "denied", Message: "身份确认未通过"}
		}
	}
	if password == "" {
		return HelloConfirmResult{
			OK:      false,
			Reason:  "needs-password",
			Message: "未检测到可用的 Windows Hello，请输入当前 Windows 账户密码以确认身份",
		}
	}
	outcome := g.env.account.verify(g.env.currentAccount(), password)
	if outcome.OK {
		return HelloConfirmResult{OK: true, Verified: true, Reason: "verified"}
	}
	if outcome.Reason == accountReasonUnavailable || outcome.Reason == accountReasonUnsupported {
		g.env.log.Warn("账户验证不可用", "reason", messageOr(outcome.Message, outcome.Reason))
		return HelloConfirmResult{
			OK:      false,
			Reason:  "verification-unavailable",
			Message: outcome.Message,
		}
	}
	g.env.log.Warn("账户密码验证未通过", "reason", outcome.Reason)
	return HelloConfirmResult{OK: false, Reason: outcome.Reason, Message: outcome.Message}
}

// ── 包级缝（给聚合层/相邻组用，不进绑定面） ─────────────────────────────────

// ConfirmStartupIdentity 是启动前的「确认是本人」，供 2a 的主窗启动门禁调用。
func ConfirmStartupIdentity(message string) HelloConfirmResult {
	return newHelloGuard(sharedEnv()).ConfirmStartup(message)
}

// ConfirmSensitiveAction 是敏感操作前的确认，供 2f 的数据擦除等流程调用。
func ConfirmSensitiveAction(message, password string) HelloConfirmResult {
	return newHelloGuard(sharedEnv()).ConfirmSensitive(message, password)
}

func availabilityOrUnknown(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}
