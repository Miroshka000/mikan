"""Errors of the add-on API: RFC 9457 bodies with a machine code in `detail` (see the addons-v3/reference/errors docs)."""

import json

# Codes after which no retry helps: the container must stop and the admin sees the reason.
FATAL_CODES = frozenset({
    "bootstrap_invalid",
    "not_approved",
    "grant_suspended",
    "grant_digest",
    "epoch_stale",
    "api_unsupported",
    "protocol_removed",
    "wrong_listener",
})

TOKEN_CODES = frozenset({"unauthorized", "token_expired"})


class ApiError(Exception):
    """A refusal the caller may handle: scope_denied, interaction_expired, link_host_denied, …"""

    def __init__(self, status: int, code: str, hint: str = "", value: str = ""):
        super().__init__(f"{status} {code}")
        self.status = status
        self.code = code
        self.hint = hint
        self.value = value


class FatalError(Exception):
    """The installation cannot go on with this token or this build."""


class TransportError(Exception):
    """The request did not reach the panel or no answer came back."""


def parse_problem(status: int, body: bytes) -> ApiError:
    try:
        problem = json.loads(body) if body else {}
    except ValueError:
        problem = {}
    if not isinstance(problem, dict):
        problem = {}
    errors = problem.get("errors") or [{}]
    first = errors[0] if isinstance(errors[0], dict) else {}
    return ApiError(
        status=status,
        code=str(problem.get("detail") or f"http_{status}"),
        hint=str(problem.get("hint") or ""),
        # For scope_denied the missing scope lies here (see the addons-v3/reference/errors docs).
        value=str(first.get("value") or ""),
    )
