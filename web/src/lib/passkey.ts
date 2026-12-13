// Passkeys (WebAuthn): the panel sends its options as JSON ({publicKey: …}, binary fields in
// base64url) and takes the browser's answer as PublicKeyCredential.toJSON() gives it.

/** The browser can make and use passkeys, with the JSON forms of WebAuthn level 3. */
export function passkeysSupported(): boolean {
  return typeof window !== "undefined" && typeof window.PublicKeyCredential === "function" && typeof PublicKeyCredential.parseRequestOptionsFromJSON === "function";
}

type Options<T> = { publicKey: T };

/** Makes a passkey with the options of POST /auth/passkeys/begin. */
export async function createPasskey(options: unknown): Promise<PublicKeyCredentialJSON> {
  const o = options as Options<PublicKeyCredentialCreationOptionsJSON>;
  const cred = (await navigator.credentials.create({ publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(o.publicKey) })) as PublicKeyCredential | null;
  if (!cred) throw new DOMException("no credential", "NotAllowedError");
  return cred.toJSON();
}

/** Signs with a passkey for the options of POST /auth/login/passkey/begin. */
export async function getPasskey(options: unknown): Promise<PublicKeyCredentialJSON> {
  const o = options as Options<PublicKeyCredentialRequestOptionsJSON>;
  const cred = (await navigator.credentials.get({ publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(o.publicKey) })) as PublicKeyCredential | null;
  if (!cred) throw new DOMException("no credential", "NotAllowedError");
  return cred.toJSON();
}

/** The domain the options of POST /auth/login/passkey/begin are for: the panel's. */
export function passkeyRpId(options: unknown): string {
  return (options as Options<PublicKeyCredentialRequestOptionsJSON>).publicKey.rpId ?? window.location.hostname;
}

/** The admin closed the browser's prompt, or it timed out: nothing to say about it. */
export function passkeyCancelled(e: unknown): boolean {
  return e instanceof DOMException && (e.name === "NotAllowedError" || e.name === "AbortError");
}

/** PublicKeyCredential with the Signal API of WebAuthn level 3, where the browser has it (Chrome 132, Safari 26). */
type Signals = { signalUnknownCredential?: (o: { rpId: string; credentialId: string }) => Promise<void> };

/**
 * Tells the browser's password manager that the panel has no passkey credentialId (base64url) of the domain rpId, so
 * it stops offering it: once the admin deletes a key here, and when a sign-in names one the panel no longer has.
 * Without the Signal API the browser keeps the key, and the admin deletes it there by hand.
 */
export async function forgetPasskey(rpId: string, credentialId: string): Promise<void> {
  const pkc = (globalThis as { PublicKeyCredential?: Signals }).PublicKeyCredential;
  if (typeof pkc?.signalUnknownCredential !== "function") return;
  try {
    await pkc.signalUnknownCredential({ rpId, credentialId });
  } catch {
    // Refused (a key of another domain, a manager that takes no signals): nothing changes.
  }
}
