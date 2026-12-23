"""What the SDK raises. No message has a credential, the address of the panel or a body in it."""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from typing import Any, TypeVar


class AddonError(Exception):
    """Any error of the SDK."""


class ScopeError(AddonError):
    """The grant has no scope of the operation, or the panel has not turned it on. The call was not
    made."""


class UnsupportedError(AddonError):
    """The operation came with a later minor of the addon API than the panel speaks. The call was not
    made."""


class NamedKeyError(AddonError):
    """key= names the key of a call whose scope the admin granted by the event, and the panel would not
    open the object of the event to it. The call was not made."""


class NoAnswer(AddonError):
    """A request without a whole answer: no connection, a cut one, a timeout. The panel may have acted
    on it, unless it was unsent."""

    def __init__(self, reason: str, *, unsent: bool = False) -> None:
        super().__init__(f"no answer of the panel: {reason}")
        self.unsent = unsent


class BadAnswer(AddonError):
    """An answer that is not what the operation gives."""


class Stopped(AddonError):
    """The addon stops, and the time its handlers had is over."""

    def __init__(self) -> None:
        super().__init__("the addon stops")


@dataclass(frozen=True, slots=True, kw_only=True)
class Detail:
    """One entry of a refusal: the field at fault and the value the code speaks of, such as the scope
    of scope_denied."""

    location: str = ""
    message: str = ""
    value: Any = None


class ApiError(AddonError):
    """A refusal of the panel, a problem of RFC 9457. The message leaves the values of errors out: they
    may repeat what the call sent."""

    def __init__(
        self,
        *,
        op: str = "",
        status: int,
        code: str = "",
        title: str = "",
        hint: str = "",
        errors: tuple[Detail, ...] = (),
        retry_after: float = 0,
        temporary: bool = False,
    ) -> None:
        self.op = op  # operationId
        self.status = status
        self.code = code  # of the reference of errors, "" for a refusal without one
        self.title = title
        self.hint = hint
        self.errors = errors
        self.retry_after = retry_after  # seconds the panel asks to wait, 0 when it does not say
        self.temporary = temporary  # the same call may succeed later without a change by anybody
        self.attempt = 1  # which attempt of the call was refused
        said = f"{op or 'the panel answered'}{':' if op else ''} {status}"
        super().__init__(f"{said}{' ' + code if code else ''}{': ' + hint if hint else ''}")


class KvConflict(AddonError):
    """if_absent found a value, or if_version another version: read the value again and decide anew. A
    handler that lets it out gets its event once more."""

    def __init__(self) -> None:
        super().__init__("the key has another value than the write expects")


class Fail(AddonError):
    """The answer to an item with a code of the addon's own: a-z, 0-9, _ and ., up to 64 characters.

    retry tells that the item may succeed later. For an event, which nobody waits an answer of, retry
    has it come again, and without it the event is passed over. The reason goes into the journal alone.
    """

    def __init__(self, code: str, *, retry: bool = False, reason: str = "") -> None:
        super().__init__(f"{code}: {reason}" if reason else code)
        self.code = code
        self.retry = retry


class Unseen(AddonError):
    """An item its handler has not looked at, because of a trouble that is not the item's: an event waits
    until it is over, however long, and no such delivery counts as a try. Any other item is answered as
    after what this is raised from. The message is what the admin reads while the events wait."""

    def __init__(self, message: Mapping[str, str], reason: Exception) -> None:
        super().__init__(f"the handler has not seen the item: {reason}")
        self.message = message


class Refused(AddonError):
    """Why the addon cannot go on until the admin or the author acts. The message is the line for
    stderr, which the admin sees as the reason of the exit."""

    def __init__(self, code: str, hint: str = "") -> None:
        super().__init__(f"mikan: {code}{': ' + hint if hint else ''}")
        self.code = code
        self.hint = hint


class ManifestError(AddonError):
    """The manifest, the archive of the pages or a handler is not what the addon needs to start."""


Found = TypeVar("Found", bound=BaseException)


Chain = Sequence[BaseException]


def chains(err: BaseException, above: Chain = ()) -> list[Chain]:
    """The failures err stands for, each with what it was raised from. There is one, but for a group,
    such as one of asyncio.TaskGroup: each error of it is a failure of its own."""
    chain = [*above]
    at: BaseException | None = err
    while at is not None and all(at is not one for one in chain):
        chain.append(at)
        if isinstance(at, BaseExceptionGroup):
            return [one for each in at.exceptions for one in chains(each, chain)]
        at = at.__cause__
    return [chain]


def first_of(chain: Chain, kind: type[Found]) -> Found | None:
    """The first error of the kind in one failure."""
    return next((err for err in chain if isinstance(err, kind)), None)


def found_in(err: BaseException, kind: type[Found]) -> Found | None:
    """The first error of the kind in any failure of err."""
    return next((found for chain in chains(err) if (found := first_of(chain, kind)) is not None), None)
