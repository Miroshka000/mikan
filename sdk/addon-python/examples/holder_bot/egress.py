"""Requests to outside hosts. They leave only through the host's egress proxy (see the addons-v3/proxy docs):
the proxy allows the manifest's hosts and the admin's `x-mikan-egress` fields, TLS only."""

from urllib.parse import urlsplit

from problems import TransportError
from transport import Request

STATUS_TIMEOUT_S = 10


def probe_status_page(transport, url: str) -> str:
    """Returns "" when the page answers 2xx or 3xx, otherwise a short reason for the admin."""
    if urlsplit(url).scheme != "https":
        # The proxy takes only CONNECT with TLS: a plain http:// URL never gets out.
        return "not https"
    try:
        answer = transport.send(Request("GET", url, {"User-Agent": "mikan-holder-example"},
                                        None, STATUS_TIMEOUT_S, via_egress=True))
    except TransportError as error:
        return str(error)
    return "" if answer.status < 400 else f"HTTP {answer.status}"
