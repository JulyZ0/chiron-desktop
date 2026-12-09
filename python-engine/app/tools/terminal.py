from __future__ import annotations

import asyncio
import logging
import os
import sys
import tempfile
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from app.shellsafe import (
    SOURCE_MODULE,
    SOURCE_STDIN,
    InlineCodeVerdict,
    argv_carries_inline_code,
)
from app.tools.context import get_session_id
from app.tools.git_tools import git_shell_env
from app.tools.registry import registry
from app.tools.sandbox import (
    _rlimit_kwargs,
    check_command_text,
    parse_shell_program,
    sandboxed_env,
    workspace_dir,
)

logger = logging.getLogger(__name__)

DEFAULT_TIMEOUT_SECONDS = 120


def _shell_command() -> str:
    if sys.platform == "win32":
        return os.environ.get("COMSPEC", "cmd.exe")
    return os.environ.get("SHELL", "/bin/bash")



_UNINSPECTABLE_SOURCES: frozenset[str] = frozenset({SOURCE_STDIN, SOURCE_MODULE})


def _default_shell_dialect() -> str:
    return "cmd" if sys.platform == "win32" else "posix"


@dataclass(frozen=True)
class InlineCodeFinding:

    argv: tuple[str, ...]
    verdict: InlineCodeVerdict

    @property
    def kind(self) -> str:
        return self.verdict.program_source

    def rendered(self) -> str:
        return " ".join(self.argv)


@dataclass(frozen=True)
class InlineCodeAnalysis:

    command: str
    dialect: str
    findings: tuple[InlineCodeFinding, ...] = ()
    uninspectable: tuple[InlineCodeFinding, ...] = ()
    error: str | None = None

    @property
    def carries(self) -> bool:
        return bool(self.findings) or self.error is not None

    @property
    def uncertain(self) -> bool:
        return self.error is not None or any(
            finding.verdict.carries is None for finding in self.findings
        )

    @property
    def interpreters(self) -> tuple[str, ...]:
        seen: dict[str, None] = {}
        for finding in self.findings:
            name = finding.verdict.interpreter
            if name:
                seen.setdefault(name, None)
        return tuple(seen)

    def codes(self) -> tuple[str, ...]:
        from app.shellsafe import flatten_verdicts

        bodies: list[str] = []
        for verdict in flatten_verdicts(f.verdict for f in self.findings):
            if verdict.code:
                bodies.append(verdict.code)
        return tuple(bodies)

    def reason(self) -> str | None:
        if self.error is not None:
            return f"无法静态判定内联代码：{self.error}"
        if not self.findings:
            return None
        parts: list[str] = []
        for finding in self.findings:
            verdict = finding.verdict
            if verdict.carries is None:
                parts.append(verdict.evidence)
            else:
                parts.append(f"{verdict.interpreter} {verdict.flag or '操作数'}")
        return (
            "命令携带内联代码（"
            + "；".join(parts)
            + "），这类代码会绕过 run_code/execute_python 的静态守卫，不能在此执行"
        )


def analyse_inline_code(command: str, dialect: str | None = None) -> InlineCodeAnalysis:
    resolved = dialect or _default_shell_dialect()
    if not command or not command.strip():
        return InlineCodeAnalysis(command=command, dialect=resolved)

    try:
        program = parse_shell_program(command, dialect=resolved)
    except ValueError as exc:
        return InlineCodeAnalysis(
            command=command,
            dialect=resolved,
            error=f"invalid command syntax: {exc}",
        )

    findings: list[InlineCodeFinding] = []
    uninspectable: list[InlineCodeFinding] = []
    for parsed in program.commands:
        if not parsed.argv:
            continue
        verdict = argv_carries_inline_code(list(parsed.argv))
        finding = InlineCodeFinding(argv=parsed.argv, verdict=verdict)
        if verdict.treated_as_inline:
            findings.append(finding)
        elif verdict.program_source in _UNINSPECTABLE_SOURCES:
            uninspectable.append(finding)
    return InlineCodeAnalysis(
        command=command,
        dialect=resolved,
        findings=tuple(findings),
        uninspectable=tuple(uninspectable),
    )


def command_carries_inline_code(command: str, dialect: str | None = None) -> bool:
    return analyse_inline_code(command, dialect=dialect).carries


def inline_code_bodies_in_command(
    command: str, dialect: str | None = None
) -> tuple[str, ...]:
    return analyse_inline_code(command, dialect=dialect).codes()


class PersistentTerminal:

    def __init__(self) -> None:
        self._procs: dict[str, Any] = {}
        self._jobs: dict[str, Any] = {}
        self._sessions: dict[str, Any] = {}
        self._levels: dict[str, Any] = {}

    def _needs_workspace_scratch(self, key: str) -> bool:
        level = self._levels.get(key)
        if level is None:
            return key in self._sessions
        try:
            from app.isolation import Level

            return bool(level.rank >= Level.LOW_IL.rank)
        except Exception:  # noqa: BLE001 — 判不出来时退回旧判据，不阻断命令执行
            return key in self._sessions

    def _prune_procs(self) -> None:
        dead = [
            k
            for k, p in self._procs.items()
            if p is not None and p.returncode is not None
        ]
        for k in dead:
            self._procs.pop(k, None)
            self._levels.pop(k, None)
            session = self._sessions.pop(k, None)
            if session is not None:
                session.close()
            job = self._jobs.pop(k, None)
            if job is not None:
                job.close()

    async def _get_proc(self, key: str) -> Any:
        proc = self._procs.get(key)
        if proc is not None and proc.returncode is None:
            return proc
        self._prune_procs()
        decision = None
        try:
            from app.isolation import resolve_level

            decision = resolve_level()
        except Exception as exc:  # noqa: BLE001 — 隔离模块异常时按既有路径走
            logger.warning("persistent_shell: resolve_level failed: %s", exc)
        ws = str(workspace_dir())
        shell_exe = _shell_command()
        shell_argv = [shell_exe]
        if decision is not None:
            try:
                from app.isolation import child_launch_argv

                shell_argv = child_launch_argv(decision, shell_argv)
            except Exception as exc:  # noqa: BLE001
                raise RuntimeError(
                    f"persistent_shell 无法按 {decision.effective.value} 档启动：{exc}"
                ) from exc
        proc = await asyncio.create_subprocess_exec(
            *shell_argv,
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.DEVNULL,
            stderr=asyncio.subprocess.DEVNULL,
            cwd=ws,
            env=await git_shell_env(sandboxed_env()),
            **_rlimit_kwargs(),
        )
        job = None
        try:
            from app.isolation import SHELL_LIMITS, resolve_level, wrap_async_process

            job = wrap_async_process(proc, resolve_level(), SHELL_LIMITS)
        except Exception as exc:  # noqa: BLE001 — 附加失败不应让 shell 起不来
            logger.warning("persistent_shell: job object attach failed: %s", exc)
        assert proc.stdin is not None
        try:
            if sys.platform == "win32":
                proc.stdin.write(f'cd /d "{ws}"\n'.encode())
            else:
                proc.stdin.write(f'cd "{ws}"\n'.encode())
            await proc.stdin.drain()
        except Exception:
            pass
        stale = self._jobs.pop(key, None)
        if stale is not None:
            stale.close()
        self._procs[key] = proc
        self._levels[key] = decision.effective if decision is not None else None
        if job is not None:
            self._jobs[key] = job
        return proc

    async def execute(
        self, key: str, command: str, timeout: int = DEFAULT_TIMEOUT_SECONDS
    ) -> dict[str, Any]:
        proc = await self._get_proc(key)

        reason = check_command_text(command)
        if reason:
            return {
                "output": f"[blocked: {reason}] command not allowed in sandbox",
                "exit_code": -1,
                "persistent": True,
            }

        base = str(workspace_dir()) if self._needs_workspace_scratch(key) else None
        workdir = Path(tempfile.mkdtemp(prefix="chiron_sh_", dir=base))
        out_file = workdir / "out.txt"
        code_file = workdir / "code.txt"
        done_file = workdir / "done.txt"

        if sys.platform == "win32":
            lines = (
                f'{command} > "{out_file}" 2>&1',
                f'echo %errorlevel% > "{code_file}"',
                f'type nul > "{done_file}"',
            )
        else:
            lines = (
                f'{command} > "{out_file}" 2>&1',
                f'echo $? > "{code_file}"',
                f'touch "{done_file}"',
            )

        assert proc.stdin is not None
        try:
            proc.stdin.write("\n".join(lines).encode("utf-8") + b"\n")
            await proc.stdin.drain()
        except (BrokenPipeError, ConnectionResetError, ValueError):
            await self._discard(key)
            return {
                "output": "[shell exited — reset]",
                "exit_code": -1,
                "persistent": False,
                "reset": True,
            }

        elapsed = 0.0
        while elapsed < timeout:
            if done_file.exists():
                break
            if proc.returncode is not None:
                await self._discard(key)
                return {
                    "output": f"[shell exited: code {proc.returncode} — reset]",
                    "exit_code": proc.returncode or 0,
                    "persistent": False,
                    "reset": True,
                }
            await asyncio.sleep(0.05)
            elapsed += 0.05
        else:
            await self._discard(key)
            partial = (
                out_file.read_text(encoding="utf-8", errors="replace")
                if out_file.exists()
                else ""
            )
            return {
                "output": (partial + "\n" if partial else "")
                + f"[timed out after {timeout}s — shell reset]",
                "exit_code": -1,
                "persistent": False,
                "reset": True,
            }

        output = (
            out_file.read_text(encoding="utf-8", errors="replace")
            if out_file.exists()
            else ""
        )
        exit_code = 0
        try:
            exit_code = int(code_file.read_text(encoding="utf-8").strip() or 0)
        except (OSError, ValueError):
            pass

        try:
            import shutil
            shutil.rmtree(workdir, ignore_errors=True)
        except Exception:
            pass

        return {"output": output, "exit_code": exit_code, "persistent": True}

    async def _discard(self, key: str) -> None:
        proc = self._procs.pop(key, None)
        job = self._jobs.pop(key, None)
        session = self._sessions.pop(key, None)
        self._levels.pop(key, None)
        if proc is not None and proc.returncode is None:
            try:
                proc.kill()
                await proc.wait()
            except Exception:  # noqa: BLE001
                pass
        if job is not None:
            job.close()
        if session is not None:
            session.close()

    async def close_all(self) -> None:
        for key in list(self._procs.keys()):
            await self._discard(key)


_terminal = PersistentTerminal()


async def persistent_shell(
    command: str, timeout: int = DEFAULT_TIMEOUT_SECONDS
) -> dict[str, Any]:
    if not command.strip():
        return {"error": "command is required"}
    key = get_session_id() or "default"

    import time

    from app.tools.exec_audit import (
        OUTCOME_BLOCKED,
        OUTCOME_ERROR,
        OUTCOME_OK,
        OUTCOME_TIMEOUT,
        record_execution,
    )

    started = time.monotonic()
    result = await _terminal.execute(key, command, timeout=timeout)
    output = str(result.get("output", ""))
    if output.startswith("[blocked"):
        outcome = OUTCOME_BLOCKED
    elif "timed out" in output:
        outcome = OUTCOME_TIMEOUT
    elif result.get("error"):
        outcome = OUTCOME_ERROR
    elif result.get("exit_code") == 0:
        outcome = OUTCOME_OK
    else:
        outcome = OUTCOME_ERROR

    raw_exit = result.get("exit_code")
    record_execution(
        tool="persistent_shell",
        command=command,
        outcome=outcome,
        exit_code=raw_exit if isinstance(raw_exit, int) else None,
        reason=output[:200] if outcome == OUTCOME_BLOCKED else None,
        duration_ms=int((time.monotonic() - started) * 1000),
    )
    return result


registry.register(
    name="persistent_shell",
    description=(
        "Run a command in a persistent shell shared across calls in this session. "
        "State (cwd, exports, activated venv, functions, background jobs) persists "
        "between calls — use `cd` once and it stays. Prefer this over shell_exec "
        "for multi-step work. "
        "The command's stdout/stderr are captured and returned as `output`; "
        "do NOT use `>`/`2>` redirection to files inside the command (it is "
        "captured by the tool) — save files with the write_file tool instead. "
        "A timeout or shell crash resets the shell and the next call starts fresh."
    ),
    parameters={
        "type": "object",
        "properties": {
            "command": {"type": "string", "description": "Shell command to run"},
            "timeout": {
                "type": "integer",
                "default": DEFAULT_TIMEOUT_SECONDS,
                "description": "Seconds before the shell is reset",
            },
        },
        "required": ["command"],
    },
    handler=persistent_shell,
)
