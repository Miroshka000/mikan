// The addons of protocol v3 as the admin installs them: what the signed indexes offer, the window of
// consent of a version, and its approval.
import { mutationOptions, queryOptions, useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { getLocale } from "../../i18n";
import { api, unwrap, type Schemas } from "../client";
import { qk } from "./keys";

/** How often a catalog the panel has not read yet is asked about again. */
const UNREAD_MS = 10_000;

/** What the catalog, the registry and the sources offer; with `ref` one addon, with its publisher and versions. Only for a panel with the addons v3. */
export function useAddonCatalog(ref?: string) {
  return useQuery({
    queryKey: qk.addonCatalogOf(ref),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-catalog", { params: { query: { ref } }, signal })),
    refetchInterval: (q) => (q.state.data?.places.some((p) => p.state === "unread" && !p.error) ? UNREAD_MS : false),
  });
}

/** A version of an addon somebody lists. With `iid` it updates that installation, or rolls it back; without `version` it is the last one. */
export type ListedAddon = { kind: "listed"; ref: string } & Pick<Schemas["AddonConsentPreviewInputBody"], "version" | "iid" | "from" | "source_id">;
/** An addon of the admin's own, by the files as they are: the signature and the hash are over their very bytes. */
export type LocalAddon = { kind: "local" } & Pick<Schemas["AddonLocalPreviewInputBody"], "manifest" | "sig" | "iid">;
/** What a window of consent is about. */
export type ConsentTarget = ListedAddon | LocalAddon;

type Choices = Schemas["ConsentChoices"];

function pathOf(ref: string): { ns: string; name: string } {
  const [ns = "", name = ""] = ref.split("/");
  return { ns, name };
}

function readConsent(target: ConsentTarget, choices: Choices, signal: AbortSignal): Promise<Schemas["ConsentWindow"]> {
  const query = { lang: getLocale() };
  if (target.kind === "local") {
    const { manifest, sig, iid } = target;
    return unwrap(api.POST("/api/v1/addon-installs/consent", { params: { query }, body: { manifest, sig, iid, choices }, signal }));
  }
  const { ref, version, iid, from, source_id } = target;
  const path = pathOf(ref);
  const pick = { version, iid, from, source_id };
  // Without a choice it is a read, which a support operator may make too.
  if (Object.keys(choices).length === 0) return unwrap(api.GET("/api/v1/marketplace/{ns}/{name}/consent", { params: { path, query: { ...query, ...pick } }, signal }));
  return unwrap(api.POST("/api/v1/marketplace/{ns}/{name}/consent", { params: { path, query }, body: { ...pick, choices }, signal }));
}

/**
 * The window of consent with the admin's choices. It changes only by his choice or his word: a window
 * read again behind his back would have him approve what he has not seen.
 */
export const consentQuery = (target: ConsentTarget, choices: Choices) =>
  queryOptions({
    queryKey: qk.addonConsent(target, choices, getLocale()),
    queryFn: ({ signal }) => readConsent(target, choices, signal),
    staleTime: Infinity,
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });

/** The admin's word on a window; the data of a removed addon are asked about for one of his own alone. */
export type Approval = Omit<Schemas["AddonLocalInstallInputBody"], "manifest" | "sig" | "iid" | "$schema">;

function approve(target: ConsentTarget, body: Approval): Promise<Schemas["AddonInstallView"]> {
  if (target.kind === "local") {
    const { manifest, sig, iid } = target;
    return unwrap(api.POST("/api/v1/addon-installs", { body: { ...body, manifest, sig, iid } }));
  }
  const { ref, version, iid, from, source_id } = target;
  return unwrap(api.POST("/api/v1/marketplace/{ns}/{name}/install", { params: { path: pathOf(ref) }, body: { ...body, version, iid, from, source_id } }));
}

/** Reads again what an installation of v3 shows in: the catalog, the installations, the menu of the addons' pages and who holds the bot. */
export function addonInstallsChanged(qc: QueryClient) {
  for (const queryKey of [qk.addonCatalog, qk.addonInstalls, qk.addonMenu, qk.botSlot]) void qc.invalidateQueries({ queryKey });
}

/**
 * Approves a window: installs the addon, updates it or rolls it back. The cache of mutations holds the
 * password it was called with: with no time to keep it, the caller's reset() once it is settled drops it.
 */
export function approvingAddon(qc: QueryClient, target: ConsentTarget) {
  return mutationOptions({
    gcTime: 0,
    mutationFn: (body: Approval) => approve(target, body),
    // A refusal is read again too: the server may have undone what it had begun.
    onSettled: () => addonInstallsChanged(qc),
  });
}

export const useApproveAddon = (target: ConsentTarget) => useMutation(approvingAddon(useQueryClient(), target));
