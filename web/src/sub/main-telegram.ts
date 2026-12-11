// The Mini App's side of Telegram's bridge: the page tells Telegram it is ready and asks for its
// safe areas; Telegram tells the page of its safe areas, full screen, back button and payment sheet.
import { useEffect, useRef } from "react";
import { tgEvent, tgMode } from "./net";

/** Pauses between the reloads after a payment: the panel applies a paid one within seconds. */
const AFTER_PAYMENT_MS = [2_000, 5_000, 10_000];

type Insets = { top?: number; bottom?: number; left?: number; right?: number };

/**
 * Telegram's two safe areas: the device's (notch, home bar) and, in full screen, the room
 * its own buttons take on top of it. Their sums go to --tg-top and --tg-bottom on <html>,
 * which the page's padding takes when they exceed the browser's own safe area.
 */
const insets: { safe?: Insets; content?: Insets } = {};
function applyInsets() {
  const root = document.documentElement.style;
  const sum = (side: "top" | "bottom") => (insets.safe?.[side] ?? 0) + (insets.content?.[side] ?? 0);
  root.setProperty("--tg-top", `${sum("top")}px`);
  root.setProperty("--tg-bottom", `${sum("bottom")}px`);
}

/** Asks Telegram for its two safe areas: it answers with safe_area_changed and content_safe_area_changed. */
function requestSafeAreas() {
  tgEvent("web_app_request_safe_area");
  tgEvent("web_app_request_content_safe_area");
}

/** What one of Telegram's events does to the page; onPaid follows a paid invoice. */
function onTelegramEvent(type: string, data: unknown, onPaid: () => void) {
  if (type === "safe_area_changed" || type === "content_safe_area_changed") {
    insets[type === "safe_area_changed" ? "safe" : "content"] = data as Insets;
    applyInsets();
    return;
  }
  if (type === "fullscreen_changed") {
    requestSafeAreas();
    return;
  }
  if (type === "back_button_pressed") {
    history.back();
    return;
  }
  if (type === "invoice_closed" && (data as { status?: string } | null)?.status === "paid") onPaid();
}

type TelegramWindow = Window & { Telegram?: { WebView?: { receiveEvent?: (type: string, data: unknown) => void } } };

/**
 * The Mini App in Telegram, nothing outside it: it tells Telegram it is ready, signs in (session)
 * and loads the plans on sale (loadOffers), and follows Telegram's events while the page is open.
 */
export function useMiniApp({ session, loadOffers, refresh }: { session: () => Promise<void>; loadOffers: () => Promise<void>; refresh: () => void }) {
  const refreshRef = useRef(refresh);
  refreshRef.current = refresh;

  useEffect(() => {
    if (!tgMode) return;
    tgEvent("web_app_ready");
    tgEvent("web_app_expand");
    // In full screen Telegram draws its own buttons over the top of the page: it tells how
    // much room they take when asked, and again whenever that changes.
    requestSafeAreas();
    void session();
    void loadOffers();
  }, [session, loadOffers]);

  // Telegram tells the Mini App when its payment sheet closes; a paid one is applied by
  // the panel within seconds, so the page reloads a few times, a little later each time.
  useEffect(() => {
    if (!tgMode) return;
    let timers: number[] = [];
    const reloadAfterPayment = () => {
      timers.forEach((id) => window.clearTimeout(id));
      timers = AFTER_PAYMENT_MS.map((ms) => window.setTimeout(() => refreshRef.current(), ms));
    };
    const onEvent = (type: string, data: unknown) => onTelegramEvent(type, data, reloadAfterPayment);
    const w = window as TelegramWindow;
    w.Telegram ??= {};
    w.Telegram.WebView ??= {};
    const prev = w.Telegram.WebView.receiveEvent;
    w.Telegram.WebView.receiveEvent = (type, data) => {
      prev?.(type, data);
      onEvent(type, data);
    };
    const onMessage = (e: MessageEvent) => {
      if (e.origin !== "https://web.telegram.org" || typeof e.data !== "string") return;
      try {
        const m = JSON.parse(e.data) as { eventType?: string; eventData?: unknown };
        if (m.eventType) onEvent(m.eventType, m.eventData);
      } catch {
        // not Telegram's
      }
    };
    window.addEventListener("message", onMessage);
    return () => {
      window.removeEventListener("message", onMessage);
      timers.forEach((id) => window.clearTimeout(id));
      if (w.Telegram?.WebView) w.Telegram.WebView.receiveEvent = prev;
    };
  }, []);
}
