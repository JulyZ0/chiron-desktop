from __future__ import annotations

import re
import shlex
from collections.abc import Iterable, Sequence
from dataclasses import dataclass

__all__ = [
    "MAX_NESTING_DEPTH",
    "SOURCE_INLINE",
    "SOURCE_MODULE",
    "SOURCE_SCRIPT",
    "SOURCE_STDIN",
    "SOURCE_UNKNOWN",
    "InlineCodeVerdict",
    "argv_carries_inline_code",
    "argv_takes_program_from_stdin",
    "carries_inline_code",
    "executable_base",
    "flatten_verdicts",
    "inline_code_bodies",
    "is_inline_code_interpreter",
]

MAX_NESTING_DEPTH = 4

SOURCE_INLINE = "inline"
SOURCE_MODULE = "module"
SOURCE_STDIN = "stdin"
SOURCE_SCRIPT = "script"
SOURCE_UNKNOWN = "unknown"

_WINDOWS_EXE_SUFFIXES: tuple[str, ...] = (".exe", ".cmd", ".bat", ".com")

_POSIX_SHELLS = frozenset({"bash", "dash", "fish", "ksh", "mksh", "sh", "zsh"})

_POWERSHELLS = frozenset({"powershell", "pwsh"})

_AWK_FAMILY = frozenset({"awk", "gawk", "mawk", "nawk"})

_SIMPLE_INLINE_FLAGS: dict[str, tuple[str, ...]] = {
    "node": ("-e", "--eval", "-p", "--print"),
    "bun": ("-e", "--eval", "-p", "--print"),
    "deno": ("eval",),
    "perl": ("-e",),
    "ruby": ("-e",),
    "lua": ("-e",),
    "luajit": ("-e",),
    "r": ("-e",),
    "rscript": ("-e",),
    "osascript": ("-e",),
    "php": ("-r",),
    "python": ("-c",),
    "pypy": ("-c",),
}

_ALIASES: dict[str, str] = {
    "py": "python",
    "pyw": "python",
    "pythonw": "python",
    "nodejs": "node",
}

_VERSION_SUFFIX = re.compile(r"^(python|pypy|perl|php|ruby|lua|node)(\d+(?:\.\d+)*)$")

_FLAG_CLUSTER = re.compile(r"^-[A-Za-z]{2,3}$")

_UNRESOLVED = re.compile(r"\$\{|\$\(|\$[A-Za-z_(]|`|%[A-Za-z_][A-Za-z0-9_]*%|![A-Za-z_][A-Za-z0-9_]*!")

_STRONG_INLINE_HINTS: tuple[str, ...] = (
    "--eval",
    "--source",
    "--eval-file",
    "-command",
    "-encodedcommand",
    "/c",
    "/k",
    "eval",
)

_COMMAND_SEPARATORS = frozenset({";", ";;", "&", "&&", "|", "||"})

_INDIRECT_EXEC_BASES = frozenset({"eval", "source", ".", "xargs"})

_WRAPPER_BASES = frozenset({"command", "builtin", "exec", "nohup", "sudo", "env"})

_WRAPPER_VALUE_FLAGS: dict[str, frozenset[str]] = {
    "sudo": frozenset({"-u", "-g", "-p", "-C", "-h", "-r", "-t", "-T", "-U"}),
    "env": frozenset({"-u", "--unset", "-C", "--chdir", "-P"}),
    "exec": frozenset({"-a"}),
}

_WRAPPER_FLAGS: dict[str, frozenset[str]] = {
    "sudo": frozenset(
        {"-E", "-H", "-n", "-S", "-b", "-i", "-s", "-k", "-K", "-A", "-B", "-P", "-N", "-M"}
    ),
    "env": frozenset({"-i", "--ignore-environment", "-0", "--null", "-v", "--debug"}),
    "command": frozenset({"-p"}),
    "exec": frozenset({"-c", "-l"}),
    "nohup": frozenset({"--help", "--version"}),
    "builtin": frozenset(),
}

_ENV_ASSIGNMENT = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*=")

_FIND_EXEC_PRIMARIES = frozenset({"-exec", "-execdir", "-ok", "-okdir"})

_PY_VALUE_OPTS = frozenset({"-X", "-W", "--check-hash-based-pycs"})


@dataclass(frozen=True)
class InlineCodeVerdict:

    carries: bool | None
    interpreter: str | None = None
    flag: str | None = None
    code: str | None = None
    program_source: str = SOURCE_UNKNOWN
    evidence: str = ""
    nested: tuple[InlineCodeVerdict, ...] = ()

    @property
    def certain(self) -> bool:
        return self.carries is not None

    @property
    def treated_as_inline(self) -> bool:
        return self.carries is not False


def executable_base(command: str) -> str:
    name = (command or "").strip()
    if len(name) >= 2 and name[0] == name[-1] and name[0] in "\"'":
        name = name[1:-1].strip()
    cut = max(name.rfind("/"), name.rfind("\\"))
    if cut >= 0:
        name = name[cut + 1 :]
    lowered = name.strip().lower()
    for suffix in _WINDOWS_EXE_SUFFIXES:
        if lowered.endswith(suffix) and len(lowered) > len(suffix):
            return lowered[: -len(suffix)]
    return lowered


def _canonical_base(base: str) -> str:
    alias = _ALIASES.get(base)
    if alias is not None:
        return alias
    matched = _VERSION_SUFFIX.match(base)
    if matched is not None:
        return matched.group(1)
    return base


def _is_known_interpreter(base: str) -> bool:
    canonical = _canonical_base(base)
    return (
        canonical in _AWK_FAMILY
        or canonical in _POSIX_SHELLS
        or canonical in _POWERSHELLS
        or canonical == "cmd"
        or canonical in _SIMPLE_INLINE_FLAGS
    )


def is_inline_code_interpreter(program: str) -> bool:
    return _is_known_interpreter(executable_base(program))


def argv_carries_inline_code(argv: Sequence[str], *, _depth: int = 0) -> InlineCodeVerdict:
    args = [str(item) for item in argv]
    if not args:
        return InlineCodeVerdict(carries=False, evidence="argv 为空，没有可执行的程序")
    if _depth > MAX_NESTING_DEPTH:
        return InlineCodeVerdict(
            carries=None,
            evidence=f"嵌套超过 {MAX_NESTING_DEPTH} 层，不再继续静态展开，按不确定处理",
        )
    base = executable_base(args[0])
    if not base:
        return InlineCodeVerdict(carries=None, evidence="程序名为空，无法判定")

    if len(args) == 1:
        flattened, problem = _flatten_command_string(args[0])
        if problem is not None:
            return problem
        if flattened is not None:
            return argv_carries_inline_code(flattened, _depth=_depth)

    return _analyse(base, args[1:], depth=_depth)


def _flatten_command_string(text: str) -> tuple[list[str] | None, InlineCodeVerdict | None]:
    if " " not in text and "\t" not in text:
        return None, None
    looks_like_interpreter = _is_known_interpreter(executable_base(text))
    try:
        tokens = shlex.split(text, posix=True)
    except ValueError:
        if not looks_like_interpreter:
            return None, None
        return None, InlineCodeVerdict(
            carries=None,
            evidence=f"程序名含空白且无法拆分成 argv：{text!r}，按不确定处理",
        )
    if len(tokens) >= 2 and _is_known_interpreter(executable_base(tokens[0])):
        return tokens, None
    if looks_like_interpreter and any(token.startswith("-") for token in tokens[1:]):
        return None, InlineCodeVerdict(
            carries=None,
            evidence=(
                f"{text!r} 是含空格的程序路径或命令串，无法可靠拆分成 argv，"
                "无法确定是否携带内联代码，按携带处理"
            ),
        )
    return None, None


def _wrapper_verdict(base: str, args: list[str], *, depth: int) -> InlineCodeVerdict:
    canonical = _canonical_base(base)

    if canonical == "command":
        for arg in args:
            if arg == "--" or not arg.startswith("-"):
                break
            if "v" in arg[1:] or "V" in arg[1:]:
                return InlineCodeVerdict(
                    carries=False,
                    interpreter=base,
                    evidence="command -v/-V 只查询命令解析结果，不执行程序",
                )

    index = 0
    while index < len(args):
        arg = args[index]
        if arg == "--":
            index += 1
            break
        if canonical == "env" and _ENV_ASSIGNMENT.match(arg):
            index += 1
            continue
        if not arg.startswith("-") or arg == "-":
            break
        flag = arg.split("=", 1)[0]
        if flag in _WRAPPER_VALUE_FLAGS.get(canonical, frozenset()):
            index += 2
            continue
        if flag in _WRAPPER_FLAGS.get(canonical, frozenset()):
            index += 1
            continue
        return InlineCodeVerdict(
            carries=None,
            interpreter=base,
            evidence=f"{base} 的开关 {arg!r} 语义未知，看不到它后面真正运行的程序",
        )

    rest = args[index:]
    if not rest:
        return InlineCodeVerdict(
            carries=None,
            interpreter=base,
            evidence=f"{base} 之后没有给出要运行的程序",
        )
    nested = argv_carries_inline_code(rest, _depth=depth + 1)
    if nested.carries is False:
        return InlineCodeVerdict(
            carries=False,
            interpreter=base,
            evidence=f"{base} 包装的 {' '.join(rest)} 不携带内联代码",
        )
    return InlineCodeVerdict(
        carries=nested.carries,
        interpreter=nested.interpreter or base,
        flag=nested.flag,
        code=nested.code,
        program_source=nested.program_source,
        evidence=f"{base} 包装的命令：{nested.evidence}",
        nested=nested.nested,
    )


def _find_exec_end(args: Sequence[str], start: int) -> int:
    for index in range(start, len(args)):
        if args[index] == ";":
            return index
        if args[index] == "+" and index > start and args[index - 1] == "{}":
            return index
    return -1


def _find_verdict(base: str, args: list[str], *, depth: int) -> InlineCodeVerdict:
    for index, arg in enumerate(args):
        if arg not in _FIND_EXEC_PRIMARIES:
            continue
        end = _find_exec_end(args, index + 1)
        if end < 0:
            return InlineCodeVerdict(
                carries=None,
                interpreter=base,
                evidence=(
                    f"find 的 {arg} 没有可识别的终止符"
                    "（`;` 在解析阶段已被切成命令分隔符），无法判定它执行什么"
                ),
            )
        inner = args[index + 1 : end]
        if not inner:
            return InlineCodeVerdict(
                carries=None,
                interpreter=base,
                evidence=f"find 的 {arg} 后面没有程序",
            )
        nested = argv_carries_inline_code(inner, _depth=depth + 1)
        if nested.treated_as_inline:
            return InlineCodeVerdict(
                carries=nested.carries,
                interpreter=nested.interpreter or base,
                flag=nested.flag,
                code=nested.code,
                program_source=nested.program_source,
                evidence=f"find {arg} 执行：{nested.evidence}",
                nested=nested.nested,
            )
    return InlineCodeVerdict(
        carries=False,
        interpreter=base,
        evidence="find 没有把 argv 交给其他程序执行，或交给的程序不携带内联代码",
    )


def _analyse(base: str, tail: Sequence[str], *, depth: int) -> InlineCodeVerdict:
    canonical = _canonical_base(base)
    args = list(tail)

    if canonical in _INDIRECT_EXEC_BASES:
        return InlineCodeVerdict(
            carries=True,
            interpreter=base,
            evidence=f"{base!r} 把参数当作另一条命令执行，argv 里看不到真正运行的程序",
        )
    if canonical == "find":
        verdict = _find_verdict(base, args, depth=depth)
    elif canonical in _WRAPPER_BASES:
        verdict = _wrapper_verdict(base, args, depth=depth)
    elif canonical in _AWK_FAMILY:
        verdict = _awk_verdict(base, args)
    elif canonical in _POSIX_SHELLS:
        verdict = _posix_shell_verdict(base, args, depth=depth)
    elif canonical in _POWERSHELLS:
        verdict = _powershell_verdict(base, args, depth=depth)
    elif canonical == "cmd":
        verdict = _cmd_verdict(base, args, depth=depth)
    elif canonical == "deno":
        verdict = _deno_verdict(base, args, depth=depth)
    elif canonical in {"python", "pypy"}:
        verdict = _python_verdict(base, args, depth=depth)
    elif canonical in _SIMPLE_INLINE_FLAGS:
        verdict = _simple_flag_verdict(base, _SIMPLE_INLINE_FLAGS[canonical], args, depth=depth)
    else:
        verdict = _unknown_program_verdict(base, args)

    if verdict.carries is not True and _takes_program_from_args(canonical):
        unresolved = _unresolved_head(args)
        if unresolved is not None:
            return InlineCodeVerdict(
                carries=None,
                interpreter=base,
                evidence=(
                    f"{unresolved!r} 含无法静态展开的片段（变量 / 命令替换 / 延迟展开），"
                    "程序来源无法确定，按携带内联代码处理"
                ),
            )
    return verdict


def _takes_program_from_args(canonical: str) -> bool:
    return (
        canonical in _INDIRECT_EXEC_BASES
        or canonical in _WRAPPER_BASES
        or canonical == "find"
        or _is_known_interpreter(canonical)
    )


def _unresolved_head(args: Sequence[str]) -> str | None:
    for arg in args:
        if arg == "--":
            return None
        if _UNRESOLVED.search(arg):
            return arg
        if not arg.startswith("-") or arg == "-":
            return None
    return None


def _inline_verdict(
    interpreter: str,
    flag: str,
    code: str | None,
    *,
    evidence: str,
    nested: tuple[InlineCodeVerdict, ...] = (),
) -> InlineCodeVerdict:
    note = evidence if code is not None else f"{evidence}，但缺少代码操作数"
    return InlineCodeVerdict(
        carries=True,
        interpreter=interpreter,
        flag=flag,
        code=code,
        program_source=SOURCE_INLINE,
        evidence=note,
        nested=nested,
    )


def _next_value(args: Sequence[str], index: int) -> str | None:
    if 0 <= index + 1 < len(args):
        return args[index + 1]
    return None




def _posix_shell_verdict(base: str, args: list[str], *, depth: int) -> InlineCodeVerdict:
    for index, arg in enumerate(args):
        lower = arg.lower()
        if lower == "--":
            break
        if lower == "--command" or lower.startswith("--command="):
            attached = arg.partition("=")[2] if "=" in arg else ""
            code = attached or _next_value(args, index)
            return _shell_carries(base, "--command", code, depth=depth)
        if not arg.startswith("-"):
            break
        if arg == "-" or arg.startswith("--"):
            continue
        position = lower.find("c", 1)
        if position < 0:
            continue
        attached = arg[position + 1 :]
        code = attached or _next_value(args, index)
        return _shell_carries(base, arg[: position + 1], code, depth=depth)

    if _takes_program_from_stdin(args):
        return InlineCodeVerdict(
            carries=False,
            interpreter=base,
            program_source=SOURCE_STDIN,
            evidence=f"{base} 没有 -c 也没有脚本操作数，程序从标准输入读取（here-doc 即 -c 的另一种写法）",
        )
    return InlineCodeVerdict(
        carries=False,
        interpreter=base,
        program_source=SOURCE_SCRIPT,
        evidence=f"{base} 运行的是脚本文件，未见 -c",
    )


def _shell_carries(base: str, flag: str, code: str | None, *, depth: int) -> InlineCodeVerdict:
    nested = _nested_verdicts(code, "posix", depth + 1) if code else ()
    return _inline_verdict(
        base,
        flag,
        code,
        evidence=f"{base} 的 {flag} 之后是一段由 shell 解释的命令串",
        nested=nested,
    )


def _takes_program_from_stdin(args: Sequence[str]) -> bool:
    for arg in args:
        if arg == "-" or arg.startswith("-"):
            continue
        return False
    return True




_PS_EXACT_FLAGS: dict[str, tuple[str, bool]] = {
    "-command": ("-Command", False),
    "-c": ("-c", False),
    "-encodedcommand": ("-EncodedCommand", True),
    "-enc": ("-EncodedCommand", True),
    "-ec": ("-EncodedCommand", True),
    "-e": ("-EncodedCommand", True),
}

_PS_OTHER_SWITCHES: tuple[str, ...] = (
    "-executionpolicy",
    "-encoding",
    "-file",
    "-help",
    "-inputformat",
    "-login",
    "-mta",
    "-noexit",
    "-nologo",
    "-noninteractive",
    "-noprofile",
    "-noprofilestandard",
    "-outputformat",
    "-settingsfile",
    "-sta",
    "-version",
    "-windowstyle",
    "-workingdirectory",
)


def _powershell_flag(arg: str) -> tuple[str, bool] | None:
    lowered = arg.lower()
    if not lowered.startswith("-"):
        return None
    exact = _PS_EXACT_FLAGS.get(lowered)
    if exact is not None:
        return exact
    if len(lowered) <= 2:
        return None
    matches = [name for name in _PS_EXACT_FLAGS if name.startswith(lowered)]
    matches.extend(name for name in _PS_OTHER_SWITCHES if name.startswith(lowered))
    if len(matches) != 1:
        return None
    return _PS_EXACT_FLAGS.get(matches[0])


def _powershell_verdict(base: str, args: list[str], *, depth: int) -> InlineCodeVerdict:
    for index, arg in enumerate(args):
        if arg == "--":
            break
        matched = _powershell_flag(arg)
        if matched is None:
            continue
        spelling, encoded = matched
        rest = args[index + 1 :]
        if encoded:
            code = rest[0] if rest else None
            return _inline_verdict(
                base,
                spelling,
                code,
                evidence=f"{base} 的 {spelling} 携带 base64 编码的命令（未解码，按携带处理）",
            )
        code = " ".join(rest) if rest else None
        nested = _nested_verdicts_for_tokens(rest, "posix", depth + 1) if rest else ()
        return _inline_verdict(
            base,
            spelling,
            code,
            evidence=f"{base} 的 {spelling} 之后是一段由 PowerShell 解释的命令串",
            nested=nested,
        )
    return InlineCodeVerdict(
        carries=False,
        interpreter=base,
        program_source=SOURCE_SCRIPT,
        evidence=f"{base} 未出现 -Command / -EncodedCommand，运行的是脚本文件",
    )




def _cmd_verdict(base: str, args: list[str], *, depth: int) -> InlineCodeVerdict:
    for index, arg in enumerate(args):
        if arg.lower() not in {"/c", "/k"}:
            continue
        rest = args[index + 1 :]
        code = " ".join(rest) if rest else None
        nested = _nested_verdicts_for_tokens(rest, "cmd", depth + 1) if rest else ()
        return _inline_verdict(
            base,
            arg,
            code,
            evidence=f"{base} {arg} 之后是一条由 cmd.exe 解释的命令串",
            nested=nested,
        )
    return InlineCodeVerdict(
        carries=False,
        interpreter=base,
        program_source=SOURCE_UNKNOWN,
        evidence=f"{base} 未出现 /c 或 /k —— 若它确实启动了 cmd，那是交互式会话，argv 里没有代码",
    )




def _deno_verdict(base: str, args: list[str], *, depth: int) -> InlineCodeVerdict:
    for index, arg in enumerate(args):
        if arg == "--":
            break
        if arg.lower() != "eval":
            continue
        code = _next_value(args, index)
        return _inline_verdict(
            base,
            "eval",
            code,
            evidence=f"{base} 的 eval 子命令在 argv 里携带代码",
        )
    return InlineCodeVerdict(
        carries=False,
        interpreter=base,
        program_source=SOURCE_SCRIPT,
        evidence=f"{base} 未使用 eval 子命令",
    )




def _python_verdict(base: str, args: list[str], *, depth: int) -> InlineCodeVerdict:
    index = 0
    while index < len(args):
        arg = args[index]
        index += 1

        if arg == "--":
            for item in args[index:]:
                if not item.startswith("-"):
                    return InlineCodeVerdict(
                        carries=False,
                        interpreter=base,
                        program_source=SOURCE_SCRIPT,
                        evidence=f"{base} 的 -- 之后第一个操作数 {item!r} 是脚本文件",
                    )
            return InlineCodeVerdict(
                carries=False,
                interpreter=base,
                program_source=SOURCE_STDIN,
                evidence=f"{base} -- 之后没有脚本操作数，程序从标准输入读取",
            )
        if arg == "-":
            return InlineCodeVerdict(
                carries=False,
                interpreter=base,
                program_source=SOURCE_STDIN,
                evidence=f"{base} - 显式从标准输入读取程序",
            )
        if not arg.startswith("-"):
            return InlineCodeVerdict(
                carries=False,
                interpreter=base,
                program_source=SOURCE_SCRIPT,
                evidence=f"{base} 的脚本操作数是文件 {arg!r}",
            )
        if arg in _PY_VALUE_OPTS:
            index += 1
            continue
        if arg.startswith("--"):
            continue

        flags = arg.lstrip("-")
        for position, char in enumerate(flags):
            if char not in "cm":
                continue
            attached = flags[position + 1 :]
            if attached:
                value: str | None = attached
            else:
                value = _next_value(args, index)
                if value is not None:
                    index += 1
            if char == "c":
                return _inline_verdict(
                    base,
                    arg[: position + 2],
                    value or None,
                    evidence=f"{base} 的 -c 在 argv 里携带 Python 源码",
                )
            return InlineCodeVerdict(
                carries=False,
                interpreter=base,
                flag="-m",
                code=value,
                program_source=SOURCE_MODULE,
                evidence=f"{base} -m {value} 运行的是已安装模块，源码既不在 argv 也不在工作区",
            )

    return InlineCodeVerdict(
        carries=False,
        interpreter=base,
        program_source=SOURCE_STDIN,
        evidence=f"{base} 没有任何脚本操作数，程序从标准输入读取（here-doc 即 -c 的另一种写法）",
    )




def _simple_flag_verdict(
    base: str,
    candidates: Sequence[str],
    args: list[str],
    *,
    depth: int,
) -> InlineCodeVerdict:
    for index, arg in enumerate(args):
        if arg == "--":
            break
        for candidate in candidates:
            attached = _match_flag(arg, candidate)
            if attached is None:
                continue
            code = attached if attached else _next_value(args, index)
            return _inline_verdict(
                base,
                candidate,
                code or None,
                evidence=f"{base} 的 {candidate} 标志在 argv 里携带代码",
            )
    return InlineCodeVerdict(
        carries=False,
        interpreter=base,
        program_source=SOURCE_SCRIPT,
        evidence=f"{base} 未出现内联代码标志（{' / '.join(candidates)}）",
    )


def _match_flag(arg: str, candidate: str) -> str | None:
    if arg == candidate:
        return ""
    if candidate.startswith("--"):
        for sep in ("=", ":"):
            prefix = candidate + sep
            if arg.startswith(prefix):
                return arg[len(prefix) :]
        return None
    if not candidate.startswith("-"):
        return None
    if arg.startswith("--"):
        return None
    if len(candidate) == 2:
        if arg.startswith(candidate):
            return arg[2:]
        if _FLAG_CLUSTER.match(arg):
            position = arg.find(candidate[1], 1)
            if position > 0:
                return arg[position + 1 :]
        return None
    if arg.startswith(candidate + ":"):
        return arg[len(candidate) + 1 :]
    return None




def _awk_verdict(base: str, args: list[str]) -> InlineCodeVerdict:
    index = 0
    while index < len(args):
        arg = args[index]
        index += 1

        if arg == "--":
            for item in args[index:]:
                if not item.startswith("-"):
                    return _inline_verdict(
                        base,
                        "operand",
                        item,
                        evidence=f"{base} 的 -- 之后第一个操作数是 awk 程序",
                    )
            return InlineCodeVerdict(
                carries=False,
                interpreter=base,
                program_source=SOURCE_STDIN,
                evidence=f"{base} -- 之后没有程序操作数，程序从标准输入读取",
            )
        if arg in {"-e", "--source"} or arg.startswith("--source="):
            attached = arg.partition("=")[2] if arg.startswith("--source=") else ""
            return _inline_verdict(
                base,
                "-e",
                attached or _next_value(args, index - 1),
                evidence=f"{base} 的 -e / --source 显式在 argv 里携带程序",
            )
        if arg == "-f" or (arg.startswith("-f") and len(arg) > 2) or arg == "--file" or arg.startswith("--file="):
            return InlineCodeVerdict(
                carries=False,
                interpreter=base,
                flag="-f",
                program_source=SOURCE_SCRIPT,
                evidence=f"{base} 的程序来自 -f / --file 指定的文件",
            )
        if _awk_is_value_flag(arg):
            index += 1
            continue
        if not arg.startswith("-"):
            return _inline_verdict(
                base,
                "operand",
                arg,
                evidence=f"{base} 的第一个操作数就是 awk 程序",
            )
    return InlineCodeVerdict(
        carries=False,
        interpreter=base,
        program_source=SOURCE_STDIN,
        evidence=f"{base} 未给出程序操作数，程序从标准输入读取",
    )


_AWK_VALUE_FLAGS = frozenset({"-F", "-v", "--field-separator", "--assign", "--include", "-i", "-l"})


def _awk_is_value_flag(arg: str) -> bool:
    return arg in _AWK_VALUE_FLAGS




def _unknown_program_verdict(base: str, args: list[str]) -> InlineCodeVerdict:
    hint = _inline_hint(args)
    if hint is not None:
        return InlineCodeVerdict(
            carries=None,
            interpreter=base,
            flag=hint,
            evidence=(
                f"{base!r} 不在内联解释器表里，但参数含内联代码标志 {hint!r}；"
                "无法证实它不携带代码，按携带处理（可用 is_inline_code_interpreter 补登记）"
            ),
        )
    return InlineCodeVerdict(
        carries=False,
        interpreter=base,
        evidence=f"{base!r} 不在内联解释器表里，参数中也未见内联代码标志",
    )


def _inline_hint(args: Sequence[str]) -> str | None:
    for arg in args:
        if arg == "--":
            return None
        lowered = arg.lower()
        if lowered in _STRONG_INLINE_HINTS:
            return arg
        for hint in _STRONG_INLINE_HINTS:
            if lowered.startswith(hint) and hint.startswith("--"):
                return arg
    return None




def _nested_verdicts(text: str, dialect: str, depth: int) -> tuple[InlineCodeVerdict, ...]:
    if depth > MAX_NESTING_DEPTH or not text.strip():
        return ()
    try:
        tokens = _split_command_text(text, dialect)
    except ValueError:
        return ()
    return tuple(
        argv_carries_inline_code(group, _depth=depth)
        for group in _split_commands(tokens)
        if group
    )


def _nested_verdicts_for_tokens(
    tokens: Sequence[str], dialect: str, depth: int
) -> tuple[InlineCodeVerdict, ...]:
    if not tokens or depth > MAX_NESTING_DEPTH:
        return ()
    if len(tokens) == 1:
        return _nested_verdicts(tokens[0], dialect, depth)
    return (argv_carries_inline_code(list(tokens), _depth=depth),)


def _split_command_text(text: str, dialect: str) -> list[str]:
    try:
        if dialect == "cmd":
            return [_strip_pair_quotes(token) for token in shlex.split(text, posix=False)]
        return shlex.split(text, posix=True)
    except ValueError as exc:
        raise ValueError(f"无法拆分成 argv：{exc}") from exc


def _strip_pair_quotes(token: str) -> str:
    if len(token) >= 2 and token[0] == token[-1] and token[0] in "\"'":
        return token[1:-1]
    return token


def _split_commands(tokens: Sequence[str]) -> list[list[str]]:
    groups: list[list[str]] = []
    current: list[str] = []
    for token in tokens:
        if token in _COMMAND_SEPARATORS:
            if current:
                groups.append(current)
                current = []
            continue
        current.append(token)
    if current:
        groups.append(current)
    return groups




def carries_inline_code(argv: Sequence[str]) -> bool:
    return argv_carries_inline_code(argv).treated_as_inline


def argv_takes_program_from_stdin(argv: Sequence[str]) -> bool:
    verdict = argv_carries_inline_code(argv)
    return verdict.interpreter is not None and verdict.program_source == SOURCE_STDIN


def flatten_verdicts(verdicts: Iterable[InlineCodeVerdict]) -> tuple[InlineCodeVerdict, ...]:
    flattened: list[InlineCodeVerdict] = []
    for verdict in verdicts:
        flattened.append(verdict)
        flattened.extend(flatten_verdicts(verdict.nested))
    return tuple(flattened)


def inline_code_bodies(argv: Sequence[str]) -> tuple[str, ...]:
    verdicts = flatten_verdicts((argv_carries_inline_code(argv),))
    return tuple(verdict.code for verdict in verdicts if verdict.code)
