from __future__ import annotations

HEADING = "## 影子工作区"

_BODY = (
    "你的工作目录是一个**影子工作区**：它是真实项目的一份隔离副本，"
    "你对它的改动**不会自动进入**真实项目。"
)
_RULES = (
    "据此调整你的说法与做法：\n"
    "1. 不要说\"我已经改好了\"——正确说法是\"我在影子里改好了，需要你在工作台点击"
    "「应用」才会落到真实项目\"；\n"
    "2. 用户在文件树里看到的是**真实项目**的旧内容，那不是你改错了；\n"
    "3. 依赖目录与构建产物（`node_modules` / `.venv` / `dist` …）不进影子："
    "需要时在当前工作区里安装或构建；\n"
    "4. 影子共享真实仓库的 `.git`：不要用 `git worktree` / `git gc` / "
    "`git branch -D` / `git checkout` 这类会改到真实仓库或切换上下文的命令。"
)


def render_shadow_workspace() -> str:
    from app.tools.context import get_tool_context

    shadow_root = str(get_tool_context("shadow_root") or "").strip()
    mode = str(get_tool_context("workspace_mode") or "").strip().lower()
    if not shadow_root and mode != "shadow":
        return ""

    lines = [HEADING, _BODY, _RULES]
    if shadow_root:
        lines.insert(1, f'你的工作目录："{shadow_root}"（影子，不是真实项目根）。')
    project = str(get_tool_context("project_root") or "").strip()
    if project:
        lines.append(f'真实项目根："{project}"。你**不要**直接读写它。')

    try:
        from app.isolation_policy import policy_from_context

        policy = policy_from_context()
    except Exception:  # noqa: BLE001 — 策略读不到时省略这两行，不影响主提示
        policy = None
    if policy is not None:
        if policy.isolated_credentials:
            lines.append(
                "凭证隔离已开启：项目里的密钥文件（`.env` / `.npmrc` / 证书…）是"
                "`[redacted]` 占位，真实值不在你的可读范围内；依赖真实密钥的验证跑不了，"
                "把这一点写进结论，不要改密钥文件。"
            )
        if policy.offline:
            lines.append(
                "网络策略 offline：外部网络工具与联网的包管理器命令会被拒绝；"
                "本地缓存/离线构建仍可用。"
            )
        if not policy.git_online:
            lines.append(
                "git 网络命令已关闭：`git clone/fetch/pull/push` 会被拒绝，"
                "本地 git（status/add/commit/log）正常可用；需要联网时让用户开启"
                "`git 网络命令`。"
            )
    return "\n".join(lines)


__all__ = ["HEADING", "render_shadow_workspace"]
