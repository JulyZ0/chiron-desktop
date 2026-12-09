package isolation

import (
	"fmt"
	"os"
	"runtime"
	"sync"
)

var (
	labeledMu        sync.Mutex
	labeledWorkspace = map[string]struct{}{}
)

// EnsureWorkspaceLowLabel 给工作区目录打上 Low 完整性标签。
//
// 对应 __init__.py:242 的 _ensure_workspace_low_label。
//
// 为什么单独处理工作区：低完整性进程只能写带 Low 标签的路径。工作区是沙箱里
// 唯一**应该**可写的地方，所以它必须被打标；其余路径保持 Medium，沙箱进程写不进去。
//
// 四步，每步失败都有明确原因：
//  1. 目录不存在就创建（第一次跑的时候还没有）
//  2. 清掉残留的 AppContainer 授权（上一个容器的 SID 已经失效，留着是孤儿 ACE）
//  3. 打 Low 标签
//  4. 打标失败时给当前用户授完全控制再重试——打标需要写 ACL 权限，
//     目录是别人建的时这一步会失败
func EnsureWorkspaceLowLabel(path string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	if path == "" {
		return fmt.Errorf("isolation: 工作区路径为空")
	}

	labeledMu.Lock()
	if _, done := labeledWorkspace[path]; done {
		labeledMu.Unlock()
		return nil
	}
	labeledMu.Unlock()

	if err := os.MkdirAll(path, 0o755); err != nil {
		return fmt.Errorf("isolation: 无法创建工作区 %s: %w", path, err)
	}

	if _, err := RemoveAppContainerACEs(path); err != nil {
		return fmt.Errorf("isolation: 无法清理残留的 AppContainer 授权: %w", err)
	}

	err := SetPathIntegrity(path, "(OI)(CI)L")
	if err != nil {
		grantErr := GrantCurrentUserFullControl(path)
		if grantErr != nil {
			return fmt.Errorf("isolation: %w；授权重试也失败: %v", err, grantErr)
		}
		if retryErr := SetPathIntegrity(path, "(OI)(CI)L"); retryErr != nil {
			return fmt.Errorf("isolation: %w；授权后重试仍失败: %v", err, retryErr)
		}
	}

	labeledMu.Lock()
	labeledWorkspace[path] = struct{}{}
	labeledMu.Unlock()
	return nil
}

// ResetWorkspaceLabelsForTest 清掉「已打标」缓存，供测试重置。
func ResetWorkspaceLabelsForTest() {
	labeledMu.Lock()
	defer labeledMu.Unlock()
	labeledWorkspace = map[string]struct{}{}
}

// WorkspaceLabeled 返回某路径是否已经打过标签。
func WorkspaceLabeled(path string) bool {
	labeledMu.Lock()
	defer labeledMu.Unlock()
	_, ok := labeledWorkspace[path]
	return ok
}
