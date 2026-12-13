import * as Dialog from "@radix-ui/react-dialog";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { X } from "lucide-react";
import { AnimatePresence, motion, useReducedMotion } from "motion/react";
import { useId, useRef, useState, type CSSProperties, type FormEvent, type ReactNode } from "react";
import { t } from "../i18n";
import { clampWidth, DRAWER_WIDE, keepWidth, keyWidth, readWidth, widest } from "../lib/drawer-width";
import { confirmActionOptions, type ConfirmDone } from "./confirm-action";
import { useToast } from "./toast";
import { Button, Field } from "./ui";

/** Side sheet on desktop, full-height sheet on phones. Title is required for screen readers. */
export function Drawer({
  open,
  onOpenChange,
  onClosed,
  title,
  meta,
  lead,
  children,
  footer,
  wide,
  resizable,
  titleAction,
  layoutScroll,
}: {
  open: boolean;
  onOpenChange: (v: boolean) => void;
  /** The drawer has slid shut: what it showed may go (useRecordDrawer). */
  onClosed?: () => void;
  title: string;
  /** A small button beside the title, such as renaming the record. */
  titleAction?: ReactNode;
  meta?: ReactNode;
  lead?: ReactNode;
  children: ReactNode;
  footer?: ReactNode;
  /** A record's card with many sections: a little wider than a form. */
  wide?: boolean;
  /** A wide drawer the admin may drag wider by its left edge, the width kept in this browser under this name. */
  resizable?: string;
  /** The body holds items that move under the pointer (a list dragged into order): motion measures its scroll. */
  layoutScroll?: boolean;
}) {
  const reduce = useReducedMotion();
  const [width, setWidth] = useState(() => (wide && resizable ? readWidth(resizable) : null));
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <AnimatePresence onExitComplete={onClosed}>
        {open ? (
          <Dialog.Portal forceMount>
            <Dialog.Overlay asChild forceMount>
              <motion.div className="scrim" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: 0.2 }} />
            </Dialog.Overlay>
            <Dialog.Content asChild forceMount aria-describedby={undefined} onEscapeKeyDown={keepOpenForLocalEscape}>
              <motion.aside
                className={wide ? "drawer wide glass-strong" : "drawer glass-strong"}
                style={width ? ({ "--drawer-w": `${width}px` } as CSSProperties) : undefined}
                initial={reduce ? { opacity: 0 } : { x: "110%" }}
                animate={reduce ? { opacity: 1 } : { x: 0 }}
                exit={reduce ? { opacity: 0 } : { x: "110%" }}
                transition={{ type: "spring", stiffness: 380, damping: 40 }}
              >
                {wide && resizable ? <DrawerEdge name={resizable} width={width ?? DRAWER_WIDE} setWidth={setWidth} /> : null}
                <header className="dr-head">
                  {lead}
                  <div className="dr-title min-w-0 flex-1">
                    <div className="flex min-w-0 items-center gap-1">
                      <Dialog.Title asChild>
                        <h2 className="min-w-0" title={title}>
                          {title}
                        </h2>
                      </Dialog.Title>
                      {titleAction}
                    </div>
                    {meta ? <div className="dr-meta">{meta}</div> : null}
                  </div>
                  <Dialog.Close className="icon-btn" aria-label={t("common.close")}>
                    <X size={18} />
                  </Dialog.Close>
                </header>
                {layoutScroll ? (
                  <motion.div className="dr-body" layoutScroll>
                    {children}
                  </motion.div>
                ) : (
                  <div className="dr-body">{children}</div>
                )}
                {footer ? <footer className="dr-foot">{footer}</footer> : null}
              </motion.aside>
            </Dialog.Content>
          </Dialog.Portal>
        ) : null}
      </AnimatePresence>
    </Dialog.Root>
  );
}

/**
 * The footer of a drawer that holds a form: Cancel, and the button that submits the form.
 * The footer sits outside the <form>, so the button names it by id (`form`). `children` is
 * the submit button's label.
 */
/**
 * The left edge of a resizable drawer: dragged, or moved by the arrow keys as a splitter, it
 * makes the drawer wider; a double click gives the drawer back its own width. What it is left
 * at is kept once the pointer lets go. On a phone the drawer takes the screen and the edge is
 * hidden (styles/app.css).
 */
function DrawerEdge({ name, width, setWidth }: { name: string; width: number; setWidth: (w: number | null) => void }) {
  const drag = useRef<{ x: number; from: number; to: number } | null>(null);
  const [dragging, setDragging] = useState(false);
  const settle = (w: number | null) => {
    setWidth(w === null || w <= DRAWER_WIDE ? null : w);
    keepWidth(name, w);
  };
  const stop = () => {
    if (!drag.current) return;
    settle(drag.current.to);
    drag.current = null;
    setDragging(false);
  };
  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label={t("common.drawerWidth")}
      aria-valuemin={DRAWER_WIDE}
      aria-valuemax={widest(window.innerWidth)}
      aria-valuenow={clampWidth(width, window.innerWidth)}
      tabIndex={0}
      className="dr-edge"
      data-dragging={dragging || undefined}
      title={t("common.drawerWidthHint")}
      onPointerDown={(e) => {
        if (e.button !== 0) return;
        e.preventDefault();
        e.currentTarget.setPointerCapture(e.pointerId);
        // From the width as drawn: a window narrower than the width kept has fitted it.
        const from = e.currentTarget.parentElement?.getBoundingClientRect().width ?? width;
        drag.current = { x: e.clientX, from, to: from };
        setDragging(true);
      }}
      onPointerMove={(e) => {
        if (!drag.current) return;
        drag.current.to = clampWidth(drag.current.from + drag.current.x - e.clientX, window.innerWidth);
        setWidth(drag.current.to);
      }}
      onPointerUp={stop}
      onLostPointerCapture={stop}
      onKeyDown={(e) => {
        const w = keyWidth(e.key, clampWidth(width, window.innerWidth), window.innerWidth);
        if (w === null) return;
        e.preventDefault();
        settle(w);
      }}
      onDoubleClick={() => settle(null)}
    />
  );
}

export function DrawerFooter({
  form,
  onCancel,
  loading,
  disabled,
  children,
}: {
  form: string;
  onCancel: () => void;
  loading?: boolean;
  disabled?: boolean;
  children: ReactNode;
}) {
  return (
    <>
      <Button variant="ghost" onClick={onCancel}>
        {t("common.cancel")}
      </Button>
      <Button variant="primary" type="submit" form={form} loading={loading} disabled={disabled}>
        {children}
      </Button>
    </>
  );
}

/**
 * A dialog that asks for one name: renaming a client or a device. `optional` lets it be
 * emptied (the device goes back to the name its app reports, shown as the placeholder).
 * `error` is the API's word on the name; the dialog stays open with it.
 */
export function NameDialog({
  open,
  onOpenChange,
  title,
  label,
  initial,
  placeholder,
  hint,
  maxLength,
  optional,
  error,
  loading,
  onSubmit,
}: {
  open: boolean;
  onOpenChange: (v: boolean) => void;
  title: string;
  label: string;
  initial: string;
  placeholder?: string;
  hint?: ReactNode;
  maxLength: number;
  optional?: boolean;
  error?: string;
  loading?: boolean;
  onSubmit: (name: string) => void;
}) {
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <AnimatePresence>
        {open ? (
          <Dialog.Portal forceMount>
            <Dialog.Overlay asChild forceMount>
              <motion.div className="scrim" style={{ zIndex: 55 }} initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} />
            </Dialog.Overlay>
            <Dialog.Content asChild forceMount aria-describedby={undefined} onEscapeKeyDown={keepOpenForLocalEscape}>
              <motion.div className="dialog glass-strong" initial={{ opacity: 0, scale: 0.96 }} animate={{ opacity: 1, scale: 1 }} exit={{ opacity: 0, scale: 0.98 }} transition={{ duration: 0.18 }}>
                <Dialog.Title asChild>
                  <h2>{title}</h2>
                </Dialog.Title>
                <NameForm label={label} initial={initial} placeholder={placeholder} hint={hint} maxLength={maxLength} optional={optional} error={error} loading={loading} onSubmit={onSubmit} />
              </motion.div>
            </Dialog.Content>
          </Dialog.Portal>
        ) : null}
      </AnimatePresence>
    </Dialog.Root>
  );
}

function NameForm({
  label,
  initial,
  placeholder,
  hint,
  maxLength,
  optional,
  error,
  loading,
  onSubmit,
}: {
  label: string;
  initial: string;
  placeholder?: string;
  hint?: ReactNode;
  maxLength: number;
  optional?: boolean;
  error?: string;
  loading?: boolean;
  onSubmit: (name: string) => void;
}) {
  const id = useId();
  const [name, setName] = useState(initial);
  const clean = name.trim();
  const ok = (optional || clean !== "") && clean !== initial.trim();
  const send = (e: FormEvent) => {
    e.preventDefault();
    // React carries a submit through the portal to the forms around the dialog: a dialog
    // opened from a form must not send that form too.
    e.stopPropagation();
    if (ok && !loading) onSubmit(clean);
  };
  return (
    <form onSubmit={send} noValidate className="mt-4">
      <Field label={label} htmlFor={id} hint={hint} error={error}>
        <input
          id={id}
          className="input"
          value={name}
          maxLength={maxLength}
          placeholder={placeholder}
          aria-invalid={!!error}
          autoComplete="off"
          autoFocus
          onFocus={(e) => e.currentTarget.select()}
          onChange={(e) => setName(e.target.value)}
        />
      </Field>
      <div className="mt-6 flex justify-end gap-2">
        <Dialog.Close asChild>
          <Button variant="ghost">{t("common.cancel")}</Button>
        </Dialog.Close>
        <Button variant="primary" type="submit" loading={loading} disabled={!ok}>
          {t("common.save")}
        </Button>
      </div>
    </form>
  );
}

export function Confirm({
  open,
  onOpenChange,
  title,
  text,
  confirm,
  danger,
  loading,
  confirmDisabled,
  onConfirm,
  children,
}: {
  open: boolean;
  onOpenChange: (v: boolean) => void;
  title: string;
  text: ReactNode;
  confirm: string;
  danger?: boolean;
  loading?: boolean;
  /** The confirm button waits for something the children ask of the admin (a box to tick). */
  confirmDisabled?: boolean;
  onConfirm: () => void;
  /** What the text cannot hold: a list to approve, a warning. */
  children?: ReactNode;
}) {
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <AnimatePresence>
        {open ? (
          <Dialog.Portal forceMount>
            <Dialog.Overlay asChild forceMount>
              <motion.div className="scrim" style={{ zIndex: 55 }} initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} />
            </Dialog.Overlay>
            <Dialog.Content asChild forceMount onEscapeKeyDown={keepOpenForLocalEscape}>
              {/* Centred by CSS layout, not by the transform: motion owns the transform and drops
                  it with reduced motion (Android's battery saver), which left the corner at the centre. */}
              <motion.div
                className="dialog glass-strong"
                initial={{ opacity: 0, scale: 0.96 }}
                animate={{ opacity: 1, scale: 1 }}
                exit={{ opacity: 0, scale: 0.98 }}
                transition={{ duration: 0.18 }}
              >
                <Dialog.Title asChild>
                  <h2>{title}</h2>
                </Dialog.Title>
                <Dialog.Description asChild>
                  <p className="muted mt-2">{text}</p>
                </Dialog.Description>
                {children}
                <div className="mt-6 flex justify-end gap-2">
                  <Dialog.Close asChild>
                    <Button variant="ghost">{t("common.cancel")}</Button>
                  </Dialog.Close>
                  <Button variant={danger ? "danger-solid" : "primary"} loading={loading} disabled={confirmDisabled} onClick={onConfirm}>
                    {confirm}
                  </Button>
                </div>
              </motion.div>
            </Dialog.Content>
          </Dialog.Portal>
        ) : null}
      </AnimatePresence>
    </Dialog.Root>
  );
}

/** What useConfirmAction asks and does: the texts of its dialog are an item's. */
type ConfirmAction<T, R> = ConfirmDone<T, R> & {
  /**
   * What follows once it is done while the component that asked is still there: its drawer
   * shut. A drawer mounted anew at each opening (useRecordDrawer) is another component once the
   * admin opens another, so the late answer of a question asked in the last one leaves it alone.
   */
  onDoneHere?: (item: T) => void;
  title: (item: T) => string;
  text: (item: T) => ReactNode;
  confirm: string;
  danger?: boolean;
};

/**
 * The question before an action on one item (a delete, an archive, a revoke): ask(item) opens
 * it, and its button runs mutationFn on that item, with the dialog's spinner on until the panel
 * answers. Done, the dialog shuts; refused, the reason is said and the dialog stays open for
 * another try or Cancel (confirmActionOptions). `dialog` goes once into the page.
 */
export function useConfirmAction<T, R = unknown>({ title, text, confirm, danger, onDoneHere, ...done }: ConfirmAction<T, R>) {
  const qc = useQueryClient();
  const toast = useToast();
  const [item, setItem] = useState<T | null>(null);
  const action = useMutation(confirmActionOptions(qc, toast, setItem, done));
  const dialog = (
    <Confirm
      open={item !== null}
      onOpenChange={(open) => !open && setItem(null)}
      title={item === null ? "" : title(item)}
      text={item === null ? "" : text(item)}
      confirm={confirm}
      danger={danger}
      loading={action.isPending && action.variables === item}
      // The call's own onSuccess is dropped with the component that made it.
      onConfirm={() => item !== null && action.mutate(item, onDoneHere && { onSuccess: () => onDoneHere(item) })}
    />
  );
  return { ask: (next: T) => setItem(() => next), dialog };
}

/**
 * Escape in a field marked data-local-escape (an inline editor inside a drawer or a dialog)
 * is the field's own: it closes the field, the window around it stays open.
 */
function keepOpenForLocalEscape(e: KeyboardEvent) {
  if (e.target instanceof Element && e.target.closest("[data-local-escape]")) e.preventDefault();
}
