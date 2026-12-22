// A page of an addon of protocol v3 (spec §8.6). The panel serves the page's files itself into a
// frame sandboxed without allow-same-origin: it has an opaque origin, so no cookie, no storage,
// no admin API and no reach into this window. All it has is the bridge (addon-page-bridge.ts). Here
// are the frame and what stands in place of a page that is not there.
import { Link } from "@tanstack/react-router";
import { CircleAlert, Hourglass, LogOut, RefreshCw, ShieldOff, type LucideIcon } from "lucide-react";
import { useRef, useState, type ReactNode } from "react";
import type { AddonPages } from "../../api/hooks";
import { Button, EmptyState, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { localized } from "../../lib/localized";
import { frameSource } from "./addon-bridge-model";
import { usePageBridge, type Gone, type OpenedPage } from "./addon-page-bridge";

/** The page fills the content area below the header, but never gets too short to use. */
export const FRAME_HEIGHT = "max(480px, calc(100dvh - 176px))";
/** The least a page may ask to be: one line of text with its margins. */
const LEAST_HEIGHT = 80;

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

function Instead({ icon, title, text, children }: { icon: LucideIcon; title: string; text: string; children?: ReactNode }) {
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

function OpenPage({ iid, view, page, frameURL, onGone }: OpenedPage) {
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

