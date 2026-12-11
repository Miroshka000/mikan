// The subscription page's instructions on their own screen, each a step of the history.
import { useEffect, useRef, useState } from "react";
import { docOf } from "./main-model";
import { tgEvent, tgMode } from "./net";

/**
 * The instruction open on its own screen (docId; null: the page) and openDoc, which opens one;
 * back on the page, the focus goes to the element of id `from` (the instruction's row of the list
 * without one).
 */
export function useDocScreen() {
  // The instruction open on its own screen; the browser's (or Telegram's) back closes it.
  // A reload keeps the instruction that was open (its id is in the history entry).
  const [docId, setDocId] = useState<number | null>(() => docOf(history.state));
  const docScroll = useRef(0);
  // The element the focus goes back to from the instruction, when another than its row of
  // the list opened it: an app's "Instruction".
  const docFrom = useRef("");

  // An instruction opens as a step of the history: back (the browser's, the phone's or
  // Telegram's button) returns to the page where it was left.
  useEffect(() => {
    const onPop = (e: PopStateEvent) => {
      setDocId(docOf(e.state));
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);
  const prevDoc = useRef<number | null>(null);
  useEffect(() => {
    if (tgMode && (docId !== null || prevDoc.current !== null)) tgEvent("web_app_setup_back_button", { is_visible: docId !== null });
    if (docId !== null) window.scrollTo(0, 0);
    else if (prevDoc.current !== null) {
      // Back on the page: where it was, with the focus on what opened the instruction just
      // read; its row of the list after a reload, which forgets the rest.
      const from = docFrom.current || `doc-${prevDoc.current}`;
      docFrom.current = "";
      window.requestAnimationFrame(() => {
        window.scrollTo(0, docScroll.current);
        document.getElementById(from)?.focus({ preventScroll: true });
      });
    }
    prevDoc.current = docId;
  }, [docId]);
  const openDoc = (id: number, from?: string) => {
    docScroll.current = window.scrollY;
    docFrom.current = from ?? "";
    history.pushState({ doc: id }, "");
    setDocId(id);
  };
  return { docId, openDoc };
}
