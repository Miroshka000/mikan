// The subscription page's body as the admin set it up (page.ts): its header, backdrop and
// blocks in their order. The page (main.tsx) gives it the subscriber's data; the admin's
// preview gives it a sample, so both show the same thing.
import { Check, ChevronDown, ChevronLeft, ChevronRight, Copy, Download, FileText, LifeBuoy, MapPin, QrCode, Send } from "lucide-react";
import { Fragment, useEffect, useRef, useState, type ReactNode } from "react";
import { Atmosphere } from "../components/atmosphere";
import { Bar, Button, Pill, QR, Ring, Skeleton } from "../components/ui";
import { t } from "../i18n";
import { bytes, dateLong, dateShort, expiryText } from "../lib/format";
import { Markdown } from "../lib/markdown";
import { safeHref } from "../lib/url";
import { appIcon, appNote, appRows, detect, waysToGet, type AppCatalog, type AppRow, type CatalogApp, type IconSource, type Platform, type Source } from "./apps";
import { Devices } from "./devices";
import { outside } from "./net";
import { backdropStyle, blockTitle, MINI_APP_ONLY, orderApps, PLATFORMS, type BlockType, type DocItem, type DocView, type PageBlock, type PageConfig, type PageLook } from "./page";
import { serversBlock } from "./servers";
import { localApp, localBlock, localDoc, textIn, type TextLang } from "./texts";
import type { Info } from "./types";

const PLATFORM_LABEL: Record<Platform, string> = { ios: "iPhone", android: "Android", windows: "Windows", macos: "Mac", linux: "Linux" };

/** What is behind the cards: the theme's dawn, or the admin's colour, gradient or picture. */
export function PageBackdrop({ look, image }: { look: PageLook; image?: string }) {
  const style = backdropStyle(look, image);
  if (!style) return <Atmosphere calm />;
  const dim = look.background.kind === "image" ? look.background.dim : 0;
  return (
    <div className="sub-backdrop" style={style} aria-hidden>
      {dim > 0 ? <i style={{ opacity: dim / 100 }} /> : null}
    </div>
  );
}

/** The column the page lives in, with the brand on top; lang is the language of the admin's texts. */
export function PageShell({ config, brand, logo, lang, right, children }: { config: PageConfig; brand: string; logo?: string; lang: TextLang; right?: ReactNode; children: ReactNode }) {
  const b = config.brand;
  const subtitle = textIn(lang, b.subtitle, b.i18n, "subtitle");
  const mark =
    b.logo === "image" && logo ? (
      <img src={logo} alt="" width={28} height={28} className="h-7 w-7 shrink-0 rounded-[9px] object-cover" decoding="async" />
    ) : b.logo === "emoji" && b.emoji ? (
      <span className="grid h-7 w-7 shrink-0 place-items-center text-[20px] leading-none" aria-hidden>
        {b.emoji}
      </span>
    ) : b.logo === "none" ? null : (
      <span className="font-display grid h-7 w-7 shrink-0 place-items-center rounded-[9px] bg-[var(--fill)] text-[13px] font-semibold text-[var(--on-fill)]" aria-hidden>
        {Array.from(brand || "V")[0]}
      </span>
    );
  return (
    <main className="calm-glass mx-auto flex max-w-[440px] flex-col gap-3 px-4 pt-[calc(24px+max(env(safe-area-inset-top),var(--tg-top,0px)))] pb-[calc(40px+max(env(safe-area-inset-bottom),var(--tg-bottom,0px)))]">
      <div className="flex items-center gap-2 px-1 pb-1">
        {mark}
        {subtitle ? (
          <span className="flex min-w-0 flex-col">
            <span className="font-display truncate text-[15px] leading-5 font-semibold tracking-tight">{brand}</span>
            <span className="truncate text-xs text-[var(--ink-500)]">{subtitle}</span>
          </span>
        ) : (
          <span className="font-display text-[15px] font-semibold tracking-tight">{brand}</span>
        )}
        {right}
      </div>
      {children}
    </main>
  );
}

type BlocksProps = {
  config: PageConfig;
  /** The language of the admin's texts: the visitor's on the page, the one picked in the admin's preview. */
  lang: TextLang;
  info: Info;
  subURL: string;
  /** The page runs as the bot's Mini App: the shop and promo codes show, links leave through Telegram. */
  tgMode: boolean;
  docs: DocItem[];
  /** The apps the page may show (the server's catalogue), which config.apps orders and hides. */
  catalog: AppCatalog;
  /** Where the apps' pictures are: the page's own links, or the admin's in the preview. */
  iconSrc: IconSource;
  /** The Mini App's own sections, built by the page: promo codes, the shop and the packages. */
  promo?: ReactNode;
  shop?: ReactNode;
  /** The Mini App's "new link" section: it needs the Telegram sign-in, so the page builds it. */
  reissue?: ReactNode;
  /** The shop sells here: "renew" goes to it instead of support. */
  selling?: boolean;
  /** Traffic packages on sale for the subscription on screen: for the main traffic, for these groups by name; go shows them. */
  buy?: { main: boolean; pools: Set<string>; go: () => void };
  reload: () => Promise<void>;
  /** Opens an instruction; back on the page, the focus goes to the element of id `from` (the instruction's row of the list without one). */
  onOpenDoc: (id: number, from?: string) => void;
  /** The platform tab open first; the admin's choice (or the device) when not given. */
  platform?: Platform;
};

/** The page's blocks in the admin's order, the ones turned off left out, their texts in the language of the admin's texts. */
export function PageBlocks(p: BlocksProps) {
  return (
    <>
      {p.config.blocks.map((b) => (b.on && (p.tgMode || !MINI_APP_ONLY.includes(b.type)) ? <Fragment key={b.id}>{block(localBlock(b, p.lang), p)}</Fragment> : null))}
    </>
  );
}

/** What a block of each type shows; null when it has nothing to show. */
const BLOCK_VIEWS: Record<BlockType, (b: PageBlock, p: BlocksProps) => ReactNode> = {
  announce: (b, p) => (p.info.announce ? <Announce block={b} text={p.info.announce} url={p.info.announce_url} /> : null),
  status: (_, p) => <Status info={p.info} selling={!!p.selling} />,
  promo: (_, p) => p.promo ?? null,
  shop: (_, p) => p.shop ?? null,
  traffic: (b, p) => <Traffic block={b} info={p.info} buy={p.buy} />,
  devices: (b, p) => (p.info.binding || p.info.devices?.length ? <Devices info={p.info} subURL={p.subURL} reload={p.reload} title={b.title} /> : null),
  apps: (b, p) => <Apps key={p.platform} block={b} info={p.info} config={p.config} lang={p.lang} catalog={p.catalog} iconSrc={p.iconSrc} docs={p.docs} subURL={p.subURL} tgMode={p.tgMode} platform={p.platform} onOpenDoc={p.onOpenDoc} />,
  guide: (b) => <Guide block={b} />,
  instructions: (b, p) => (p.docs.length ? <Instructions block={b} docs={p.docs.map((d) => localDoc(d, p.lang))} onOpen={p.onOpenDoc} /> : null),
  link: (b, p) => <SubLink block={b} subURL={p.subURL} qr={p.config.apps.qr} />,
  reissue: (_, p) => p.reissue ?? null,
  locations: (b, p) => <Servers block={b} info={p.info} />,
  telegram: (b, p) => {
    const telegram = safeHref(p.info.telegram);
    return telegram && !p.tgMode ? (
      <a className="btn btn-glass btn-block h-12 rounded-2xl" href={telegram} target="_blank" rel="noreferrer noopener">
        <Send size={18} aria-hidden /> {blockTitle(b, t("sub.openTelegram"))}
      </a>
    ) : null;
  },
  support: (b, p) => {
    const support = safeHref(p.info.support_url, { tg: true });
    return support ? (
      <a className="btn btn-glass btn-block h-12 rounded-2xl" href={support} target="_blank" rel="noreferrer noopener" {...outside(support)}>
        <LifeBuoy size={18} aria-hidden /> {blockTitle(b, t("sub.support"))}
      </a>
    ) : null;
  },
  text: (b, p) => (b.text ? <TextBlock block={b} tgMode={p.tgMode} /> : null),
  links: (b) => (b.links?.length ? <Links block={b} /> : null),
};

function block(b: PageBlock, p: BlocksProps): ReactNode {
  // A block of a type this page does not know shows nothing. Not Object.hasOwn: it is newer than
  // some phones' WebViews that open this page, and this runs for every block.
  return Object.prototype.hasOwnProperty.call(BLOCK_VIEWS, b.type) ? BLOCK_VIEWS[b.type](b, p) : null;
}

/** A block's heading: the admin's own, or its usual one. */
function Heading({ children, className = "mb-3" }: { children: ReactNode; className?: string }) {
  return <h2 className={`${className} text-[15px] font-semibold`}>{children}</h2>;
}

function Status({ info, selling }: { info: Info; selling: boolean }) {
  // What is left in the admin lists' words ("today", "5 days"); a term that has ended has no countdown.
  const left = info.expires_at ? expiryText(info.expires_at) : null;
  const firstName = info.name.split(/\s+/)[0] ?? "";
  const tone = ({ active: "ok", expiring: "warn", limited: "bad", expired: "bad", disabled: "off" } as const)[info.state];
  // Links from the server are followed only when they are http(s) (or Telegram's own).
  const support = safeHref(info.support_url, { tg: true });
  return (
    <section className="glass sub-card reveal p-4">
      <h1 className="font-display text-xl leading-7 font-medium tracking-tight">{t(`sub.status.${info.state}`, { name: firstName })}</h1>
      <div className="mt-2 flex items-center justify-between gap-2 text-[13px] text-[var(--ink-600)]">
        <span>{info.expires_at ? t("sub.until", { date: dateLong(info.expires_at) }) : t("sub.forever")}</span>
        {left && left.tone !== "bad" ? <Pill tone={tone}>{left.text}</Pill> : null}
      </div>
      {(info.state === "expired" || info.state === "limited" || info.state === "disabled") && support && !selling ? (
        <a className="btn btn-primary btn-block mt-4" href={support} target="_blank" rel="noreferrer noopener" {...outside(support)}>
          {t("sub.renew")}
        </a>
      ) : null}
    </section>
  );
}

function Traffic({ block: b, info, buy }: { block: PageBlock; info: Info; buy?: BlocksProps["buy"] }) {
  const used = info.used_up + info.used_down;
  const extra = info.extra ?? 0;
  // Traffic packages are spent after the tariff's traffic: they add to what is left.
  const left = info.limit != null ? Math.max(0, info.limit - used) + extra : null;
  const cap = info.limit != null ? Math.max(info.limit, used) + extra : 0;
  const pct = cap ? (used / cap) * 100 : 0;
  const ofTotal = (limit: number, more: number) => t("sub.of", { total: more > 0 ? t("sub.plusPackages", { limit: bytes(limit), extra: bytes(more) }) : bytes(limit) });
  const [leftValue, leftUnit] = left != null ? bytes(left).split(" ") : ["∞", ""];
  const numbers = (
    <>
      <Ring size={104} pct={pct} unlimited={info.limit == null} label={leftValue} sub={left != null ? t("sub.left", { unit: leftUnit ?? "" }) : t("sub.unlimited")} />
      <div className="flex flex-col gap-2 text-xs text-[var(--ink-500)]">
        <div>
          {t("sub.used")}
          <b className="num block text-base font-medium text-[var(--ink-900)]">{info.limit != null ? `${bytes(used)} ${ofTotal(info.limit, extra)}` : bytes(used)}</b>
        </div>
        {buy?.main && info.limit != null ? (
          <button type="button" className="btn btn-glass h-9 self-start rounded-xl px-3 text-[13px]" onClick={buy.go} aria-label={t("sub.buyMoreMain")}>
            {t("sub.buyMore")}
          </button>
        ) : null}
        {info.resets_at ? (
          <div>
            {t("sub.resets")}
            <b className="block text-base font-medium text-[var(--ink-900)]">{dateShort(info.resets_at)}</b>
          </div>
        ) : null}
        {info.device_limit ? (
          <div>
            {t("sub.devices")}
            <b className="num block text-base font-medium text-[var(--ink-900)]">{t(info.device_mode === "online" ? "sub.upToOnline" : "sub.upTo", { n: info.device_limit })}</b>
          </div>
        ) : null}
        {info.speed_limit ? (
          <div>
            {t("sub.speed")}
            <b className="num block text-base font-medium text-[var(--ink-900)]">{t("sub.speedUpTo", { n: info.speed_limit })}</b>
          </div>
        ) : null}
      </div>
    </>
  );
  return (
    <>
      {b.title ? (
        <section className="glass sub-card p-4">
          <Heading>{b.title}</Heading>
          <div className="grid grid-cols-[104px_1fr] items-center gap-4">{numbers}</div>
        </section>
      ) : (
        <section className="glass sub-card grid grid-cols-[104px_1fr] items-center gap-4 p-4">{numbers}</section>
      )}
      {info.pools?.length ? (
        <section className="glass sub-card p-4">
          <Heading>{t("sub.pools")}</Heading>
          <ul className="flex flex-col gap-3">
            {info.pools.map((pool) => (
              <li key={pool.name}>
                <div className="mb-1 flex items-center justify-between gap-2 text-[13px]">
                  <span className="font-medium">{pool.name}</span>
                  <span className="num text-xs text-[var(--ink-600)]">{pool.limit != null ? `${bytes(pool.used)} ${ofTotal(pool.limit, pool.extra ?? 0)}` : `${bytes(pool.used)} · ${t("sub.poolUnlimited")}`}</span>
                </div>
                {pool.limit != null ? <Bar label={pool.name} pct={Math.min(100, (pool.used / (Math.max(pool.limit, pool.used) + (pool.extra ?? 0))) * 100)} /> : null}
                {pool.limit != null && pool.used >= pool.limit && !pool.extra ? <p className="mt-1 text-xs text-[var(--berry-600)]">{t("sub.poolOut")}</p> : null}
                {pool.limit != null && buy?.pools.has(pool.name) ? (
                  <button type="button" className="link-btn mt-1 text-xs" onClick={buy.go} aria-label={t("sub.buyMoreOf", { name: pool.name })}>
                    {t("sub.buyMore")}
                  </button>
                ) : null}
              </li>
            ))}
          </ul>
        </section>
      ) : null}
    </>
  );
}

/** The tab a page opens on: the admin's, or the visitor's device. */
export function firstPlatform(config: PageConfig, detected: Platform): Platform {
  return config.apps.platform === "auto" ? detected : config.apps.platform;
}

/** Each platform's apps the page offers (appRows), in the page's order, the admin's texts of them in lang. */
function platformRows(catalog: AppCatalog, config: PageConfig, lang: TextLang, info: Info, subURL: string): Record<Platform, AppRow[]> {
  const values = { url: subURL, brand: info.brand, happ: info.happ_link, smproxy: info.smproxy_link };
  const rows = (k: Platform) => appRows(orderApps(catalog[k], config.apps[k]), info.blocked_apps, values).map((r) => ({ ...r, app: localApp(r.app, lang) }));
  return Object.fromEntries(PLATFORMS.map((k) => [k, rows(k)])) as Record<Platform, AppRow[]>;
}

// Where "Connect a device" was left when one of its instructions opened: the page shows the
// instruction in place of its blocks, and the tab and the open row come back with them,
// unless the tab to open first has changed meanwhile (the admin's preview).
let appsLeft: { want: Platform; tab: Platform; open: string | null } | undefined;

type AppsProps = Pick<BlocksProps, "config" | "lang" | "catalog" | "iconSrc" | "docs" | "subURL" | "tgMode" | "platform" | "onOpenDoc"> & { block: PageBlock; info: Info };

function Apps({ block: b, info, config, lang, catalog, iconSrc, docs, subURL, tgMode, platform, onOpenDoc }: AppsProps) {
  const lists = platformRows(catalog, config, lang, info, subURL);
  const shown = PLATFORMS.filter((k) => lists[k].length > 0);
  const want = platform ?? firstPlatform(config, detectOnce());
  const left = appsLeft?.want === want ? appsLeft : undefined;
  const [current, setCurrent] = useState<Platform>(() => left?.tab ?? (shown.includes(want) ? want : (shown[0] ?? want)));
  // The app whose ways to get it are open under its row.
  const [open, setOpen] = useState<string | null>(() => left?.open ?? null);
  useEffect(() => {
    appsLeft = undefined;
  }, []);
  if (shown.length === 0) return null;
  const tab = shown.includes(current) ? current : shown[0]!;
  return (
    <section className="glass sub-card p-4">
      <Heading>{blockTitle(b, t("sub.connect"))}</Heading>
      {shown.length > 1 ? (
        <div className="mb-3 flex gap-1 overflow-x-auto rounded-[14px] bg-[var(--hover)] p-1" role="group" aria-label={t("sub.platform")}>
          {shown.map((k) => (
            <button
              key={k}
              type="button"
              aria-pressed={tab === k}
              onClick={() => {
                setCurrent(k);
                setOpen(null);
              }}
              className="h-8 flex-auto shrink-0 rounded-[10px] px-1.5 text-xs font-semibold whitespace-nowrap text-[var(--ink-600)] aria-pressed:bg-[var(--surface-solid)] aria-pressed:text-[var(--ink-900)] aria-pressed:shadow-sm"
            >
              {PLATFORM_LABEL[k]}
            </button>
          ))}
        </div>
      ) : null}
      <div className="row-list">
        {lists[tab].map((row, i) => (
          <AppItem
            key={row.app.id}
            row={row}
            iconSrc={iconSrc}
            first={i === 0}
            docs={docs}
            subURL={subURL}
            tgMode={tgMode}
            open={open === row.app.id}
            onToggle={() => setOpen(open === row.app.id ? null : row.app.id)}
            onOpenDoc={(id) => {
              appsLeft = { want, tab, open };
              onOpenDoc(id, `app-doc-${row.app.id}`);
            }}
          />
        ))}
      </div>
    </section>
  );
}

const QUIET_LINK = "link-btn mt-1 inline-flex min-h-6 items-center gap-1 text-xs";

type AppItemProps = { row: AppRow; iconSrc: IconSource; first: boolean; docs: DocItem[]; subURL: string; tgMode: boolean; open: boolean; onToggle: () => void; onOpenDoc: (id: number) => void };

/** An app's row: its icon, name and note, how to get it and "Add". */
function AppItem({ row: { app: a, link }, iconSrc, first, docs, subURL, tgMode, open, onToggle, onOpenDoc }: AppItemProps) {
  const { sources, doc, toggles } = waysToGet(a, (id) => docs.some((d) => d.id === id));
  const panel = `app-get-${a.id}`;
  const note = appNote(a);
  return (
    <div className="grid grid-cols-[40px_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-2 py-2">
      <AppMark app={a} src={iconSrc} />
      <div className="min-w-0">
        <div className="text-sm font-semibold">{a.name}</div>
        <div className="text-xs text-[var(--ink-500)]">
          {first ? (
            <span className="font-medium text-[var(--mikan-700)]">
              {t("sub.recommended")}
              {note ? " · " : ""}
            </span>
          ) : null}
          {note}
        </div>
        <GetApp app={a} sources={sources} doc={doc} panel={toggles ? panel : undefined} open={open} onToggle={onToggle} onOpenDoc={onOpenDoc} />
      </div>
      {link ? (
        <a className={first ? "btn btn-primary btn-sm" : "btn btn-glass btn-sm"} href={link} title={tgMode ? t("sub.tgBrowser") : undefined} {...outside(subURL + "#open=" + encodeURIComponent(a.id))}>
          {t("common.add")}
        </a>
      ) : null}
      {open && toggles ? (
        <div id={panel} role="group" aria-label={t("sub.downloadOf", { name: a.name })} className="col-span-2 col-start-2 flex flex-wrap gap-2">
          {sources.map((s, i) => (
            <a key={i} className="btn btn-glass btn-sm" href={s.href} target="_blank" rel="noreferrer noopener" {...outside(s.href)}>
              {s.label}
            </a>
          ))}
          {doc ? <GuideButton app={a} doc={doc} className="btn btn-glass btn-sm" onOpenDoc={onOpenDoc} /> : null}
        </div>
      ) : null}
    </div>
  );
}

const MARK = "h-10 w-10 shrink-0 rounded-xl border border-[var(--hairline)] bg-[var(--surface-solid)]";

/** An app's icon, 40 pixels square: its picture, its emoji or the first letter of its name. A picture that does not load is the letter. */
export function AppMark({ app, src }: { app: Pick<CatalogApp, "id" | "name" | "icon">; src: IconSource }) {
  const [failed, setFailed] = useState("");
  const icon = appIcon(app, (a) => {
    const url = src(a);
    return url === failed ? undefined : url;
  });
  if (icon.kind === "image") return <img src={icon.src} alt="" width={40} height={40} decoding="async" className={`${MARK} object-cover`} onError={() => setFailed(icon.src)} />;
  return (
    <span className={`${MARK} grid place-items-center ${icon.kind === "emoji" ? "text-[22px] leading-none" : "font-display text-sm font-semibold text-[var(--ink-700)]"}`} aria-hidden>
      {icon.kind === "emoji" ? icon.emoji : icon.letter}
    </span>
  );
}

/** The way to get an app, under its note: the button that shows its sources (panel, the id of what it shows), its one download, or its instruction. */
function GetApp({ app: a, sources, doc, panel, open, onToggle, onOpenDoc }: { app: CatalogApp; sources: Source[]; doc: number; panel?: string; open: boolean; onToggle: () => void; onOpenDoc: (id: number) => void }) {
  const label = t("sub.downloadOf", { name: a.name });
  if (panel) {
    return (
      <button type="button" className={QUIET_LINK} aria-expanded={open} aria-controls={panel} aria-label={label} onClick={onToggle}>
        <Download size={14} aria-hidden /> {t("sub.download")}
        <ChevronDown size={14} className={`transition-transform ${open ? "rotate-180" : ""}`} aria-hidden />
      </button>
    );
  }
  const only = sources[0];
  if (only) {
    return (
      <a className={QUIET_LINK} href={only.href} target="_blank" rel="noreferrer noopener" title={only.label} aria-label={label} {...outside(only.href)}>
        <Download size={14} aria-hidden /> {t("sub.download")}
      </a>
    );
  }
  return doc ? <GuideButton app={a} doc={doc} className={QUIET_LINK} onOpenDoc={onOpenDoc} /> : null;
}

/** The button of an app's instruction; back from it, the page puts the focus on it again (its id). */
function GuideButton({ app, doc, className, onOpenDoc }: { app: CatalogApp; doc: number; className: string; onOpenDoc: (id: number) => void }) {
  return (
    <button type="button" id={`app-doc-${app.id}`} className={className} onClick={() => onOpenDoc(doc)} aria-label={t("sub.guideOf", { name: app.name })}>
      <FileText size={14} aria-hidden /> {t("sub.guide")}
    </button>
  );
}

let detected: Platform | undefined;
// The device does not change while the page is open.
const detectOnce = (): Platform => (detected ??= detect());

function Guide({ block: b }: { block: PageBlock }) {
  return (
    <section className="glass sub-card p-4">
      <Heading>{blockTitle(b, t("sub.howTo"))}</Heading>
      <ol className="flex flex-col gap-3 text-[13px] text-[var(--ink-600)]">
        {([1, 2, 3] as const).map((n) => (
          <li key={n} className="grid grid-cols-[28px_1fr] items-start gap-3">
            <span className="font-display grid h-7 w-7 place-items-center rounded-full border border-[var(--hairline)] bg-[var(--surface-solid)] text-xs font-semibold">{n}</span>
            <div>
              <b className="block font-semibold text-[var(--ink-900)]">{t(`sub.steps.${n}.title`)}</b>
              {t(`sub.steps.${n}.text`)}
            </div>
          </li>
        ))}
      </ol>
    </section>
  );
}

function Instructions({ block: b, docs, onOpen }: { block: PageBlock; docs: DocItem[]; onOpen: (id: number) => void }) {
  return (
    <section className="glass sub-card p-4">
      <Heading className="mb-1">{blockTitle(b, t("sub.docs"))}</Heading>
      <ul className="row-list">
        {docs.map((d) => (
          <li key={d.id}>
            <button type="button" id={`doc-${d.id}`} className="grid w-full grid-cols-[32px_minmax(0,1fr)_auto] items-center gap-3 py-3 text-left" onClick={() => onOpen(d.id)}>
              <span className="grid h-8 w-8 place-items-center rounded-[10px] bg-[var(--hover)] text-base leading-none text-[var(--ink-600)]" aria-hidden>
                {d.emoji || <FileText size={16} />}
              </span>
              <span className="min-w-0">
                <span className="block truncate text-sm font-semibold">{d.title}</span>
                {d.platform ? <span className="block text-xs text-[var(--ink-500)]">{PLATFORM_LABEL[d.platform as Platform] ?? d.platform}</span> : null}
              </span>
              <ChevronRight size={18} className="text-[var(--ink-400)]" aria-hidden />
            </button>
          </li>
        ))}
      </ul>
    </section>
  );
}

function SubLink({ block: b, subURL, qr }: { block: PageBlock; subURL: string; qr: boolean }) {
  const [showQR, setShowQR] = useState(false);
  const [copied, setCopied] = useState(false);
  const field = useRef<HTMLSpanElement>(null);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(subURL);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2000);
    } catch {
      // No clipboard here: the code, or the link selected for the system's own copy.
      if (qr) setShowQR(true);
      else if (field.current) window.getSelection()?.selectAllChildren(field.current);
    }
  };
  return (
    <section className="glass sub-card p-4">
      <Heading>{blockTitle(b, t("sub.link"))}</Heading>
      <div className="link-field">
        <span ref={field} className="mono">
          {subURL}
        </span>
        <button type="button" className="icon-btn" onClick={copy} aria-label={t("common.copyLink")}>
          {copied ? <Check size={18} className="text-[var(--leaf-500)]" /> : <Copy size={18} />}
        </button>
      </div>
      {qr ? (
        <>
          <button type="button" className="btn btn-glass btn-sm mt-2" onClick={() => setShowQR((v) => !v)} aria-expanded={showQR}>
            <QrCode size={16} aria-hidden /> {t("sub.qrOther")}
          </button>
          {showQR ? (
            <div className="mt-3 flex justify-center">
              <QR value={subURL} size={200} />
            </div>
          ) : null}
        </>
      ) : null}
    </section>
  );
}

function Announce({ block: b, text, url }: { block: PageBlock; text: string; url?: string }) {
  const href = safeHref(url, { tg: true });
  return (
    <section className="glass sub-card p-4" role="note">
      {b.title ? <Heading className="mb-1">{b.title}</Heading> : null}
      <p className="break-words whitespace-pre-wrap text-[13px] leading-5 text-[var(--ink-700)]">{text}</p>
      {href ? (
        <a className="btn btn-glass btn-sm mt-3" href={href} target="_blank" rel="noreferrer noopener" {...outside(href)}>
          {t("sub.announceMore")}
        </a>
      ) : null}
    </section>
  );
}

/** The subscriber's servers by the sections they are in, each under its heading; its nodes when none is in one. */
function Servers({ block: b, info }: { block: PageBlock; info: Info }) {
  const shown = serversBlock(info);
  if (!shown) return null;
  return (
    <section className="glass sub-card p-4">
      <Heading>{blockTitle(b, t("sub.locations"))}</Heading>
      {"nodes" in shown ? (
        <Chips names={shown.nodes} places />
      ) : (
        <div className="flex flex-col gap-4">
          {shown.sections.map((s, i) => (
            <div key={`${i}:${s.name}`}>
              {s.name ? <h3 className="mb-2 text-[13px] font-semibold break-words text-[var(--ink-700)]">{s.name}</h3> : null}
              <Chips names={s.servers} />
            </div>
          ))}
        </div>
      )}
    </section>
  );
}

/** Names in a row of chips; places marks them as the places they are (the nodes). */
function Chips({ names, places }: { names: string[]; places?: boolean }) {
  return (
    <ul className="flex flex-wrap gap-2">
      {names.map((n, i) => (
        <li key={`${i}:${n}`} className="inline-flex h-8 max-w-full items-center gap-1.5 rounded-full border border-[var(--hairline)] bg-[var(--surface-soft)] px-3 text-[13px] font-medium text-[var(--ink-700)]">
          {places ? <MapPin size={14} className="shrink-0 text-[var(--mikan-600)]" aria-hidden /> : null}
          <span className="truncate" title={n}>
            {n}
          </span>
        </li>
      ))}
    </ul>
  );
}

/** Links of the Markdown open outside the Mini App (Telegram's bridge), in a new tab elsewhere. */
const mdLink = (tgMode: boolean) => (tgMode ? (href: string) => outside(href) : undefined);

function TextBlock({ block: b, tgMode }: { block: PageBlock; tgMode: boolean }) {
  return (
    <section className="glass sub-card p-4">
      {b.title ? <Heading>{b.title}</Heading> : null}
      <Markdown text={b.text ?? ""} link={mdLink(tgMode)} />
    </section>
  );
}

function Links({ block: b }: { block: PageBlock }) {
  const buttons = (b.links ?? []).map((l, i) => {
    const href = safeHref(l.url, { tg: true });
    return href ? (
      <a key={i} className="btn btn-glass btn-block h-12 rounded-2xl" href={href} target="_blank" rel="noreferrer noopener" {...outside(href)}>
        {l.emoji ? (
          <span className="text-base leading-none" aria-hidden>
            {l.emoji}
          </span>
        ) : null}
        <span className="truncate">{l.label}</span>
      </a>
    ) : null;
  });
  if (!b.title) return <>{buttons}</>;
  return (
    <section className="glass sub-card p-4">
      <Heading>{b.title}</Heading>
      <div className="flex flex-col gap-2">{buttons}</div>
    </section>
  );
}

/** An instruction on a screen of its own, with the way back to the page; lang is the language of the admin's texts. */
export function DocScreen({ item, load, onBack, tgMode, lang }: { item?: DocItem; load: () => Promise<DocView>; onBack: () => void; tgMode: boolean; lang: TextLang }) {
  const [loaded, setLoaded] = useState<DocView | "loading" | "failed">("loading");
  // Texts are picked at render time: a switch of the language shows the other one at once.
  const doc = typeof loaded === "object" ? localDoc(loaded, lang) : loaded;
  const [attempt, setAttempt] = useState(0);
  const heading = useRef<HTMLHeadingElement>(null);
  const loadRef = useRef(load);
  loadRef.current = load;
  useEffect(() => {
    let live = true;
    setLoaded("loading");
    loadRef
      .current()
      .then((d) => live && setLoaded(d))
      .catch(() => live && setLoaded("failed"));
    return () => {
      live = false;
    };
  }, [attempt]);
  useEffect(() => {
    if (typeof loaded === "object") heading.current?.focus();
  }, [loaded]);
  const shown = typeof doc === "object" ? doc : item && localDoc(item, lang);
  return (
    <>
      <div>
        <Button variant="ghost" size="sm" className="-ml-2" onClick={onBack}>
          <ChevronLeft size={16} aria-hidden /> {t("sub.docsBack")}
        </Button>
      </div>
      <article className="glass sub-card p-4" aria-busy={doc === "loading" || undefined}>
        {shown ? (
          <div className="mb-3 flex items-start gap-3">
            {shown.emoji ? (
              <span className="text-[24px] leading-7" aria-hidden>
                {shown.emoji}
              </span>
            ) : null}
            <div className="min-w-0">
              <h1 ref={heading} tabIndex={-1} className="font-display text-xl leading-7 font-medium tracking-tight outline-none">
                {shown.title}
              </h1>
              {shown.platform ? <div className="mt-1 text-xs text-[var(--ink-500)]">{PLATFORM_LABEL[shown.platform as Platform] ?? shown.platform}</div> : null}
            </div>
          </div>
        ) : null}
        {doc === "loading" ? (
          <div className="flex flex-col gap-2" role="status" aria-label={t("common.loading")}>
            <Skeleton style={{ width: "92%" }} />
            <Skeleton style={{ width: "80%" }} />
            <Skeleton style={{ width: "86%" }} />
            <Skeleton style={{ width: "40%" }} />
          </div>
        ) : doc === "failed" ? (
          <div role="alert">
            <p className="text-[13px] text-[var(--ink-600)]">{t("sub.docsFailed")}</p>
            <Button variant="primary" size="sm" className="mt-3" onClick={() => setAttempt((n) => n + 1)}>
              {t("common.retry")}
            </Button>
          </div>
        ) : doc.body ? (
          <Markdown text={doc.body} link={mdLink(tgMode)} />
        ) : (
          <p className="text-[13px] text-[var(--ink-500)]">{t("sub.docsEmpty")}</p>
        )}
      </article>
    </>
  );
}
