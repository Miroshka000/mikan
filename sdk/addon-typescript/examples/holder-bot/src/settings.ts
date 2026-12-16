import type { GrantedChat, SettingsProblem } from "./types.ts";

// Values of the form declared in mikan.addon.json → settings. The panel draws the form and
// stores the values (the addons-v3/manifest docs); the add-on checks them in `configure` (the addons-v3/runtime docs) and reads them
// with GET /api/v1/addon/settings.

export interface BotSettings {
  welcomeText: string;
  postPayments: boolean;
  staffChat?: number;
  statusUrl?: string;
}

const WELCOME_MAX = 1000;

export const DEFAULT_SETTINGS: BotSettings = {
  welcomeText: "Здравствуйте! Это ваш VPN-бот.",
  postPayments: true,
};

export function parseSettings(raw: Record<string, unknown>): BotSettings {
  return {
    welcomeText: typeof raw.welcome_text === "string" ? raw.welcome_text : DEFAULT_SETTINGS.welcomeText,
    postPayments: typeof raw.post_payments === "boolean" ? raw.post_payments : DEFAULT_SETTINGS.postPayments,
    staffChat: typeof raw.staff_chat === "number" ? raw.staff_chat : undefined,
    statusUrl: typeof raw.status_url === "string" && raw.status_url !== "" ? raw.status_url : undefined,
  };
}

// The panel already checked types against the schema; here go the rules a schema
// cannot hold: the chat must be one the admin granted, the text must fit a message.
export function validateSettings(raw: Record<string, unknown>, chats: GrantedChat[]): SettingsProblem[] {
  const s = parseSettings(raw);
  const problems: SettingsProblem[] = [];
  if (s.welcomeText.length > WELCOME_MAX) {
    problems.push({ field: "welcome_text", code: "too_long", message: { ru: `Не длиннее ${WELCOME_MAX} символов` } });
  }
  if (s.staffChat !== undefined && !chats.some((c) => c.id === s.staffChat)) {
    problems.push({
      field: "staff_chat",
      code: "not_granted",
      message: { ru: "Этот чат не выдан аддону: выдайте его на странице аддона" },
    });
  }
  if (s.statusUrl !== undefined && !s.statusUrl.startsWith("https://")) {
    // The egress proxy passes TLS only (the addons-v3/proxy docs), so plain http would fail later anyway.
    problems.push({ field: "status_url", code: "https_only", message: { ru: "Нужен адрес https://" } });
  }
  return problems;
}
