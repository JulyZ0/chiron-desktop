package stack

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 打包脚本是"安装包是否带 Python"的唯一决策点，但它不是 Go 代码，
// 常规测试碰不到。这里做**契约检查**：开关存在、且只跳过约定的三个目录。
// 脚本改坏了（比如把 python-engine 无条件同步）这里会先炸。

func readPackagingScript(t *testing.T) string {
	t.Helper()
	// 测试工作目录是 internal/shell/stack，往上三级回到仓库根。
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "cmd", "chiron-desktop", "scripts", "package-windows.ps1")
	raw, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Skipf("打包脚本不可读（可能是裁剪检出）：%v", readErr)
	}
	return strings.TrimPrefix(string(raw), "\ufeff")
}

func TestPackagingScriptHasGoOnlySwitch(t *testing.T) {
	script := readPackagingScript(t)
	if !strings.Contains(script, "[switch]$GoOnly") {
		t.Fatal("打包脚本应当有 -GoOnly 开关（P7-5 第 3 步）")
	}
}

func TestPackagingScriptGoOnlyExcludesPythonSide(t *testing.T) {
	script := readPackagingScript(t)
	// 三个目录名集中在 `$PythonSideDirs` 声明里，GoOnly 分支引用它。
	for _, dir := range []string{"python-engine", "python-runtime", "uv"} {
		if !strings.Contains(script, "'"+dir+"'") {
			t.Fatalf("$PythonSideDirs 应当列出 %s", dir)
		}
	}
	block := goOnlyBlock(t, script)
	if !strings.Contains(block, "PythonSideDirs") {
		t.Fatalf("-GoOnly 分支应当引用 $PythonSideDirs：%s", block)
	}
	// python-engine 已从仓库删除（P7-5）：不该再有它的同步语句。
	// 若有人把 Sync-Tree ... 'python-engine' 加回来，打包会直接失败
	// （源目录不存在时 Sync-Tree 会 Fail），这里提前拦住。
	syncLine := regexp.MustCompile(`(?m)^\s*Sync-Tree \(Join-Path \$repoRoot 'python-engine'\)`)
	if syncLine.MatchString(script) {
		t.Fatal("python-engine 已删除，不该再有它的同步语句")
	}
}
func TestPackagingScriptKeepsRequiredPythonSide(t *testing.T) {
	script := readPackagingScript(t)
	// desktop-local（本地栈引导器）与 pageindex-service（知识库服务）**暂时必须随包**，
	// 它们不在 -GoOnly 的排除列表里。
	block := goOnlyBlock(t, script)
	for _, dir := range []string{"desktop-local", "pageindex-service"} {
		if strings.Contains(block, dir) {
			t.Fatalf("%s 不该出现在 -GoOnly 排除列表里（它会破坏引导与知识库）：%s", dir, block)
		}
	}
}

// goOnlyBlock 截取 `if ($GoOnly)` 到 `} else {` 之间的文本。
func goOnlyBlock(t *testing.T, script string) string {
	t.Helper()
	start := strings.Index(script, "if ($GoOnly)")
	if start < 0 {
		t.Fatal("找不到 if ($GoOnly) 分支")
	}
	end := strings.Index(script[start:], "} else {")
	if end < 0 {
		t.Fatal("找不到 if ($GoOnly) 的 else 分支")
	}
	return script[start : start+end]
}
