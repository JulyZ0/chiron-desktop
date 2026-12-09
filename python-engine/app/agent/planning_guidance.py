from __future__ import annotations

_HEADER = "## Planning and delegation"

_PLAN_RULE = (
    "- **Plan before you act, when the work needs more than about three steps or "
    "touches more than one file.** Call `todo_write` once with the full list, then keep "
    "the same list current: mark an item `in_progress` when you start it and switch it "
    "to `completed` the moment it is actually done. Do not re-plan on every message and "
    "do not batch several completions into one late update — the list is what you "
    "re-read to know what is still owed."
)

_DELEGATE_RULE = (
    "- **Delegate work that is independent and self-contained.** Use `subagent` for side "
    "quests that would otherwise flood this conversation with material you will not need "
    "afterwards: reading and summarising several files, researching an area you know "
    "nothing about, drafting a document, or a read-only review pass. Give it the goal and "
    "the constraints, not a script. Do **not** delegate work on your own critical path, "
    "work that needs the context you already hold, or a task that is a single tool call — "
    "the handoff costs more than it saves."
)

_BACKGROUND_RULE = (
    "- **Run long commands in the background.** Builds, test suites, dev servers and "
    "anything likely to exceed about 30 seconds should go through `run_in_background` "
    "with the full command instead of blocking the turn. Poll with `job_output(job_id)`, "
    "use `job_list` to recover job ids and status after a long stretch, and call "
    "`job_kill` only when the user asks to stop it or the process is clearly runaway. "
    "Do not background interactive commands that need prompts — they will hang."
)

_FINISH_RULE = (
    "- **A turn is not finished while the list still has `pending` or `in_progress` "
    "items.** If you are blocked, say which item is blocked and what you need, instead of "
    "stopping quietly. Reporting a partial result as if it were complete is worse than "
    "reporting that you stopped."
)

_CONCISE_NOTE = (
    '- Instructions to be brief ("Reply briefly", "be concise", "简短回答") constrain '
    "wording only. They never mean skipping a step you already know the task needs."
)


def render_planning_guidance(
    *, has_todo: bool, has_subagent: bool, has_background: bool = False
) -> str:
    rules: list[str] = []
    if has_todo:
        rules.append(_PLAN_RULE)
    if has_subagent:
        rules.append(_DELEGATE_RULE)
    if has_background:
        rules.append(_BACKGROUND_RULE)
    if not rules:
        return ""
    if has_todo:
        rules.append(_FINISH_RULE)
    rules.append(_CONCISE_NOTE)
    return "\n\n".join([_HEADER, "\n\n".join(rules)])


__all__ = ["render_planning_guidance"]
