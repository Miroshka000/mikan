"""The settings of the addon: what the admin saved in the form of the manifest, and what the addon says
of them (spec §9.3)."""

from __future__ import annotations

import asyncio
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass, field
from typing import Any, Literal

from . import jsontext
from .client import Calls
from .gen.api import OPERATIONS, Call

_GET = OPERATIONS["get-addon-settings"]


@dataclass(frozen=True, slots=True, kw_only=True)
class Problem:
    """Something wrong with a value, which the admin sees at its field."""

    code: str  # the addon's own: a-z, 0-9, _ and ., up to 64 characters
    message: Mapping[str, str] = field(default_factory=dict)  # a plain text up to 500 characters by language, ru and en
    field: str = ""  # a field of the form by its name, "" for the whole form; the last here, as it hides dataclasses.field

    def to_json(self) -> dict[str, Any]:
        return {"field": self.field, "code": self.code, **({"message": dict(self.message)} if self.message else {})}


@dataclass(frozen=True, slots=True, kw_only=True)
class CheckResult:
    """The answer to the button Check: warn tells that the addon works, and something is not right."""

    status: Literal["ok", "warn", "fail"]
    problems: Sequence[Problem] = ()

    def to_json(self) -> dict[str, Any]:
        return {"status": self.status, **({"problems": [one.to_json() for one in self.problems]} if self.problems else {})}


@dataclass(frozen=True, slots=True)
class Saved:
    """The settings as the panel gives them. A field the admin left empty is not among the values."""

    values: Mapping[str, Any] = field(default_factory=dict)
    secrets: Mapping[str, Any] = field(default_factory=dict)


class Settings:
    """The settings in force: ctx.settings.bonus_days or ctx.settings["bonus_days"], None for a field
    without a value. A name the form of the manifest does not have is an error: a misspelled one must
    not read as an empty field. The default of the manifest is what the form suggests to the admin, and
    is no value until he saves it."""

    __slots__ = ("_form", "_now")

    def __init__(self, form: Mapping[str, Any], now: Callable[[], Saved]) -> None:
        self._form = form
        self._now = now

    def __getitem__(self, name: str) -> Any:
        if name not in self._form:
            raise KeyError(f"the settings of the manifest have no field {name}")
        value = self._now().values.get(name)
        # 7.0 is a whole number for the panel too.
        if self._form[name].get("type") == "integer" and isinstance(value, float) and value.is_integer():
            return int(value)
        return value

    def __getattr__(self, name: str) -> Any:
        if name.startswith("_"):  # of Python itself, such as those copy looks for
            raise AttributeError(name)
        try:
            return self[name]
        except KeyError as err:
            raise AttributeError(err.args[0]) from None

    def get(self, name: str, default: Any = None) -> Any:
        """The value of a field, or default for one without."""
        value = self[name]
        return default if value is None else value

    def secret_set(self, name: str) -> bool:
        """Whether the admin has entered a secret of the manifest."""
        return bool(jsontext.fields(self._now().secrets.get(name)).get("set"))


class SettingsStore:
    """Keeps the settings in force. They are read once and then after each change, which the panel
    tells by settings.changed."""

    def __init__(self, form: Mapping[str, Any], *, needed: bool) -> None:
        self._form = form
        self._needed = needed  # the addon has a form or secrets: there is something to read
        self._saved = Saved()
        self._read = -1  # the change the values are of
        self._change = 0
        self._reading = asyncio.Lock()

    def forget(self) -> None:
        """Has the next handler read the settings anew."""
        self._change += 1

    async def load(self, calls: Calls) -> Settings:
        """The settings as they are now, for one handler: they do not change under it."""
        if self._needed:
            async with self._reading:
                if self._read != self._change:
                    change = self._change  # a reading that began before a change may have missed it
                    said = jsontext.fields(await calls.json(Call(op=_GET)))
                    self._saved = Saved(jsontext.fields(said.get("values")), jsontext.fields(said.get("secrets")))
                    self._read = change
        saved = self._saved
        return Settings(self._form, lambda: saved)

    def current(self) -> Settings:
        """The settings in force whenever they are looked at."""
        return Settings(self._form, lambda: self._saved)
