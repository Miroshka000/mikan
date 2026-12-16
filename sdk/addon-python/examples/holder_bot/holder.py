"""Telegram updates through the panel's proxy: menu, purchase, link, binding result (see the addons-v3/bot docs)."""

import logging
from dataclasses import dataclass, field

import screens
import texts
from bot_api import BotApiError
from problems import ApiError, FatalError, TransportError

log = logging.getLogger("holder")

POLL_TIMEOUT_S = 25
ALLOWED_UPDATES = ["message", "callback_query"]
ACCOUNT_EXPAND = "subscriptions,offers,balance"
REOPEN_CODES = frozenset({"interaction_required", "interaction_expired"})


@dataclass
class Turn:
    """One update of one subscriber: the account handle and interaction the panel attached."""

    chat_id: int
    account: str
    interaction: str
    update_id: int
    _keys_issued: int = field(default=0)

    def idempotency_key(self) -> str:
        # The update id keeps the key stable when the panel delivers the same update again
        # (no offset confirmed yet), and differs between two purchases in one interaction.
        # The addons-v3/runtime docs name itx:<interaction>:<n>; <n> here is "<update>.<call>".
        key = f"itx:{self.interaction}:{self.update_id}.{self._keys_issued}"
        self._keys_issued += 1
        return key


class UpdateHandler:
    def __init__(self, panel, bot, settings):
        self._panel = panel
        self._bot = bot
        self._settings = settings

    def handle(self, update: dict) -> None:
        mikan = update.get("mikan") or {}
        if "callback_query" in update:
            self._on_callback(update, mikan)
        elif "message" in update:
            self._on_message(update, mikan)

    # --- messages ----------------------------------------------------------------

    def _on_message(self, update: dict, mikan: dict) -> None:
        message = update["message"]
        turn = _turn(update, message["chat"]["id"], mikan)
        self._tell_link_result(turn.chat_id, mikan.get("link"))
        text = message.get("text", "")
        # The panel already took the binding code out: the holder sees a bare /start (see the addons-v3/bot docs).
        if text.startswith(("/start", "/menu")):
            self._guarded(turn, self._show_menu)
        else:
            self._send(turn.chat_id, {"text": texts.HELP})

    def _tell_link_result(self, chat_id: int, link: dict | None) -> None:
        if not link:
            return
        result_text = texts.LINK_RESULTS.get(link.get("result"))
        if result_text:
            self._send(chat_id, {"text": result_text})

    # --- buttons -----------------------------------------------------------------

    def _on_callback(self, update: dict, mikan: dict) -> None:
        query = update["callback_query"]
        # Answer first: Telegram shows a spinner on the button until then.
        self._bot.call("answerCallbackQuery", {"callback_query_id": query["id"]})
        chat_id = (query.get("message") or {}).get("chat", {}).get("id") or query["from"]["id"]
        turn = _turn(update, chat_id, mikan)
        action, *args = query.get("data", "").split(":")
        route = {"menu": self._show_menu, "link": self._send_link,
                 "buy": self._buy, "pay": self._invoice}.get(action)
        if route:
            self._guarded(turn, route, *args)

    def _guarded(self, turn: Turn, action, *args) -> None:
        if not turn.account or not turn.interaction:
            self._send(turn.chat_id, {"text": texts.MENU_REOPEN})
            return
        try:
            action(turn, *args)
        except ApiError as error:
            self._explain(turn.chat_id, error)

    def _explain(self, chat_id: int, error: ApiError) -> None:
        log.warning("panel refused: %s %s", error.code, error.value)
        if error.code in REOPEN_CODES:
            self._send(chat_id, {"text": texts.MENU_REOPEN})
        elif error.status == 404:
            self._send(chat_id, {"text": texts.OFFER_GONE})
        else:
            self._send(chat_id, {"text": texts.TRY_LATER})

    # --- screens -----------------------------------------------------------------

    def show_after_notice(self, notice: dict) -> None:
        """The menu after a payment notice, with the account and interaction it carries.

        Best effort: the subscriber already got the notice, and a failure here must not
        deliver the notice again.
        """
        turn = Turn(chat_id=notice["tg_id"], account=notice["account"],
                    interaction=notice["interaction"], update_id=0)
        try:
            self._show_menu(turn)
        except ApiError as error:
            log.warning("menu after payment failed: %s", error.code)

    def _show_menu(self, turn: Turn) -> None:
        view = self._account_view(turn)
        screen = screens.menu(view, self._settings.get("welcome"), self._settings.get("status_url"))
        self._send(turn.chat_id, screen)

    def _send_link(self, turn: Turn, user: str) -> None:
        # The panel substitutes the link only if this account owns subscription <user>,
        # otherwise 403 placeholder_denied: a forged callback reveals nothing.
        self._send(turn.chat_id, screens.subscription_link(int(user)))

    def _buy(self, turn: Turn, offer_id: str) -> None:
        offer = screens.find_offer(self._account_view(turn), offer_id)
        if offer is None:
            self._send(turn.chat_id, {"text": texts.OFFER_GONE})
            return
        methods = offer.get("methods", [])
        if len(methods) == 1:
            self._invoice(turn, offer.get("kind", ""), str(offer.get("user") or ""), offer_id, methods[0]["id"])
        else:
            self._send(turn.chat_id, screens.method_choice(offer))

    def _invoice(self, turn: Turn, kind: str, user: str, offer_id: str, method: str) -> None:
        body = {"kind": kind, "offer": offer_id, "method": method}
        if user:
            body["user"] = int(user)
        reply = self._panel.call("POST", f"/api/v1/accounts/{turn.account}/invoices", body,
                                 interaction=turn.interaction, idempotency_key=turn.idempotency_key())
        if reply.status == 202:
            # confirmation_pending: a balance payment the subscriber confirms with the panel's button.
            self._send(turn.chat_id, {"text": texts.INVOICE_CONFIRM})
            return
        self._send(turn.chat_id, screens.invoice(reply.data))

    def _account_view(self, turn: Turn) -> dict:
        # One request for the whole screen instead of 8–12 RPC calls in v2 (see the addons-v3/bot docs).
        path = f"/api/v1/accounts/{turn.account}?expand={ACCOUNT_EXPAND}"
        return self._panel.call("GET", path, interaction=turn.interaction).data

    def _send(self, chat_id: int, message: dict) -> None:
        try:
            self._bot.call("sendMessage", {"chat_id": chat_id, **message})
        except BotApiError as error:
            log.warning("sendMessage refused: %s", error.description)


def _turn(update: dict, chat_id: int, mikan: dict) -> Turn:
    return Turn(chat_id=chat_id, account=mikan.get("account", ""),
                interaction=mikan.get("interaction", ""), update_id=update["update_id"])


class UpdateLoop:
    def __init__(self, bot, handler: UpdateHandler, stopping):
        self._bot = bot
        self._handler = handler
        self._stopping = stopping
        self._offset = 0

    def run(self) -> None:
        while not self._stopping.is_set():
            self.run_once()

    def run_once(self) -> None:
        params = {"offset": self._offset, "timeout": POLL_TIMEOUT_S, "allowed_updates": ALLOWED_UPDATES}
        try:
            updates = self._bot.call("getUpdates", params, timeout=POLL_TIMEOUT_S + 10)
        except (BotApiError, TransportError) as error:
            log.warning("getUpdates failed, retrying in 5 s: %s", error)
            self._stopping.wait(5)
            return
        for update in updates or []:
            self._handle_one(update)
            # Confirmed only after handling: a crash mid-update gets the update again.
            self._offset = update["update_id"] + 1

    def _handle_one(self, update: dict) -> None:
        try:
            self._handler.handle(update)
        except (BotApiError, TransportError) as error:
            log.warning("update %s dropped: %s", update.get("update_id"), error)
        except FatalError:
            raise
        except Exception:
            # One broken update must not stop the bot for every subscriber or loop the
            # container into crashloop; the traceback goes to the log for the author.
            log.exception("update %s crashed the handler", update.get("update_id"))
