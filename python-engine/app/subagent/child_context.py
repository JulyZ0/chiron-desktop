from __future__ import annotations

from dataclasses import dataclass
from typing import Any

CONTEXT_TAG = "child-context"

SANDBOX_READ_ONLY = "read-only"
SANDBOX_WORKSPACE_WRITE = "workspace-write"
SANDBOX_DANGER_FULL_ACCESS = "danger-full-access"

HEADING_WORKING_DIRECTORY = "## 工作目录"
HEADING_SANDBOX_POLICY = "## 文件与执行策略"
HEADING_APPROVAL_POLICY = "## 审批模式"
HEADING_IDENTITY = "## 你的身份与范围"
HEADING_DELEGATION = "## 委派与返回"

SLOT_WORKING_DIRECTORY = "working_directory"
SLOT_SANDBOX = "sandbox"
SLOT_APPROVAL = "approval"
SLOT_IDENTITY = "identity"
SLOT_DELEGATION = "delegation"

SLOT_ORDER: tuple[tuple[int, str], ...] = (
    (100, SLOT_WORKING_DIRECTORY),
    (110, SLOT_SANDBOX),
    (115, SLOT_APPROVAL),
    (120, SLOT_IDENTITY),
    (125, SLOT_DELEGATION),
)

SLOT_HEADINGS: dict[str, str] = {
    SLOT_WORKING_DIRECTORY: HEADING_WORKING_DIRECTORY,
    SLOT_SANDBOX: HEADING_SANDBOX_POLICY,
    SLOT_APPROVAL: HEADING_APPROVAL_POLICY,
    SLOT_IDENTITY: HEADING_IDENTITY,
    SLOT_DELEGATION: HEADING_DELEGATION,
}

RETURN_GUIDANCE = (
    "**返回方式**：你的最终回复就是交付物 —— 写成自包含的结论（结论、依据、改动位置、"
    "未完成项），父 Agent 只能看到它，看不到你的过程记录。"
    "如果你有向父 Agent 发消息或写共享状态的通道：发送成功 ≠ 对方已处理"
    "（对方可能还没读到）；发消息也不结束你的回合 —— 只有给出最终回复才算交付。"
)


@dataclass(frozen=True)
class SandboxState:

    mode: str = SANDBOX_WORKSPACE_WRITE
    writable_paths: tuple[str, ...] = ()
    isolation_level: str = ""


@dataclass(frozen=True)
class ApprovalState:

    prompts_enabled: bool = True
    tools_mode: str = "auto"


@dataclass(frozen=True)
class ChildIdentity:

    run_id: str = ""
    parent_agent_id: str = ""
    current_depth: int = 0
    max_depth: int = 0
    read_only: bool = False
    remaining: int | None = None
    display_name: str = ""


def remaining_levels(current_depth: int, max_depth: int) -> int:
    return max(0, int(max_depth) - int(current_depth))


def _isolation_level() -> str:
    try:
        from app.isolation import resolve_level

        return str(resolve_level().effective.value)
    except Exception:  # noqa: BLE001 - 隔离信息是增强，读不到不该让派发失败
        return ""


def read_sandbox_state(read_only: bool) -> SandboxState:
    from app.tools.sandbox import workspace_dir

    if read_only:
        return SandboxState(mode=SANDBOX_READ_ONLY, isolation_level=_isolation_level())

    root = str(workspace_dir())
    return SandboxState(
        mode=SANDBOX_WORKSPACE_WRITE,
        writable_paths=(root,) if root else (),
        isolation_level=_isolation_level(),
    )


def read_approval_state(tools_mode: Any, unattended: bool) -> ApprovalState:
    from app.agent.guards import SESSION_MODE_YOLO, resolve_tools_mode

    mode = resolve_tools_mode(tools_mode)
    return ApprovalState(
        prompts_enabled=(mode != SESSION_MODE_YOLO) and not unattended,
        tools_mode=mode,
    )




def _render_working_directory(working_directory: str) -> str:
    path = (working_directory or "").strip()
    if not path:
        return f"{HEADING_WORKING_DIRECTORY}\n工作目录未知；调用文件工具时使用相对路径，不要猜测绝对路径。"
    return (
        f"{HEADING_WORKING_DIRECTORY}\n"
        f'你的工作目录是 "{path}"。相对路径以它为根；不要假设工作区之外的目录可写。'
    )


def _render_sandbox(sandbox: SandboxState) -> str:
    lines = [HEADING_SANDBOX_POLICY]
    if sandbox.mode == SANDBOX_READ_ONLY:
        lines.append("模式：read-only（只读）。")
        lines.append(
            "不要仅凭\"只读\"就认定自己不能开工：读文件、搜索、grep、outline 等只读工具要"
            "**正常调用**；写文件与执行命令会被**拒绝**。被拒绝时不要重试同一个调用，"
            "把限制写进结论。"
        )
    elif sandbox.mode == SANDBOX_DANGER_FULL_ACCESS:
        lines.append("模式：danger-full-access。")
        lines.append("不限制文件修改与命令执行；系统约束、参数级硬拦截与审批仍然生效。")
    else:
        lines.append("模式：workspace-write（可写）。")
        if sandbox.writable_paths:
            paths = "、".join(f'"{p}"' for p in sandbox.writable_paths)
            lines.append(f"可写路径：{paths}。只有这些路径下的修改会生效；路径外会被拒绝。")
        else:
            lines.append("可写路径：当前工作区。路径外会被拒绝。")
    if sandbox.isolation_level:
        lines.append(f"实际隔离档位：{sandbox.isolation_level}。")
    return "\n".join(lines)


def _render_approval(approval: ApprovalState) -> str:
    lines = [HEADING_APPROVAL_POLICY]
    if approval.prompts_enabled:
        lines.append(f"tools_mode={approval.tools_mode}：写文件 / 执行命令等操作需要用户确认。")
        lines.append(
            "审批是 fail-closed：等待超时、被拒绝或没有可用的应答者时，一律按失败处理，"
            "不要假定\"应该已经批准\"，也不要空等。"
        )
    elif approval.tools_mode == "yolo":
        lines.append("tools_mode=yolo：本会话不弹审批。")
        lines.append(
            "不要请求批准：需要写或执行时直接做（参数级硬拦截仍然生效）。"
            "被自动拒绝的操作不要重试。"
        )
    else:
        lines.append(f"tools_mode={approval.tools_mode}：本次派发无人值守，没有人能应答审批。")
        lines.append(
            "审批会被自动拒绝：不要请求批准；需要写或执行时直接做，被自动拒绝的操作不要重试。"
        )
    return "\n".join(lines)


def _render_identity(identity: ChildIdentity) -> str:
    who = []
    if identity.run_id:
        who.append(f"run={identity.run_id}")
    if identity.parent_agent_id:
        who.append(f"父会话={identity.parent_agent_id}")
    if identity.display_name:
        who.append(f"任务名={identity.display_name}")
    suffix = f"（{'，'.join(who)}）" if who else ""
    lines = [
        HEADING_IDENTITY,
        f"你是父 Agent 派发的子 Agent{suffix}。",
        "你的权限范围（工具面、只读 / 可写、审批模式）在启动时就固定了，会话内**无法**扩大。",
        "被拒绝的操作不要重试 —— 把结论做完整，把限制说明白，让派发你的 Agent 处理。",
    ]
    return "\n".join(lines)


def _render_delegation(identity: ChildIdentity) -> str:
    remaining = (
        identity.remaining
        if identity.remaining is not None
        else remaining_levels(identity.current_depth, identity.max_depth)
    )
    depth = f"当前深度 {identity.current_depth}/{identity.max_depth}，剩余 {remaining} 层可继续委派。"
    lines = [HEADING_DELEGATION, depth]
    if remaining <= 0:
        lines.append(
            "不要调用 subagent 工具：直接自己完成；确实需要拆分时，先把可独立执行的部分做完。"
        )
    else:
        lines.append("需要时可把独立的子任务再派发；否则直接完成。")
    return "\n".join(lines)


def build_child_context(
    *,
    working_directory: str,
    sandbox: SandboxState,
    approval: ApprovalState,
    identity: ChildIdentity,
) -> str:
    renderers = {
        SLOT_WORKING_DIRECTORY: lambda: _render_working_directory(working_directory),
        SLOT_SANDBOX: lambda: _render_sandbox(sandbox),
        SLOT_APPROVAL: lambda: _render_approval(approval),
        SLOT_IDENTITY: lambda: _render_identity(identity),
        SLOT_DELEGATION: lambda: _render_delegation(identity),
    }
    sections = [renderers[key]() for _number, key in sorted(SLOT_ORDER, key=lambda item: item[0])]
    body = "\n\n".join(sections)
    return f"<{CONTEXT_TAG}>\n{body}\n</{CONTEXT_TAG}>"


__all__ = [
    "CONTEXT_TAG",
    "HEADING_APPROVAL_POLICY",
    "HEADING_DELEGATION",
    "HEADING_IDENTITY",
    "HEADING_SANDBOX_POLICY",
    "HEADING_WORKING_DIRECTORY",
    "RETURN_GUIDANCE",
    "SANDBOX_DANGER_FULL_ACCESS",
    "SANDBOX_READ_ONLY",
    "SANDBOX_WORKSPACE_WRITE",
    "SLOT_HEADINGS",
    "SLOT_ORDER",
    "ApprovalState",
    "ChildIdentity",
    "SandboxState",
    "build_child_context",
    "read_approval_state",
    "read_sandbox_state",
    "remaining_levels",
]
