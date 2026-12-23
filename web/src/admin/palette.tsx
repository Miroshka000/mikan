// The command palette (Ctrl+K, ⌘K on a Mac): a client by name or id, a node, a section of the
// menu and the few actions the panel has a button for, from anywhere in it. Clients are found
// by the list's own search on the server; the nodes, the sections and the actions are few and
// already here, so they are filtered in the page.
import * as Dialog from "@radix-ui/react-dialog";
import { useQuery } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { Search } from "lucide-react";
import { AnimatePresence, motion } from "motion/react";
import { useEffect, useId, useState, type Dispatch, type KeyboardEvent as ReactKeyboardEvent, type SetStateAction } from "react";
import { api, unwrap } from "../api/client";
import { qk, useNodes, useUpdates } from "../api/hooks";
import { useSupportMode } from "../api/support";
import { t } from "../i18n";
import { useDebounced } from "../lib/debounce";
import { isPaletteKey, onMac, step } from "../lib/palette";
import { GROUPS, isSearching, paletteAccess, paletteItems, searchNote, type Item, type PaletteSearch } from "./palette-model";
import { useAddonLinks, useNav } from "./use-nav";

/** How many clients the search shows: the palette is a way to one of them, not the list. */
const USERS_SHOWN = 8;

/** The palette's key as the sidebar shows it and as aria-keyshortcuts names it. */
export function paletteKeyLabel(): { text: string; aria: string } {
  return onMac() ? { text: "⌘K", aria: "Meta+K" } : { text: "Ctrl K", aria: "Control+K" };
}

/**
 * Opens and closes the palette by its key anywhere in the panel, except in the terminal: there
 * Ctrl+K is the shell's own (cut to the end of the line).
 */
export function usePaletteKey(setOpen: Dispatch<SetStateAction<boolean>>) {
  useEffect(() => {
    const mac = onMac();
    const onKey = (e: KeyboardEvent) => {
      if (e.repeat || !isPaletteKey(e, mac)) return;
      if (e.target instanceof Element && e.target.closest(".xterm")) return;
      e.preventDefault();
      setOpen((o) => !o);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [setOpen]);
}

export function CommandPalette({ open, onOpenChange }: { open: boolean; onOpenChange: (v: boolean) => void }) {
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <AnimatePresence>
        {open ? (
          <Dialog.Portal forceMount>
            <Dialog.Overlay asChild forceMount>
              <motion.div className="scrim" style={{ zIndex: 65 }} initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: 0.15 }} />
            </Dialog.Overlay>
            <Dialog.Content asChild forceMount aria-describedby={undefined}>
              <motion.div className="palette glass-strong" initial={{ opacity: 0, scale: 0.98 }} animate={{ opacity: 1, scale: 1 }} exit={{ opacity: 0, scale: 0.98 }} transition={{ duration: 0.15 }}>
                <Dialog.Title className="sr-only">{t("palette.title")}</Dialog.Title>
                <PaletteBody close={() => onOpenChange(false)} />
              </motion.div>
            </Dialog.Content>
          </Dialog.Portal>
        ) : null}
      </AnimatePresence>
    </Dialog.Root>
  );
}

/** What the palette holds while it is open: a new search each time it opens. */
function PaletteBody({ close }: { close: () => void }) {
  const p = usePalette(close);
  const { items, cur, listId, search } = p;
  const searching = isSearching(search);
  const note = searchNote(search);
  return (
    <>
      <div className="palette-input">
        <Search size={18} aria-hidden className="shrink-0 text-[var(--ink-500)]" />
        <input
          role="combobox"
          aria-expanded={items.length > 0}
          aria-controls={listId}
          aria-autocomplete="list"
          aria-activedescendant={items.length ? optionId(listId, cur) : undefined}
          aria-label={t("palette.title")}
          placeholder={search.hidesPeople ? t("palette.placeholderNoPeople") : t("palette.placeholder")}
          autoComplete="off"
          spellCheck={false}
          maxLength={100}
          value={p.q}
          onChange={(e) => {
            p.setQ(e.target.value);
            p.setActive(0);
          }}
          onKeyDown={p.onKeyDown}
        />
      </div>
      <div className="palette-list">
        <PaletteOptions listId={listId} items={items} cur={cur} setActive={p.setActive} />
        {/* Outside the listbox: a listbox holds only options and their groups. */}
        {note ? <p className="palette-note">{t(note)}</p> : null}
        {!items.length && !note && !searching ? <p className="palette-note">{t("palette.nothing")}</p> : null}
      </div>
      <p className="sr-only" role="status">
        {searching ? t("palette.searching") : t("palette.count", { n: items.length })}
      </p>
      <PaletteKeys />
    </>
  );
}

/** The palette's search: what is typed, the clients the server found for it, the lines it makes, and the active one the arrows move and Enter runs. */
function usePalette(close: () => void) {
  const nav = useNav();
  const links = useAddonLinks();
  const navigate = useNavigate();
  const access = paletteAccess(useSupportMode());

  const [q, setQ] = useState("");
  const [active, setActive] = useState(0);
  const query = q.trim();
  const asked = useDebounced(query, 200);
  const users = useQuery({
    queryKey: [...qk.users, "palette", asked],
    queryFn: ({ signal }) => unwrap(api.GET("/api/v1/users", { params: { query: { state: "all", q: asked, hidden: "show", limit: USERS_SHOWN } }, signal })),
    enabled: asked !== "" && !access.hidesPeople,
    staleTime: 10_000,
  });
  const nodes = useNodes();
  const updates = useUpdates();

  const go = (to: () => unknown) => () => {
    close();
    void to();
  };
  const search: PaletteSearch = { query, asked, hidesPeople: access.hidesPeople, users };
  const items = paletteItems(search, { nodes, updates, nav, links, access }, { go, navigate });

  const cur = Math.min(active, Math.max(items.length - 1, 0));
  const listId = useId();
  useEffect(() => {
    document.getElementById(optionId(listId, cur))?.scrollIntoView({ block: "nearest" });
  }, [listId, cur]);

  const onKeyDown = (e: ReactKeyboardEvent<HTMLInputElement>) => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      setActive(step(cur, items.length, e.key === "ArrowDown" ? 1 : -1));
    } else if (e.key === "Enter" && !e.nativeEvent.isComposing) {
      e.preventDefault();
      items[cur]?.run();
    }
  };
  return { q, setQ, setActive, search, items, cur, listId, onKeyDown };
}

/** The id of the option at place i of the list. */
function optionId(listId: string, i: number): string {
  return `${listId}-${i}`;
}

/** The lines under the names of their groups, the active one selected. */
function PaletteOptions({ listId, items, cur, setActive }: { listId: string; items: Item[]; cur: number; setActive: (i: number) => void }) {
  return (
    <div id={listId} role="listbox" aria-label={t("palette.title")}>
      {GROUPS.map((g) => {
        const of = items.map((it, i) => [it, i] as const).filter(([it]) => it.group === g);
        if (!of.length) return null;
        return (
          <div key={g} role="group" aria-labelledby={`${listId}-${g}`}>
            <div className="menu-label" id={`${listId}-${g}`}>
              {t(`palette.group.${g}`)}
            </div>
            {of.map(([it, i]) => (
              <div
                key={it.id}
                id={optionId(listId, i)}
                role="option"
                aria-selected={i === cur}
                className="palette-item"
                // The focus stays in the field: the arrows and Enter go on working after a click.
                onMouseDown={(e) => e.preventDefault()}
                onMouseMove={() => i !== cur && setActive(i)}
                onClick={it.run}
              >
                <it.icon size={16} aria-hidden className="shrink-0" />
                <span className="truncate">{it.label}</span>
                {it.hint ? <span className="palette-hint truncate">{it.hint}</span> : null}
              </div>
            ))}
          </div>
        );
      })}
    </div>
  );
}

/** The keys the palette answers to. */
function PaletteKeys() {
  return (
    <div className="palette-foot" aria-hidden>
      <span>
        <kbd>↑</kbd> <kbd>↓</kbd> {t("palette.hintMove")}
      </span>
      <span>
        <kbd>Enter</kbd> {t("palette.hintOpen")}
      </span>
      <span>
        <kbd>Esc</kbd> {t("palette.hintClose")}
      </span>
    </div>
  );
}
