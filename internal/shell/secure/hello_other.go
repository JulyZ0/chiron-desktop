//go:build !windows

// hello_other.go：非 Windows 没有 UserConsentVerifier，也没有账户口令校验，
// 因此 Hello 恒不可用。上层据此走「不可用」分支（启动确认跳过、敏感操作拒绝），
// 与 windows-hello.cjs 在非 win32 上的行为一致。
package secure

type unsupportedHello struct{}

func (unsupportedHello) CheckAvailability() (string, error) { return "NotSupported", nil }

func (unsupportedHello) RequestVerification(string) (string, error) { return "Unsupported", nil }

// newHelloVerifier 返回平台默认实现（不可用）。
func newHelloVerifier() helloVerifier { return unsupportedHello{} }
