"""Run by TestSDKPyRuns next to a client whose API is named with reserved words."""

import asyncio
from datetime import UTC, datetime

from .api import Areas, CreateThingRequest, Part, Raw, Thing

THING = {"id": 1, "state": "a later one", "tags": ["x", None], "till": "2027-01-01T00:00:00.123456789Z", "later": {}, "part": {"weight": 1, "icon": "AAE="}}


class Panel:
    answer = None

    async def json(self, call):
        self.call = call
        return self.answer

    async def raw(self, call):
        return Raw(headers={}, body=b"png")

    async def send(self, call):
        self.call = call


def refused(kind, run):
    try:
        run()
    except kind:
        return True
    return False


async def main():
    panel = Panel()
    api = Areas(panel)

    # What is closed or absent is None, what is unknown is passed over.
    panel.answer = [THING]
    [thing] = await api.things.list_things(hidden=False, limit=0, state="", from_="a", default="b", key_="c")
    assert panel.call.query == {"hidden": "false", "limit": "0", "from": "a", "default": "b", "key": "c"}, panel.call.query
    assert (thing.name, thing.parent, thing.state) == (None, None, "a later one")
    assert thing.till == datetime(2027, 1, 1, 0, 0, 0, 123456, UTC) and thing.part.icon == b"\0\1"

    # An absent field is not sent, an empty list is; a time needs its zone.
    panel.answer = THING
    till = datetime(2027, 1, 1, tzinfo=UTC)
    await api.things.create_thing(CreateThingRequest(name="n", tags=[], till=till, part=Part(weight=1, from_="f", icon=b"\0\1")), key="one")
    sent = {"name": "n", "tags": [], "till": "2027-01-01T00:00:00+00:00", "part": {"weight": 1, "from": "f", "icon": "AAE="}}
    assert panel.call.body == sent and panel.call.key == "one", panel.call
    assert refused(ValueError, lambda: CreateThingRequest(name="n", tags=[], till=datetime(2027, 1, 1)).to_json())
    assert refused(TypeError, lambda: CreateThingRequest(name="n"))

    panel.answer = {"one": {"weight": 2}}
    assert (await api.things.grant_thing(7))["one"].weight == 2
    assert panel.call.path == ("7",) and panel.call.body is None
    await api.things.delete(7)
    await api.things.put_thing_image(7, b"png")
    assert panel.call.body == b"png"

    panel.answer = {"weight": 1}
    await api.accounts.act_account("acc")
    await api.thing_parts.update_part(1, "wheel", Part(weight=1, from_="f"))
    assert panel.call.path == ("1", "wheel")

    # An answer that is no object is an error and never an empty value.
    for panel.answer in (None, [], "text"):
        assert refused(ValueError, lambda: Thing.from_json(panel.answer))
        try:
            await api.things.get_thing(1)
        except ValueError:
            continue
        raise AssertionError(panel.answer)


asyncio.run(main())
