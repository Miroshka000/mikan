import { describe, expect, it } from "vitest";
import type { Schemas } from "../../../api/client";
import { githubAppBody, linkableProviders, providersReady, type Provider } from "./identities-model";

/** The setup of both services with everything in place, and `github` and `telegram` made. */
const setup = (github: Partial<Schemas["GitHubProvider"]> = {}, telegram: Partial<Schemas["TelegramProvider"]> = {}): Schemas["IdentityProviders"] => ({
  github: { callback_url: "https://panel.example.com/api/v1/auth/github/callback", client_id: "Iv1.0123456789abcdef", secret_set: true, ...github },
  telegram: { bot: "mikan_panel_bot", domain: "panel.example.com", ...telegram },
});

const linked = (id: number, provider: Provider): Schemas["IdentityView"] => ({ id, provider, name: "admin", current: false, created_at: "2026-12-01T10:00:00Z" });

describe("the services an account can be linked from", () => {
  it("are both once GitHub's app and Telegram's bot are set up", () => {
    expect(providersReady(setup())).toStrictEqual({ github: true, telegram: true });
  });

  it("are not GitHub without its app's client ID or secret, whatever Telegram has", () => {
    expect(providersReady(setup({ client_id: "" }))).toStrictEqual({ github: false, telegram: true });
    expect(providersReady(setup({ secret_set: false }))).toStrictEqual({ github: false, telegram: true });
  });

  it("are not Telegram without the panel's bot or domain, whatever GitHub has", () => {
    expect(providersReady(setup({}, { bot: "" }))).toStrictEqual({ github: true, telegram: false });
    expect(providersReady(setup({}, { domain: "" }))).toStrictEqual({ github: true, telegram: false });
  });

  it("are none while the setup is not known", () => {
    expect(providersReady(undefined)).toStrictEqual({ github: false, telegram: false });
  });
});

describe("the services offered to link", () => {
  it("are those no account is linked from, GitHub first", () => {
    expect(linkableProviders([])).toStrictEqual(["github", "telegram"]);
    expect(linkableProviders([linked(1, "github")])).toStrictEqual(["telegram"]);
    expect(linkableProviders([linked(2, "telegram")])).toStrictEqual(["github"]);
    expect(linkableProviders([linked(2, "telegram"), linked(1, "github")])).toStrictEqual([]);
  });

  it("are both while the list is not known", () => {
    expect(linkableProviders(undefined)).toStrictEqual(["github", "telegram"]);
  });
});

describe("what a save of GitHub's app sends", () => {
  it("is the client ID as typed, without the spaces around it", () => {
    expect(githubAppBody(" Iv1.new ", "", "Iv1.old")).toStrictEqual({ client_id: "Iv1.new", client_secret: undefined });
  });

  it("is the saved client ID while the field is untouched, and an empty one without it", () => {
    expect(githubAppBody(null, "", " Iv1.old ")).toStrictEqual({ client_id: "Iv1.old", client_secret: undefined });
    expect(githubAppBody(null, "", undefined)).toStrictEqual({ client_id: "", client_secret: undefined });
  });

  it("is an empty client ID once the field is emptied, not the saved one: that turns the login off", () => {
    expect(githubAppBody("", "", "Iv1.old").client_id).toBe("");
    expect(githubAppBody("   ", "", "Iv1.old").client_id).toBe("");
  });

  it("is the secret only when one is typed, without the spaces around it, so a secret of spaces goes as an empty one", () => {
    expect(githubAppBody(null, " s3cret ", "Iv1.old")).toStrictEqual({ client_id: "Iv1.old", client_secret: "s3cret" });
    expect(githubAppBody(null, "   ", "Iv1.old").client_secret).toBe("");
    expect(githubAppBody(null, "", "Iv1.old").client_secret).toBeUndefined();
  });
});
