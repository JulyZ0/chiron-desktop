//go:build !windows

package device

// acl_other.go 是 data-dir-acl.cjs 在非 Windows 上的分支：chmod 0700。
// 源实现同样不看 audit 选项，命令行的等价收口只有权限位。

import (
	"os"
	"runtime"
)

func hardenDataDirPlatform(_ HardenOptions, dir string) HardeningResult {
	if err := os.Chmod(dir, dataDirPerm); err != nil {
		return HardeningResult{Reason: "chmod-failed: " + err.Error()}
	}
	return HardeningResult{OK: true, DACL: &DACLSummary{Platform: runtime.GOOS, Mode: "0700"}}
}
