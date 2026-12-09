from __future__ import annotations

import logging
import os
import re
import shlex
import subprocess
import sys
import time
from dataclasses import dataclass
from pathlib import Path
from typing import Any

logger = logging.getLogger(__name__)

SANDBOX_ROOT_ENV = "SANDBOX_ROOT"

_PROXY_ENV_KEYS: tuple[str, ...] = (
    "HTTP_PROXY",
    "HTTPS_PROXY",
    "ALL_PROXY",
    "http_proxy",
    "https_proxy",
    "all_proxy",
    "NO_PROXY",
    "no_proxy",
)

_SHELL_META = re.compile(r"[|&;`$()<>#\n]")


def sandbox_root() -> Path:
    env = os.environ.get(SANDBOX_ROOT_ENV)
    if env:
        return Path(env).resolve()
    return Path(os.getcwd()).resolve().parent.parent / "chiron-sandbox"


def get_sandbox_dir() -> Path:
    from app.tools.context import get_tenant_id, get_user_id

    tenant = get_tenant_id() or "default"
    user = get_user_id() or "anonymous"
    d = sandbox_root() / tenant / user
    try:
        d.mkdir(parents=True, exist_ok=True)
    except OSError as e:
        logger.warning("sandbox dir create failed: %s", e)
    return d


def project_root() -> Path | None:
    from app.tools.context import get_tool_context

    raw = get_tool_context("project_root")
    if not raw:
        return None
    try:
        candidate = Path(str(raw))
        if not candidate.is_absolute() or not candidate.is_dir():
            return None
        return candidate.resolve()
    except OSError:
        return None


def workspace_dir() -> Path:
    return active_workspace_root()


def sandbox_workspace() -> Path:
    d = get_sandbox_dir() / "workspace"
    try:
        d.mkdir(parents=True, exist_ok=True)
    except OSError as e:
        logger.warning("workspace dir create failed: %s", e)
    return d


def active_workspace_root() -> Path:
    from app.tools.context import get_tool_context

    raw = get_tool_context("shadow_root")
    if raw:
        try:
            candidate = Path(str(raw))
            if candidate.is_absolute() and candidate.is_dir():
                return candidate
        except OSError:
            pass
    root = project_root()
    if root is not None:
        return root
    return sandbox_workspace()


def _sandbox_tmp_dir() -> Path:
    d = get_sandbox_dir() / "workspace" / ".tmp"
    try:
        d.mkdir(parents=True, exist_ok=True)
    except OSError as e:  # noqa: BLE001 — 建不出来时退回沙箱 scratch，不阻断执行
        logger.warning("sandbox tmp dir create failed: %s", e)
        return sandbox_workspace()
    return d


def safe_join(rel: str) -> Path:
    base = workspace_dir().resolve()
    raw = str(rel or "").replace("\\", "/")
    if re.match(r"^[A-Za-z]:[\\/]", raw) or raw.startswith(("\\\\", "//")):
        candidate = Path(raw)
        if not candidate.is_absolute():
            raise ValueError(f"path escapes sandbox: {rel}")
        target = candidate.resolve()
        raise_if_outside(base, target, rel)
        return target
    target = (base / raw).resolve()
    raise_if_outside(base, target, rel)
    return target


def raise_if_outside(base: Path, target: Path, shown: str) -> None:
    base_s = os.path.normcase(str(base))
    target_s = os.path.normcase(str(target))
    if base_s == target_s:
        return
    try:
        if os.path.commonpath([base_s, target_s]) == base_s:
            return
    except ValueError:
        pass
    raise ValueError(f"path escapes sandbox: {shown}")


def _egress_env_overrides() -> dict[str, str]:
    from app.isolation_policy import NETWORK_ENV_KEY, NetworkPolicy, policy_from_context

    from app.tools.context import get_tool_context

    raw = get_tool_context("isolation")
    if isinstance(raw, dict):
        try:
            return {NETWORK_ENV_KEY: policy_from_context().network.value}
        except Exception as exc:  # noqa: BLE001 — 见 docstring：判定崩溃即 fail-closed
            logger.warning("sandboxed_env: isolation policy unreadable, failing closed: %s", exc)
            return {NETWORK_ENV_KEY: NetworkPolicy.OFFLINE.value}
    inherited = os.environ.get(NETWORK_ENV_KEY, "").strip()
    return {NETWORK_ENV_KEY: inherited or NetworkPolicy.DEFAULT.value}


def sandboxed_env() -> dict[str, str]:
    allow = {
        "PATH",
        "SYSTEMROOT",
        "WINDIR",
        "COMSPEC",
        "TEMP",
        "TMP",
        "HOME",
        "USERPROFILE",
    }
    env = {k: v for k, v in os.environ.items() if k in allow}
    env.pop("PYTHONPATH", None)
    env.pop("PYTHONHOME", None)
    env.pop("PYTHONSTARTUP", None)
    for key in _PROXY_ENV_KEYS:
        env.pop(key, None)
    env.update(_egress_env_overrides())
    env["HOME"] = str(workspace_dir())
    env["USERPROFILE"] = str(workspace_dir())
    env["TEMP"] = str(_sandbox_tmp_dir())
    env["TMP"] = str(_sandbox_tmp_dir())
    env["CHIRON_TOOLS_SKIP_REGISTRY"] = "1"
    return env




def isolation_exec_argv(command: list[str]) -> list[str]:
    from app.isolation import child_launch_argv, resolve_level

    return child_launch_argv(resolve_level(), command)


_ESCAPE_PATTERNS = [
    r"[A-Za-z]:[\\/]",
    r"\\\\",
    r"(^|[^A-Za-z0-9_.])(\.\.)[\\/]",
    r"\bcd\b[^&|;]*[A-Za-z]:[\\/]",
    r"(?:^|[\s\"';])(?:/(?:[A-Za-z0-9_.-]{2,}|$)|~/?|\$\{?HOME\}?\b)",
    r"(?:^|[\s\"';])(?:curl|wget)\s+https?://(?:169\.254\.169\.254|127\.0\.0\.1|localhost)",
    r"\$\(",
    r"`",
    r"[\r\n]",
]

_ALLOWED_EXECUTABLES: set[str] = {
    "python",
    "python3",
    "git",
    "echo",
    "ls",
    "dir",
    "cat",
    "type",
    "head",
    "tail",
    "wc",
    "find",
    "grep",
    "sort",
    "uniq",
    "cut",
    "tr",
    "tee",
}

_DEV_EXECUTABLES: frozenset[str] = frozenset(
    {
        "npm",
        "npx",
        "pnpm",
        "yarn",
        "bun",
        "node",
        "tsc",
        "pip",
        "pip3",
        "pytest",
        "uv",
        "poetry",
        "tox",
        "nox",
        "cargo",
        "rustc",
        "go",
        "make",
        "cmake",
        "mvn",
        "gradle",
    }
)

_DEV_NETWORK_SUBCOMMANDS: dict[str, frozenset[str]] = {
    "npm": frozenset(
        {
            "install",
            "i",
            "add",
            "ci",
            "update",
            "upgrade",
            "up",
            "dedupe",
            "publish",
            "dlx",
            "exec",
            "create",
            "init",
            "link",
            "view",
            "search",
            "outdated",
            "audit",
        }
    ),
    "pnpm": frozenset(
        {
            "install",
            "i",
            "add",
            "update",
            "up",
            "upgrade",
            "dlx",
            "create",
            "publish",
            "import",
            "outdated",
            "audit",
            "fetch",
        }
    ),
    "yarn": frozenset(
        {"install", "add", "upgrade", "up", "dlx", "create", "publish", "import", "outdated", "audit"}
    ),
    "bun": frozenset({"install", "i", "add", "update", "create", "publish", "x"}),
    "npx": frozenset(),
    "pip": frozenset({"install", "download", "wheel"}),
    "pip3": frozenset({"install", "download", "wheel"}),
    "uv": frozenset({"add", "sync", "lock", "pip", "tool", "run"}),
    "poetry": frozenset({"add", "install", "update", "lock", "publish"}),
    "cargo": frozenset({"fetch", "install", "add", "update", "publish", "vendor", "search", "login"}),
    "go": frozenset({"get", "install"}),
    "mvn": frozenset({"dependency:resolve", "install", "deploy"}),
    "gradle": frozenset({"dependencies"}),
}

_OFFLINE_FRIENDLY_FLAGS: frozenset[str] = frozenset(
    {"--no-index", "--offline", "--frozen-lockfile", "--prefer-offline", "--fetch", "--no-remote"}
)

_PYTHON_DEV_MODULES: frozenset[str] = frozenset(
    {
        "pytest",
        "unittest",
        "tox",
        "nox",
        "pip",
        "pip3",
        "uv",
        "poetry",
        "build",
        "venv",
        "compileall",
    }
)

_DEV_MODULE_NETWORK_NAMES: dict[str, str] = {
    "pip": "pip",
    "pip3": "pip3",
    "uv": "uv",
    "poetry": "poetry",
}


def _dev_commands_enabled() -> bool:
    from app.tools.context import get_tool_context

    if str(get_tool_context("shadow_root") or "").strip():
        return True
    return project_root() is not None


def _exe_allowed(exe_name: str, *, builtins: bool = False) -> bool:
    if exe_name in _ALLOWED_EXECUTABLES:
        return True
    if builtins and exe_name in _SHELL_BUILTINS:
        return True
    return exe_name in _DEV_EXECUTABLES and _dev_commands_enabled()


def offline_dev_reason(exe_name: str, args: list[str]) -> str | None:
    if exe_name not in _DEV_EXECUTABLES:
        return None
    try:
        from app.isolation_policy import policy_from_context

        policy = policy_from_context()
    except Exception:  # noqa: BLE001 — 策略层异常不阻断本地构建/测试
        return None
    if not policy.offline:
        return None
    if exe_name in {"npx"}:
        return (
            "isolation_network_denied: `npx` downloads and executes packages from the "
            f"registry, which needs network; session network policy is {policy.network.value} "
            f"(source={policy.source_network})"
        )
    blocked = _DEV_NETWORK_SUBCOMMANDS.get(exe_name)
    if not blocked:
        return None
    if any(arg in _OFFLINE_FRIENDLY_FLAGS for arg in args):
        return None
    subcommand = next((arg for arg in args if arg and not arg.startswith("-")), "")
    if subcommand.lower() not in blocked:
        return None
    return (
        f"isolation_network_denied: `{exe_name} {subcommand}` needs the package registry, "
        f"which session network policy {policy.network.value} forbids "
        f"(source={policy.source_network}); 用本地缓存（如 --no-index / --offline）"
        "或把该会话的网络策略改成 default"
    )


def offline_module_reason(module: str, argv: tuple[str, ...]) -> str | None:
    top = (module or "").split(".")[0]
    exe = _DEV_MODULE_NETWORK_NAMES.get(top)
    if not exe:
        return None
    return offline_dev_reason(exe, _module_tail(list(argv), module))


def _module_tail(args: list[str], module: str) -> list[str]:
    for index, arg in enumerate(args):
        if arg == module or arg.endswith(f"-m{module}") or arg == f"-m{module}":
            return args[index + 1 :]
    return []


_SHELL_BUILTINS: frozenset[str] = frozenset(
    {
        "cd",
        "exit",
        "export",
        "unset",
        "set",
        "pwd",
        "alias",
        "unalias",
        "source",
        ".",
        "true",
        "false",
        "test",
        "read",
        "shift",
        "return",
        "wait",
    }
)

_TEXT_ALLOWED: frozenset[str] = frozenset(_ALLOWED_EXECUTABLES) | _SHELL_BUILTINS


def _normalize_exe(name: str) -> str:
    name = Path(name).name.lower()
    for suffix in (".exe", ".cmd", ".bat", ".com"):
        if name.endswith(suffix):
            name = name[: -len(suffix)]
            break
    return name


@dataclass(frozen=True)
class ShellCommand:
    argv: tuple[str, ...] = ()
    assignments: tuple[str, ...] = ()
    redirections: tuple[tuple[str, str], ...] = ()


@dataclass(frozen=True)
class ShellProgram:
    commands: tuple[ShellCommand, ...] = ()
    operators: tuple[str, ...] = ()
    grouped: bool = False
    asynchronous: bool = False


@dataclass(frozen=True)
class _ShellToken:
    kind: str
    raw: str


_POSIX_OPERATORS = ("&>>", "<<<", "&&", "||", ">>", "<<", ">&", "<&", "<>", ">|", "&>", ";", "&", "|", "<", ">", "(", ")")
_CMD_OPERATORS = ("&&", "||", ">>", ">&", "<&", ">", "<", "&", "|", ";", "(", ")")
_RESERVED_WORDS = frozenset(
    {"if", "then", "elif", "else", "fi", "for", "while", "until", "do", "done", "case", "esac", "function", "select", "time", "coproc", "!"}
)
_ASSIGNMENT_RE = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*=")
_DANGEROUS_ENV_NAMES = frozenset(
    {
        "PATH", "PATHEXT", "HOME", "USERPROFILE", "CDPATH", "COMSPEC", "SYSTEMROOT", "WINDIR",
        "ENV", "BASH_ENV", "PYTHONPATH", "PYTHONHOME", "PYTHONSTARTUP", "PYTHONINSPECT",
        "PYTHONWARNINGS", "PYTHONBREAKPOINT", "PYTHONUSERBASE",
    }
)


def _lex_shell(command: str, dialect: str) -> list[_ShellToken]:
    operators = _CMD_OPERATORS if dialect == "cmd" else _POSIX_OPERATORS
    tokens: list[_ShellToken] = []
    buf: list[str] = []
    quote = ""
    index = 0

    def flush() -> None:
        if buf:
            tokens.append(_ShellToken("word", "".join(buf)))
            buf.clear()

    while index < len(command):
        char = command[index]
        if dialect == "posix" and char == "\\":
            if index + 1 >= len(command):
                raise ValueError("trailing escape")
            buf.extend((char, command[index + 1]))
            index += 2
            continue
        if dialect == "posix" and char in ("'", '"'):
            buf.append(char)
            if not quote:
                quote = char
            elif quote == char:
                quote = ""
            index += 1
            continue
        if dialect == "cmd" and char == '"':
            buf.append(char)
            quote = "" if quote else '"'
            index += 1
            continue
        if not quote and char.isspace():
            flush()
            if dialect == "posix" and char in "\r\n":
                tokens.append(_ShellToken("op", ";"))
            index += 1
            continue
        if not quote and char == "#" and not buf:
            break
        operator = next((op for op in operators if command.startswith(op, index)), None)
        if operator and not quote:
            flush()
            tokens.append(_ShellToken("op", operator))
            index += len(operator)
            continue
        buf.append(char)
        index += 1
    if quote:
        raise ValueError("unterminated quote")
    flush()
    return tokens


def _word_value(raw: str, dialect: str) -> str:
    if dialect == "cmd":
        if "!" in raw:
            raise ValueError("delayed environment expansion is not inspectable")
        if "%" in raw and raw != "%CD%":
            raise ValueError("environment expansion is not inspectable")
        return raw.replace('"', "")
    quote = ""
    index = 0
    while index < len(raw):
        char = raw[index]
        if char == "\\":
            index += 2
            continue
        if char in ("'", '"'):
            if not quote:
                quote = char
            elif quote == char:
                quote = ""
        elif char == "$" and quote != "'":
            raise ValueError("parameter expansion is not inspectable")
        index += 1
    try:
        parts = shlex.split(raw, posix=True)
    except ValueError as exc:
        raise ValueError(f"invalid word: {exc}") from exc
    if len(parts) != 1:
        raise ValueError("invalid shell word")
    return parts[0]


class _ShellParser:
    def __init__(self, tokens: list[_ShellToken], dialect: str) -> None:
        self.tokens = tokens
        self.dialect = dialect
        self.index = 0
        self.operators: list[str] = []
        self.grouped = False
        self.asynchronous = False

    def parse(self) -> ShellProgram:
        commands = self._list(set())
        if self._peek() is not None:
            raise ValueError(f"unexpected token: {self._peek()}")
        if not commands:
            raise ValueError("empty command")
        return ShellProgram(tuple(commands), tuple(self.operators), self.grouped, self.asynchronous)

    def _peek(self) -> str | None:
        return self.tokens[self.index].raw if self.index < len(self.tokens) else None

    def _take(self) -> _ShellToken:
        token = self.tokens[self.index]
        self.index += 1
        return token

    def _list(self, stops: set[str]) -> list[ShellCommand]:
        commands: list[ShellCommand] = []
        while self._peek() not in stops and self._peek() is not None:
            if self._peek() == ";":
                if not commands:
                    raise ValueError("leading command separator")
                self._take()
                if self._peek() == ";":
                    raise ValueError("consecutive command separators")
                continue
            commands.extend(self._and_or())
            if self._peek() == ";":
                self._take()
                if self._peek() == ";":
                    raise ValueError("consecutive command separators")
                continue
            if self._peek() == "&":
                self._take()
                self.operators.append("&")
                self.asynchronous = True
                if self._peek() in {";", "&"}:
                    raise ValueError("invalid background command separator")
                continue
            break
        return commands

    def _and_or(self) -> list[ShellCommand]:
        commands = self._pipeline()
        while self._peek() in {"&&", "||"}:
            self.operators.append(self._take().raw)
            commands.extend(self._pipeline())
        return commands

    def _pipeline(self) -> list[ShellCommand]:
        commands = self._simple()
        while self._peek() == "|":
            self.operators.append(self._take().raw)
            commands.extend(self._simple())
        return commands

    def _simple(self) -> list[ShellCommand]:
        if self._peek() == "(":
            self._take()
            self.grouped = True
            commands = self._list({")"})
            if self._peek() != ")" or not commands:
                raise ValueError("unclosed or empty subshell")
            self._take()
            return commands
        if self._peek() == "{":
            self._take()
            self.grouped = True
            commands = self._list({"}"})
            if self._peek() != "}" or not commands:
                raise ValueError("unclosed or empty command group")
            self._take()
            return commands
        argv: list[str] = []
        assignments: list[str] = []
        redirections: list[tuple[str, str]] = []
        while self._peek() is not None:
            token = self._take()
            if token.kind == "op":
                if token.raw in {")", "}"}:
                    self.index -= 1
                    break
                if token.raw in {";", "&", "&&", "||", "|"}:
                    self.index -= 1
                    break
                if token.raw in {"<<", "<<<", "<>"}:
                    raise ValueError("heredoc and complex redirection are not inspectable")
                if self.index >= len(self.tokens) or self.tokens[self.index].kind != "word":
                    raise ValueError("redirection missing target")
                target_raw = self._take().raw
                target = _word_value(target_raw, self.dialect)
                if token.raw in {">&", "<&"}:
                    if not target.isdigit():
                        raise ValueError("dynamic file descriptor redirection is not inspectable")
                elif argv and argv[-1].isdigit() and token.raw in {"<", ">", ">>", "&>", "&>>", ">|"}:
                    argv.pop()
                redirections.append((token.raw, target))
                continue
            if not argv and not redirections and _ASSIGNMENT_RE.match(token.raw):
                assignments.append(token.raw)
                continue
            value = _word_value(token.raw, self.dialect)
            if not argv and value in _RESERVED_WORDS:
                raise ValueError(f"shell control construct is not inspectable: {value}")
            if not argv and value == "{" and token.raw == "{":
                raise ValueError("invalid command group")
            argv.append(value)
        if not argv and not assignments and not redirections:
            raise ValueError("missing command")
        return [ShellCommand(tuple(argv), tuple(assignments), tuple(redirections))]


def parse_shell_program(command: str, dialect: str | None = None) -> ShellProgram:
    dialect = dialect or ("cmd" if sys.platform == "win32" else "posix")
    if dialect not in {"posix", "cmd"}:
        raise ValueError(f"unsupported shell dialect: {dialect}")
    return _ShellParser(_lex_shell(command, dialect), dialect).parse()


def _parse_command(command: str) -> tuple[list[str], str | None]:
    try:
        program = parse_shell_program(command, dialect="posix")
    except ValueError as exc:
        return [], f"invalid command syntax: {exc}"
    if program.operators or program.grouped or program.asynchronous:
        return [], "shell operators require a shell-aware execution entrypoint"
    if len(program.commands) != 1:
        return [], "expected exactly one command"
    parsed = program.commands[0]
    if parsed.assignments or parsed.redirections or not parsed.argv:
        return [], "direct exec does not support assignments or redirections"
    parts = list(parsed.argv)
    exe_name = _normalize_exe(parts[0])
    if "/" in parts[0] or "\\" in parts[0] or not _exe_allowed(exe_name):
        return [], f"executable not allowed: {exe_name}"
    offline_reason = offline_dev_reason(exe_name, parts[1:])
    if offline_reason:
        return [], offline_reason
    return parts, None


_PYTHON_VALUE_OPTS = frozenset({"-X", "-W", "--check-hash-based-pycs"})


def _python_code_operand(args: list[str]) -> tuple[str, str | None]:
    index = 0
    while index < len(args):
        arg = args[index]
        index += 1

        if arg == "--":
            for item in args[index:]:
                if not item.startswith("-"):
                    return "script", item
            return "none", None
        if arg == "-":
            return "stdin", None
        if not arg.startswith("-"):
            return "script", arg
        if arg.startswith("--"):
            if arg in _PYTHON_VALUE_OPTS:
                index += 1
            continue
        if arg in _PYTHON_VALUE_OPTS:
            index += 1
            continue

        flags = arg.lstrip("-")
        if not flags:
            continue
        for pos, ch in enumerate(flags):
            if ch not in "cm":
                continue
            attached = flags[pos + 1 :]
            if attached:
                value = attached
            elif index < len(args):
                value = args[index]
                index += 1
            else:
                value = ""
            return ("inline" if ch == "c" else "module"), value or None
    return "none", None


_SCRIPT_INSPECT_MAX_BYTES = 1024 * 1024


def _read_workspace_script_sync(name: str) -> tuple[str | None, str | None]:
    try:
        path = safe_join(name)
    except ValueError as exc:
        return None, f"script path rejected: {exc}"
    if not path.is_file():
        return None, f"script not found in workspace: {name}"
    size = path.stat().st_size
    if size > _SCRIPT_INSPECT_MAX_BYTES:
        return None, f"script too large to inspect ({size} bytes)"
    try:
        return path.read_text(encoding="utf-8"), None
    except (UnicodeDecodeError, OSError) as exc:
        return None, f"script not readable as utf-8 source: {exc}"


async def _read_workspace_script(name: str) -> tuple[str | None, str | None]:
    import asyncio

    return await asyncio.to_thread(_read_workspace_script_sync, name)


def _has_escape(command: str) -> str | None:
    import re

    for pat in _ESCAPE_PATTERNS:
        m = re.search(pat, command)
        if m:
            return pat
    return None


def text_escape_reason(command: str) -> str | None:
    return _has_escape(command)


def _split_segments(command: str) -> list[str]:
    return [shlex.join(cmd.argv) for cmd in parse_shell_program(command).commands if cmd.argv]


def _iter_executables(command: str) -> list[str]:
    return [_normalize_exe(cmd.argv[0]) for cmd in parse_shell_program(command).commands if cmd.argv]


def _assignment_reason(assignments: tuple[str, ...]) -> str | None:
    for assignment in assignments:
        name = assignment.strip('"\'').split("=", 1)[0].upper()
        if name in _DANGEROUS_ENV_NAMES:
            return f"environment assignment is not allowed: {name}"
    return None


def _whole_tree_add_reason(argv: list[str]) -> str | None:
    from app.isolation_policy import is_secret_path
    from app.shadow.git_guard import stages_whole_tree

    if not stages_whole_tree(argv):
        return None
    try:
        root = Path(workspace_dir())
    except Exception:  # noqa: BLE001 — 没有工作区就交给后续白名单判定
        return None
    try:
        proc = subprocess.run(
            ["git", "-C", str(root), "ls-files", "-z", "--others", "--exclude-standard"],
            capture_output=True,
            timeout=10,
        )
    except (OSError, subprocess.SubprocessError):
        return None
    if proc.returncode != 0:
        return None
    hits = [
        os.fsdecode(item)
        for item in proc.stdout.split(b"\0")
        if item and is_secret_path(os.fsdecode(item))
    ]
    if not hits:
        return None
    shown = ", ".join(sorted(hits)[:5])
    more = f" 等 {len(hits)} 个" if len(hits) > 5 else ""
    return (
        f"git add 会整树暂存，而这会把密钥文件写进 .git 对象库：{shown}{more}。"
        "请改为显式路径（git add <文件>），或先把它们加入 .gitignore。"
    )


def _command_text_reason(program: ShellProgram) -> str | None:
    for cmd in program.commands:
        reason = _assignment_reason(cmd.assignments)
        if reason:
            return reason
        for operator, target in cmd.redirections:
            if operator in {">&", "<&"}:
                continue
            try:
                safe_join(target)
            except ValueError as exc:
                return f"redirection target rejected: {exc}"
        if not cmd.argv:
            continue
        exe_name = _normalize_exe(cmd.argv[0])
        if "/" in cmd.argv[0] or "\\" in cmd.argv[0]:
            return f"executable not allowed: {exe_name}"
        if exe_name == "git":
            from app.shadow.git_guard import shadow_git_denial

            shadow_reason = shadow_git_denial(list(cmd.argv[1:]))
            if shadow_reason:
                return shadow_reason
            secret_reason = _whole_tree_add_reason(list(cmd.argv[1:]))
            if secret_reason:
                return secret_reason
        if not _exe_allowed(exe_name, builtins=True):
            return f"executable not allowed: {exe_name}"
        offline_reason = offline_dev_reason(exe_name, list(cmd.argv[1:]))
        if offline_reason:
            return offline_reason
        if exe_name in {"source", ".", "alias", "unalias"}:
            return f"shell builtin cannot be inspected safely: {exe_name}"
        if exe_name in {"export", "set"} and _assignment_reason(tuple(cmd.argv[1:])):
            return "environment assignment is not allowed"
        if exe_name in {"python", "python3"}:
            return _python_source_reason(cmd.argv, cmd.assignments)
        from app.shellsafe import argv_carries_inline_code

        inline = argv_carries_inline_code(list(cmd.argv))
        if inline.treated_as_inline:
            return f"command carries inline code: {inline.evidence}"
    return None


def _inline_code_denial(argv: tuple[str, ...]) -> str | None:
    from app.shellsafe import argv_carries_inline_code

    verdict = argv_carries_inline_code(list(argv))
    if not verdict.treated_as_inline:
        return None
    return f"command carries inline code: {verdict.evidence}"


def check_command_text(command: str, dialect: str | None = None) -> str | None:
    escape = _has_escape(command)
    if escape:
        return f"escape pattern blocked: {escape}"
    try:
        program = parse_shell_program(command, dialect=dialect)
    except ValueError as exc:
        return f"invalid command syntax: {exc}"
    return _command_text_reason(program)


def _python_invocation_reason(argv: tuple[str, ...], assignments: tuple[str, ...]) -> str | None:
    if assignments:
        return "python environment assignments cannot be inspected"
    if tuple(arg.lower() for arg in argv) in {("python", "--version"), ("python3", "--version")}:
        return None
    args = list(argv[1:])
    if any(arg == "-X" or (arg.startswith("-X") and not arg.startswith("--")) for arg in args):
        return "python -X options can load code before static inspection"
    if any(arg == "-W" or (arg.startswith("-W") and not arg.startswith("--")) for arg in args):
        return "python -W options can import warning categories before static inspection"
    if any(arg == "-i" or (arg.startswith("-") and not arg.startswith("--") and "i" in arg[1:]) for arg in args):
        return "interactive python entrypoints cannot be inspected"
    kind, operand = _python_code_operand(args)
    if kind == "module":
        module = (operand or "").split(".")[0]
        if module not in _PYTHON_DEV_MODULES:
            return "python module source cannot be inspected in the sandbox"
        return None
    if kind in {"stdin", "none"}:
        return "python code source cannot be inspected in the sandbox"
    if kind == "inline" and not operand:
        return "python missing inline code operand"
    return None


def _python_source_reason(argv: tuple[str, ...], assignments: tuple[str, ...]) -> str | None:
    from app.tools.code_guard import check_static

    reason = _python_invocation_reason(argv, assignments)
    if reason:
        return reason
    kind, operand = _python_code_operand(list(argv[1:]))
    if kind == "module" and operand:
        module_reason = offline_module_reason(operand, argv)
        if module_reason:
            return module_reason
    code = operand if kind == "inline" else None
    if kind == "script":
        if not operand:
            return "python missing script operand"
        code, read_reason = _read_workspace_script_sync(operand)
        if code is None:
            return str(read_reason)
    if code:
        blocked = check_static(code)
        if blocked:
            return f"python code rejected — {blocked}"
    return None


async def check_shell_command(command: str) -> str | None:
    return check_command_text(command)



MEM_LIMIT_BYTES = 512 * 1024 * 1024
CPU_LIMIT_SECONDS = 30
FILE_LIMIT_BYTES = 10 * 1024 * 1024

MAX_EXECUTE_OUTPUT_BYTES = 512 * 1024
EXECUTE_HEAD_BYTES = 8 * 1024
EXECUTE_TAIL_BYTES = 2 * 1024

EXEC_OFFLOAD_DIR = ".chiron/exec"

EXEC_OFFLOAD_KEEP = 40


def truncate_execute_output(text: str) -> tuple[str, bool]:
    encoded = text.encode("utf-8", errors="replace")
    if len(encoded) <= MAX_EXECUTE_OUTPUT_BYTES:
        return text, False
    head = encoded[:EXECUTE_HEAD_BYTES].decode("utf-8", errors="replace")
    tail = encoded[-EXECUTE_TAIL_BYTES:].decode("utf-8", errors="replace")
    omitted = len(encoded) - EXECUTE_HEAD_BYTES - EXECUTE_TAIL_BYTES
    return f"{head}\n... [{omitted} bytes truncated] ...\n{tail}", True


def _exec_offload_dir() -> Path:
    folder = workspace_dir() / EXEC_OFFLOAD_DIR
    folder.mkdir(parents=True, exist_ok=True)
    return folder


def _prune_exec_logs(folder: Path) -> None:
    try:
        logs = sorted(
            folder.glob("*.log"), key=lambda p: p.stat().st_mtime, reverse=True
        )
    except OSError:
        return
    for stale in logs[EXEC_OFFLOAD_KEEP:]:
        try:
            stale.unlink()
        except OSError:
            pass


def offload_execute_output(
    text: str, kind: str
) -> tuple[str, bool, str | None]:
    encoded = text.encode("utf-8", errors="replace")
    if len(encoded) <= MAX_EXECUTE_OUTPUT_BYTES:
        return text, False, None

    rel: str | None = None
    try:
        folder = _exec_offload_dir()
        stamp = time.strftime("%Y%m%d-%H%M%S")
        name = f"exec-{stamp}-{os.getpid()}-{kind}.log"
        target = folder / name
        counter = 1
        while target.exists():
            target = folder / f"exec-{stamp}-{os.getpid()}-{kind}-{counter}.log"
            counter += 1
        target.write_bytes(encoded)
        _prune_exec_logs(folder)
        rel = f"{EXEC_OFFLOAD_DIR}/{target.name}"
    except Exception as exc:  # noqa: BLE001 — 落盘失败不能连累执行结果
        logger.warning("exec offload failed (%s); falling back to head+tail only", exc)

    head = encoded[:EXECUTE_HEAD_BYTES].decode("utf-8", errors="replace")
    tail = encoded[-EXECUTE_TAIL_BYTES:].decode("utf-8", errors="replace")
    omitted = len(encoded) - EXECUTE_HEAD_BYTES - EXECUTE_TAIL_BYTES
    if rel is None:
        return f"{head}\n... [{omitted} bytes truncated] ...\n{tail}", True, None
    notice = (
        f"\n... [{omitted} bytes truncated of {len(encoded)} total; FULL output saved at "
        f"{rel} — read the middle with read_file(path=\"{rel}\", offset=N) or narrow it "
        f"with grep_files(query, root=\"{EXEC_OFFLOAD_DIR}\")] ...\n"
    )
    return f"{head}{notice}{tail}", True, rel


def _attach_log_paths(
    payload: dict[str, Any], stdout_log: str | None, stderr_log: str | None
) -> None:
    if stdout_log:
        payload["stdout_log"] = stdout_log
    if stderr_log:
        payload["stderr_log"] = stderr_log
    if stdout_log or stderr_log:
        payload["log_note"] = (
            f"full output under {EXEC_OFFLOAD_DIR}/ (keeps the latest "
            f"{EXEC_OFFLOAD_KEEP} files)"
        )


def apply_resource_limits() -> None:
    if sys.platform != "win32":
        try:
            import resource
        except ImportError:
            return
        try:
            resource.setrlimit(resource.RLIMIT_AS, (MEM_LIMIT_BYTES, MEM_LIMIT_BYTES))
            resource.setrlimit(resource.RLIMIT_CPU, (CPU_LIMIT_SECONDS, CPU_LIMIT_SECONDS))
            resource.setrlimit(resource.RLIMIT_FSIZE, (FILE_LIMIT_BYTES, FILE_LIMIT_BYTES))
        except (ValueError, OSError) as exc:  # pragma: no cover - 平台相关
            sys.stderr.write(f"[sandbox] setrlimit failed (relaxed): {exc}\n")


def _rlimit_kwargs() -> dict[str, Any]:
    if sys.platform == "win32":
        return {}
    return {"preexec_fn": apply_resource_limits}


async def run_in_sandbox(command: str, timeout: int = 120) -> dict[str, Any]:
    import time

    from app.tools.exec_audit import (
        OUTCOME_BLOCKED,
        OUTCOME_ERROR,
        OUTCOME_OK,
        OUTCOME_TIMEOUT,
        record_execution,
    )

    started = time.monotonic()
    result = await _run_in_sandbox_impl(command, timeout)

    blocked = bool(result.get("reason")) or str(result.get("error", "")).startswith(
        "command blocked"
    )
    if result.get("error") == "timeout":
        outcome = OUTCOME_TIMEOUT
    elif blocked:
        outcome = OUTCOME_BLOCKED
    elif "error" in result:
        outcome = OUTCOME_ERROR
    elif result.get("exit_code") == 0:
        outcome = OUTCOME_OK
    else:
        outcome = OUTCOME_ERROR

    raw_exit = result.get("exit_code")
    raw_reason = result.get("reason") or result.get("error")
    record_execution(
        tool="shell_exec",
        command=command,
        outcome=outcome,
        exit_code=raw_exit if isinstance(raw_exit, int) else None,
        reason=str(raw_reason)[:200] if raw_reason else None,
        duration_ms=int((time.monotonic() - started) * 1000),
    )
    return result


async def _run_in_sandbox_impl(command: str, timeout: int = 120) -> dict[str, Any]:
    import asyncio.subprocess

    esc = _has_escape(command)
    if esc:
        return {
            "error": "command blocked: absolute-path / parent-directory access is not allowed in sandbox",
            "reason": esc,
        }

    from app.shadow.lazy import shell_denial

    lazy_reason = shell_denial()
    if lazy_reason:
        return {"error": f"command blocked: {lazy_reason}", "reason": "shadow_lazy"}

    args, reason = _parse_command(command)
    if reason:
        return {"error": f"command blocked: {reason}"}

    prog = args[0]
    rest = args[1:]

    if _normalize_exe(prog) in ("python", "python3"):
        from app.tools.code_guard import check_static

        invocation_reason = _python_invocation_reason((prog, *rest), ())
        if invocation_reason:
            return {"error": f"command blocked: {invocation_reason}"}
        kind, operand = _python_code_operand(rest)
        if kind == "module" and operand:
            module_reason = offline_module_reason(operand, (prog, *rest))
            if module_reason:
                return {"error": f"command blocked: {module_reason}"}
        code: str | None = operand if kind == "inline" else None
        if kind == "script":
            if not operand:
                return {"error": "command blocked: python missing script operand"}
            code, read_reason = await _read_workspace_script(operand)
            if code is None:
                return {"error": f"command blocked: {read_reason}"}
        if code:
            block_reason = check_static(code)
            if block_reason:
                return {"error": f"command blocked: python code rejected — {block_reason}"}
    else:
        inline_reason = _inline_code_denial(tuple(args))
        if inline_reason:
            return {"error": f"command blocked: {inline_reason}"}

    from app.isolation import Level, resolve_level

    _decision = resolve_level()
    if _decision.requested is Level.CONTAINER:
        if _decision.effective is not Level.CONTAINER:
            return {
                "error": "sandbox unavailable: container isolation requested but not available",
                "reason": "; ".join(_decision.reasons) or "container runtime unavailable",
            }
        from app.isolation.container import exec_in_container

        return await exec_in_container(
            list(args),
            workspace=str(workspace_dir()),
            workdir=str(workspace_dir()),
            timeout=timeout,
        )

    is_git = _normalize_exe(prog) == "git"
    if is_git and rest:
        subcmd = rest[0] if rest and not rest[0].startswith("-") else ""
        if subcmd:
            from app.isolation_policy import git_network_denial

            denial = git_network_denial(subcmd)
            if denial:
                return {"error": f"command blocked: {denial}"}
        from app.tools.git_tools import harden_shell_git

        hardened, git_error = await harden_shell_git(list(rest))
        if git_error is not None:
            return git_error
        assert hardened is not None
        args = hardened
        prog, rest = args[0], args[1:]

    if is_git:
        from app.tools.git_tools import _git_environment

        child_env = _git_environment()
    else:
        child_env = sandboxed_env()

    exe_name = _normalize_exe(prog)
    if sys.platform == "win32" and exe_name not in ("python", "python3"):
        for part in args:
            if _SHELL_META.search(part):
                return {"error": f"command blocked: shell meta-character in argument: {part!r}"}
        prog, rest = os.environ.get("COMSPEC", "cmd.exe"), ["/d", "/s", "/c", *args]

    try:
        from app.isolation import resolve_level

        _isolation_decision: Any = resolve_level()
    except Exception as exc:  # noqa: BLE001 — 探测失败按"无隔离"降级
        logger.warning("shell_exec: resolve_level failed: %s", exc)
        _isolation_decision = None

    exec_argv = [prog, *rest]
    if _isolation_decision is not None:
        try:
            from app.isolation import child_launch_argv

            exec_argv = child_launch_argv(_isolation_decision, exec_argv)
        except Exception as exc:  # noqa: BLE001
            return {"error": f"sandbox unavailable: isolation launcher failed — {exc}"}

    proc = await asyncio.create_subprocess_exec(
        *exec_argv,
        cwd=str(workspace_dir()),
        env=child_env,
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
        **_rlimit_kwargs(),
    )
    job = None
    try:
        from app.isolation import COMMAND_LIMITS, resolve_level, wrap_async_process

        job = wrap_async_process(proc, resolve_level(), COMMAND_LIMITS)
    except Exception as exc:  # noqa: BLE001 — 隔离附加失败不应让命令跑不起来
        logger.warning("shell_exec: job object attach failed: %s", exc)
    try:
        from app.agent.cancellation import communicate_or_cancel

        stdout, stderr = await communicate_or_cancel(proc, timeout=timeout)
    except TimeoutError:
        return {"error": "timeout", "timeout": timeout}
    finally:
        if job is not None:
            job.close()
    stdout_text, stdout_truncated, stdout_log = offload_execute_output(
        stdout.decode("utf-8", errors="replace"), "stdout"
    )
    stderr_text, stderr_truncated, stderr_log = offload_execute_output(
        stderr.decode("utf-8", errors="replace"), "stderr"
    )
    result_payload: dict[str, Any] = {
        "exit_code": proc.returncode,
        "stdout": stdout_text,
        "stderr": stderr_text,
        "truncated": stdout_truncated or stderr_truncated,
    }
    _attach_log_paths(result_payload, stdout_log, stderr_log)
    return result_payload
