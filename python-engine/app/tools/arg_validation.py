from __future__ import annotations

import json
import logging
from typing import Any

logger = logging.getLogger(__name__)

MAX_REPORTED_ERRORS = 5


def _pointer(error: Any) -> str:
    parts: list[str] = []
    for segment in error.absolute_path:
        if isinstance(segment, int):
            if parts:
                parts[-1] = f"{parts[-1]}[{segment}]"
            else:
                parts.append(f"[{segment}]")
        else:
            parts.append(str(segment))
    return ".".join(parts)


def _missing_properties(error: Any) -> list[str]:
    names = getattr(error, "validator_value", None)
    instance = getattr(error, "instance", None)
    if not isinstance(names, list) or not isinstance(instance, dict):
        return []
    return [str(n) for n in names if isinstance(str(n), str) and n not in instance]


def describe_error(error: Any) -> str:
    parent = _pointer(error)
    if error.validator == "required":
        missing = _missing_properties(error)
        if missing:
            return ", ".join(
                f"{parent + '.' if parent else ''}{name}: required field is missing"
                for name in missing
            )
    location = parent or "<arguments>"
    return f"{location}: {error.message}"


def _coerce_value(value: Any, target: Any) -> Any:
    if not isinstance(value, str):
        return value
    if target == "integer":
        text = value.strip()
        if text and (text.lstrip("+-").isdigit()):
            try:
                return int(text)
            except ValueError:
                return value
        return value
    if target == "number":
        text = value.strip()
        if not text:
            return value
        try:
            return float(text)
        except ValueError:
            return value
    if target == "boolean":
        lowered = value.strip().lower()
        if lowered in ("true", "yes", "1"):
            return True
        if lowered in ("false", "no", "0"):
            return False
        return value
    if target in ("object", "array"):
        text = value.strip()
        if not text or text[0] not in ("{", "["):
            return value
        try:
            parsed = json.loads(text)
        except (ValueError, TypeError):
            return value
        expected = dict if target == "object" else list
        return parsed if isinstance(parsed, expected) else value
    return value


def _declared_type(schema: Any) -> Any:
    if not isinstance(schema, dict):
        return None
    declared = schema.get("type")
    if isinstance(declared, list):
        for item in declared:
            if item != "null":
                return item
        return None
    return declared if isinstance(declared, str) else None


def coerce_params(params: dict[str, Any], schema: Any) -> dict[str, Any]:
    if not isinstance(schema, dict) or not isinstance(params, dict):
        return params
    properties = schema.get("properties")
    if not isinstance(properties, dict) or not properties:
        return params
    additional = schema.get("additionalProperties")
    coerced: dict[str, Any] = {}
    for key, value in params.items():
        spec = properties.get(key)
        if spec is None:
            coerced[key] = _coerce_value(value, _declared_type(additional))
            continue
        expected = _declared_type(spec)
        value = _coerce_value(value, expected)
        if expected == "object" and isinstance(value, dict):
            value = coerce_params(value, spec)
        elif expected == "array" and isinstance(value, list):
            items = spec.get("items")
            if isinstance(items, dict):
                item_type = _declared_type(items)
                value = [
                    coerce_params(item, items)
                    if item_type == "object" and isinstance(item, dict)
                    else _coerce_value(item, item_type)
                    for item in value
                ]
        coerced[key] = value
    return coerced


def validate_params(params: dict[str, Any], schema: Any) -> list[str]:
    if not isinstance(schema, dict) or not schema:
        return []
    if schema.get("type") not in ("object", None):
        return []
    try:
        from jsonschema import Draft7Validator
        from jsonschema.exceptions import SchemaError

        validator = Draft7Validator(schema)
    except SchemaError as exc:
        logger.warning("tool parameter schema is invalid, skipping validation: %s", exc)
        return []
    except Exception as exc:  # noqa: BLE001 - 校验器不可用不该让工具不可用
        logger.warning("could not build schema validator, skipping validation: %s", exc)
        return []

    errors: list[str] = []
    try:
        for error in sorted(
            validator.iter_errors(params), key=lambda e: list(e.absolute_path)
        ):
            described = describe_error(error)
            if described and described not in errors:
                errors.append(described)
            if len(errors) >= MAX_REPORTED_ERRORS:
                break
    except Exception as exc:  # noqa: BLE001 - 校验器不可用不该让工具不可用
        logger.warning("schema validation aborted, skipping validation: %s", exc)
        return []
    return errors


def prepare_params(
    tool_name: str, params: dict[str, Any], schema: Any
) -> tuple[dict[str, Any], list[str]]:
    if not isinstance(params, dict):
        return {}, ["arguments: expected a JSON object"]
    normalized = coerce_params(params, schema)
    return normalized, validate_params(normalized, schema)


def format_errors(tool_name: str, errors: list[str]) -> str:
    if not errors:
        return ""
    joined = "; ".join(errors)
    return (
        f"Invalid arguments for tool '{tool_name}': {joined}. "
        "Fix these fields and call the tool again."
    )
