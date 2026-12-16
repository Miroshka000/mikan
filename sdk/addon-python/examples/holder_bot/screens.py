"""Builds messages from the account view; no I/O here, so the shapes are easy to follow."""

import texts

# Telegram's limit for callback_data; offer and method ids are short, but a long one must
# not break the keyboard.
MAX_CALLBACK_BYTES = 64


def menu(view: dict, welcome: str, status_url: str) -> dict:
    """The subscription menu from one GET /api/v1/accounts/{account}?expand=… (see the addons-v3/bot docs)."""
    lines = [welcome, ""] + _subscription_lines(view)
    if view.get("balance") is not None:
        lines.append(texts.MENU_BALANCE.format(balance=texts.format_money(_balance(view))))
    rows = _link_rows(view) + _offer_rows(view)
    if status_url:
        # Allowed in messages because the field carries x-mikan-links (see the addons-v3/manifest and addons-v3/bot docs).
        rows.append([{"text": texts.BUTTON_STATUS, "url": status_url}])
    return {"text": "\n".join(lines), "reply_markup": {"inline_keyboard": rows}}


def method_choice(offer: dict) -> dict:
    rows = []
    for method in offer.get("methods", []):
        data = callback("pay", offer.get("kind", ""), offer.get("user", ""), offer["id"], method["id"])
        if data:
            rows.append([{"text": texts.BUTTON_METHOD.format(title=method.get("title", method["id"])),
                          "callback_data": data}])
    return {"text": texts.CHOOSE_METHOD.format(title=offer.get("title", offer["id"])),
            "reply_markup": {"inline_keyboard": rows}}


def invoice(invoice_view: dict) -> dict:
    """The pay button carries the exact pay_url the checkout gave this installation (see the addons-v3/bot docs)."""
    price = texts.format_money(invoice_view.get("amount"))
    button = {"text": texts.BUTTON_PAY.format(price=price), "url": invoice_view["pay_url"]}
    return {"text": texts.INVOICE_READY.format(price=price),
            "reply_markup": {"inline_keyboard": [[button]]}}


def subscription_link(user: int) -> dict:
    """copy_text and url hold the placeholder whole, with nothing around it (see the addons-v3/bot docs)."""
    rows = [[{"text": texts.BUTTON_COPY, "copy_text": {"text": texts.SUB_LINK_COPY.format(user=user)}}],
            [{"text": texts.BUTTON_IMPORT, "url": texts.SUB_LINK_IMPORT.format(user=user)}]]
    return {"text": texts.SUB_LINK.format(user=user), "reply_markup": {"inline_keyboard": rows}}


def menu_button() -> dict:
    return {"inline_keyboard": [[{"text": texts.BUTTON_MENU, "callback_data": "menu"}]]}


def callback(*parts) -> str:
    """Joins callback parts; "" when too long. Never starts with "~": that prefix is the panel's."""
    data = ":".join(str(part) for part in parts)
    return data if len(data.encode()) <= MAX_CALLBACK_BYTES else ""


def find_offer(view: dict, offer_id: str) -> dict | None:
    return next((o for o in view.get("offers", []) if o.get("id") == offer_id), None)


def _subscription_lines(view: dict) -> list[str]:
    subscriptions = view.get("subscriptions", [])
    if not subscriptions:
        return [texts.MENU_EMPTY]
    return [texts.MENU_SUBSCRIPTION.format(name=s.get("name", s.get("user")),
                                           tariff=s.get("tariff", texts.MISSING_VAR),
                                           until=s.get("until", texts.MISSING_VAR))
            for s in subscriptions]


def _link_rows(view: dict) -> list[list[dict]]:
    return [[{"text": texts.BUTTON_LINK.format(name=s.get("name", s["user"])),
              "callback_data": callback("link", s["user"])}]
            for s in view.get("subscriptions", [])]


def _offer_rows(view: dict) -> list[list[dict]]:
    rows = []
    for offer in view.get("offers", []):
        data = callback("buy", offer["id"])
        if data:
            label = texts.BUTTON_BUY.format(title=offer.get("title", offer["id"]),
                                            price=texts.format_money(offer.get("price")))
            rows.append([{"text": label, "callback_data": data}])
    return rows


def _balance(view: dict):
    balance = view["balance"]
    return balance.get("amount", balance) if isinstance(balance, dict) and "minor" not in balance else balance
