"""What the bot does for a subscriber: the menu, the purchase and the link of a subscription."""

from dataclasses import dataclass
from typing import Any

from mikan_addon import Ctx
from mikan_addon.gen.api import AddonInvoiceInputBody, Offer

import screens
from settings import welcome_of
from telegram import Telegram


@dataclass(frozen=True, slots=True)
class Turn:
    """One subscriber's update, or a notice of what he did."""

    telegram: Telegram
    ctx: Ctx
    chat: int
    account: str  # the handle of his account

    async def show(self, screen: dict[str, Any]) -> None:
        await self.telegram.send(self.chat, screen)


async def show_menu(turn: Turn) -> None:
    """One request reads all the menu shows."""
    account = await turn.ctx.api.accounts.get_account(turn.account, expand="subscriptions,offers,balance")
    await turn.show(screens.menu(welcome_of(turn.ctx), turn.ctx.settings.status_url, account))


async def choose(turn: Turn, user: int, offer_id: str) -> None:
    """Asks how to pay. The price depends on it: Stars have their own, and the balance its currency."""
    offer = await _read_offer(turn, user, offer_id)
    await turn.show(screens.methods(offer) if offer and offer.prices else screens.OFFER_GONE)


async def pay(turn: Turn, user: int, offer_id: str, method: str) -> None:
    """Has the panel make the invoice. The SDK gives the call a key made of the update, so an update that comes
    again gets the same invoice, and a second press a new one."""
    offer = await _read_offer(turn, user, offer_id)
    if offer is None:
        await turn.show(screens.OFFER_GONE)
        return
    order = AddonInvoiceInputBody(kind=offer.kind, offer=offer.id, user=offer.user, method=method)
    await turn.show(screens.invoice(await turn.ctx.api.accounts.create_account_invoice(turn.account, order)))


async def send_link(turn: Turn, user: int) -> None:
    await turn.show(screens.subscription_link(user))


async def _read_offer(turn: Turn, user: int, offer_id: str) -> Offer | None:
    """Reads an offer anew: since the button was drawn it may have gone, or have another price. Several
    subscriptions may have an offer of one id; user is 0 for a new one."""
    account = await turn.ctx.api.accounts.get_account(turn.account, expand="offers")
    return next((one for one in account.offers or () if one.id == offer_id and (one.user or 0) == user), None)
