package stack

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 打包脚本是"安装包是否带 Python"的唯一决策点，但它不是 Go 代码，
// 常规测试碰不到。这里做**契约检查**：脚本始终排除全部 Python 侧目录。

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
		t.Fatal("打包脚本应保留 -GoOnly 兼容开关")
	}
}

func TestPackagingScriptExcludesAllPythonSide(t *testing.T) {
	script := readPackagingScript(t)
	for _, dir := range []string{"python-engine", "python-runtime", "uv", "desktop-local", "pageindex-service"} {
		if !strings.Contains(script, "'"+dir+"'") {
			t.Fatalf("$PythonSideDirs 应当列出 %s", dir)
		}
	}
	// 这些目录已从仓库删除：不允许再出现把源码目录同步进安装包的语句。
	forbidden := regexp.MustCompile(`(?m)^\s*Sync-Tree \(Join-Path \$repoRoot '(python-engine|python-runtime|uv|desktop-local|pageindex-service)'\)`)
	if match := forbidden.FindString(script); match != "" {
		t.Fatalf("Python 侧目录不该再被同步进安装包：%s", match)
	}
	// 自检必须在所有同步语句之后无条件执行，而不是只在 -GoOnly 分支里。
	if !strings.Contains(script, "载荷不含 $($PythonSideDirs -join ', ')") {
		t.Fatal("缺少 Python 侧目录自检")
	}
}

func TestPackagingScriptRequiresRedisDir(t *testing.T) {
	script := readPackagingScript(t)
	if strings.Contains(script, "desktop-local\\bin\\redis") {
		t.Fatal("desktop-local 已删除，Redis 目录不能再指向它")
	}
	if !strings.Contains(script, "CHIRON_REDIS_PACK_DIR") {
		t.Fatal("Redis 目录应改由 -RedisDir / CHIRON_REDIS_PACK_DIR 提供")
	}
}
