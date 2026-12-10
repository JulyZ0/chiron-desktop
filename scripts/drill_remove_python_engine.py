"""删除演练：列出 Go 代码里所有对 python-engine 的**代码级**引用（排除注释）。

存在意义：真删之前要知道"删了会怎样"。改名/移动目录的演练常被占用进程挡住，
而编译期依赖可以纯静态地回答——本项目里没有 `//go:embed` 引用 python-engine，
所以风险全在**运行期**：路径解析、启动序列、组件登记。

用法：
    python scripts/drill_remove_python_engine.py
"""

from __future__ import annotations

import re
import sys
from pathlib import Path


# Windows CI 的 Python 默认 stdout 是 cp1252，中文 print 会直接
# UnicodeEncodeError 把脚本打成失败（本地 UTF-8 终端下看不出来）。
# 这里显式切到 UTF-8；workflow 里的 PYTHONUTF8=1 是第二道保险。
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")
ROOT = Path(__file__).resolve().parent.parent
PATTERN = re.compile(r"python-engine")
FUNC_RE = re.compile(r"^func\s+(?:\([^)]*\)\s*)?([A-Za-z0-9_]+)")
SKIP_DIRS = {"node_modules", ".git", "tmp", "logs", "dist", "python-engine", "venv", ".venv"}


def is_comment(line: str) -> bool:
    stripped = line.strip()
    return stripped.startswith(("//", "*", "/*"))


def scan() -> list[tuple[str, int, str, str]]:
    """返回 [(相对路径, 行号, 所在函数, 代码行)]。"""
    out: list[tuple[str, int, str, str]] = []
    for path in ROOT.rglob("*.go"):
        if set(path.relative_to(ROOT).parts) & SKIP_DIRS:
            continue
        try:
            lines = path.read_text(encoding="utf-8", errors="ignore").splitlines()
        except OSError:
            continue
        current_func = "<file scope>"
        for index, line in enumerate(lines, start=1):
            match = FUNC_RE.match(line)
            if match:
                current_func = match.group(1)
                continue
            if PATTERN.search(line) and not is_comment(line):
                out.append((path.relative_to(ROOT).as_posix(), index, current_func, line.strip()))
    return out


def main(argv: list[str] | None = None) -> int:
    args = argv if argv is not None else sys.argv[1:]
    if "--checklist" in args:
        return main_checklist()

    hits = scan()
    if not hits:
        print("OK: Go 代码里没有 python-engine 的代码级引用")
        return 0

    print(f"Go 代码级引用：{len(hits)} 处\n")
    by_file: dict[str, list[tuple[int, str, str]]] = {}
    for rel, line_no, func, line in hits:
        by_file.setdefault(rel, []).append((line_no, func, line))

    for rel in sorted(by_file):
        print(f"== {rel}")
        for line_no, func, line in sorted(by_file[rel]):
            print(f"   {line_no:>5}  {func:<34} {line[:96]}")
        print()

    print("逐条确认清单（每条都要有'缺失时怎么办'的答案）：")
    print("  [ ] 路径解析：目录不存在时返回空串（不是 panic、不是硬编码回退）")
    print("  [ ] 启动序列：解析为空时跳过并记录原因（不是当成致命错误）")
    print("  [ ] 组件登记：登记项在源目录缺失时不被尝试（不是报错退出）")
    return 0


# 删除动作分类：把每处引用映射成"删那一轮具体做什么"。
# 规则按文件与内容特征匹配，顺序敏感（先具体、后兜底）。
ACTION_RULES: list[tuple[str, str, str, str]] = [
    # (文件片段, 内容片段, 动作, 说明)
    # 组件表那一行**必须排在最前**：它的文本是 `SourceDir: "python-engine"`，
    # 若先匹配下面的通用规则会被误判成"改文案"。
    ("components.go", 'SourceDir: "python-engine"', "删表行", "组件表里删掉 engine 那一行（resolver 与安装目标自动失效）"),
    ("components.go", "python-engine", "改文案", "EnsureEngineRuntime 的提示文案（代码已无生产调用点）"),
    ("install.go", "python-engine", "改文案", "runtimeTargetMeta 里删掉 engine 条 + Manifest/Fingerprint 兜底逻辑"),
    ("stack.go", "no-launch", "保留", "缺失引擎的合法分支，删完仍是纯 Go 入口"),
    ("stack.go", "not-configured", "保留", "纯 Go 模式对外文案，保留"),
    ("stack.go", "python-engine", "改文案", "启动失败信息里的组件名"),
    ("service.go", "python-engine", "改文案", "onEngineExit 日志里的组件名"),
    ("observability.go", "python-engine", "改 tracing 名", "DefaultTracingServiceName + **同步通知看板/告警改过滤条件**"),
    ("crashforensics.go", "python-engine", "改文案", "崩溃报告标题"),
    ("admin_monitor_overview.go", "python-engine", "改文案", "监控面板的 section source / 探活组件名"),
    ("admin_extras.go", "python-engine", "保留", "python_engine 统计字段名属于对外 JSON 契约，删字段要前端同步"),
    ("logs.go", "python-engine", "改文案", "CLI 帮助里的 service 名示例"),
    ("_test.go", "python-engine", "随测试改", "测试夹具与断言（编译期必须同步，否则测试不过）"),
]


def classify_action(rel: str, line: str) -> tuple[str, str]:
    for file_part, snippet, action, note in ACTION_RULES:
        if file_part in rel and snippet in line:
            return action, note
    return "待分类", "需人工判断"


def print_checklist(hits: list[tuple[str, int, str, str]]) -> None:
    """按删除动作分组打印清单（删除那一轮照这个做）。"""
    groups: dict[str, list[tuple[str, int, str]]] = {}
    for rel, line_no, _func, line in hits:
        action, note = classify_action(rel, line)
        groups.setdefault(f"{action}｜{note}", []).append((rel, line_no, line))

    print("\n" + "=" * 70)
    print("删除动作清单（按动作分组）")
    print("=" * 70)
    order = ["删表行", "改 tracing 名", "改文案", "随测试改", "保留", "待分类"]
    for action in order:
        for key in sorted(groups):
            if not key.startswith(action + "｜"):
                continue
            note = key.split("｜", 1)[1]
            entries = groups[key]
            print(f"\n[{action}] {note}（{len(entries)} 处）")
            for rel, line_no, line in sorted(entries):
                print(f"   {rel}:{line_no}  {line[:74]}")
    print()


def main_checklist() -> int:
    hits = scan()
    if not hits:
        print("OK: Go 代码里没有 python-engine 的代码级引用")
        return 0
    print(f"Go 代码级引用：{len(hits)} 处")
    print_checklist(hits)
    return 0


if __name__ == "__main__":
    sys.exit(main())
