"""The way out of the addon to the hosts of its egress."""

from __future__ import annotations

import os

import httpx2

# The limits of one step of a request, whose whole time is the caller's to bound.
_TIMEOUT = httpx2.Timeout(30.0, connect=10.0)


def outside() -> httpx2.AsyncClient:
    """The client for the hosts of egress: through the proxy of the environment, which is the only way
    out of a container. The panel is never asked through it."""
    return httpx2.AsyncClient(trust_env=True, timeout=_TIMEOUT)


def has_proxy() -> bool:
    return bool(os.environ.get("HTTPS_PROXY") or os.environ.get("https_proxy"))
