// The files of an addon of the admin's own, read as they are: its signature and the hash of its window
// of consent are over the very bytes.

/** The most a manifest takes (addontrust's MaxBytes) and its signature (the API's maxLength). */
export const MANIFEST_MAX = 64 * 1024;
export const SIGNATURE_MAX = 256;

export type AddonFile = { text: string } | { wrong: "empty" | "tooLarge" | "notText" };

/** Not Blob.text(): it drops a byte order mark and puts U+FFFD for what is no UTF-8, and the text would be another file's. */
export async function readAddonFile(file: Blob, max: number): Promise<AddonFile> {
  if (file.size === 0) return { wrong: "empty" };
  if (file.size > max) return { wrong: "tooLarge" };
  const bytes = await file.arrayBuffer();
  try {
    return { text: new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(bytes) };
  } catch {
    return { wrong: "notText" };
  }
}
