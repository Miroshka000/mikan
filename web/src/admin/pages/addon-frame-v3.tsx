// A page of an addon of protocol v3 (spec §8.6). The panel serves the page's files itself into a
// frame sandboxed without allow-same-origin: it has an opaque origin, so no cookie, no storage,
// no admin API and no reach into this window. All it has is the bridge (addon-bridge-model.ts), and
// this is the bridge's other end on the screen: the frame, the panel's dialogs and toasts with the
// addon's name, and what stands in place of a page that is not there.
import { Link, useNavigate } from "@tanstack/react-router";
import { CircleAlert, Hourglass, LogOut, RefreshCw, ShieldOff, type LucideIcon } from "lucide-react";
import { useEffect, useEffectEvent, useRef, useState } from "react";
import { errorText } from "../../api/client";
import { callAddonPage, reportAddonPageLeft, type AddonPages } from "../../api/hooks";
import { useToast } from "../../components/toast";
import { Button, EmptyState, Skeleton } from "../../components/ui";
import type { BridgeScreen } from "../../gen/bridge";
import { t, useLocale } from "../../i18n";
import { localized } from "../../lib/localized";
import { frameSource, openBridge, type Bridge, type Ending, type Target } from "./addon-bridge-model";
import { watchGestures } from "./addon-gesture";
import { panelLook, watchTheme } from "./addon-look";
import { usePageQuestions } from "./addon-question";

/** The page fills the content area below the header, but never gets too short to use. */
export const FRAME_HEIGHT = "max(480px, calc(100dvh - 176px))";
/** The least a page may ask to be: one line of text with its margins. */
const LEAST_HEIGHT = 80;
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
type Gone = Ending | "closed" | "stale";

type PageProps = { iid: string; view: AddonPages; page: string; frameURL: string };

/** The frame of a page of iid while its addon is ready, or why there is none. It holds one page: the caller gives each opening of each page a key of its own. */
export function AddonFrameV3({ iid, view, page }: { iid: string; view: AddonPages; page: string }) {
  const [gone, setGone] = useState<Gone | null>(null);
  const name = localized(view.name, iid);
  if (!view.ready || !view.frame_url) return <Instead icon={Hourglass} title={t("addonPage.waitingTitle")} text={t("addonPage.waitingText", { name })} />;
  const { url, own } = frameSource(view.frame_url, window.location);
  // By plain http a browser does not tell the panel that a frame asks, and the panel opens a page to nothing else.
  if (own && !window.isSecureContext) return <Instead icon={ShieldOff} title={t("addonPage.httpTitle")} text={t("addonPage.httpText")} />;
  if (gone) return <GonePage why={gone} name={name} host={new URL(url).host} onOpen={() => setGone(null)} />;
  return <OpenPage iid={iid} view={view} page={page} frameURL={url} onGone={setGone} />;
}

function Instead({ icon, title, text, children }: { icon: LucideIcon; title: string; text: string; children?: React.ReactNode }) {
  return (
    <section className="card glass">
      <EmptyState icon={icon} title={title} text={text}>
        {children}
      </EmptyState>
    </section>
  );
}

function GonePage({ why, name, host, onOpen }: { why: Gone; name: string; host: string; onOpen: () => void }) {
  if (why === "stale") {
    return (
      <Instead icon={RefreshCw} title={t("addonPage.staleTitle")} text={t("addonPage.staleText", { host })}>
        <Button variant="primary" onClick={() => window.location.reload()}>
          {t("addonPage.staleDo")}
        </Button>
      </Instead>
    );
  }
  const words = {
    left: { icon: LogOut, title: t("addonPage.leftTitle"), text: t("addonPage.leftText", { name }) },
    flood: { icon: CircleAlert, title: t("addonPage.floodTitle"), text: t("addonPage.floodText", { name }) },
    closed: { icon: LogOut, title: t("addonPage.closedTitle"), text: t("addonPage.closedText", { name }) },
  }[why];
  return (
    <Instead {...words}>
      <Button variant="primary" onClick={onOpen}>
        {t("addonPage.openAgain")}
      </Button>
    </Instead>
  );
}

function OpenPage({ iid, view, page, frameURL, onGone }: PageProps & { onGone: (why: Gone) => void }) {
  const frame = useRef<HTMLIFrameElement>(null);
  const bridge = usePageBridge({ iid, view, page, frameURL, onGone });
  const title = localized(view.pages.find((p) => p.id === page)?.title, page);
  return (
    <>
      {bridge.silent ? <SilentNote frameURL={frameURL} /> : null}
      <section className="card glass relative overflow-hidden" style={{ padding: 0 }}>
        {!bridge.loaded ? <FrameSkeleton /> : null}
        <iframe
          ref={frame}
          src={frameURL}
          title={title}
          // Scripts only: without allow-same-origin the page cannot read the panel's cookie, storage
          // or API, nor this window; the policy it is served with sandboxes it again.
          sandbox="allow-scripts"
          referrerPolicy="no-referrer"
          onLoad={() => bridge.onLoad(frame.current?.contentWindow ?? null)}
          className="block w-full border-0"
          // On the frame itself: a page told less than it asked for would have a scroll bar of its own.
          style={{ height: bridge.height === null ? FRAME_HEIGHT : Math.max(LEAST_HEIGHT, bridge.height), opacity: bridge.loaded ? 1 : 0 }}
        />
      </section>
      {bridge.dialog}
    </>
  );
}

function FrameSkeleton() {
  return (
    <div className="absolute inset-0 flex flex-col gap-4 p-5" role="status" aria-busy aria-label={t("addonPage.loading")}>
      <Skeleton style={{ width: 240, height: 28 }} />
      <Skeleton style={{ height: 96, borderRadius: 16 }} />
      <Skeleton style={{ flex: 1, borderRadius: 16 }} />
    </div>
  );
}

/** What to look at when a page has said nothing: a proxy before the panel is the usual cause of an empty frame. */
function SilentNote({ frameURL }: { frameURL: string }) {
  const { host, origin } = new URL(frameURL);
  const own = origin === window.location.origin;
  return (
    <div className="banner warn" role="status">
      <CircleAlert size={16} className="shrink-0" aria-hidden />
      <span className="min-w-0 flex-1">{own ? t("addonPage.silentOwn") : t("addonPage.silentDomain", { host })}</span>
      {own ? null : (
        <Link to="/settings" search={{ tab: "general" }} className="link-btn shrink-0">
          {t("addonPage.toSettings")}
        </Link>
      )}
    </div>
  );
}

/**
 * The bridge of the one frame this component shows, from its first load to its end. The frame and
 * the bridge are of one age: what the page is and may do is taken once, as the frame opens.
 */
function usePageBridge({ iid, view, page, frameURL, onGone }: PageProps & { onGone: (why: Gone) => void }) {
  const [facts] = useState({ iid, page, frameURL, pages: view.pages.map((p) => p.id), links: view.links, role: view.role });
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
  const onGo = useEffectEvent((target: Target) => void ("page" in target ? navigate({ to: "/addons/app/$id", params: { id: iid }, search: { page: target.page } }) : navigate({ to: SCREENS[target.screen] })));
  const onEnded = useEffectEvent((why: Ending) => {
    if (why === "left") reportAddonPageLeft(iid, page).catch((e: unknown) => toast.error(errorText(e)));
    onGone(why);
  });
  const onStale = useEffectEvent(() => onGone("stale"));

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

/** Whether ms have passed since the component came. */
function useElapsed(ms: number): boolean {
  const [elapsed, setElapsed] = useState(false);
  useEffect(() => {
    const timer = window.setTimeout(() => setElapsed(true), ms);
    return () => window.clearTimeout(timer);
  }, [ms]);
  return elapsed;
}

/**
 * Hears of a frame the admin panel's policy did not let open: stale for the page's own address, which
 * a tab opened before the addons got their domain does not know, left for any other, which the
 * page tried to go to.
 */
function watchPolicy(frameURL: string, stale: () => void, left: () => void): () => void {
  const own = new URL(frameURL).origin;
  const onBlocked = (e: SecurityPolicyViolationEvent) => {
    if (e.effectiveDirective !== "frame-src") return;
    if (URL.canParse(e.blockedURI) && new URL(e.blockedURI).origin === own) stale();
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
