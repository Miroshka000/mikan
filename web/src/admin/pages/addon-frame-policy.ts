// Where the frame of an addon's page may go. A page can send its frame elsewhere before it has loaded,
// and the bridge is given to the first document that loads (addon-bridge-model.ts), so the admin panel
// lets the frame open nothing but the files the addons signed. The addons' domain is held to them by
// the policy the panel sends; its own origin is there as 'self', since behind a proxy the panel may not
// know the address it is open at, and it is the browser that holds it to the paths of pages here.

/** The paths of the pages: of v3 on the panel's own origin and on the addons' domain, and of v2 under the admin panel's address. */
const OWN_FOLDER = "/_a/";
const DOMAIN_FOLDER = "/ui/";
const V2_FOLDER = "addons-ui/";

type Here = Pick<Location, "origin" | "hostname">;

/** The files on the addons' domain, at any port, as the panel's own policy names them; undefined for a frame of the panel's origin. */
function domainFiles(frameURL: string, here: Here): string | undefined {
  const { origin, protocol, hostname } = new URL(frameURL);
  return origin === here.origin ? undefined : `${protocol}//${hostname}:*${DOMAIN_FOLDER}`;
}

/**
 * The policy that holds the frames of an admin panel open at here, with its address base, to the pages;
 * undefined at an IPv6 address, which no policy can name: there the panel's own holds alone.
 */
export function framePolicy(frameURL: string, here: Here, base: string): string | undefined {
  if (here.hostname.startsWith("[")) return undefined;
  const sources = [here.origin + OWN_FOLDER, new URL(V2_FOLDER, base).href, domainFiles(frameURL, here)];
  return `frame-src ${sources.filter(Boolean).join(" ")}`;
}

/** Holds the frames of this tab to the pages from now on. A policy can be added to a document and never taken back, so it is added once. */
export function holdFrames(frameURL: string) {
  const id = "addon-frame-policy";
  const policy = framePolicy(frameURL, window.location, document.baseURI);
  if (!policy || document.getElementById(id)) return;
  const meta = document.createElement("meta");
  meta.id = id;
  meta.httpEquiv = "Content-Security-Policy";
  meta.content = policy;
  document.head.append(meta);
}

type Blocked = Pick<SecurityPolicyViolationEvent, "blockedURI" | "originalPolicy">;

/**
 * What a frame that a policy of the admin panel did not let open means: stale for the page's own
 * address, on a domain this tab was opened without; left for any other, which the page tried to go to.
 * A browser may name no more than the origin of what it blocked, so another path of the addons' domain
 * is told by the policy, which has the domain then.
 */
export function endOfBlocked({ blockedURI, originalPolicy }: Blocked, frameURL: string, here: Here): "stale" | "left" {
  const files = domainFiles(frameURL, here);
  const isDomain = URL.canParse(blockedURI) && new URL(blockedURI).origin === new URL(frameURL).origin;
  return files && isDomain && !originalPolicy.includes(files) ? "stale" : "left";
}
