"""The journal of an addon, without its credentials: an error of a Telegram framework has the address
of the proxy with the token in it."""

from __future__ import annotations

import logging
import sys
from collections.abc import MutableMapping
from typing import Any

from .secret import redact

NAME = "mikan_addon"

_TRACEBACKS = logging.Formatter()


class _Redacting(logging.Filter):
    """Puts the record together before any handler sees it, and cuts the credentials out."""

    def filter(self, record: logging.LogRecord) -> bool:
        try:
            text = record.getMessage()
        except (TypeError, ValueError):  # the arguments do not fit the line
            text = str(record.msg)
        record.msg, record.args = redact(text), None
        if record.exc_info:
            record.exc_text = _TRACEBACKS.formatException(record.exc_info)
            record.exc_info = None
        if record.exc_text:
            record.exc_text = redact(record.exc_text)
        return True


class Journal(logging.LoggerAdapter):
    """A logger that names at the end of each line what is being handled."""

    def process(self, msg: Any, kwargs: MutableMapping[str, Any]) -> tuple[Any, MutableMapping[str, Any]]:
        if not self.extra:
            return msg, kwargs
        about = " ".join(f"{name}={value}" for name, value in self.extra.items())
        # The line goes through % with the author's arguments.
        return f"{msg} [{about.replace('%', '?')}]", kwargs

    def about(self, **what: Any) -> Journal:
        return Journal(self.logger, {**(self.extra or {}), **what})


def journal(logger: logging.Logger | None) -> Journal:
    """The journal over logger, or over the logger mikan_addon."""
    logger = logger or logging.getLogger(NAME)
    redact_records(logger)
    return Journal(logger, {})


def redact_records(logger: logging.Logger) -> None:
    """Cuts the credentials of the addon out of what is written by logger itself."""
    if not any(isinstance(one, _Redacting) for one in logger.filters):
        logger.addFilter(_Redacting())


def write_to_stderr(journal: Journal) -> None:
    """Has the journal written to stderr, where the host takes it, unless the program has set the
    logging up itself."""
    if journal.logger.hasHandlers():
        return
    handler = logging.StreamHandler(sys.stderr)
    handler.setFormatter(logging.Formatter("%(asctime)s %(levelname)s %(message)s"))
    journal.logger.addHandler(handler)
    if journal.logger.level == logging.NOTSET:
        journal.logger.setLevel(logging.INFO)
