from __future__ import annotations

from app.tools.context import get_tool_context

_VALUE_OPTIONS: frozenset[str] = frozenset(
    {
        "-C",
        "-c",
        "--git-dir",
        "--work-tree",
        "--namespace",
        "--exec-path",
        "--config",
        "--config-env",
        "--super-prefix",
        "--upload-pack",
        "--receive-pack",
    }
)

_DESTRUCTIVE: dict[str, str] = {
    "worktree": "影子本身就是一个 linked worktree，增删 worktree 会改真实仓库的 .git/worktrees",
    "gc": "会重写真实仓库的对象库，并可能回收影子正在引用的对象",
    "prune": "会删除真实仓库的对象/refs 记录",
    "repack": "会重写真实仓库的对象库",
    "filter-branch": "会重写真实仓库历史",
    "update-ref": "会直接改真实仓库的 refs",
    "symbolic-ref": "会改 HEAD/refs 指向",
    "checkout": "切换分支后 apply 的内容可能来自另一个分支的上下文",
    "switch": "切换分支后 apply 的内容可能来自另一个分支的上下文",
    "reset": "会移动影子 HEAD 并丢弃工作区状态，apply 的基准随之失效",
    "stash": "stash 写的是真实仓库共享的 refs/stash",
    "submodule": "子模块操作会改真实仓库的工作区与配置",
    "clean": "会删掉影子里的未跟踪文件（含密钥占位），使 base manifest 与磁盘脱节",
}

_DESTRUCTIVE_FLAGS: tuple[tuple[str, frozenset[str], str], ...] = (
    (
        "branch",
        frozenset({"-d", "-D", "-m", "-M", "-c", "-C", "--delete", "--move", "--copy", "--force"}),
        "会改真实仓库的分支 refs",
    ),
    (
        "tag",
        frozenset({"-d", "--delete", "-f", "--force", "-a", "-s", "-u"}),
        "会改真实仓库的 tag refs",
    ),
    (
        "remote",
        frozenset({"add", "remove", "rm", "set-url", "rename", "prune", "set-head"}),
        "会改真实仓库的 remote 配置（含凭据 URL）",
    ),
)

_CREDENTIAL_SENSITIVE: dict[str, str] = {
    "show": "能直接读历史里的 blob（`git show HEAD:.env` 绕过影子里的占位文件）",
    "cat-file": "能直接读对象库里的历史内容",
    "config": "能读到仓库配置（remote URL 里可能带 token）",
    "reflog": "能读到历史操作与提交内容",
}

_PATCH_FLAGS: frozenset[str] = frozenset(
    {
        "-p",
        "--patch",
        "-u",
        "--full-diff",
        "--binary",
        "--word-diff",
        "-U",
    }
)

_REVISION_MARKERS: tuple[str, ...] = ("~", "^", "..", "@{")

_PREFIX = "shadow_git_denied: "


def shadow_active() -> bool:
    raw = get_tool_context("shadow_root")
    if raw and str(raw).strip():
        return True
    mode = str(get_tool_context("workspace_mode") or "").strip().lower()
    return mode == "shadow"


def split_subcommand(argv: list[str]) -> tuple[str, list[str]]:
    index = 0
    items = list(argv)
    while index < len(items):
        token = items[index]
        if token == "--":
            index += 1
            break
        if token.startswith("-"):
            if token in _VALUE_OPTIONS:
                index += 2
                continue
            index += 1
            continue
        return token, items[index + 1 :]
    if index < len(items):
        return items[index], items[index + 1 :]
    return "", []


def _looks_like_revision(arg: str) -> bool:
    if any(marker in arg for marker in _REVISION_MARKERS):
        return True
    stripped = arg.strip()
    return len(stripped) >= 7 and all(ch in "0123456789abcdefABCDEF" for ch in stripped)


def _denial_text(hit: str, reason: str) -> str:
    return (
        f"{_PREFIX}`git {hit}` is not allowed inside a shadow workspace — {reason}. "
        "影子共享真实仓库的 .git，请改用文件工具或直接修改工作区文件；"
        "需要这类操作时请在真实项目里自行执行"
    )


def _destructive_reason(subcommand: str, args: list[str]) -> str | None:
    reason = _DESTRUCTIVE.get(subcommand)
    if reason:
        return _denial_text(subcommand, reason)
    for name, flags, flag_reason in _DESTRUCTIVE_FLAGS:
        if subcommand != name:
            continue
        for arg in args:
            if arg in flags or any(
                arg.startswith(flag + "=") for flag in flags if len(flag) > 2
            ):
                return _denial_text(f"{subcommand} {arg}", flag_reason)
    return None


def _credential_reason(subcommand: str, args: list[str]) -> str | None:
    reason = _CREDENTIAL_SENSITIVE.get(subcommand)
    if reason:
        return (
            f"{_PREFIX}`git {subcommand}` is blocked while credential policy is isolated — "
            f"{reason}. 切换会话凭证策略为 standard 才能读仓库历史/配置"
        )
    if subcommand in {"log", "diff"}:
        for arg in args:
            if arg in _PATCH_FLAGS or arg.startswith(("--patch", "--word-diff", "-U")):
                return (
                    f"{_PREFIX}`git {subcommand} {arg}` can print committed file content, "
                    "which bypasses the redacted secret files in the shadow. "
                    "切换会话凭证策略为 standard 才能读仓库历史/配置"
                )
            if _looks_like_revision(arg):
                return (
                    f"{_PREFIX}`git {subcommand} {arg}` targets a historical commit whose blob "
                    "may still contain real secrets. "
                    "切换会话凭证策略为 standard 才能读仓库历史/配置"
                )
    return None


def shadow_git_denial(
    argv: list[str], *, isolated_credentials: bool | None = None
) -> str | None:
    if not argv or not shadow_active():
        return None
    if isolated_credentials is None:
        from app.isolation_policy import policy_from_context

        isolated_credentials = policy_from_context().isolated_credentials
    subcommand, rest = split_subcommand(argv)
    if not subcommand:
        return None
    blocked = _destructive_reason(subcommand, rest)
    if blocked:
        return blocked
    if isolated_credentials:
        return _credential_reason(subcommand, rest)
    return None


WHOLE_TREE_ADD_FLAGS = frozenset({"-A", "--all", "--no-ignore-removal", ":/"})


def stages_whole_tree(argv: list[str]) -> bool:
    subcommand, rest = split_subcommand(argv)
    if subcommand != "add":
        return False
    for token in rest:
        if token == "--":
            continue
        if token in WHOLE_TREE_ADD_FLAGS or token == ".":
            return True
        if token.startswith("-") and not token.startswith("--") and "A" in token[1:]:
            return True
    return False
