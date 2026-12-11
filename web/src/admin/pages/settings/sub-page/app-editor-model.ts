// What the dialog of a built-in app makes of its fields: whether they change the app, whether
// its buttons lack a translation, and what its icon's picker says.
import type { Schemas } from "../../../../api/client";
import { t } from "../../../../i18n";
import { same } from "../../../../lib/draft";
import type { CatalogApp } from "../../../../sub/apps";
import type { TextLang } from "../../../../sub/texts";
import { cleanDownloads, iconOf, type PlatformDraft } from "./app-edits";
import { downloadsLack } from "./text-edits";

type AppIcon = Schemas["AppIcon"];
type AppDownload = Schemas["AppDownload"];

/** Whether the dialog changes app, saved with savedIcon: its icon, its instruction or its buttons, compared as the server keeps them. */
export function appChanged(app: CatalogApp, savedIcon: AppIcon, icon: AppIcon, draft: PlatformDraft): boolean {
  return !same(iconOf(icon), iconOf(savedIcon)) || draft.doc !== app.doc || !same(cleanDownloads(draft.downloads), cleanDownloads(app.downloads));
}

/** Whether the download buttons lack a translation into lang; preset are the app's built-in ones. */
export function downloadsUntranslated(downloads: readonly AppDownload[], preset: readonly AppDownload[], lang: TextLang): boolean {
  // The built-in buttons' texts are names (happ.info, F-Droid): only the admin's own call for a translation.
  return !!lang && !same(cleanDownloads(downloads), cleanDownloads(preset)) && downloadsLack(downloads, lang);
}

/**
 * What the icon's picker says: once a save was tried, that an image icon has no picture (ready:
 * iconReady); else why the picture was refused, else the API's error of the icon (errors are
 * the app's own fields').
 */
export function iconError(tried: boolean, ready: boolean, pictureError: string, errors: Record<string, string>): string | undefined {
  return (tried && !ready ? t("settings.page.appIconMissing") : "") || pictureError || errors["icon.emoji"] || errors["icon.kind"];
}
