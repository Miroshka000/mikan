// The bar of bulk actions on the users the page chose, and the confirmation of an action as the
// server's preview worked it out.
import * as Menu from "@radix-ui/react-dropdown-menu";
import { useMutation } from "@tanstack/react-query";
import { CalendarPlus, Eye, EyeOff, FolderInput, Power, RotateCcw, Trash2, UsersRound, X } from "lucide-react";
import { useEffect, useState, type ReactNode } from "react";
import { errorText, type Schemas, type User } from "../../../api/client";
import { userActions, useUserMutation } from "../../../api/hooks";
import { FloatingBar } from "../../../components/layout";
import { Confirm } from "../../../components/overlay";
import { useToast } from "../../../components/toast";
import { Button, Field, StatePill } from "../../../components/ui";
import { t } from "../../../i18n";
import { bytes, dateShort } from "../../../lib/format";
import { GroupMenuItems } from "../groups/menu-items";
import type { Group } from "../groups/model";
import { FolderMenuItems, type Folder } from "../user-folders";
import { bulkToggles, confirmNotes, confirmTexts, stakeWarnings, type Asked, type BulkAction, type Matching } from "./bulk-model";

/** Where move and group put the users: a folder, a group of their own; none takes them out. */
type MoveTo = { folder_id?: number; group_id?: number };

export function BulkBar({ chosen, matching, clear, folders, groups }: { chosen: User[]; matching?: Matching; clear: () => void; folders: Folder[]; groups: Group[] }) {
  const { bulk, n, busy, running, toggles, asked, setAsked, run, ask, now } = useBulkActions(chosen, matching, clear);
  return (
    <>
      <FloatingBar open={n > 0} className="bulk-bar" label={t("users.bulkLabel")}>
        <span className="num mr-2 font-semibold whitespace-nowrap">{matching ? t("users.allMatching", { n }) : t("users.selected", { n })}</span>
        <Button size="sm" loading={running("extend")} disabled={busy} onClick={() => ask("extend")} title={t("users.extendPeriodHint")}>
          <CalendarPlus size={16} aria-hidden />
          <span className="max-sm:hidden">{t("users.extendPeriod")}</span>
        </Button>
        <Button size="sm" loading={running("reset")} disabled={busy} onClick={() => ask("reset")} aria-label={t("users.resetTraffic")}>
          <RotateCcw size={16} aria-hidden />
          <span className="max-sm:hidden">{t("users.resetTraffic")}</span>
        </Button>
        {folders.length > 0 ? (
          <BarMenu icon={<FolderInput size={16} aria-hidden />} label={t("users.toFolder")} menuLabel={t("users.moveMenu")} loading={running("move")} disabled={busy}>
            <FolderMenuItems folders={folders} onPick={(id) => now("move", id === null ? undefined : { folder_id: id })} />
          </BarMenu>
        ) : null}
        {groups.length > 0 ? (
          // A group decides what its clients see: the change is counted and confirmed first.
          <BarMenu icon={<UsersRound size={16} aria-hidden />} label={t("users.toGroup")} menuLabel={t("users.groupMenu")} loading={running("group")} disabled={busy}>
            <GroupMenuItems groups={groups} onPick={(id) => ask("group", id === null ? undefined : { group_id: id })} />
          </BarMenu>
        ) : null}
        <HideButton action={toggles.hide} loading={running(toggles.hide)} disabled={busy} onClick={() => now(toggles.hide)} />
        {/* Access is confirmed both ways, on and off: it changes the subscriptions. */}
        <PowerButton action={toggles.power} loading={running(toggles.power)} disabled={busy} onClick={() => ask(toggles.power)} />
        <Button size="sm" variant="danger" loading={running("delete")} disabled={busy} onClick={() => ask("delete")} aria-label={t("users.deleteSelected")}>
          <Trash2 size={16} aria-hidden />
        </Button>
        <button type="button" className="icon-btn" aria-label={t("users.clearSelection")} disabled={busy} onClick={clear}>
          <X size={16} />
        </button>
      </FloatingBar>
      {asked ? <BulkConfirm asked={asked} loading={bulk.isPending} onClose={() => setAsked(null)} onConfirm={() => run(asked.action, asked.body)} /> : null}
    </>
  );
}

/**
 * The bar's actions on the users chosen (the rows ticked, or everyone `matching`): done at once,
 * or previewed by the server and asked about first; and the action being asked about.
 */
function useBulkActions(chosen: User[], matching: Matching | undefined, clear: () => void) {
  const toast = useToast();
  const bulk = useUserMutation(userActions.bulk, "users");
  // What changes a subscription is shown before it is done: the server says how many it
  // changes and who the first of them are, and the admin confirms. Where a user is listed
  // (hide, move) changes nothing of the subscription and is undone with one click: at once,
  // for the rows ticked. By filter everything is counted and confirmed first: the admin sees
  // the number, not the users.
  const preview = useMutation({ mutationFn: userActions.bulkPreview });
  const [asked, setAsked] = useState<Asked | null>(null);
  const n = matching ? matching.total : chosen.length;
  const target = matching ? { filter: matching.filter } : { ids: chosen.map((u) => u.id) };
  const busy = bulk.isPending || preview.isPending;
  const running = (action: BulkAction) => (bulk.isPending && bulk.variables?.action === action) || (preview.isPending && preview.variables?.action === action);
  const toggles = bulkToggles(chosen, matching);
  const run = (action: Asked["action"], body: Schemas["BulkInputBody"]) =>
    bulk.mutate(
      body,
      {
        onSuccess: (r) => {
          toast.ok(t(`users.bulkDone.${action}`, { n: r.affected }));
          clear();
          setAsked(null);
        },
        onError: (e) => {
          toast.error(errorText(e));
          // The users confirmed may be others by now (filter_changed): counted again on the next ask.
          if (body.filter) setAsked(null);
        },
      },
    );
  const ask = (action: Asked["action"], extra?: MoveTo) => {
    const body = { ...target, action, ...extra };
    preview.mutate(body, {
      onSuccess: (plan) => setAsked({ action, body: body.filter ? { ...body, expect: plan.digest } : body, byFilter: !!body.filter, plan }),
      onError: (e) => toast.error(errorText(e)),
    });
  };
  const now = (action: Asked["action"], extra?: MoveTo) => (matching ? ask(action, extra) : run(action, { ...target, action, ...extra }));
  // The confirmation has nothing to confirm once the selection is gone.
  useEffect(() => {
    if (n === 0) setAsked(null);
  }, [n]);
  return { bulk, n, busy, running, toggles, asked, setAsked, run, ask, now };
}

/** A button of the bar that opens a menu to pick where the users go. */
function BarMenu({ icon, label, menuLabel, loading, disabled, children }: { icon: ReactNode; label: string; menuLabel: string; loading: boolean; disabled: boolean; children: ReactNode }) {
  return (
    <Menu.Root>
      <Menu.Trigger asChild>
        <Button size="sm" loading={loading} disabled={disabled} aria-label={menuLabel}>
          {icon}
          <span className="max-sm:hidden">{label}</span>
        </Button>
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Content className="menu glass-strong" side="top" align="center" sideOffset={8}>
          {children}
        </Menu.Content>
      </Menu.Portal>
    </Menu.Root>
  );
}

/** The button that hides the users chosen, or brings them back (bulkToggles). */
function HideButton({ action, loading, disabled, onClick }: { action: "hide" | "unhide"; loading: boolean; disabled: boolean; onClick: () => void }) {
  const unhide = action === "unhide";
  return (
    <Button size="sm" loading={loading} disabled={disabled} onClick={onClick} aria-label={unhide ? t("users.unhide") : t("users.hide")} title={unhide ? t("users.unhideHint") : t("users.hideHint")}>
      {unhide ? <Eye size={16} aria-hidden /> : <EyeOff size={16} aria-hidden />}
      <span className="max-sm:hidden">{unhide ? t("users.unhide") : t("users.hide")}</span>
    </Button>
  );
}

/** The button that turns the users chosen off, or back on (bulkToggles). */
function PowerButton({ action, loading, disabled, onClick }: { action: "enable" | "disable"; loading: boolean; disabled: boolean; onClick: () => void }) {
  const enable = action === "enable";
  return (
    <Button size="sm" variant={enable ? "glass" : "danger"} loading={loading} disabled={disabled} onClick={onClick} aria-label={enable ? t("users.enable") : t("users.disable")}>
      <Power size={16} aria-hidden />
      <span className="max-sm:hidden">{enable ? t("users.enable") : t("users.disable")}</span>
    </Button>
  );
}

/** What a bulk action will do, as the server worked it out, for the admin to confirm: how
 * many it changes and how many it leaves as they are, the first of those it changes, and
 * before a deletion what goes with the users. */
function BulkConfirm({ asked, loading, onClose, onConfirm }: { asked: Asked; loading: boolean; onClose: () => void; onConfirm: () => void }) {
  const { action, plan, byFilter } = asked;
  // Deleting everyone a filter matches is confirmed by typing how many: a number read, not a
  // button pressed by habit.
  const [typed, setTyped] = useState("");
  const typeCount = byFilter && action === "delete";
  const notes = confirmNotes(asked);
  const warnings = stakeWarnings(plan.at_stake);
  const texts = confirmTexts(action, plan.changed);
  return (
    <Confirm
      open
      onOpenChange={(v) => !v && onClose()}
      title={texts.title}
      text={texts.text}
      confirm={texts.confirm}
      danger={action === "delete" || action === "disable"}
      loading={loading}
      confirmDisabled={plan.changed === 0 || (typeCount && typed.trim() !== String(plan.found))}
      onConfirm={onConfirm}
    >
      {notes.length ? <p className="mt-2 text-xs text-[var(--ink-600)]">{notes.join(" ")}</p> : null}
      {typeCount && plan.changed > 0 ? (
        <div className="mt-3">
          <Field label={t("users.bulkConfirm.typeCount", { n: plan.found })} htmlFor="bulk-type-count">
            <input id="bulk-type-count" className="input num" inputMode="numeric" autoComplete="off" value={typed} onChange={(e) => setTyped(e.target.value)} />
          </Field>
        </div>
      ) : null}
      {warnings.length ? (
        <ul className="banner warn mt-3 flex flex-col items-start gap-1 text-[13px]" role="alert">
          {warnings.map((w) => (
            <li key={w}>{w}</li>
          ))}
        </ul>
      ) : null}
      {plan.sample.length ? <BulkSample action={action} sample={plan.sample} /> : null}
      {plan.changed > plan.sample.length ? <p className="mt-2 text-xs text-[var(--ink-500)]">{t("users.bulkConfirm.more", { n: plan.changed - plan.sample.length })}</p> : null}
    </Confirm>
  );
}

/** The first of the users the action changes, each with what it does to them: the new end of the term, the traffic used before a reset, or the state. */
function BulkSample({ action, sample }: { action: BulkAction; sample: Schemas["BulkPreviewOutputBody"]["sample"] }) {
  return (
    <ul className="row-list mt-3 max-h-[240px] overflow-y-auto rounded-2xl border border-[var(--hairline)] px-3" aria-label={t("users.bulkConfirm.sample")}>
      {sample.map((s) => (
        <li key={s.user_id} className="flex items-center justify-between gap-3 py-2 text-[13px]">
          <span className="min-w-0 truncate font-medium">{s.user_name}</span>
          <span className="shrink-0 text-xs text-[var(--ink-600)]">
            {action === "extend" && s.expires_after ? (
              <span className="num">
                {s.expires_at ? dateShort(s.expires_at) : t("time.forever")} → {dateShort(s.expires_after)}
              </span>
            ) : action === "reset" ? (
              <span className="num">{t("users.bulkConfirm.used", { used: bytes(s.used) })}</span>
            ) : (
              <StatePill state={s.state} />
            )}
          </span>
        </li>
      ))}
    </ul>
  );
}
