#!/usr/bin/env python3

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
ROOT = Path(__file__).resolve().parents[1]
GO_FILE = ROOT / "internal" / "api" / "tool_policy.go"
PY_FILE = ROOT / "python-engine" / "app" / "agent" / "tool_policy.py"
GO_MODES_FILE = ROOT / "internal" / "api" / "session_runtime.go"
PY_MODES_FILE = ROOT / "python-engine" / "app" / "agent" / "modes.py"
GO_CATALOG_FILE = ROOT / "internal" / "api" / "llm_providers.go"
PY_CATALOG_FILE = ROOT / "python-engine" / "app" / "providers" / "catalog.py"
GO_TOOLS_MODE_FILE = ROOT / "internal" / "api" / "mode.go"
PY_TOOLS_MODE_FILE = ROOT / "python-engine" / "app" / "agent" / "guards.py"
GO_TERMINAL_FILE = ROOT / "internal" / "api" / "subagent_cancel.go"
PY_TERMINAL_FILE = ROOT / "python-engine" / "app" / "subagent" / "store.py"
PY_REPORT_FILE = ROOT / "python-engine" / "app" / "subagent" / "reporting.py"
GO_PLAN_PHASE_FILE = ROOT / "internal" / "api" / "plan_mode.go"
PY_PLAN_PHASE_FILE = ROOT / "python-engine" / "app" / "agent" / "guards.py"

SHARED_REDIS_KEY_PREFIXES: tuple[tuple[str, str, str, str, str], ...] = (
    (
        "subagent:run:",
        "internal/engine/run_affinity.go",
        r'subagentRunPrefix\s*=\s*"subagent:run:"',
        "python-engine/app/subagent/affinity.py",
        r'OWNER_KEY_PREFIX\s*=\s*"subagent:run:"',
    ),
    (
        "subagent:cancel:ack:",
        "internal/api/subagent_cancel.go",
        r'db\.RedisKey\("subagent:cancel:ack:"\)',
        "python-engine/app/subagent/affinity.py",
        r'ACK_KEY_PREFIX\s*=\s*"subagent:cancel:ack:"',
    ),
    (
        "engine:instance:",
        "internal/engine/run_affinity.go",
        r'instanceKeyPrefix\s*=\s*"engine:instance:"',
        "python-engine/app/subagent/remote.py",
        r'rkey\("engine:instance:"\)',
    ),
    (
        "engine:run:",
        "internal/engine/run_affinity.go",
        r'runRecordPrefix\s*=\s*"engine:run:"',
        "python-engine/app/run_registry.py",
        r'rkey\("engine:run:"\)',
    ),
)

SHARED_CONSTANTS: tuple[tuple[str, str, str, str, str], ...] = (
    (
        "defaultBranchKeepTail",
        "4",
        "internal/session/manager_branch.go",
        "DEFAULT_KEEP_TAIL",
        "python-engine/app/context/branch_condense.py",
    ),
    (
        "minCondenseMessages",
        "3",
        "internal/session/manager_branch.go",
        "MIN_COMPRESSIBLE_MESSAGES",
        "python-engine/app/context/branch_condense.py",
    ),
)

LEVELS = ("READ", "WRITE", "DELETE", "EXTERNAL")
_NAME_RE = re.compile(r'"([A-Za-z_][A-Za-z0-9_]*)"')


def _strip_comment(line: str, marker: str) -> str:
    idx = line.find(marker)
    return line[:idx] if idx >= 0 else line


def parse_go_table(text: str) -> tuple[dict[str, set[str]], set[str]]:
    table: dict[str, set[str]] = {lvl: set() for lvl in LEVELS}
    command: set[str] = set()

    lines = [_strip_comment(raw, "//") for raw in text.splitlines()]
    current: str | None = None
    depth = 0
    for line in lines:
        if current is not None:
            depth += line.count("(") - line.count(")")
            table[current].update(_NAME_RE.findall(line))
            if depth <= 0:
                current = None
            continue
        match = re.search(r"\badd\(ToolLevel(Read|Write|Delete|External)\s*,", line)
        if match:
            current = match.group(1).upper()
            depth = line.count("(") - line.count(")")
            table[current].update(_NAME_RE.findall(line[match.end():]))
            if depth <= 0:
                current = None

    block = re.search(r"var commandTools = map\[string\]bool\{(.*?)\n\}", text, re.S)
    if block:
        body = "\n".join(_strip_comment(raw, "//") for raw in block.group(1).splitlines())
        command = set(re.findall(r'"([A-Za-z_][A-Za-z0-9_]*)"\s*:\s*true', body))
    return table, command


def parse_py_table(text: str) -> tuple[dict[str, set[str]], set[str]]:
    table: dict[str, set[str]] = {lvl: set() for lvl in LEVELS}
    command: set[str] = set()

    lines = [_strip_comment(raw, "#") for raw in text.splitlines()]
    bucket: set[str] | None = None
    depth = 0
    for line in lines:
        if bucket is not None:
            depth += line.count("(") - line.count(")")
            bucket.update(_NAME_RE.findall(line))
            if depth <= 0:
                bucket = None
            continue
        match = re.match(
            r"(_?(?:READ|WRITE|DELETE|EXTERNAL)_TOOLS|COMMAND_TOOLS)\s*:.*?frozenset\(",
            line.strip(),
        )
        if not match:
            continue
        key = match.group(1)
        bucket = command if key == "COMMAND_TOOLS" else table[key.lstrip("_").split("_")[0]]
        depth = line.count("(") - line.count(")")
        bucket.update(_NAME_RE.findall(line[line.index("frozenset(") :]))
        if depth <= 0:
            bucket = None
    return table, command


def parse_go_modes(text: str) -> set[str]:
    block = re.search(r"var validAgentModes\s*=\s*map\[string\]bool\{(.*?)\}", text, re.S)
    if not block:
        return set()
    return set(re.findall(r'"([a-z][a-z0-9_]*)"\s*:\s*true', block.group(1)))


def parse_py_modes(text: str) -> tuple[set[str], set[str]]:
    block = re.search(
        r"class AgentMode\([^)]*\):(.*?)(?=\nclass |\n_BASE_MODES|\Z)", text, re.S
    )
    pairs = (
        re.findall(r'(?m)^\s+([A-Z][A-Z0-9_]*)\s*=\s*"([a-z][a-z0-9_]*)"', block.group(1))
        if block
        else []
    )
    values = {value for _name, value in pairs}
    name_to_value = dict(pairs)

    base_block = re.search(r"_BASE_MODES[^=]*=\s*\{(.*?)\n\}", text, re.S)
    covered: set[str] = set()
    if base_block:
        for name in re.findall(r"(?m)^\s+AgentMode\.([A-Z][A-Z0-9_]*)\s*:", base_block.group(1)):
            covered.add(name_to_value.get(name, name.lower()))
    return values, covered


def parse_go_catalog(text: str) -> set[str]:
    block = re.search(
        r"llmProviderCatalog\s*=\s*\[\]llmProviderPreset\{(.*?)\n\}", text, re.S
    )
    if not block:
        return set()
    return set(re.findall(r'(?m)^\s*ID:\s*"([a-z0-9-]+)"', block.group(1)))


def parse_py_catalog(text: str) -> set[str]:
    return set(re.findall(r'"id":\s*"([a-z0-9-]+)"', text))


def parse_go_bool_map(text: str, name: str) -> set[str]:
    block = re.search(rf"{name}\s*=\s*map\[string\]bool\{{(.*?)\}}", text, re.S)
    return set(re.findall(r'"([a-z_]+)"\s*:\s*true', block.group(1))) if block else set()


def parse_py_frozenset(text: str, name: str) -> set[str]:
    block = re.search(rf"{name}\s*=\s*frozenset\(\{{(.*?)\}}\)", text, re.S)
    return set(re.findall(r'"([a-z_]+)"', block.group(1))) if block else set()


def parse_py_tuple(text: str, name: str) -> set[str]:
    block = re.search(rf"{name}\s*=\s*\((.*?)\)", text, re.S)
    return set(re.findall(r'"([a-z_]+)"', block.group(1))) if block else set()


def parse_go_tools_modes(text: str) -> set[str]:
    consts = dict(re.findall(r'(?m)^\s*(Mode[A-Za-z0-9_]*)\s*=\s*"([a-z]+)"', text))
    block = re.search(r"validModes\s*=\s*map\[string\]bool\{(.*?)\}", text, re.S)
    if not block:
        return set()
    return {
        consts.get(key, key)
        for key in re.findall(r"([A-Za-z0-9_]+)\s*:\s*true", block.group(1))
    }


def parse_py_session_modes(text: str) -> set[str]:
    consts = dict(re.findall(r'(?m)^(SESSION_MODE_[A-Z]+)\s*=\s*"([a-z]+)"', text))
    block = re.search(r"_VALID_SESSION_MODES\s*=\s*frozenset\(\{(.*?)\}\)", text, re.S)
    if not block:
        return set()
    return {
        consts.get(name, name)
        for name in re.findall(r"([A-Z][A-Z0-9_]*)", block.group(1))
    }


def parse_go_plan_phases(text: str) -> set[str]:
    consts = dict(re.findall(r'(?m)^\s*(PlanPhase[A-Za-z0-9_]*)\s*=\s*"([a-z_]+)"', text))
    block = re.search(r"validPlanPhases\s*=\s*map\[string\]bool\{(.*?)\}", text, re.S)
    if not block:
        return set()
    return {
        consts.get(key, key)
        for key in re.findall(r"([A-Za-z0-9_]+)\s*:\s*true", block.group(1))
    }


def parse_py_plan_phases(text: str) -> set[str]:
    consts = dict(re.findall(r'(?m)^(PLAN_PHASE_[A-Z0-9_]+)\s*=\s*"([a-z_]+)"', text))
    block = re.search(r"_VALID_PLAN_PHASES\s*=\s*frozenset\(\s*\{(.*?)\}\s*\)", text, re.S)
    if not block:
        return set()
    return {
        consts.get(name, name)
        for name in re.findall(r"([A-Z][A-Z0-9_]*)", block.group(1))
    }




def _code_lines(text: str) -> str:
    keep = [
        line
        for line in text.splitlines()
        if not line.strip().startswith(("//", "#", "*", "/*"))
    ]
    return "\n".join(keep)


GO_DESCRIPTOR_FILE = ROOT / "internal" / "market" / "descriptor.go"
GO_MARKET_CONST_FILE = ROOT / "internal" / "market" / "catalog.go"
PY_DESCRIPTOR_FILE = ROOT / "python-engine" / "app" / "plugins" / "descriptor.py"


def _go_string_consts(text: str) -> dict[str, str]:
    return dict(
        re.findall(r'(?m)^\s*(?:const\s+)?([A-Z][A-Za-z0-9_]*)\s*=\s*"([a-z_]+)"', text)
    )


def _go_string_slice(text: str, name: str, consts: dict[str, str]) -> set[str]:
    block = re.search(rf"var\s+{name}\s*=\s*\[\]string\{{(.*?)\}}", text, re.S)
    if not block:
        return set()
    return {
        consts.get(item, item)
        for item in re.findall(r"[A-Za-z_][A-Za-z0-9_]*", block.group(1))
    }


def parse_go_descriptor(text: str) -> dict[str, set[str]]:
    code = _code_lines(text)
    consts = _go_string_consts(code)
    return {
        "sources": _go_string_slice(code, "Sources", consts),
        "provides": _go_string_slice(code, "KnownProvides", consts),
        "executable": _go_string_slice(code, "ExecutableProvides", consts),
    }


def _py_string_consts(text: str) -> dict[str, str]:
    return dict(re.findall(r'(?m)^([A-Z][A-Z0-9_]*)\s*=\s*"([a-z_]+)"', text))


def _py_name_set(text: str, pattern: str, consts: dict[str, str]) -> set[str]:
    block = re.search(pattern, text, re.S)
    if not block:
        return set()
    return {
        consts.get(item, item)
        for item in re.findall(r"[A-Z][A-Z0-9_]*", block.group(1))
    }


def parse_py_descriptor(text: str) -> dict[str, set[str]]:
    code = _code_lines(text)
    consts = _py_string_consts(code)
    return {
        "sources": _py_name_set(code, r"(?m)^SOURCES[^=\n]*=\s*\((.*?)\)", consts),
        "provides": _py_name_set(
            code, r"KNOWN_PROVIDES[^=\n]*=\s*frozenset\(\s*\{(.*?)\}\s*\)", consts
        ),
        "executable": _py_name_set(
            code, r"EXECUTABLE_PROVIDES[^=\n]*=\s*frozenset\(\s*\{(.*?)\}\s*\)", consts
        ),
    }


def main() -> int:
    # **脚本已退役**（P7-5）：对照物 python-engine 已从仓库删除。
    #
    # 这个脚本存在的唯一目的是"Go 策略表与引擎策略表是否一致"。引擎退场后
    # 没有对照物，"不一致"无从谈起——继续报 FAIL 会变成永久红灯，
    # 掩盖真正的漂移（这比没有检查更糟）。
    #
    # 真正的一致性由 Go 侧用例覆盖：internal/agent 的 TestToolSetSizes /
    # TestToolLevelsNoOverlap 等。保留脚本是为了让"曾经比对过什么"有迹可循。
    if not PY_FILE.exists():
        print(
            "SKIP: python-engine 已移除，策略表对照脚本退役。"
            "（Go 侧一致性由 internal/agent 的用例保证）"
        )
        return 0
    if not GO_FILE.exists():
        print(f"FAIL: 找不到 Go 策略表（{GO_FILE}）", file=sys.stderr)
        return 1

    go_table, go_command = parse_go_table(GO_FILE.read_text(encoding="utf-8"))
    py_table, py_command = parse_py_table(PY_FILE.read_text(encoding="utf-8"))

    problems: list[str] = []
    for level in LEVELS:
        go, py = go_table[level], py_table[level]
        if go != py:
            only_go = sorted(go - py)
            only_py = sorted(py - go)
            problems.append(
                f"{level}: 只在 Go {only_go or '—'}；只在 Python {only_py or '—'}"
            )
    if go_command != py_command:
        problems.append(
            f"COMMAND: 只在 Go {sorted(go_command - py_command) or '—'}；"
            f"只在 Python {sorted(py_command - go_command) or '—'}"
        )

    # **MODES 比对已移除**（P7-5）。
    #
    # 原因：两侧已经不是在比同一件事。
    #   Go  侧：`agent.ValidSessionModes` = ask / auto / yolo（代理循环的会话模式）
    #   引擎侧：`app/agent/modes.py`      = code / normal（引擎内部的模式枚举）
    # 脚本原来的 GO_MODES_FILE 指向 `internal/api/session_runtime.go` 里的
    # `validAgentModes`，那个符号早已不存在 → 解析为空 → 每次都报"解析为空"。
    # 留着只会产生恒假的红灯，掩盖真正的漂移。真正的对照改由
    # `internal/agent/policy.go` 的用例覆盖（TestToolSetSizes 等）。
    #
    # 删除 python-engine 之后这个脚本的其余部分也会随之退役。

    go_catalog = (
        parse_go_catalog(GO_CATALOG_FILE.read_text(encoding="utf-8"))
        if GO_CATALOG_FILE.exists()
        else set()
    )
    py_catalog = (
        parse_py_catalog(PY_CATALOG_FILE.read_text(encoding="utf-8"))
        if PY_CATALOG_FILE.exists()
        else set()
    )
    if not go_catalog or not py_catalog:
        problems.append(
            f"CATALOG: 解析为空（Go {len(go_catalog)} / Python {len(py_catalog)} 条）"
            " —— 表名或文件位置变了，请更新本脚本的解析规则"
        )
    elif go_catalog != py_catalog:
        problems.append(
            f"CATALOG: 只在 Go {sorted(go_catalog - py_catalog) or '—'}；"
            f"只在 Python {sorted(py_catalog - go_catalog) or '—'}"
        )


    for literal, go_rel, go_pat, py_rel, py_pat in SHARED_REDIS_KEY_PREFIXES:
        go_path, py_path = ROOT / go_rel, ROOT / py_rel
        go_text = _code_lines(go_path.read_text(encoding="utf-8")) if go_path.exists() else ""
        py_text = _code_lines(py_path.read_text(encoding="utf-8")) if py_path.exists() else ""
        if not re.search(go_pat, go_text):
            problems.append(f"KEY {literal!r}: Go 侧 {go_rel} 匹配不到 /{go_pat}/（改名了？）")
        if not re.search(py_pat, py_text):
            problems.append(f"KEY {literal!r}: Python 侧 {py_rel} 匹配不到 /{py_pat}/（改名了？）")

    for go_var, value, go_rel, py_var, py_rel in SHARED_CONSTANTS:
        go_path, py_path = ROOT / go_rel, ROOT / py_rel
        go_text = _code_lines(go_path.read_text(encoding="utf-8")) if go_path.exists() else ""
        py_text = _code_lines(py_path.read_text(encoding="utf-8")) if py_path.exists() else ""
        if not re.search(rf"\b{go_var}\s*=\s*{value}\b", go_text):
            problems.append(
                f"CONST {go_var}: {go_rel} 匹配不到 `{go_var} = {value}`（值被改了？）"
            )
        if not re.search(rf"\b{py_var}\s*=\s*{value}\b", py_text):
            problems.append(
                f"CONST {py_var}: {py_rel} 匹配不到 `{py_var} = {value}`（值被改了？）"
            )

    go_tm = (
        parse_go_tools_modes(GO_TOOLS_MODE_FILE.read_text(encoding="utf-8"))
        if GO_TOOLS_MODE_FILE.exists()
        else set()
    )
    py_tm = (
        parse_py_session_modes(PY_TOOLS_MODE_FILE.read_text(encoding="utf-8"))
        if PY_TOOLS_MODE_FILE.exists()
        else set()
    )
    if not go_tm or not py_tm:
        problems.append(
            f"TOOLS_MODE: 解析为空（Go {sorted(go_tm) or '—'} / Python {sorted(py_tm) or '—'}）"
            " —— 文件或写法变了，请更新本脚本的解析规则"
        )
    elif go_tm != py_tm:
        problems.append(
            f"TOOLS_MODE: 两侧不一致 —— Go {sorted(go_tm)} / Python {sorted(py_tm)}"
        )

    go_term = (
        parse_go_bool_map(GO_TERMINAL_FILE.read_text(encoding="utf-8"), "terminalRunStatuses")
        if GO_TERMINAL_FILE.exists()
        else set()
    )
    py_term = (
        parse_py_frozenset(PY_TERMINAL_FILE.read_text(encoding="utf-8"), "_TERMINAL_STATUSES")
        if PY_TERMINAL_FILE.exists()
        else set()
    )
    py_report = (
        parse_py_tuple(PY_REPORT_FILE.read_text(encoding="utf-8"), "REPORTABLE")
        if PY_REPORT_FILE.exists()
        else set()
    )
    if not go_term or not py_term:
        problems.append(
            f"TERMINAL: 解析为空（Go {sorted(go_term) or '—'} / Python {sorted(py_term) or '—'}）"
            " —— 表名或文件位置变了，请更新本脚本的解析规则"
        )
    elif go_term != py_term:
        problems.append(
            f"TERMINAL: 只在 Go {sorted(go_term - py_term) or '—'}；"
            f"只在 Python {sorted(py_term - go_term) or '—'}（少一个 ⇒ 取消已终态的 run 会假成功）"
            " —— 本族**权威在引擎**（状态是引擎写的，Go 只做幂等判定）"
        )
    if py_term and not py_report:
        problems.append(
            "TERMINAL REPORTABLE: 解析为空 —— `reporting.REPORTABLE` 的写法变了，请更新本脚本"
        )
    elif py_term and py_report != py_term:
        problems.append(
            f"TERMINAL REPORTABLE: 与 `_TERMINAL_STATUSES` 不一致 —— "
            f"只在 REPORTABLE {sorted(py_report - py_term) or '—'}；"
            f"只在终态白名单 {sorted(py_term - py_report) or '—'}"
            "（漏项 ⇒ 该状态的 run 永远不会回传给父会话）"
        )

    total = sum(len(v) for v in go_table.values())
    go_plan = (
        parse_go_plan_phases(GO_PLAN_PHASE_FILE.read_text(encoding="utf-8"))
        if GO_PLAN_PHASE_FILE.exists()
        else set()
    )
    py_plan = (
        parse_py_plan_phases(PY_PLAN_PHASE_FILE.read_text(encoding="utf-8"))
        if PY_PLAN_PHASE_FILE.exists()
        else set()
    )
    if not go_plan or not py_plan:
        problems.append(
            f"PLAN_PHASE: 解析为空（Go {sorted(go_plan) or '—'} / Python {sorted(py_plan) or '—'}）"
            " —— 表名或文件位置变了，请更新本脚本的解析规则"
        )
    elif go_plan != py_plan:
        problems.append(
            f"PLAN_PHASE: 两侧不一致 —— 只在 Go {sorted(go_plan - py_plan) or '-'}；"
            f"只在 Python {sorted(py_plan - go_plan) or '-'}"
            "（Go 多一个: 引擎收缩成 planning 把用户卡住；Python 少一个: 该阶段写入门失效）"
            " —— 本族**权威在 Go**（阶段由 host 写入并持久化）"
        )

    go_desc: dict[str, set[str]] = {"sources": set(), "provides": set(), "executable": set()}
    if GO_DESCRIPTOR_FILE.exists():
        go_desc = parse_go_descriptor(
            GO_DESCRIPTOR_FILE.read_text(encoding="utf-8")
            + "\n"
            + (
                GO_MARKET_CONST_FILE.read_text(encoding="utf-8")
                if GO_MARKET_CONST_FILE.exists()
                else ""
            )
        )
    py_desc: dict[str, set[str]] = {"sources": set(), "provides": set(), "executable": set()}
    if PY_DESCRIPTOR_FILE.exists():
        py_desc = parse_py_descriptor(PY_DESCRIPTOR_FILE.read_text(encoding="utf-8"))

    if not all(go_desc.values()) or not all(py_desc.values()):
        problems.append(
            f"EXTENSION_DESCRIPTOR: 解析为空（Go {go_desc} / Python {py_desc}）"
            " —— 表名或文件位置变了，请更新本脚本的解析规则"
        )
    else:
        for key, label in (
            ("sources", "来源"),
            ("provides", "已知能力"),
            ("executable", "可执行能力"),
        ):
            if go_desc[key] != py_desc[key]:
                problems.append(
                    f"EXTENSION_DESCRIPTOR[{key}]: {label}两侧不一致 —— "
                    f"只在 Go {sorted(go_desc[key] - py_desc[key]) or '-'}；"
                    f"只在 Python {sorted(py_desc[key] - go_desc[key]) or '-'}"
                )
        if not go_desc["executable"] <= go_desc["provides"]:
            problems.append(
                "EXTENSION_DESCRIPTOR: Go 的 ExecutableProvides 不在 KnownProvides 内："
                f"{sorted(go_desc['executable'] - go_desc['provides'])}"
            )
        if not py_desc["executable"] <= py_desc["provides"]:
            problems.append(
                "EXTENSION_DESCRIPTOR: Python 的 EXECUTABLE_PROVIDES 不在 KNOWN_PROVIDES 内："
                f"{sorted(py_desc['executable'] - py_desc['provides'])}"
            )

    if problems:
        print("FAIL: Go 与 Python 的判定/目录/键约定已漂移（两侧必须同构）：")
        for problem in problems:
            print("  - " + problem)
        print("\n同步规则见两个文件开头的注释；权威侧是 Go。")
        return 1

    print(
        f"OK: 两侧同构 —— read/write/delete/external 共 {total} 条，"
        f"共享键前缀 {len(SHARED_REDIS_KEY_PREFIXES)} 个，共享常量 {len(SHARED_CONSTANTS)} 个，"
        f"工具执行模式 {len(go_tm)} 个（{'/'.join(sorted(go_tm))}，Go/Python 一致），"
        f"子 Agent 终态 {len(go_term)} 个（{'/'.join(sorted(go_term))}），"
        f"计划阶段 {len(go_plan)} 个（{'/'.join(sorted(go_plan))}，Go/Python 一致）。"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
