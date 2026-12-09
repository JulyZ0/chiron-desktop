from __future__ import annotations

import logging
from typing import Any

from app.tools.registry import registry

logger = logging.getLogger(__name__)

BEST_OF_N_TOOL = "best_of_n"


async def best_of_n(
    task: str,
    candidates: list[dict[str, Any]],
    criteria: str = "",
) -> dict[str, Any]:
    from app.agent.best_of_n import judge_candidates, parse_candidates

    parsed, errors = parse_candidates(candidates)
    if errors:
        return {"error": "invalid candidates: " + "; ".join(errors)}

    from app.config import settings
    from app.tools.context import get_gateway

    gateway = get_gateway()
    if gateway is None:
        return {"error": "no LLM gateway available for judging"}

    judgment = await judge_candidates(
        gateway,
        task=str(task or ""),
        candidates=parsed,
        model=settings.default_model,
        criteria=criteria,
    )
    if not judgment.ok:
        return {
            "error": f"judge failed: {judgment.error}",
            "candidates": [{"label": c.label, "content": c.content} for c in parsed],
        }

    winner = next((c for c in parsed if c.label == judgment.winner), None)
    return {
        "winner": judgment.winner,
        "content": winner.content if winner else "",
        "scores": judgment.scores,
        "rationale": judgment.rationale,
        "count": len(parsed),
        "candidates": [{"label": c.label, "content": c.content} for c in parsed],
    }


registry.register(
    name=BEST_OF_N_TOOL,
    description=(
        "Compare several candidate answers to the SAME task and let an independent judge pick "
        "the best one. Use it when a problem has genuinely different approaches worth comparing "
        "(refactors, bug fixes, design trade-offs): pass 2-6 candidates and the shared task, and "
        "you get the winner plus every candidate's score and rationale. Prefer it over committing "
        "to your first idea when the choice matters."
    ),
    parameters={
        "type": "object",
        "properties": {
            "task": {"type": "string", "description": "The single task all candidates must solve"},
            "criteria": {
                "type": "string",
                "description": "Optional judging criteria (defaults to correctness > clarity > brevity)",
            },
            "candidates": {
                "type": "array",
                "description": "2-6 candidates: [{\"label\": \"A\", \"content\": \"...\"}]",
                "items": {
                    "type": "object",
                    "properties": {
                        "label": {"type": "string", "description": "Optional short label"},
                        "content": {"type": "string", "description": "The candidate answer"},
                    },
                    "required": ["content"],
                },
            },
        },
        "required": ["task", "candidates"],
    },
    handler=best_of_n,
)
