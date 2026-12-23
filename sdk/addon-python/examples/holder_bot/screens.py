"""The texts and the buttons, without a network. No message has a parse_mode, so nothing is escaped."""

import re
from collections.abc import Mapping
from typing import Any

from mikan_addon import Notice
from mikan_addon.gen.api import Account, AccountInvoice, AccountSubscription, Offer

Screen = dict[str, Any]
Rows = list[list[dict[str, Any]]]

CALLBACK_BYTES = 64  # the most Telegram takes in callback_data

OFFER_GONE: Screen = {"text": "Это предложение уже недоступно. Откройте меню: /menu"}

_LINK_OUTCOMES = {
    "linked": "Подписка привязана.",
    "already": "Эта подписка уже ваша.",
    "expired": "Код привязки истёк. Попросите новый.",
    "invalid": "Код привязки не подошёл.",
    "limit": "К аккаунту привязано максимум подписок.",
    "asked": "У подписки есть владелец. Мы спросили его, ответ придёт сюда.",
    "busy": "Владельца уже спрашивают о другом аккаунте. Попробуйте через час.",
    "declined": "Владелец недавно отказал. Попробуйте завтра.",
}

_FAILURES = {
    "interaction_expired": "Меню устарело. Откройте его заново: /menu",
    "interaction_required": "Меню устарело. Откройте его заново: /menu",
    "account_refused": "Сейчас это недоступно. Откройте меню: /menu",
    "rate_limited": "Слишком много запросов. Попробуйте через минуту.",
    "budget_exhausted": "Слишком много запросов. Попробуйте через минуту.",
}

_NOTICES = {
    "payment.paid": "Оплата {amount} прошла: {title}. Подписка «{name}» действует до {until}.",
    "payment.refunded": "Платёж {amount} возвращён.",
    "trial.not_given": "Пробный период выдать не удалось. Деньги вернёт администратор, напишите в поддержку.",
    "user.expiring": "Подписка «{name}» закончится {until}, осталось: {days}.",
    "user.expired": "Подписка «{name}» закончилась.",
    "traffic.90": "Подписка «{name}»: израсходовано {used} из {limit}.",
    "traffic.100": "Подписка «{name}»: трафик закончился. Обновится {reset}.",
    "balance.topup": "Баланс пополнен на {amount}. Сейчас на нём {balance}.",
    "account.transfer.confirmed": "Подписка «{name}» теперь ваша.",
    "account.transfer.declined": "Владелец не отдал подписку «{name}».",
}


def menu(welcome: str, status_url: str | None, account: Account) -> Screen:
    lines, rows = [], []
    for sub in account.subscriptions or ():
        lines.append(f"• {_name(sub)}: {sub.tariff}, до {sub.vars.get('until', '—')}")
        rows += _row(f"Ссылка: {_name(sub)}", "link", sub.user)
    if not lines:
        lines.append("Подписок пока нет.")
    if account.balance and account.balance.enabled and account.balance.amount:
        lines.append(f"Баланс: {money(account.balance.amount)}")
    for offer in account.offers or ():
        renewal = f"Продлить №{offer.user}: " if offer.user else ""
        rows += _row(f"{renewal}{offer.title}, {offer.summary}", "buy", offer.user or 0, offer.id)
    if status_url:
        # The proxy lets it through as the field has x-mikan-links and the admin approved the host.
        rows.append([{"text": "Статус сервиса", "url": status_url}])
    return _screen(f"{welcome}\n\n" + "\n".join(lines), rows)


def methods(offer: Offer) -> Screen:
    rows: Rows = []
    for price in offer.prices:
        rows += _row(f"{price.title}: {money(price.amount)}", "pay", offer.user or 0, offer.id, price.method)
    return _screen(f"{offer.title}. Чем оплатить?", rows)


def invoice(made: AccountInvoice) -> Screen:
    if made.status == "confirmation_pending":
        return {"text": "Подтвердите оплату с баланса: кнопка в сообщении рядом."}
    if made.status == "paid":
        return {"text": "Оплачено с баланса."}
    if not made.pay_url:
        return {"text": f"Счёт создан: {made.title}"}
    # The proxy passes exactly this address, as the invoice is this addon's.
    return _screen(f"Счёт: {made.title}", [[{"text": f"Оплатить {money(made.amount)}", "url": made.pay_url}]])


def subscription_link(user: int) -> Screen:
    """The link of a subscription, which the addon does not see: the panel puts it in place of the placeholder,
    and only for the owner of the subscription."""
    link = _placeholder("sub_link", user)
    rows = [
        [{"text": "Скопировать", "copy_text": {"text": link}}],
        [{"text": "Подключить в Happ", "url": _placeholder("import:happ", user)}],
    ]
    return _screen(f"Ваша ссылка подписки:\n{link}", rows)


def link_outcome(result: str) -> Screen:
    return {"text": _LINK_OUTCOMES.get(result, "Привязать подписку не получилось.")}


def failure(code: str) -> Screen:
    """By the code of the panel."""
    return {"text": _FAILURES.get(code, "Не получилось. Попробуйте чуть позже.")}


def notice(said: Notice) -> Screen | None:
    """What the subscriber reads, None for a type of a later panel. It goes by the fields where the text depends
    on what has happened: the variables are words for the text alone. The words of the admin are in
    ctx.api.bot.get_bot_config, for a bot that wants them."""
    template = _NOTICES.get(said.type)
    if template is None:
        return None
    if said.type == "balance.topup" and said.vars.get("status") == "rejected":
        template = "Пополнение на {amount} отклонено. {reason}"
    # The same two types answer the question about an unlinking. state is there when the subscription is the
    # subscriber's after the answer.
    if said.type == "account.transfer.confirmed" and said.state is None:
        template = "Подписка «{name}» отвязана."
    if said.type == "account.transfer.declined" and said.state is not None:
        template = "Подписка «{name}» осталась у вас."
    text = _fill(template, said.vars)
    if said.type == "payment.paid" and said.created and said.user:
        text += f"\n\nСсылка подписки:\n{_placeholder('sub_link', said.user)}"
    return _screen(text, _row("Докупить трафик" if said.package_offers else "Меню", "menu"))


def staff_payment(said: Notice) -> Screen:
    """What the staff reads of a payment. Many people read a granted chat, so it has nothing of the subscriber."""
    return {"text": _fill("Оплата {amount}: {title}.", said.vars)}


def money(amount: Any) -> str:
    """Writes an amount, of the API or of a notice, out by its digits: a float would round a large one."""
    digits = str(amount.minor).rjust(amount.exp + 1, "0")
    if amount.exp > 0:
        digits = f"{digits[: -amount.exp]}.{digits[-amount.exp :]}"
    return f"{digits} {amount.currency}"


def _name(sub: AccountSubscription) -> str:
    """The name comes only with users:read and pii, which the example does not ask for."""
    return sub.name or f"№{sub.user}"


def _screen(text: str, rows: Rows) -> Screen:
    return {"text": text, "reply_markup": {"inline_keyboard": rows}}


def _row(text: str, *data: str | int) -> Rows:
    """A row with one button, or no row when Telegram would not take its data. Data never starts with ~: those
    are the panel's own buttons."""
    joined = ":".join(map(str, data))
    return [[{"text": text, "callback_data": joined}]] if len(joined.encode()) <= CALLBACK_BYTES else []


def _placeholder(name: str, user: int) -> str:
    """Stands apart in a text, and is the whole address of a button."""
    return f"{{{{mikan:{name}:{user}}}}}"


def _fill(template: str, variables: Mapping[str, Any]) -> str:
    """Puts the variables in place of {name}. One the notice does not have leaves nothing."""

    def word(found: re.Match[str]) -> str:
        value = variables.get(found[1], "")
        return value if isinstance(value, str) else money(value)

    return re.sub(r"\{([a-z_]+)\}", word, template).strip()
