import type { Schemas } from "../../../api/client";

export type Provider = Schemas["IdentityView"]["provider"];
const PROVIDERS: Provider[] = ["github", "telegram"];

/** The services an account can be linked from: GitHub once its app has a client ID and a secret, Telegram once the panel has a bot and a domain. */
export function providersReady(p: Schemas["IdentityProviders"] | undefined): Record<Provider, boolean> {
  return {
    github: !!p?.github.client_id && !!p.github.secret_set,
    telegram: !!p?.telegram.bot && !!p.telegram.domain,
  };
}

/** The services no account is linked from yet, in the order the card offers them. */
export function linkableProviders(rows: Schemas["IdentityView"][] | undefined): Provider[] {
  const linked = new Set((rows ?? []).map((i) => i.provider));
  return PROVIDERS.filter((x) => !linked.has(x));
}

/**
 * What a save of GitHub's app sends: the client ID as typed, even emptied (that turns the login
 * off), and the saved one while the field is untouched (null); a secret only when one is typed.
 */
export const githubAppBody = (clientID: string | null, secret: string, saved: string | undefined): Schemas["GithubAppInputBody"] => ({
  client_id: (clientID ?? saved ?? "").trim(),
  client_secret: secret ? secret.trim() : undefined,
});
