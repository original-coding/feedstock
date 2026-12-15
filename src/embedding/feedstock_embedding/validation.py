"""Request validation for POST /v1/embed.

Validation is done by hand rather than through Pydantic so that error payloads
never echo request content (texts, or the offending values) and so that limits
follow the configured settings.
"""

from __future__ import annotations

from typing import Any, Mapping

from .errors import validation_error

_KNOWN_FIELDS = ("schema_version", "texts")
_MAX_FIELD_NAME_LEN = 128


def _safe_field(name: Any) -> str:
    """Unknown field names are request-controlled; keep them bounded."""
    if isinstance(name, str) and 0 < len(name) <= _MAX_FIELD_NAME_LEN:
        return name
    return "body"


def validate_embed_payload(
    payload: Mapping[str, Any], *, max_batch: int, max_text_len: int
) -> list[str]:
    """Validate a decoded /v1/embed body and return the texts to embed.

    Raises ProblemError(validation.failed) with a field/message list. Messages
    describe the rule, never the submitted value.
    """
    errors: list[dict[str, str]] = []

    for key in payload:
        if key not in _KNOWN_FIELDS:
            errors.append({"field": _safe_field(key), "message": "Unknown field."})

    if "schema_version" not in payload:
        errors.append({"field": "schema_version", "message": "Field is required."})
    else:
        schema_version = payload["schema_version"]
        if not isinstance(schema_version, str):
            errors.append({"field": "schema_version", "message": 'Must be the string "1".'})
        elif schema_version != "1":
            errors.append(
                {"field": "schema_version", "message": 'Unsupported schema_version; expected "1".'}
            )

    texts: list[str] | None = None
    if "texts" not in payload:
        errors.append({"field": "texts", "message": "Field is required."})
    else:
        raw_texts = payload["texts"]
        if not isinstance(raw_texts, list):
            errors.append({"field": "texts", "message": "Must be an array of strings."})
        else:
            texts = []
            if len(raw_texts) == 0:
                errors.append({"field": "texts", "message": "Must contain at least 1 text."})
            elif len(raw_texts) > max_batch:
                errors.append(
                    {"field": "texts", "message": f"Must contain at most {max_batch} texts."}
                )
            for index, item in enumerate(raw_texts):
                field = f"texts[{index}]"
                if not isinstance(item, str):
                    errors.append({"field": field, "message": "Must be a string."})
                    continue
                if len(item) == 0:
                    errors.append({"field": field, "message": "Must not be empty."})
                elif len(item) > max_text_len:
                    errors.append(
                        {
                            "field": field,
                            "message": f"Must be at most {max_text_len} characters.",
                        }
                    )
                else:
                    texts.append(item)

    if errors or texts is None:
        raise validation_error(errors)
    return texts
