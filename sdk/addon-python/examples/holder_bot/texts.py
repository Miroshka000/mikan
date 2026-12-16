"""Texts the bot sends to subscribers and staff. Plain text, no parse_mode, so a placeholder
stays a separate token and never lands inside a link entity (see the addons-v3/bot docs)."""

from decimal import Decimal

MENU_EMPTY = "Подписок пока нет. Выберите тариф ниже."
MENU_SUBSCRIPTION = "• {name}: {tariff}, до {until}"
MENU_BALANCE = "Баланс: {balance}"
MENU_REOPEN = "Откройте меню заново: /start"
HELP = "Команды: /start — меню подписки."

BUTTON_BUY = "Купить «{title}» за {price}"
BUTTON_METHOD = "{title}"
BUTTON_LINK = "Ссылка «{name}»"
BUTTON_STATUS = "Статус сервиса"
BUTTON_MENU = "Меню"
BUTTON_PAY = "Оплатить {price}"
BUTTON_COPY = "Скопировать"
BUTTON_IMPORT = "Открыть в Happ"

CHOOSE_METHOD = "Чем оплатить «{title}»?"
INVOICE_READY = "Счёт на {price} готов. Оплатите по кнопке ниже."
INVOICE_CONFIRM = "Подтвердите оплату с баланса кнопкой, которую прислал бот."
OFFER_GONE = "Этот оффер больше недоступен. Откройте меню заново: /start"
TRY_LATER = "Не получилось, попробуйте позже."

# The panel substitutes the link only for the subscription's owner; the add-on never sees
# the value, its sendMessage answer shows the placeholder back (see the addons-v3/bot docs).
SUB_LINK = "Ссылка подписки:\n{{{{mikan:sub_link:{user}}}}}"
SUB_LINK_COPY = "{{{{mikan:sub_link:{user}}}}}"
SUB_LINK_IMPORT = "{{{{mikan:import:happ:{user}}}}}"

LINK_RESULTS = {
    "linked": "Подписка привязана.",
    "already": "Эта подписка уже ваша.",
    "expired": "Код устарел. Попросите новый.",
    "invalid": "Код не подошёл.",
    "limit": "К аккаунту привязано максимум подписок.",
    "asked": "Владелец подписки получил вопрос. Как только он ответит «Да», подписка станет вашей.",
}

NOTICES = {
    "payment.paid": "Оплата {amount} получена. «{name}»: {tariff}, до {until}.",
    "payment.refunded": "Возврат {amount} оформлен.",
    "trial.not_given": "Пробный период выдать не удалось. Оплату {amount} вернёт администратор, напишите в поддержку.",
    "user.expiring": "«{name}» закончится {until}: осталось {days} дн.",
    "user.expired": "«{name}» закончилась. Продлите её в меню.",
    "traffic.90": "«{name}»: израсходовано {used} из {limit}.",
    "traffic.100": "«{name}»: трафик закончился, обновится {reset}.",
    "balance.topup": "Пополнение {amount}: {status}. Баланс: {balance}.",
    "account.transfer.confirmed": "Подписку «{name}» передали вам.",
    "account.transfer.declined": "Владелец отказался передать «{name}».",
}
NOTICE_CREATED_SUFFIX = "\n\nВаша ссылка:\n{{{{mikan:sub_link:{user}}}}}"
NOTICE_OFFERS_HINT = "\nПакеты трафика — в меню."
MISSING_VAR = "—"

# Staff posts go to granted chats seen by many people: no placeholders with a subscriber's
# data (403 placeholder_denied) and no Telegram ID (see the addons-v3/bot docs).
STAFF_PAYMENT = "Оплата {amount}: тариф «{tariff}»."

CONFIGURE_TOO_LONG = "Не длиннее {limit} знаков"
CONFIGURE_NOT_HTTPS = "Нужен адрес https://"
CHECK_STATUS_DOWN = "Страница статуса не открылась: {reason}"
CHECK_NO_CHATS = "Выдайте аддону чат персонала на его странице в панели"


def format_money(amount) -> str:
    """Money is always {minor, currency, exp}, never a float (see the addons-v3/reference/events docs)."""
    if not isinstance(amount, dict):
        return MISSING_VAR if amount is None else str(amount)
    value = Decimal(int(amount.get("minor", 0))).scaleb(-int(amount.get("exp", 2)))
    return f"{value:f} {amount.get('currency', '')}".strip()


class NoticeVars(dict):
    """Fills a template from a notice's vars; money becomes text, a missing var a dash."""

    def __missing__(self, key):
        return MISSING_VAR

    def __getitem__(self, key):
        value = super().__getitem__(key) if key in self else self.__missing__(key)
        return format_money(value) if isinstance(value, dict) else value
