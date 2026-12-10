package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/JulyZ0/chiron-desktop/internal/agent"
)

func TestCheckpointsEnabledForLoop(t *testing.T) {
	// 循环关着 → 检查点也不该挂（引擎路径自己会拍）。
	// 默认已开启，所以这里显式设 "0" 才有"关着"这个前提。
	t.Setenv(GoAgentLoopEnv, "0")
	t.Setenv("CHIRON_GO_AGENT_CHECKPOINTS", "")
	if checkpointsEnabledForLoop() {
		t.Fatal("循环关闭时不该挂检查点")
	}

	t.Setenv(GoAgentLoopEnv, "1")
	if !checkpointsEnabledForLoop() {
		t.Fatal("循环开启时默认应当挂检查点")
	}

	// 可单独关掉（用于排查"是不是检查点拖慢"）。
	for _, value := range []string{"0", "false", "off", "no", "OFF"} {
		t.Setenv("CHIRON_GO_AGENT_CHECKPOINTS", value)
		if checkpointsEnabledForLoop() {
			t.Fatalf("%q 应当关掉检查点", value)
		}
	}
	for _, value := range []string{"", "1", "true", "yes"} {
		t.Setenv("CHIRON_GO_AGENT_CHECKPOINTS", value)
		if !checkpointsEnabledForLoop() {
			t.Fatalf("%q 应当保持开启", value)
		}
	}
}

func TestNewLoopCheckpointHookDisabled(t *testing.T) {
	if hook := newLoopCheckpointHook(false, "s", "w", "1", "u", "/root"); hook != nil {
		t.Fatal("禁用时应当返回 nil（循环里天然跳过）")
	}
	hook := newLoopCheckpointHook(true, "s", "w", "1", "u", "/root")
	if hook == nil {
		t.Fatal("启用时应当有钩子")
	}
}

func TestLoopCheckpointHookWithoutDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	hook := newLoopCheckpointHook(true, "s", "w", "1", "u", t.TempDir())
	// 没有数据库 → 不报错、静默跳过，并且**停用自己**（不每条工具都重试）。
	if err := hook.BeforeMutation(context.Background(), "write_file", nil); err != nil {
		t.Fatalf("没有数据库时不该报错：%v", err)
	}
	impl, ok := hook.(*loopCheckpointHook)
	if !ok {
		t.Fatal("类型断言失败")
	}
	if !impl.disabled {
		t.Fatal("没有数据库时应当标记停用")
	}
	// 第二次立刻返回，不再尝试。
	if err := hook.BeforeMutation(context.Background(), "write_file", nil); err != nil {
		t.Fatalf("停用后不该报错：%v", err)
	}
}

func TestLoopCheckpointHookEmptyRoot(t *testing.T) {
	hook := newLoopCheckpointHook(true, "s", "w", "1", "u", "   ")
	if err := hook.BeforeMutation(context.Background(), "write_file", nil); err != nil {
		t.Fatalf("空根不该报错：%v", err)
	}
}

func TestLoopCheckpointErrorFormatting(t *testing.T) {
	err := loopCheckpointError(CheckpointCreateResult{
		Status: http.StatusConflict, Code: "state_dir_inside_root", Error: "bad",
	})
	if !strings.Contains(err.Error(), "state_dir_inside_root") ||
		!strings.Contains(err.Error(), "bad") {
		t.Fatalf("错误应当带码与详情：%v", err)
	}
	empty := loopCheckpointError(CheckpointCreateResult{})
	if empty.Error() == "" {
		t.Fatal("空失败也要有文案")
	}
}

func TestWorkspaceIDForRootWithoutDB(t *testing.T) {
	restore := dbGlobalManagerForTest(t)
	defer restore()

	if got := workspaceIDForRoot(context.Background(), t.TempDir()); got != "" {
		t.Fatalf("没有数据库应当空串：%q", got)
	}
	if got := workspaceIDForRoot(context.Background(), ""); got != "" {
		t.Fatalf("空根应当空串：%q", got)
	}
}

// 编译期守卫：钩子实现满足接口。
var _ agent.CheckpointHook = (*loopCheckpointHook)(nil)
