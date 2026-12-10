package stack

import (
	"testing"
)

// 依赖矩阵：把"哪种安装形态下哪些功能可用"写成可验证的断言，
// 而不是靠文档口头承诺。
//
// 背景（P7-5 收口的最后一处事实）：安装包里有三个 Python 侧组件：
//
//	python-engine      已可删除（Go 代理循环默认 + 引擎可选）
//	desktop-local      本地栈引导器；Go 原生栈（PG/Redis/migrations）已能替代它
//	pageindex-service  知识库检索；依赖第三方 `pageindex` SDK（纯 Python 包），
//	                   不打算重写成 Go —— 按既定决策留 Python，走 runtime-python 按需下载
//
// 因此"-GoOnly 包没有 Python 运行时"意味着**知识库检索不可用**，
// 这是设计，不是缺陷。这里把这条写死，防止有人把"能启动"当成"功能齐全"。

// KnowledgeServiceNeedsPythonRuntime 报告知识库服务是否必须 Python 运行时。
//
// 恒为 true：`pageindex` SDK 只有 Python 实现。**这不是临时状态**——
// 若要改成 false，前提是把检索逻辑整体移植，那属于另一个决策。
func KnowledgeServiceNeedsPythonRuntime() bool { return true }

func TestPythonSideComponentsCoverInstallTargets(t *testing.T) {
	// 组件表里的每一项都必须能在安装目标表里找到（否则装上却不装依赖）。
	targets := map[string]bool{}
	for _, target := range RuntimeTargets {
		targets[target.ID] = true
	}
	for _, component := range PythonSideComponents {
		if !targets[component.ID] {
			t.Fatalf("组件 %s 没有对应安装目标", component.ID)
		}
	}
}

func TestKnowledgeServiceRequiresPythonRuntime(t *testing.T) {
	if !KnowledgeServiceNeedsPythonRuntime() {
		t.Fatal("pageindex 依赖 Python SDK；改成 false 前必须先完成移植")
	}
}

func TestPackagedKnowledgeServiceDirNeedsSourceOnly(t *testing.T) {
	// 源码存在即可解析目录；**是否有解释器是另一件事**（由 ResolveKnowledgeServiceLaunch 判断）。
	resources := t.TempDir()
	writeFile(t, dissect(t, resources, "pageindex-service", "app", "search_api.py"), "")
	components := NewComponents(ComponentsOptions{ResourcesDir: resources})
	if dir := components.PackagedKnowledgeServiceDir(); dir == "" {
		t.Fatal("有源码时应当解析出目录")
	}
	// 没有 venv、没有 CHIRON_PAGEINDEX_PYTHON：启动解析应当失败（不猜解释器）。
	t.Setenv("CHIRON_PAGEINDEX_PYTHON", "")
	t.Setenv(CoreEnvNames.Python, "")
	if _, ok := components.ResolveKnowledgeServiceLaunch(); ok {
		t.Fatal("没有解释器时不该凭空解析出启动命令")
	}
}

// dissect 拼接路径（只是让测试表意清楚）。
func dissect(t *testing.T, parts ...string) string {
	t.Helper()
	path := parts[0]
	for _, part := range parts[1:] {
		path += "/" + part
	}
	return path
}
