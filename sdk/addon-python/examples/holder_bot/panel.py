"""The add-on API client: bootstrap → mat_, refresh, retries and error codes (see the addons-v3/runtime and addons-v3/reference/errors docs)."""

import json
import logging
import threading
import time
from dataclasses import dataclass

import config
from credentials import Secret
from problems import FATAL_CODES, TOKEN_CODES, ApiError, FatalError, TransportError, parse_problem
from transport import Request

log = logging.getLogger("panel")

MAX_ATTEMPTS = 4
MAX_RETRY_AFTER_S = 30
REQUEST_TIMEOUT_S = 15
# The session is renewed at 2/3 of its life, so a slow request never carries a dead token (see the addons-v3/runtime docs).
REFRESH_SHARE = 2 / 3


@dataclass
class Reply:
    status: int
    data: dict


class PanelClient:
    def __init__(self, transport, api_base: str, bootstrap: Secret, stopping: threading.Event):
        self._transport = transport
        self._api_base = api_base
        self._bootstrap = bootstrap
        self._stopping = stopping
        self._identity = config.read_identity()
        self._token = Secret("")
        self._refresh_at = 0.0
        self.grant: dict = {}
        self.inbox_wait_ms = 25000

    # --- session -----------------------------------------------------------------

    def handshake(self) -> dict:
        """POST /api/v1/addon/session with the bootstrap file's mab_ (see the addons-v3/runtime docs)."""
        body = {"sdk": config.SDK_NAME, "addon_api": config.ADDON_API,
                "ref": self._identity.ref, "version": self._identity.version, "features": []}
        headers = {"Authorization": "Bootstrap " + self._bootstrap.reveal()}
        answer = self._send("POST", "/api/v1/addon/session", body, headers, timeout=REQUEST_TIMEOUT_S)
        if answer.status == 429 or answer.status >= 500:
            # The panel is restarting or busy: the caller waits and tries again.
            raise TransportError(f"handshake: HTTP {answer.status}")
        if answer.status != 200:
            raise FatalError(f"handshake refused: {parse_problem(answer.status, answer.body).code}")
        session = json.loads(answer.body)
        self._token = Secret(session["token"])
        self._refresh_at = time.monotonic() + session.get("expires_in", 900) * REFRESH_SHARE
        self.grant = session.get("grant", {})
        self.inbox_wait_ms = session.get("inbox", {}).get("max_wait_ms", self.inbox_wait_ms)
        return session

    def run_refresher(self) -> None:
        """Renews the session in the background; requests only read the current token."""
        while not self._stopping.wait(max(1.0, self._refresh_at - time.monotonic())):
            try:
                self.handshake()
            except TransportError as error:
                log.warning("session refresh failed, retrying: %s", error)
                self._refresh_at = time.monotonic() + 5

    def can(self, scope: str) -> bool:
        """Answers from the handshake's grant, without a request (see the addons-v3/runtime docs)."""
        return any(item.get("scope") == scope for item in self.grant.get("scopes", []))

    # --- calls -------------------------------------------------------------------

    def call(self, method: str, path: str, body: dict | None = None, *,
             interaction: str | None = None, idempotency_key: str | None = None,
             timeout: float = REQUEST_TIMEOUT_S) -> Reply:
        # Without a key a lost answer cannot be told from a lost request, so only reads and
        # keyed changes are sent again after a network failure (see the addons-v3/runtime docs).
        resendable = method == "GET" or idempotency_key is not None
        refreshed = False
        for attempt in range(1, MAX_ATTEMPTS + 1):
            headers = self._headers(interaction, idempotency_key)
            try:
                answer = self._send(method, path, body, headers, timeout)
            except TransportError:
                if not resendable or attempt == MAX_ATTEMPTS:
                    raise
                self._pause(2 ** attempt)
                continue
            if answer.status < 300:
                return Reply(answer.status, json.loads(answer.body) if answer.body else {})
            problem = parse_problem(answer.status, answer.body)
            if problem.code in FATAL_CODES:
                raise FatalError(f"{problem.code}: {problem.hint}")
            if problem.code in TOKEN_CODES and not refreshed:
                refreshed = True
                self.handshake()
                continue
            if _retryable(answer.status, problem.code) and attempt < MAX_ATTEMPTS:
                self._pause(_retry_after(answer, attempt))
                continue
            raise problem
        raise ApiError(0, "attempts_exhausted")

    def _headers(self, interaction: str | None, idempotency_key: str | None) -> dict:
        headers = {"Authorization": "Bearer " + self._token.reveal()}
        if interaction:
            headers["Mikan-Interaction"] = interaction
        if idempotency_key:
            # A repeat with the same key returns the stored answer, so retries below are safe.
            headers["Idempotency-Key"] = idempotency_key
        return headers

    def _send(self, method, path, body, headers, timeout):
        payload = None
        if body is not None:
            payload = json.dumps(body, ensure_ascii=False).encode()
            headers = {**headers, "Content-Type": "application/json"}
        return self._transport.send(Request(method, self._api_base + path, headers, payload, timeout))

    def _pause(self, seconds: float) -> None:
        self._stopping.wait(seconds)


def _retryable(status: int, code: str) -> bool:
    # rate_limited passes in a second; budget_exhausted waits for the next day, so it is
    # returned to the caller. idempotency_in_progress: the first request with this key still
    # runs. 5xx is the panel restarting.
    return code in ("rate_limited", "idempotency_in_progress") or status >= 500


def _retry_after(answer, attempt: int) -> float:
    header = {k.lower(): v for k, v in answer.headers.items()}.get("retry-after", "")
    if header.isdigit():
        return min(int(header), MAX_RETRY_AFTER_S)
    return min(2 ** attempt, MAX_RETRY_AFTER_S)
