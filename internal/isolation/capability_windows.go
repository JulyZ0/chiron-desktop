//go:build windows

package isolation

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	"golang.org/x/sys/windows"
)

// appContainerSIDPattern 匹配 AppContainer 的 SID 形态（S-1-15-2-…）。
// 对应 win.py:325 的 _APPCONTAINER_SID_RE。
var appContainerSIDPattern = regexp.MustCompile(`S-1-15-2(?:-\d+)+`)

// RemoveAppContainerACEs 扫出某路径上所有 AppContainer 的 ACE 并逐个移除。
//
// 对应 win.py:328。用途是清理"上一次沙箱留下的授权"——容器 SID 变了之后旧 ACE
// 就变成孤儿，留在 ACL 里会继续授予权限。
//
// 返回被移除的 SID 列表。路径上本来就没有 AppContainer ACE 时返回空列表、无错误。
func RemoveAppContainerACEs(path string) ([]string, error) {
	listed, err := exec.Command("icacls", path).Output()
	if err != nil {
		return nil, fmt.Errorf("isolation: icacls 列举 %s 失败: %w", path, err)
	}

	seen := make(map[string]struct{})
	var sids []string
	for _, match := range appContainerSIDPattern.FindAllString(string(listed), -1) {
		if _, ok := seen[match]; ok {
			continue
		}
		seen[match] = struct{}{}
		sids = append(sids, match)
	}
	if len(sids) == 0 {
		return nil, nil
	}

	for _, sid := range sids {
		if err := runIcacls(path, "/remove:g", "*"+sid); err != nil {
			return sids, err
		}
	}
	return sids, nil
}

// CapabilityReport 是沙箱能力的探测结果。对应 win.py:439 的 capability_report。
//
// 字段名与源实现逐字一致：前端与 status() 都直接读这些键。
type CapabilityReport struct {
	Platform        string   `json:"platform"`
	IsWindows       bool     `json:"is_windows"`
	JobObject       bool     `json:"job_object"`
	LowIntegrity    bool     `json:"low_integrity"`
	AppContainer    bool     `json:"appcontainer"`
	AppContainerSID string   `json:"appcontainer_sid"`
	Notes           []string `json:"notes"`
}

// ProbeCapabilities 实际探测当前机器能做到哪一级隔离。
//
// 探测方式与源实现一致：建一个瞬时 Job、打开一次自己的进程令牌、建一个临时
// AppContainer 再删掉。**不调用 SetIntegrityLevel**——那会改当前进程的级别，
// 探测不该有副作用。
func ProbeCapabilities() CapabilityReport {
	report := CapabilityReport{
		Platform:  "windows",
		IsWindows: true,
		Notes:     []string{},
	}

	if job, err := OpenJob(DefaultLimits()); err != nil {
		report.Notes = append(report.Notes, fmt.Sprintf("Job Object: %v", err))
	} else {
		report.JobObject = true
		_ = job.Close()
	}

	proc, procErr := windows.GetCurrentProcess()
	var token windows.Token
	if procErr != nil {
		report.Notes = append(report.Notes, fmt.Sprintf("GetCurrentProcess: %v", procErr))
	} else if err := windows.OpenProcessToken(proc, windows.TOKEN_QUERY|windows.TOKEN_ADJUST_DEFAULT, &token); err != nil {
		report.Notes = append(report.Notes, fmt.Sprintf("OpenProcessToken: %v", err))
	} else {
		report.LowIntegrity = true
		_ = token.Close()
	}

	probeName := AppContainerName("probe")
	sid, err := EnsureAppContainer(probeName)
	if err != nil {
		report.Notes = append(report.Notes, fmt.Sprintf("AppContainer: %v", err))
	} else {
		report.AppContainer = true
		report.AppContainerSID = sid
		if delErr := DeleteAppContainer(probeName); delErr != nil {
			report.Notes = append(report.Notes, fmt.Sprintf("清理探测容器: %v", delErr))
		}
	}

	return report
}

// Supported 表示这台机器至少能做到一级真隔离。
func (r CapabilityReport) Supported() bool {
	return r.JobObject || r.LowIntegrity || r.AppContainer
}

// String 便于日志里一眼看清探测结果。
func (r CapabilityReport) String() string {
	var parts []string
	for _, f := range []struct {
		name string
		on   bool
	}{
		{"job", r.JobObject},
		{"low_il", r.LowIntegrity},
		{"appcontainer", r.AppContainer},
	} {
		state := "no"
		if f.on {
			state = "yes"
		}
		parts = append(parts, f.name+"="+state)
	}
	text := "isolation capabilities: " + strings.Join(parts, " ")
	if len(r.Notes) > 0 {
		text += " (notes: " + strings.Join(r.Notes, "; ") + ")"
	}
	return text
}
