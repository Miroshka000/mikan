// The addons of protocol v3 as the admin installs them: what the signed indexes offer, the window of
// consent of a version, and its approval.
import { mutationOptions, queryOptions, useInfiniteQuery, useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { getLocale } from "../../i18n";
import { localized } from "../../lib/localized";
import { api, unwrap, type Schemas } from "../client";
import { qk } from "./keys";

/** How often a catalog the panel has not read yet is asked about again. */
const UNREAD_MS = 10_000;

/** What the catalog, the registry and the sources offer; with `ref` one addon, with its publisher and versions. Only for a panel with the addons v3. */
export function useAddonCatalog(ref?: string, enabled = true) {
  return useQuery({
    enabled,
    queryKey: qk.addonCatalogOf(ref),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-catalog", { params: { query: { ref } }, signal })),
    refetchInterval: (q) => (q.state.data?.places.some((p) => p.state === "unread" && !p.error) ? UNREAD_MS : false),
  });
}

/** A version of an addon somebody lists. With `iid` it updates that installation, or rolls it back; without `version` it is the last one. */
export type ListedAddon = { kind: "listed"; ref: string } & Pick<Schemas["AddonConsentPreviewInputBody"], "version" | "iid" | "from" | "source_id">;
/** An addon of the admin's own, by the files as they are: the signature and the hash are over their very bytes. */
type LocalAddon = { kind: "local" } & Pick<Schemas["AddonLocalPreviewInputBody"], "manifest" | "sig" | "iid">;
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

/** The images `mikan addon build` made on the server. They come from its console, so each opening of the list asks anew. */
export function useAddonBuilds() {
  return useQuery({
    queryKey: qk.addonBuilds,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-installs/builds", { signal })),
    select: (r) => r.builds,
    staleTime: 0,
  });
}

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

/** Reads again what an installation of v3 shows in: the catalog, the installations, the menu of the addons' pages, who holds the bot and the payment methods. */
function addonInstallsChanged(qc: QueryClient) {
  for (const queryKey of [qk.addonCatalog, qk.addonInstalls, qk.addonMenu, qk.botSlot, qk.paymentMethods]) void qc.invalidateQueries({ queryKey });
}

/**
 * Approves a window: installs the addon, updates it or rolls it back. The cache of mutations holds the
 * password it was called with: with no time to keep it, the caller's reset() once it is settled drops it.
 */
function approvingAddon(qc: QueryClient, target: ConsentTarget) {
  return mutationOptions({
    gcTime: 0,
    mutationFn: (body: Approval) => approve(target, body),
    // A refusal is read again too: the server may have undone what it had begun.
    onSettled: () => addonInstallsChanged(qc),
  });
}

export const useApproveAddon = (target: ConsentTarget) => useMutation(approvingAddon(useQueryClient(), target));

// What is installed.

export type AddonBrief = Schemas["AddonInstallBrief"];
export type AddonInstall = Schemas["AddonInstallView"];

/** How often an installation is asked about again: while the server brings a build up, and otherwise, for how the addon does. */
const MOVING_MS = 5_000;
const WATCHED_MS = 30_000;

const pollOf = (list: readonly AddonBrief[]): number => (list.some((i) => i.state === "installing" || i.update?.state === "active") ? MOVING_MS : WATCHED_MS);

const addonInstallsQuery = queryOptions({
  queryKey: qk.addonInstalls,
  queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-installs", { signal })),
});

/** The installations of addons v3 in brief. */
export function useAddonInstalls(enabled: boolean) {
  return useQuery({ ...addonInstallsQuery, enabled, select: (r) => r.installs, refetchInterval: (q) => pollOf(q.state.data?.installs ?? []) });
}

/** The card of an installation; a 404 for one that is not there or is removed. */
export function useAddonInstall(iid: string, enabled: boolean) {
  return useQuery({
    queryKey: qk.addonInstall(iid),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-installs/{iid}", { params: { path: { iid } }, signal })),
    enabled,
    refetchInterval: (q) => (q.state.data ? pollOf([q.state.data]) : false),
  });
}

/** The names of installations the panel gave by their ids; the ids themselves where it cannot be asked. */
export async function addonNames(qc: QueryClient, iids: readonly string[]): Promise<string[]> {
  const known = await qc.fetchQuery(addonInstallsQuery).catch(() => undefined);
  return iids.map((iid) => localized(known?.installs.find((i) => i.iid === iid)?.name, iid));
}

export type AddonAction = "suspend" | "emergency_stop" | "resume" | "stop" | "start" | "remove";
/** An action, with the admin's password where bringing the permissions back takes it. */
type AddonOrder = { action: AddonAction; password?: string; totp?: string };

function order(iid: string, { action, password, totp }: AddonOrder): Promise<Schemas["AddonActionResult"]> {
  const params = { path: { iid } };
  switch (action) {
    case "suspend":
      return unwrap(api.POST("/api/v1/addon-installs/{iid}/suspend", { params, body: { reason: "admin" } }));
    case "emergency_stop":
      return unwrap(api.POST("/api/v1/addon-installs/{iid}/suspend", { params, body: { reason: "emergency_stop" } }));
    case "resume":
      return unwrap(api.POST("/api/v1/addon-installs/{iid}/resume", { params, body: { password, totp } }));
    case "stop":
      return unwrap(api.POST("/api/v1/addon-installs/{iid}/stop", { params }));
    case "start":
      return unwrap(api.POST("/api/v1/addon-installs/{iid}/start", { params }));
    case "remove":
      return unwrap(api.POST("/api/v1/addon-installs/{iid}/remove", { params }));
  }
}

/** Stops an installation, brings it back or removes it. The caller's reset() drops the password, as with an approval. */
export function useAddonAction(iid: string) {
  const qc = useQueryClient();
  return useMutation({
    gcTime: 0,
    mutationFn: (what: AddonOrder) => order(iid, what),
    // A refusal is read again too: the installation is in another state than the page thinks.
    onSettled: () => addonInstallsChanged(qc),
  });
}

/** Changes what an installation may do. The caller's reset() drops the password, as with an approval. */
export function useEditAddonGrant(iid: string) {
  const qc = useQueryClient();
  return useMutation({
    gcTime: 0,
    mutationFn: (body: Schemas["AddonGrantEditInputBody"]) => unwrap(api.PATCH("/api/v1/addon-installs/{iid}/grant", { params: { path: { iid } }, body })),
    onSuccess: (view) => qc.setQueryData(qk.addonInstall(iid), view),
    onSettled: () => addonInstallsChanged(qc),
  });
}

/** The panel writes its counts of what the addons do once a minute. */
const COUNTED_MS = 60_000;

type ActivityDays = 1 | 7 | 30;

/** What an installation did in the last days. */
export function useAddonActivity(iid: string, days: ActivityDays) {
  return useQuery({
    queryKey: qk.addonActivity(iid, days),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-installs/{iid}/activity", { params: { path: { iid }, query: { days } }, signal })),
    refetchInterval: COUNTED_MS,
  });
}

/** Its changes before the one `from`, a page at a time; nothing is asked without it. */
export function useAddonChanges(iid: string, days: ActivityDays, from: number | undefined) {
  return useInfiniteQuery({
    queryKey: qk.addonChanges(iid, days, from ?? 0),
    enabled: from !== undefined,
    initialPageParam: from ?? 0,
    queryFn: async ({ pageParam, signal }) =>
      (await unwrap(api.GET("/api/v1/addon-installs/{iid}/activity", { params: { path: { iid }, query: { days, before: pageParam } }, signal }))).changes,
    getNextPageParam: (last) => last.next || undefined,
  });
}

/** Sets how much an installation may send outside a day. The caller's reset() drops the password, as with an approval. */
export function useSetAddonEgressLimit(iid: string) {
  const qc = useQueryClient();
  return useMutation({
    gcTime: 0,
    mutationFn: (body: Schemas["AddonEgressLimitInputBody"]) => unwrap(api.PATCH("/api/v1/addon-installs/{iid}/egress-limit", { params: { path: { iid } }, body })),
    onSettled: () => qc.invalidateQueries({ queryKey: qk.addonInstall(iid) }),
  });
}

// The bot of the service and the chats it publishes in.

/** Who answers in the bot, and the installations it may be handed to. Only for a panel with the addons v3. */
export function useBotHolder(enabled = true) {
  return useQuery({ queryKey: qk.botHolder, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/telegram/holder", { signal })), enabled });
}

/** Hands the bot to an installation. The caller's reset() drops the password, as with an approval. */
export function useTakeBotHolder(iid: string) {
  const qc = useQueryClient();
  return useMutation({
    gcTime: 0,
    mutationFn: (body: Schemas["BotHolderTakeInputBody"]) => unwrap(api.POST("/api/v1/addon-installs/{iid}/holder", { params: { path: { iid } }, body })),
    // A refusal is read again too: the bot or the permissions are not those the admin saw.
    onSettled: () => {
      addonInstallsChanged(qc);
      void qc.invalidateQueries({ queryKey: qk.telegram });
    },
  });
}

/** The groups and channels granted to an installation, with those the panel took back. */
export function useAddonChats(iid: string) {
  return useQuery({
    queryKey: qk.addonChats(iid),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-installs/{iid}/chats", { params: { path: { iid } }, signal })),
    select: (r) => r.chats,
  });
}

/** A chat as the admin names it. */
export type ChatRef = Schemas["AddonChatRef"];

/** Asks Telegram of a chat before it is granted; nothing changes. */
export function useCheckAddonChat(iid: string) {
  return useMutation({ mutationFn: (body: ChatRef) => unwrap(api.POST("/api/v1/addon-installs/{iid}/chats/check", { params: { path: { iid } }, body })) });
}

/** Grants a chat as the check showed it. The caller's reset() drops the password, as with an approval. */
export function useGrantAddonChat(iid: string) {
  const qc = useQueryClient();
  return useMutation({
    gcTime: 0,
    mutationFn: (body: Schemas["AddonChatGrantInputBody"]) => unwrap(api.POST("/api/v1/addon-installs/{iid}/chats", { params: { path: { iid } }, body })),
    // The grant of the installation changes with its chats.
    onSettled: () => qc.invalidateQueries({ queryKey: qk.addonInstalls }),
  });
}

export function useRevokeAddonChat(iid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, thread_id: thread }: Pick<Schemas["AddonChatView"], "id" | "thread_id">) =>
      unwrap(api.DELETE("/api/v1/addon-installs/{iid}/chats/{chat}", { params: { path: { iid, chat: id }, query: { thread } } })),
    onSettled: () => qc.invalidateQueries({ queryKey: qk.addonInstalls }),
  });
}

// What the addons tell the admin.

/** The alerts of an installation, and whether they go to the alert channels too. */
export function useAddonAlerts(iid: string) {
  return useQuery({
    queryKey: qk.addonAlerts(iid),
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-installs/{iid}/alerts", { params: { path: { iid } }, signal })),
    refetchInterval: WATCHED_MS,
  });
}

/** Marks the alerts up to one as seen. The list is left as it is: what was new to the admin stays marked until its next read. */
export function useSeeAddonAlerts(iid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (upto: number) => unwrap(api.POST("/api/v1/addon-installs/{iid}/alerts/seen", { params: { path: { iid } }, body: { upto } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: qk.addonAlertsUnread }),
  });
}

export function useSetAddonAlertsOut(iid: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (out: boolean) => unwrap(api.PUT("/api/v1/addon-installs/{iid}/alerts/out", { params: { path: { iid } }, body: { out } })),
    onSettled: () => qc.invalidateQueries({ queryKey: qk.addonAlerts(iid) }),
  });
}

/** How often the count of unread alerts is asked for: it stands in the menu of every screen. */
const UNREAD_ALERTS_MS = 60_000;

/** How many alerts the admin has not seen, in all and by installation. */
export function useUnreadAddonAlerts(enabled: boolean) {
  return useQuery({
    queryKey: qk.addonAlertsUnread,
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/addon-alerts/unread", { signal })),
    enabled,
    staleTime: UNREAD_ALERTS_MS,
    refetchInterval: UNREAD_ALERTS_MS,
  });
}
