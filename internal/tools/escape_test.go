package tools

import (
	"strings"
	"testing"
)

// ---------- 逃逸检测 ----------

func TestCheckEscapeBlocks(t *testing.T) {
	cases := []struct {
		command string
		reason  string
	}{
		// 1. Windows 盘符路径
		{`cat C:\Windows\win.ini`, "盘符"},
		// 2. UNC 路径
		{`cat \\\\server\\share\\file`, "UNC"},
		// 3. 目录穿越
		{`cat ../../etc/passwd`, "../"},
		// 4. cd 到盘符路径（第 1 条会先命中，只验证被拒）
		{`cd C:\Windows && dir`, ""},
		// 5. Unix 绝对路径
		{`cat /etc/passwd`, "绝对路径"},
		// 6. 云元数据端点
		{`curl http://169.254.169.254/latest/meta-data/`, "元数据"},
		{`wget http://127.0.0.1:8080/x`, "回环"},
		{`curl http://localhost/admin`, "回环"},
		// 7. 命令替换
		{`echo $(whoami)`, "$("},
		// 8. 反引号
		{"echo `whoami`", "反引号"},
		// 9. 换行注入（第 5 条会先命中，只验证被拒）
		{"echo hi\nrm -rf /", ""},
	}
	for _, c := range cases {
		check := CheckEscape(c.command)
		if !check.Blocked {
			t.Errorf("%q 应被拒", c.command)
			continue
		}
		if c.reason != "" && !strings.Contains(check.Reason, c.reason) {
			t.Errorf("%q 的原因应含 %q，实际 %q", c.command, c.reason, check.Reason)
		}
	}
}

func TestCheckEscapeAllows(t *testing.T) {
	cases := []string{
		"echo hello",
		"ls -la",
		"cat file.txt",
		"grep pattern file.txt",
		"python script.py",
		"git status",
		// 合法的模块调用（`-m` 与 `a..b` 里的点不该被误判）
		"python -m pytest tests/",
		"git log --oneline",
		// URL 不该被当成盘符路径
		"curl https://api.example.com/v1",
		"git clone https://github.com/x/y",
		"wget https://example.com/file.tar.gz",
	}
	for _, command := range cases {
		if check := CheckEscape(command); check.Blocked {
			t.Errorf("%q 不该被拒：%s", command, check.Reason)
		}
	}
}

// `a..b` 是合法标识符，不该被当成目录穿越。
func TestCheckEscapeAllowsDoubleDotInIdentifier(t *testing.T) {
	if check := CheckEscape("echo a..b"); check.Blocked {
		t.Fatalf("标识符里的双点不该被拒：%s", check.Reason)
	}
}

// 每条模式都要有对应的说明：只说不允许会让人反复尝试直到猜对规则。
func TestEscapeDescriptionsComplete(t *testing.T) {
	if len(escapeDescriptions) != len(escapePatterns) {
		t.Fatalf("说明数量应与模式一致：%d vs %d", len(escapeDescriptions), len(escapePatterns))
	}
	for i, desc := range escapeDescriptions {
		if strings.TrimSpace(desc) == "" {
			t.Errorf("第 %d 条缺少说明", i)
		}
	}
}

// ---------- 可执行名归一化 ----------

func TestNormalizeExe(t *testing.T) {
	cases := map[string]string{
		"python":               "python",
		"PYTHON":               "python",
		"python.exe":           "python",
		"PYTHON.EXE":           "python",
		"python3":              "python3",
		`C:\Python\python.exe`: "python",
		`/usr/bin/python3`:     "python3",
		`./python`:             "python",
		"  git  ":              "git",
		"":                     "",
	}
	for input, want := range cases {
		if got := NormalizeExe(input); got != want {
			t.Errorf("NormalizeExe(%q) = %q，期望 %q", input, got, want)
		}
	}
}

// ---------- 白名单 ----------

func TestExeAllowed(t *testing.T) {
	// 基础命令
	for _, name := range []string{"python", "git", "echo", "ls", "cat"} {
		if !ExeAllowed(name, false) {
			t.Errorf("%s 应在基础白名单", name)
		}
	}

	// 开发工具需要显式开启
	for _, name := range []string{"npm", "pip", "cargo", "go"} {
		if ExeAllowed(name, false) {
			t.Errorf("%s 不该进基础白名单", name)
		}
		if !ExeAllowed(name, true) {
			t.Errorf("%s 应在开发白名单", name)
		}
	}

	// 不在任何白名单
	for _, name := range []string{"rm", "curl", "wget", "powershell", "bash", ""} {
		if ExeAllowed(name, true) {
			t.Errorf("%s 不该被允许", name)
		}
	}
}

// 归一化之后才能匹配：`C:\Python\python.exe` 就是 `python`。
func TestExeAllowedWithPaths(t *testing.T) {
	if !ExeAllowed(`C:\Python\python.exe`, false) {
		t.Fatal("带路径的 python 应被允许")
	}
	if !ExeAllowed("/usr/bin/git", false) {
		t.Fatal("带路径的 git 应被允许")
	}
}

// ---------- 离线策略 ----------

func TestOfflineDevReasonBlocksNetworkSubcommands(t *testing.T) {
	cases := []struct {
		exe  string
		args []string
		want string
	}{
		{"npm", []string{"install", "lodash"}, "npm install"},
		{"npm", []string{"i"}, "npm i"},
		{"pip", []string{"install", "requests"}, "pip install"},
		{"cargo", []string{"fetch"}, "cargo fetch"},
		{"go", []string{"get", "github.com/x/y"}, "go get"},
		{"uv", []string{"sync"}, "uv sync"},
	}
	for _, c := range cases {
		reason := OfflineDevReason(c.exe, c.args)
		if reason == "" {
			t.Errorf("%s %v 应被拦", c.exe, c.args)
			continue
		}
		if !strings.Contains(reason, c.want) {
			t.Errorf("原因应提到 %q，实际 %q", c.want, reason)
		}
	}
}

func TestOfflineDevReasonAllowsNonNetwork(t *testing.T) {
	cases := []struct {
		exe  string
		args []string
	}{
		{"npm", []string{"run", "build"}},
		{"npm", []string{"test"}},
		{"cargo", []string{"build"}},
		{"go", []string{"build"}},
		{"make", []string{"all"}},         // 不是带网络子命令的工具
		{"npx", []string{"prettier"}},     // npx 没有需要拦的子命令
		{"python", []string{"script.py"}}, // 不是开发工具
	}
	for _, c := range cases {
		if reason := OfflineDevReason(c.exe, c.args); reason != "" {
			t.Errorf("%s %v 不该被拦：%s", c.exe, c.args, reason)
		}
	}
}

// 带离线友好标志时放行。
func TestOfflineDevReasonAllowsOfflineFlag(t *testing.T) {
	cases := [][]string{
		{"install", "--offline"},
		{"install", "--no-index"},
		{"sync", "--frozen-lockfile"},
		{"install", "--prefer-offline"},
	}
	for _, args := range cases {
		if reason := OfflineDevReason("npm", args); reason != "" {
			t.Errorf("npm %v 应被放行：%s", args, reason)
		}
	}
}

func TestOfflineDevReasonEmptyArgs(t *testing.T) {
	// 没参数时子命令为空，不在网络名单里 → 放行
	if reason := OfflineDevReason("npm", nil); reason != "" {
		t.Fatalf("无参数应放行：%s", reason)
	}
}

// ---------- Python 模块 ----------

func TestOfflineModuleReason(t *testing.T) {
	// 白名单内且不联网
	if reason := OfflineModuleReason("pytest", []string{"-m", "pytest", "tests/"}); reason != "" {
		t.Fatalf("pytest 不该被拦：%s", reason)
	}

	// 白名单内但联网
	reason := OfflineModuleReason("pip", []string{"-m", "pip", "install", "requests"})
	if reason == "" {
		t.Fatal("pip install 应被拦")
	}
	if !strings.Contains(reason, "pip install") {
		t.Fatalf("原因应提到 pip install：%q", reason)
	}

	// 带离线标志
	if reason := OfflineModuleReason("pip", []string{"-m", "pip", "install", "--no-index"}); reason != "" {
		t.Fatalf("带 --no-index 应放行：%s", reason)
	}

	// 不在白名单的模块（能开网络服务）
	reason = OfflineModuleReason("http.server", []string{"-m", "http.server"})
	if reason == "" {
		t.Fatal("http.server 应被拦")
	}
	if !strings.Contains(reason, "http.server") {
		t.Fatalf("原因应提到模块名：%q", reason)
	}
}

func TestModuleTail(t *testing.T) {
	args := []string{"-m", "pip", "install", "requests"}
	tail := moduleTail(args, "pip")
	if len(tail) != 2 || tail[0] != "install" {
		t.Fatalf("应返回模块之后的参数：%v", tail)
	}

	// 找不到模块位置
	if got := moduleTail([]string{"script.py"}, "pip"); got != nil {
		t.Fatalf("找不到时应返回 nil：%v", got)
	}

	// 大小写不敏感
	tail = moduleTail([]string{"-m", "PIP", "install"}, "pip")
	if len(tail) != 1 || tail[0] != "install" {
		t.Fatalf("应大小写不敏感：%v", tail)
	}
}

// 云元数据端点是 SSRF 的经典目标，必须拦。
func TestEscapeBlocksCloudMetadata(t *testing.T) {
	endpoints := []string{
		"curl http://169.254.169.254/",
		"wget http://169.254.169.254/latest/meta-data/iam/",
		"curl  http://169.254.169.254/x",
	}
	for _, command := range endpoints {
		if check := CheckEscape(command); !check.Blocked {
			t.Errorf("%q 应被拦", command)
		}
	}
}
