// The bridge of an addon's page on the screen: the model (addon-bridge-model.ts) with what it asks
// of the panel, that is the addon's calls, the toasts and the dialogs with the addon's name, the
// panel's own screens, its theme and language, and whose the last click was.
import { useNavigate } from "@tanstack/react-router";
import { useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from "react";
import { errorText } from "../../api/client";
import { callAddonPage, reportAddonPageLeft, type AddonPages } from "../../api/hooks";
import { useToast } from "../../components/toast";
import type { BridgeScreen } from "../../gen/bridge";
import { t, useLocale } from "../../i18n";
import { localized } from "../../lib/localized";
import { openBridge, type Bridge, type Ending, type Target } from "./addon-bridge-model";
import { endOfBlocked, holdFrames } from "./addon-frame-policy";
import { watchGestures } from "./addon-gesture";
import { panelLook, watchTheme } from "./addon-look";
import { CLICK_MS, usePageQuestions } from "./addon-question";

/** A page that has said nothing for so long may be one the browser could not open: a frame tells nothing of that. */
const SILENT_MS = 10_000;

/** Where a page may take the admin in the panel. None of these addresses does anything by itself. */
const SCREENS = {
  overview: "/",
  users: "/users",
  tariffs: "/tariffs",
  nodes: "/nodes",
  payments: "/payments",
  addons: "/addons",
  diagnostics: "/diagnostics",
} as const satisfies Record<BridgeScreen, string>;

/** Why the frame was taken down. closed: by the admin; stale: this tab's policy knows no such address yet. */
export type Gone = Ending | "closed" | "stale";

/** A page in its frame: which, at what address, and whom to tell that the frame is to go. */
export type OpenedPage = { iid: string; view: AddonPages; page: string; frameURL: string; onGone: (why: Gone) => void };

/**
 * The bridge of the one frame this component shows, from its first load to its end. The frame and
 * the bridge are of one age: what the page is and may do is taken once, as the frame opens.
 */
export function usePageBridge({ iid, view, page, frameURL, onGone }: OpenedPage) {
  // The panel's own name is no link out, whatever the manifest says: an address of the panel may do something once it opens.
  const [facts] = useState({ iid, page, frameURL, pages: view.pages.map((p) => p.id), links: view.links.filter((host) => host !== window.location.hostname), role: view.role });
  const bridge = useRef<Bridge | null>(null);
  const [height, setHeight] = useState<number | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [heard, setHeard] = useState(false);
  const silent = useElapsed(SILENT_MS) && !heard;
  const name = localized(view.name, iid);
  const toast = useToast();
  const navigate = useNavigate();
  const { ask, dialog } = usePageQuestions({ name, placeOf: (target) => placeOf(target, view), onLeave: () => onGone("closed") });

  const onAsk = useEffectEvent(ask);
  const onToast = useEffectEvent((text: string, kind: "ok" | "error") => toast[kind](t("addonPage.toast", { name, text })));
  const onGo = useEffectEvent((target: Target) => {
    ignoreClicks();
    void ("page" in target ? navigate({ to: "/addons/app/$id", params: { id: iid }, search: { page: target.page } }) : navigate({ to: SCREENS[target.screen] }));
  });
  const onEnded = useEffectEvent((why: Ending) => {
    if (why === "left") reportAddonPageLeft(iid, page).catch((e: unknown) => toast.error(errorText(e)));
    onGone(why);
  });
  const onStale = useEffectEvent(() => onGone("stale"));

  // Before the page is here: its first script may send the frame elsewhere.
  useLayoutEffect(() => holdFrames(facts.frameURL), [facts]);

  useEffect(() => {
    const now = () => performance.now();
    const gestures = watchGestures(window, () => navigator.userActivation?.isActive, now);
    const opened = openBridge({
      ...facts,
      look: panelLook,
      gesture: gestures.now,
      call: (call, signal) => callAddonPage(facts.iid, facts.page, call, signal),
      resize: setHeight,
      toast: (text, kind) => onToast(text, kind),
      ask: (question, again) => onAsk(question, again),
      go: (target) => onGo(target),
      heard: () => setHeard(true),
      ended: (why) => onEnded(why),
      now,
    });
    bridge.current = opened;
    const stopTheme = watchTheme(opened.update);
    const stopPolicy = watchPolicy(facts.frameURL, () => onStale(), opened.left);
    return () => {
      stopPolicy();
      stopTheme();
      gestures.stop();
      opened.close();
    };
  }, [facts]);

  const locale = useLocale();
  useEffect(() => bridge.current?.update(), [locale]);

  const onLoad = (window: Window | null) => {
    setLoaded(true);
    bridge.current?.loaded(window);
  };
  return { height, loaded, silent, dialog, onLoad };
}

/** Takes no clicks on the panel for a moment: the second one of a double click in the page would land on the screen it went to. */
function ignoreClicks() {
  const panel = document.getElementById("root");
  if (!panel) return;
  panel.inert = true;
  window.setTimeout(() => (panel.inert = false), CLICK_MS);
}

/** Whether ms have passed since the component came. */
function useElapsed(ms: number): boolean {
  const [elapsed, setElapsed] = useState(false);
  useEffect(() => {
    const timer = window.setTimeout(() => setElapsed(true), ms);
    return () => window.clearTimeout(timer);
  }, [ms]);
  return elapsed;
}

/** Hears of a frame a policy of the admin panel did not let open (endOfBlocked). */
function watchPolicy(frameURL: string, stale: () => void, left: () => void): () => void {
  const onBlocked = (e: SecurityPolicyViolationEvent) => {
    if (e.effectiveDirective !== "frame-src") return;
    if (endOfBlocked(e, frameURL, window.location) === "stale") stale();
    else left();
  };
  document.addEventListener("securitypolicyviolation", onBlocked);
  return () => document.removeEventListener("securitypolicyviolation", onBlocked);
}

/** The name of where a page asks to go, as the panel itself has it. */
function placeOf(target: Target, view: AddonPages): string {
  if ("screen" in target) return t(`nav.${target.screen}`);
  return localized(view.pages.find((p) => p.id === target.page)?.title, target.page);
}
