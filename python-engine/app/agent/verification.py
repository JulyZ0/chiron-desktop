from __future__ import annotations

import json
import os
import re
from dataclasses import dataclass, field
from typing import Any

_WRITE_TOOLS = frozenset({"write_file", "edit_file", "delete_file"})

VERIFY_CONFIG_PATH = os.path.join(".chiron", "verify.json")
_MAX_CONFIG_BYTES = 64 * 1024
_MAX_CONFIG_COMMANDS = 50

_PATTERNS: tuple[tuple[str, re.Pattern[str]], ...] = (
    (
        "test",
        re.compile(
            r"\b(pytest|py\.test|unittest|go\s+test|npm\s+(run\s+)?test|pnpm\s+(run\s+)?test"
            r"|yarn\s+(run\s+)?test|bun\s+test|vitest|jest|mocha|rspec|cargo\s+test"
            r"|mvn\s+test|gradle\s+test|make\s+(test|check))\b",
            re.IGNORECASE,
        ),
    ),
    (
        "typecheck",
        re.compile(
            r"\b(tsc|vue-tsc|mypy|pyright|go\s+vet|dart\s+analyze)\b",
            re.IGNORECASE,
        ),
    ),
    (
        "lint",
        re.compile(
            r"\b(eslint|ruff\s+check|golangci-lint|flake8|pylint|prettier\s+--check"
            r"|gofmt\s+-l)\b",
            re.IGNORECASE,
        ),
    ),
    (
        "build",
        re.compile(
            r"\b(go\s+build|npm\s+run\s+build|pnpm\s+(run\s+)?build|yarn\s+build"
            r"|cargo\s+build|make\s+build|mvn\s+(compile|package)|gradle\s+build)\b",
            re.IGNORECASE,
        ),
    ),
)


def classify_verification_command(command: str) -> str:
    text = str(command or "").strip()
    if not text:
        return ""
    for kind, pattern in _PATTERNS:
        if pattern.search(text):
            return kind
    return ""


def _command_of(arguments: Any) -> str:
    if isinstance(arguments, dict):
        return str(arguments.get("command") or "")
    if isinstance(arguments, str):
        try:
            parsed = json.loads(arguments)
        except (TypeError, ValueError):
            return ""
        if isinstance(parsed, dict):
            return str(parsed.get("command") or "")
    return ""


def _normalize_command(command: str) -> str:
    text = " ".join(str(command or "").split()).strip()
    previous = None
    while text and text != previous:
        previous = text
        match = re.match(r"^cd\s+[^&;]+\s*&&\s*", text, re.IGNORECASE)
        if match:
            text = text[match.end():].strip()
    return text


def command_matches_config(command: str, configured: tuple[str, ...]) -> str:
    text = _normalize_command(command)
    if not text:
        return ""
    for item in configured:
        want = _normalize_command(item)
        if not want:
            continue
        if text == want or text.startswith(want + " "):
            return item
    return ""


def load_verify_config(root: str) -> tuple[str, ...]:
    project_root = str(root or "").strip()
    if not project_root:
        return ()
    try:
        base = os.path.realpath(project_root)
        path = os.path.realpath(os.path.join(base, VERIFY_CONFIG_PATH))
        if path != base and not path.startswith(base + os.sep):
            return ()
        with open(path, encoding="utf-8") as handle:
            raw = handle.read(_MAX_CONFIG_BYTES + 1)
    except OSError:
        return ()
    if len(raw) > _MAX_CONFIG_BYTES:
        return ()
    try:
        data = json.loads(raw)
    except (TypeError, ValueError):
        return ()
    commands = data.get("commands") if isinstance(data, dict) else None
    if not isinstance(commands, list):
        return ()
    out: list[str] = []
    for item in commands:
        if not isinstance(item, str):
            continue
        command = " ".join(item.split()).strip()
        if command and command not in out:
            out.append(command)
        if len(out) >= _MAX_CONFIG_COMMANDS:
            break
    return tuple(out)


@dataclass(frozen=True)
class VerificationRecord:
    command: str
    kind: str
    exit_code: int
    passed: bool


@dataclass(frozen=True)
class VerificationSummary:

    status: str
    command: str = ""
    kind: str = ""
    exit_code: int | None = None
    wrote_files: bool = False
    source: str = "heuristic"

    def to_event(self) -> dict[str, Any]:
        return {
            "status": self.status,
            "command": self.command,
            "kind": self.kind,
            "exit_code": self.exit_code,
            "wrote_files": self.wrote_files,
            "source": self.source,
        }


@dataclass
class VerificationTracker:

    records: list[VerificationRecord] = field(default_factory=list)
    wrote_files: bool = False
    configured: tuple[str, ...] = ()

    def note_execution(
        self,
        name: str,
        arguments: Any,
        result: Any,
        *,
        executed: bool,
    ) -> None:
        if not executed:
            return
        tool_name = str(name or "")
        if tool_name in _WRITE_TOOLS:
            self.wrote_files = True
            return
        if tool_name != "shell_exec":
            return
        if not isinstance(result, dict):
            return
        raw_code = result.get("exit_code")
        if isinstance(raw_code, bool) or not isinstance(raw_code, int):
            return
        command = _command_of(arguments)
        if self.configured:
            matched = command_matches_config(command, self.configured)
            if not matched:
                return
            kind = classify_verification_command(command) or "custom"
        else:
            kind = classify_verification_command(command)
            if not kind:
                return
        self.records.append(
            VerificationRecord(
                command=command.strip(),
                kind=kind,
                exit_code=raw_code,
                passed=raw_code == 0,
            )
        )

    def summary(self) -> VerificationSummary:
        source = "config" if self.configured else "heuristic"
        if self.records:
            failed = next((r for r in self.records if not r.passed), None)
            last = self.records[-1]
            chosen = failed or last
            return VerificationSummary(
                status="failed" if failed else "passed",
                command=chosen.command,
                kind=chosen.kind,
                exit_code=chosen.exit_code,
                wrote_files=self.wrote_files,
                source=source,
            )
        if self.wrote_files:
            return VerificationSummary(status="unverified", wrote_files=True, source=source)
        return VerificationSummary(status="not-needed", source=source)

    def needs_revision(self) -> bool:
        summary = self.summary()
        if not summary.wrote_files:
            return False
        return summary.status in {"failed", "unverified"}


def revision_nudge(summary: VerificationSummary) -> str:
    if summary.status == "failed":
        return (
            f"本轮验证命令失败了（`{summary.command}`，exit {summary.exit_code}）。"
            "请先修复失败原因并重新运行验证；如果无法修复，请明确说明阻塞点、"
            "已尝试的办法与剩余风险，不要直接结束。"
        )
    return (
        "本轮修改了文件，但没有运行任何测试/类型检查/构建，因此改动**未经验证**。"
        "请运行项目对应的验证命令；如果仓库里没有可用的验证命令，"
        "请说明原因以及这次改动未被覆盖的风险。"
    )
