from __future__ import annotations

import asyncio
import logging
import os
import time
from typing import Any

from app.isolation_policy import (
    NETWORK_ENV_KEY,
    GitNetworkPolicy,
    policy_from_context,
)
from app.tools.registry import registry

logger = logging.getLogger(__name__)

_GIT_SAFE_CONFIG: tuple[tuple[str, str], ...] = (
    ("core.hooksPath", os.devnull),
    ("core.fsmonitor", "false"),
    ("core.pager", "cat"),
    ("core.alternateRefsCommand", ""),
    ("credential.helper", ""),
    ("diff.external", ""),
    ("commit.gpgSign", "false"),
    ("tag.gpgSign", "false"),
    ("log.showSignature", "false"),
    ("gpg.program", ""),
    ("core.sshCommand", ""),
    ("core.gitProxy", ""),
    ("core.askPass", ""),
    ("protocol.allow", "never"),
)

GIT_NETWORK_PROTOCOLS: tuple[str, ...] = ("file", "git", "http", "https", "ssh")


def git_safe_config(
    git_network: GitNetworkPolicy | None = None,
) -> tuple[tuple[str, str], ...]:
    policy_allow = git_network is GitNetworkPolicy.ALLOW
    if not policy_allow:
        return _GIT_SAFE_CONFIG
    base = tuple(item for item in _GIT_SAFE_CONFIG if item[0] != "protocol.allow")
    overrides: tuple[tuple[str, str], ...] = (
        ("protocol.allow", "never"),
        *((f"protocol.{name}.allow", "always") for name in GIT_NETWORK_PROTOCOLS),
    )
    return base + overrides
_GIT_ENV_KEYS = frozenset(
    {
        "PATH",
        "SYSTEMROOT",
        "WINDIR",
        "COMSPEC",
        "TEMP",
        "TMP",
        NETWORK_ENV_KEY,
    }
)

_GIT_FORBIDDEN_OPTIONS: tuple[str, ...] = (
    "-c",
    "--config",
    "--config-env",
    "--exec-path",
    "--git-dir",
    "--work-tree",
    "--namespace",
    "--upload-pack",
    "--receive-pack",
    "--super-prefix",
)


def git_allow_protocol_env(value: GitNetworkPolicy) -> str:
    if value is GitNetworkPolicy.ALLOW:
        return ":".join(GIT_NETWORK_PROTOCOLS)
    return ""


def _git_environment() -> dict[str, str]:
    from app.tools.sandbox import sandboxed_env

    policy = policy_from_context()
    env = {key: value for key, value in sandboxed_env().items() if key in _GIT_ENV_KEYS}
    env.update(
        {
            "GIT_CONFIG_NOSYSTEM": "1",
            "GIT_CONFIG_GLOBAL": os.devnull,
            "GIT_TERMINAL_PROMPT": "0",
            "GIT_PAGER": "cat",
            "PAGER": "cat",
            "GIT_OPTIONAL_LOCKS": "0",
            "GIT_ALLOW_PROTOCOL": git_allow_protocol_env(policy.git_network),
            "GIT_PROTOCOL_FROM_USER": "0",
            "LC_ALL": "C",
            "LANG": "C",
        }
    )
    return env


def _config_overrides(config_stdout: str) -> tuple[tuple[str, str], ...]:
    filter_drivers: dict[str, None] = {}
    diff_drivers: dict[str, None] = {}
    for entry in config_stdout.split("\0"):
        if not entry:
            continue
        key, separator, _value = entry.partition("\n")
        if not separator or not key:
            raise ValueError("malformed git configuration listing")
        lowered = key.lower()
        attribute = lowered.rsplit(".", 1)[-1]
        if lowered.startswith("filter.") and attribute in {"clean", "smudge", "process"}:
            driver = key[len("filter.") : -(len(attribute) + 1)]
            if not driver:
                raise ValueError("malformed git filter configuration")
            filter_drivers[driver] = None
        elif lowered.startswith("diff.") and attribute in {"textconv", "command"}:
            driver = key[len("diff.") : -(len(attribute) + 1)]
            if not driver:
                raise ValueError("malformed git diff configuration")
            diff_drivers[driver] = None

    overrides: list[tuple[str, str]] = []
    for driver in sorted(filter_drivers):
        overrides.extend((f"filter.{driver}.{attribute}", "") for attribute in ("clean", "smudge", "process"))
        overrides.append((f"filter.{driver}.required", "false"))
    for driver in sorted(diff_drivers):
        overrides.extend((f"diff.{driver}.{attribute}", "") for attribute in ("textconv", "command"))
    return tuple(overrides)


async def _run_git(
    *args: str,
    timeout: int = 30,
    config_overrides: tuple[tuple[str, str], ...] = (),
) -> dict[str, Any]:
    from app.tools.exec_audit import (
        OUTCOME_ERROR,
        OUTCOME_OK,
        OUTCOME_TIMEOUT,
        record_execution,
    )
    from app.tools.sandbox import isolation_exec_argv, workspace_dir

    started = time.monotonic()
    cmd = ["git", "--no-pager"]
    for key, value in (*git_safe_config(policy_from_context().git_network), *config_overrides):
        cmd.extend(("-c", f"{key}={value}"))
    cmd.extend(args)
    try:
        exec_argv = isolation_exec_argv(cmd)
    except Exception as exc:  # noqa: BLE001 — fail-closed，不退回无隔离执行
        record_execution(
            tool="git",
            command=" ".join(cmd),
            outcome=OUTCOME_ERROR,
            reason=f"isolation unavailable: {exc}",
            duration_ms=int((time.monotonic() - started) * 1000),
        )
        return {"error": f"isolation unavailable: {exc}"}
    try:
        proc = await asyncio.create_subprocess_exec(
            *exec_argv,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
            cwd=str(workspace_dir()),
            env=_git_environment(),
        )
    except Exception as exc:  # noqa: BLE001 — 启动失败按探测失败处理，不继续执行
        record_execution(
            tool="git",
            command=" ".join(cmd),
            outcome=OUTCOME_ERROR,
            reason=f"git process unavailable: {exc}",
            duration_ms=int((time.monotonic() - started) * 1000),
        )
        return {"error": f"git process unavailable: {exc}"}
    from app.isolation import COMMAND_LIMITS, attach_job

    _job = attach_job(proc, COMMAND_LIMITS, label="git")
    try:
        stdout, stderr = await asyncio.wait_for(proc.communicate(), timeout=timeout)
    except TimeoutError:
        proc.kill()
        record_execution(
            tool="git",
            command=" ".join(cmd),
            outcome=OUTCOME_TIMEOUT,
            reason=f"timeout after {timeout}s",
            duration_ms=int((time.monotonic() - started) * 1000),
        )
        return {"error": "timeout", "timeout": timeout}
    exit_code = proc.returncode
    record_execution(
        tool="git",
        command=" ".join(cmd),
        outcome=OUTCOME_OK if exit_code == 0 else OUTCOME_ERROR,
        exit_code=exit_code,
        duration_ms=int((time.monotonic() - started) * 1000),
    )
    return {
        "exit_code": proc.returncode,
        "stdout": stdout.decode("utf-8", errors="replace"),
        "stderr": stderr.decode("utf-8", errors="replace"),
    }


async def _probe_git_config() -> tuple[tuple[tuple[str, str], ...], dict[str, Any] | None]:
    result = await _run_git("config", "--includes", "--null", "--list")
    if "error" in result or result.get("exit_code") != 0:
        detail = result.get("stderr", "").strip() or result.get("error", "unknown git error")
        error: dict[str, Any] = {"error": f"git repository configuration probe failed: {detail}"}
        if "exit_code" in result:
            error["exit_code"] = result["exit_code"]
        return (), error
    config_stdout = result.get("stdout")
    if not isinstance(config_stdout, str):
        return (), {"error": "git repository configuration probe failed: invalid git output"}
    try:
        return _config_overrides(config_stdout), None
    except ValueError as exc:
        return (), {"error": f"git repository configuration probe failed: {exc}"}


def _forbidden_git_option(argv: list[str]) -> str | None:
    for arg in argv:
        for option in _GIT_FORBIDDEN_OPTIONS:
            if arg == option or arg.startswith(option + "="):
                return arg
            if option == "-c" and len(option) < len(arg) and arg.startswith(option):
                return arg
    return None


async def harden_shell_git(
    argv: list[str],
) -> tuple[list[str] | None, dict[str, Any] | None]:
    guard = await _ensure_sandbox_repo()
    if guard:
        return None, guard
    from app.shadow.git_guard import shadow_git_denial

    shadow_denial = shadow_git_denial(list(argv))
    if shadow_denial:
        return None, {"error": shadow_denial}
    forbidden = _forbidden_git_option(argv)
    if forbidden:
        return None, {
            "error": (
                f"git option blocked: {forbidden!r} can re-enable repository-controlled "
                "execution (config / external helper)"
            )
        }
    overrides, probe_error = await _probe_git_config()
    if probe_error:
        return None, probe_error
    cmd = ["git", "--no-pager"]
    for key, value in (*git_safe_config(policy_from_context().git_network), *overrides):
        cmd.extend(("-c", f"{key}={value}"))
    cmd.extend(argv)
    return cmd, None


def git_exec_env(base: dict[str, str] | None = None) -> dict[str, str]:
    from app.tools.sandbox import sandboxed_env

    policy = policy_from_context()
    safe_config = git_safe_config(policy.git_network)
    env = dict(sandboxed_env() if base is None else base)
    env.update(
        {
            "GIT_CONFIG_NOSYSTEM": "1",
            "GIT_CONFIG_GLOBAL": os.devnull,
            "GIT_TERMINAL_PROMPT": "0",
            "GIT_PAGER": "cat",
            "PAGER": "cat",
            "GIT_OPTIONAL_LOCKS": "0",
            "GIT_ALLOW_PROTOCOL": git_allow_protocol_env(policy.git_network),
            "GIT_PROTOCOL_FROM_USER": "0",
        }
    )
    for index, (key, value) in enumerate(safe_config):
        env[f"GIT_CONFIG_KEY_{index}"] = key
        env[f"GIT_CONFIG_VALUE_{index}"] = value
    env["GIT_CONFIG_COUNT"] = str(len(safe_config))
    return env


async def git_shell_env(base: dict[str, str] | None = None) -> dict[str, str]:
    env = git_exec_env(base)
    try:
        overrides, probe_error = await _probe_git_config()
    except Exception as exc:  # noqa: BLE001 — 探测异常同样只降级到静态层
        logger.warning("git shell env: config probe failed: %s", exc)
        return env
    if probe_error:
        logger.warning("git shell env: %s", probe_error.get("error"))
        return env
    count = int(env["GIT_CONFIG_COUNT"])
    for key, value in overrides:
        env[f"GIT_CONFIG_KEY_{count}"] = key
        env[f"GIT_CONFIG_VALUE_{count}"] = value
        count += 1
    env["GIT_CONFIG_COUNT"] = str(count)
    return env


async def _ensure_sandbox_repo() -> dict[str, Any] | None:
    from app.tools.sandbox import project_root, workspace_dir

    ws = os.path.normpath(str(workspace_dir()))
    check = await _run_git("rev-parse", "--show-toplevel")
    if "error" in check:
        return {"error": f"git repository probe failed: {check['error']}"}
    if check.get("exit_code") != 0:
        stderr = check.get("stderr", "").strip()
        if check.get("exit_code") == 128 and "not a git repository" in stderr.lower():
            return None
        return {"error": f"git repository probe failed: {stderr or 'unknown git error'}"}
    top = os.path.normpath(check.get("stdout", "").strip())
    if not top or not os.path.isabs(top):
        return {"error": "git repository probe failed: invalid repository root"}
    if top != ws:
        if project_root() is not None or not top.startswith(ws + os.sep):
            return {"error": f"git repository root does not match workspace: {top} != {ws}"}
    return None


async def _run_git_guarded(*args: str, timeout: int = 30) -> dict[str, Any]:
    guard = await _ensure_sandbox_repo()
    if guard:
        return guard
    from app.shadow.git_guard import shadow_git_denial

    shadow_denial = shadow_git_denial(list(args))
    if shadow_denial:
        return {"error": shadow_denial}
    overrides, probe_error = await _probe_git_config()
    if probe_error:
        return probe_error
    return await _run_git(*args, timeout=timeout, config_overrides=overrides)


async def git_status() -> dict[str, Any]:
    result = await _run_git_guarded("status", "--porcelain")
    if "error" in result:
        return result
    lines = [ln.rstrip("\r") for ln in result["stdout"].splitlines() if ln.strip()]
    files: list[dict[str, str]] = []
    for line in lines:
        if len(line) < 4:
            continue
        status = line[:2].strip()
        path = line[3:]
        files.append({"status": status, "path": path})
    return {
        "exit_code": result["exit_code"],
        "count": len(files),
        "files": files,
        "raw": result["stdout"].strip(),
    }


async def git_diff(staged: bool = False) -> dict[str, Any]:
    args = ["diff", "--no-ext-diff", "--no-textconv"]
    if staged:
        args.append("--cached")
    result = await _run_git_guarded(*args)
    if "error" in result:
        return result
    return {
        "exit_code": result["exit_code"],
        "diff": result["stdout"],
        "staged": staged,
    }


async def git_log(limit: int = 10) -> dict[str, Any]:
    result = await _run_git_guarded("log", "--oneline", f"-{limit}")
    if "error" in result:
        return result
    lines = [ln for ln in result["stdout"].strip().splitlines() if ln]
    commits: list[dict[str, str]] = []
    for line in lines:
        parts = line.split(" ", 1)
        commits.append({"hash": parts[0], "message": parts[1] if len(parts) > 1 else ""})
    return {"exit_code": result["exit_code"], "count": len(commits), "commits": commits}


async def git_commit(message: str) -> dict[str, Any]:
    from app.shadow.git_guard import shadow_active

    if shadow_active():
        from app.shadow.worktree import _SECRET_EXCLUDES

        stage = await _run_git_guarded("add", "-A", "--", ".", *_SECRET_EXCLUDES)
    else:
        stage = await _run_git_guarded("add", "-A")
    if "error" in stage:
        return stage
    if stage["exit_code"] != 0:
        return {"error": stage["stderr"].strip(), "exit_code": stage["exit_code"]}

    result = await _run_git_guarded("commit", "-m", message)
    if "error" in result:
        return result
    return {
        "exit_code": result["exit_code"],
        "message": message,
        "output": (result["stdout"] + result["stderr"]).strip(),
    }


async def git_branch() -> dict[str, Any]:
    result = await _run_git_guarded("branch")
    if "error" in result:
        return result
    lines = [ln for ln in result["stdout"].strip().splitlines() if ln]
    current = ""
    branches: list[str] = []
    for line in lines:
        name = line.strip()
        if name.startswith("* "):
            name = name[2:]
            current = name
        branches.append(name)
    return {"exit_code": result["exit_code"], "current": current, "branches": branches}


registry.register(
    name="git_status",
    description="Show working-tree status inside the sandbox workspace (modified/added/deleted files).",
    parameters={"type": "object", "properties": {}, "required": []},
    handler=git_status,
    concurrency_safe=True,
)

registry.register(
    name="git_diff",
    description="Show the diff of uncommitted changes in the sandbox workspace.",
    parameters={
        "type": "object",
        "properties": {
            "staged": {
                "type": "boolean",
                "description": "Show staged (--cached) changes instead of the working tree",
                "default": False,
            },
        },
        "required": [],
    },
    handler=git_diff,
    concurrency_safe=True,
)

registry.register(
    name="git_log",
    description="List recent commits in the sandbox workspace.",
    parameters={
        "type": "object",
        "properties": {
            "limit": {
                "type": "integer",
                "description": "Max commits to return (default 10)",
                "default": 10,
            },
        },
        "required": [],
    },
    handler=git_log,
    concurrency_safe=True,
)

registry.register(
    name="git_commit",
    description=(
        "Stage all changes in the sandbox workspace and commit them. "
        "Only the sandbox repository is touched — a workspace nested inside a host repo "
        "is refused rather than committing to the host."
    ),
    parameters={
        "type": "object",
        "properties": {
            "message": {"type": "string", "description": "Commit message"},
        },
        "required": ["message"],
    },
    handler=git_commit,
)

registry.register(
    name="git_branch",
    description="List branches and show the current branch in the sandbox workspace.",
    parameters={"type": "object", "properties": {}, "required": []},
    handler=git_branch,
)
