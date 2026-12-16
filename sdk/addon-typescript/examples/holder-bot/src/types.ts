// Wire types the example reads. Only the fields it uses are listed: the panel may add
// fields and enum values in any 3.x minor (the addons-v3/examples docs), so nothing here rejects unknown ones.
// AccountView follows GET /api/v1/accounts/{account} in the addons-v3/reference/operations docs.

export interface Money {
  minor: number;
  currency: string;
  exp: number;
}

// the addons-v3/bot docs: the panel adds the `mikan` field to every private update it gives the holder.
export type LinkResult = "linked" | "already" | "expired" | "invalid" | "limit" | "asked";

export interface MikanUpdateContext {
  account?: string;
  interaction?: string;
  link?: { result: LinkResult; user?: number };
}

export interface TgUser {
  id: number;
  first_name?: string;
  language_code?: string;
}

export interface TgMessage {
  message_id: number;
  chat: { id: number; type: string };
  from?: TgUser;
  text?: string;
}

export interface TgCallbackQuery {
  id: string;
  from: TgUser;
  message?: TgMessage;
  data?: string;
}

export interface TgUpdate {
  update_id: number;
  message?: TgMessage;
  callback_query?: TgCallbackQuery;
  mikan?: MikanUpdateContext;
}

export interface InlineButton {
  text: string;
  callback_data?: string;
  url?: string;
  copy_text?: { text: string };
}

export type InlineKeyboard = InlineButton[][];

export interface PaymentMethod {
  id: string;
  title: string;
}

export interface Offer {
  id: string;
  kind: string;
  title: string;
  price: Money;
  user?: number;
  methods: PaymentMethod[];
}

export interface Subscription {
  id: number;
  // The name is pii (the addons-v3/runtime docs): without users:read{pii} the panel may leave it out.
  name?: string;
  tariff?: string;
  until?: string | null;
  state?: string;
}

export interface AccountView {
  account: string;
  current?: number;
  subscriptions?: Subscription[];
  offers?: Offer[];
  balance?: Money;
}

export interface Invoice {
  id: string;
  pay_url: string;
  amount?: Money;
}

// GET /api/v1/bot/chats (the addons-v3/bot docs, points.yaml bot.chats).
export interface GrantedChat {
  id: number;
  type: string;
  title: string;
  thread_id?: number;
  granted_at?: string;
}

// Body of a bot.notice item (the addons-v3/bot docs, events.yaml notices).
// The body of a bot.notice item (the addons-v3/reference/events docs). account and interaction
// come together, only with notices about the subscriber's own action, such as a payment.
export interface Notice {
  type: string;
  tg_id: number;
  user?: number;
  account?: string;
  interaction?: string;
  tariff_id?: number;
  state?: string;
  expires_at?: string;
  vars: Record<string, string | number | Money>;
  package_offers?: boolean;
  device_offer?: boolean;
}

export interface InboxItem {
  id: string | number;
  lease: string;
  lane: string;
  kind: string;
  deadline_ms?: number;
  body: unknown;
}

export interface GrantScope {
  scope: string;
  objects?: string;
}

export interface Handshake {
  token: string;
  expires_in: number;
  addon_api: string;
  addon: { iid: string; ref: string; version: string; epoch: number };
  grant: { rev: number; state: string; scopes: GrantScope[]; denied_optional?: string[] };
}

// the addons-v3/runtime docs: a problem of one settings field, shown next to the field.
export interface SettingsProblem {
  field: string;
  code: string;
  message: { ru: string; en?: string };
}
