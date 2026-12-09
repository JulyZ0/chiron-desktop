from __future__ import annotations

OUTCOME_OK = "ok"
OUTCOME_ERROR = "error"
OUTCOME_CANCELLED = "cancelled"
OUTCOME_UNKNOWN = "unknown"
OUTCOME_NOT_STARTED = "not_started"

OUTCOMES: frozenset[str] = frozenset(
    {OUTCOME_OK, OUTCOME_ERROR, OUTCOME_CANCELLED, OUTCOME_UNKNOWN, OUTCOME_NOT_STARTED}
)

TAG_PREFIX = "[tool-outcome:"
TAG_SUFFIX = "]"


def tag(outcome: str) -> str:
    if outcome not in OUTCOMES:
        raise ValueError(f"未知的工具结果状态：{outcome!r}（合法值 {sorted(OUTCOMES)}）")
    return f"{TAG_PREFIX}{outcome}{TAG_SUFFIX}"


def with_tag(content: str, outcome: str) -> str:
    body = strip_tag(content)
    return f"{tag(outcome)} {body}".strip()


def strip_tag(content: str) -> str:
    text = str(content or "")
    if text.startswith(TAG_PREFIX):
        end = text.find(TAG_SUFFIX)
        if end != -1:
            return text[end + len(TAG_SUFFIX) :].lstrip()
    return text


def classify(content: object) -> str:
    text = str(content or "")
    if text.startswith(TAG_PREFIX):
        end = text.find(TAG_SUFFIX)
        if end != -1:
            value = text[len(TAG_PREFIX) : end]
            if value in OUTCOMES:
                return value
    return OUTCOME_UNKNOWN


def classify_result(result: object) -> str:
    if isinstance(result, dict):
        explicit = str(result.get("outcome") or "")
        if explicit in OUTCOMES:
            return explicit
        if result.get("cancelled"):
            return OUTCOME_CANCELLED
        if result.get("error"):
            return OUTCOME_ERROR
        if "output" in result or "content" in result:
            return OUTCOME_OK
    return classify(result)


def retryable(outcome: str) -> bool:
    return outcome in {OUTCOME_CANCELLED, OUTCOME_NOT_STARTED}


def needs_human_review(outcome: str) -> bool:
    return outcome == OUTCOME_UNKNOWN
