//go:build !windows

package ops

// diag_other.go 是非 Windows 的进程采集落点。
//
// 本项目只交付 Windows 壳（docs/plans.md「不做什么」与 gaps.md §F），非 Windows
// 分支保持可编译即可：`desktop:shell-process-memory` 返回 ok=false + unsupported，
// 与 Electron 在拿不到 app.getAppMetrics() 时的 catch 分支同形。

import "errors"

func collectProcessMetrics() ([]processMetric, error) {
	return nil, errors.New("unsupported")
}
