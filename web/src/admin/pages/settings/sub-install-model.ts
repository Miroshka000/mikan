import type { Schemas } from "../../../api/client";

const label = "[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?";
const dnsName = new RegExp(`^(?:${label}\\.)+(?=[a-z0-9-]*[a-z])${label}$`);

function httpsURL(value: string): URL | undefined {
  try {
    const url = new URL(value);
    if (url.protocol === "https:" && !url.username && !url.password) return url;
  } catch {
    // A draft may be incomplete while it is being typed.
  }
}

/** The subscription link pasted (the links' path and a token of 24 letters and digits) on the domain; "" before there is a command, and for any other link. */
function sampleLink(sample: string, domain: string, path: string | undefined, command: string): string {
  const sampleURL = httpsURL(sample.trim());
  const parts = sampleURL?.pathname.split("/");
  // A name dnsName passes comes out of encodeURIComponent as it went in. CodeQL does not follow
  // that check and reads the typed domain in the link as markup (js/xss-through-dom).
  return command && sampleURL && parts?.length === 3 && parts[1] === path && /^[a-zA-Z\d]{24}$/.test(parts[2] ?? "")
    ? `https://${encodeURIComponent(domain)}${sampleURL.pathname}`
    : "";
}

type InstallCheck = {
  /** Lowercase, without the spaces around it: as the panel keeps it. */
  domain: string;
  validDomain: boolean;
  /** The secret path of the subscription links; none while their address has none. */
  path: string | undefined;
  /** The command that sets the domain up on its server; "" for a domain that is no DNS name, and without the panel's command or the links' path. */
  command: string;
  /** The link to try the domain with (sampleLink). */
  test: string;
};

/** What the install drawer reads off the domain and the subscription link typed in it. */
export function installCheck(s: Pick<Schemas["SettingsView"], "sub_base_url" | "sub_install_command">, domainDraft: string, sample: string): InstallCheck {
  const domain = domainDraft.trim().toLowerCase();
  const validDomain = domain.length <= 253 && dnsName.test(domain);
  const path = httpsURL(s.sub_base_url)?.pathname.match(/^\/([a-zA-Z\d_-]{8,64})\/$/)?.[1];
  const command = validDomain && path && s.sub_install_command ? `${s.sub_install_command} --domain ${domain}` : "";
  return { domain, validDomain, path, command, test: sampleLink(sample, domain, path, command) };
}
