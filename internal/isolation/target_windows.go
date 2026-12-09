//go:build windows

package isolation

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// TokenTargetUnavailable 是「拿不到调用方令牌、退回本进程」的原因标记。
// 对应 win_token.py:52 的 TOKEN_TARGET_UNAVAILABLE。
const TokenTargetUnavailable = "token_target_unavailable"

// TOKEN_ASSIGN_PRIMARY：以调用方身份创建进程时需要它。
const tokenAssignPrimary = 0x0001

// OpenProcessToken 打开某进程的令牌。
//
// 对应 win_token.py:437。默认要求 TOKEN_QUERY | TOKEN_DUPLICATE | TOKEN_ASSIGN_PRIMARY
// ——这三个正好是「读出身份 + 造受限令牌 + 以其身份起进程」所需的全集。
func OpenProcessToken(pid int) (windows.Token, error) {
	if pid <= 0 {
		return 0, fmt.Errorf("isolation: pid 无效 %d", pid)
	}
	handle, err := windows.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return 0, fmt.Errorf("isolation: OpenProcess(pid=%d): %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()

	var token windows.Token
	access := uint32(windows.TOKEN_QUERY | tokenDuplicate | tokenAssignPrimary)
	if err := windows.OpenProcessToken(handle, access, &token); err != nil {
		return 0, fmt.Errorf("isolation: OpenProcessToken(pid=%d): %w", pid, err)
	}
	return token, nil
}

// TargetToken 是「沙箱要以谁的身份运行」的结果。
//
// 对应 win_token.py:565 的 TargetToken。Source 是 "self" 或 "caller"：
// caller 表示成功拿到了调用方令牌，沙箱进程会以调用方的用户身份运行。
type TargetToken struct {
	Token    *RestrictedToken
	UserSID  string
	Elevated bool
	Source   string
	Reason   string
	Detail   string
}

// Close 释放受限令牌。
func (t *TargetToken) Close() error {
	if t == nil || t.Token == nil {
		return nil
	}
	err := t.Token.Close()
	t.Token = nil
	return err
}

// selfTarget 用本进程令牌兜底。
func selfTarget(reason, detail string, token *RestrictedToken) *TargetToken {
	out := &TargetToken{Token: token, Source: "self", Reason: reason, Detail: detail}
	if token != nil && token.Token != 0 {
		if sid, err := TokenUserSID(token.Token); err == nil {
			out.UserSID = sid
		}
		if elevated, err := TokenElevated(token.Token); err == nil {
			out.Elevated = elevated
		}
	}
	return out
}

// RestrictedTokenForCaller 为调用方造一个受限令牌。
//
// 对应 win_token.py:589。四层降级，每一层都记 Reason 而不是静默：
//  1. pid 为空/非正/等于自己 → 用本进程令牌
//  2. 打不开调用方令牌 → 退回本进程，标记 token_target_unavailable
//  3. 创建时间不匹配 → 退回本进程（防 PID 复用：那个 pid 已经换进程了）
//  4. 基于调用方令牌造受限令牌失败 → 退回本进程
//
// 退到 2/3/4 时 Reason 都是 token_target_unavailable：调用方要据此判断
// 「沙箱身份不是我要的那个」，而不是以为一切正常。
func RestrictedTokenForCaller(pid int, expectCreationTime uint64) *TargetToken {
	if pid <= 0 || pid == os.Getpid() {
		made, err := CreateRestrictedToken()
		if err != nil {
			return &TargetToken{Source: "self", Detail: fmt.Sprintf("无法基于本进程令牌创建受限令牌：%v", err)}
		}
		return selfTarget("", "", made)
	}

	token, err := OpenProcessToken(pid)
	if err != nil {
		fallback, _ := CreateRestrictedToken()
		return selfTarget(TokenTargetUnavailable, fmt.Sprintf("无法打开调用方令牌（pid=%d）：%v", pid, err), fallback)
	}
	defer func() { _ = token.Close() }()

	if expectCreationTime != 0 {
		actual, ctErr := ProcessCreationTime(pid)
		if ctErr != nil || actual != expectCreationTime {
			detail := fmt.Sprintf("调用方 pid=%d 的创建时间不匹配（可能已被复用）", pid)
			if ctErr != nil {
				detail = fmt.Sprintf("读调用方 pid=%d 创建时间失败：%v", pid, ctErr)
			}
			fallback, _ := CreateRestrictedToken()
			return selfTarget(TokenTargetUnavailable, detail, fallback)
		}
	}

	sid, sidErr := TokenUserSID(token)
	elevated, elevErr := TokenElevated(token)

	made, makeErr := CreateRestrictedTokenFrom(token)
	if makeErr != nil {
		fallback, _ := CreateRestrictedToken()
		return selfTarget(
			TokenTargetUnavailable,
			fmt.Sprintf("无法基于调用方令牌创建受限令牌（pid=%d）：%v", pid, makeErr),
			fallback,
		)
	}

	out := &TargetToken{Token: made, Source: "caller"}
	if sidErr == nil {
		out.UserSID = sid
	}
	if elevErr == nil {
		out.Elevated = elevated
	}
	return out
}

// GrantPath 给合成 SID 授予某路径的访问权。对应 win_token.py:658。
//
// 注意权限串与 win.py 的 grant_appcontainer_path 不同：这里是 `M` / `R`（无括号包层），
// 那边是 `(M)` / `(RX)`。两者都是 icacls 的合法写法，按源实现保留差异。
func GrantPath(path, sid string, modify bool) error {
	if sid == "" {
		sid = SyntheticSID
	}
	perm := "(OI)(CI)M"
	if !modify {
		perm = "(OI)(CI)R"
	}
	return runIcacls(path, "/grant", "*"+sid+":"+perm)
}

// RevokePath 撤销合成 SID 对某路径的授权。对应 win_token.py:679。
//
// 「本来就找不到」算成功：撤销一个不存在的授权，结果与授权已撤销等价。
// icacls 在那种情况下返回码非 0，但输出里会带 "0 successfully processed"。
func RevokePath(path, sid string) error {
	if sid == "" {
		sid = SyntheticSID
	}
	cmdErr := runIcacls(path, "/remove", "*"+sid)
	if cmdErr == nil {
		return nil
	}
	text := cmdErr.Error()
	if strings.Contains(text, "0 successfully processed") ||
		strings.Contains(text, "找不到") ||
		strings.Contains(text, "not found") {
		return nil
	}
	return cmdErr
}

// GrantReport 汇总当前授权状态。对应 win_token.py:702 的 grant_report。
type GrantReport struct {
	SyntheticSID     string   `json:"synthetic_sid"`
	Paths            []string `json:"paths"`
	DesktopIsolation bool     `json:"desktop_isolation"`
}

// BuildGrantReport 生成授权状态报告。
func BuildGrantReport(paths []string) GrantReport {
	out := GrantReport{
		SyntheticSID:     SyntheticSID,
		DesktopIsolation: DesktopIsolationReady(),
	}
	out.Paths = make([]string, len(paths))
	copy(out.Paths, paths)
	return out
}

// Probe 判断当前能否造出受限令牌。对应 win_token.py:639。
func Probe() bool {
	rt, err := CreateRestrictedToken()
	if err != nil {
		return false
	}
	_ = rt.Close()
	return true
}

// DesktopIsolationReady 对应 win_token.py:648，但它的判据来自
// win_launch.desktop_ready()——那部分（1130 行进程创建）还没迁。
//
// 这里明确返回 false 而不用 Probe() 冒充：两个问题的答案不一样。
// 「能造受限令牌」不等于「能在桌面上真起出一个隔离进程」——后者还要
// 处理窗口站、桌面对象、STARTUPINFO 与 CreateProcessAsUser 的一整套约束。
func DesktopIsolationReady() bool { return false }
