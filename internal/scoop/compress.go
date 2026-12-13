package scoop

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/JulyZ0/chiron-desktop/internal/execwin"
)

// Compact 在 Windows 上对目录做 NTFS 压缩（compact /c /s:<dir>）。
//
// 失败不阻断安装：压缩只是磁盘优化，调用方记录日志/note。
func Compact(ctx context.Context, dir string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	binary, err := exec.LookPath("compact.exe")
	if err != nil {
		return errors.New("未找到 compact.exe（NTFS 压缩不可用）")
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	cmd := execwin.Hide(exec.CommandContext(runCtx, binary, "/c", "/q", "/s:"+dir))
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("compact %s 失败：%w：%s", dir, err, tail(string(output), 1024))
	}
	if strings.Contains(strings.ToLower(string(output)), "access denied") {
		return fmt.Errorf("compact %s 部分文件拒绝访问", dir)
	}
	return nil
}
