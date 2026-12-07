// The groups of clients (#290): what each group sees and how its subscriptions look. A client is
// in its own group or else its tariff's; a group's servers stand in for the tariff's, and its
// appearance goes over the panel's settings. One group opens in its own editor (GroupEditor).
import { useState } from "react";
import { errorText } from "../../../api/client";
import { groupActions, qk, useGroupMutation, useGroups, useOrderMutation } from "../../../api/hooks";
import { Confirm, Drawer } from "../../../components/overlay";
import { QueryBoundary } from "../../../components/query";
import { useToast } from "../../../components/toast";
import { Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { fieldErrors, onFormError } from "../../../lib/fields";
import { focusMoved, moved } from "../../../lib/reorder";
import { GroupEditor } from "./editor";
import { GroupForm, type GroupDraft } from "./form";
import { groupServersDraft, type Group } from "./model";
import { groupDownId, GroupRow, groupUpId } from "./row";

const EMPTY: GroupDraft = { name: "", emoji: "", color: "gray", servers: groupServersDraft() };

export function GroupsDrawer({ open, onOpenChange }: { open: boolean; onOpenChange: (v: boolean) => void }) {
  const groups = useGroups();
  const toast = useToast();
  const create = useGroupMutation(groupActions.create, { users: false });
  const remove = useGroupMutation(groupActions.remove);
  // What a change of the groups reads again (useGroupMutation), the clients aside: an order moves none.
  const order = useOrderMutation({ keys: [qk.groups, qk.tariffs, qk.inbounds], save: groupActions.order, ids: (ids: number[]) => ids, onError: (e) => toast.error(errorText(e)) });
  const [editing, setEditing] = useState<number | null>(null);
  const [fresh, setFresh] = useState(0);
  const [removing, setRemoving] = useState<Group | null>(null);
  const [said, setSaid] = useState("");
  const move = (list: Group[], i: number, step: -1 | 1) => {
    const g = list[i]!;
    order.mutate(moved(list, i, step).map((x) => x.id));
    setSaid(t("reorder.moved", { name: g.name, n: i + step + 1, total: list.length }));
    focusMoved(step, groupUpId(g.id), groupDownId(g.id));
  };
  const only = removing ? removing.hosts.filter((h) => h.mode === "only").length : 0;
  // The group open in its editor, as the list has it now: a save shows at once, a group
  // deleted elsewhere closes the editor.
  const current = editing === null ? undefined : groups.data?.find((g) => g.id === editing);
  return (
    <Drawer wide open={open} onOpenChange={onOpenChange} title={current ? current.name : t("groups.title")} meta={current ? t("groups.editorMeta") : t("groups.meta")}>
      {current ? (
        <div className="pt-5">
          <GroupEditor group={current} onBack={() => setEditing(null)} />
        </div>
      ) : (
      <div className="pt-5">
        <p className="text-[13px] text-[var(--ink-500)]">{t("groups.intro")}</p>
        <section className="panel-soft mt-4 p-4" aria-label={t("groups.new")}>
          <h3 className="mb-3 text-sm font-semibold">{t("groups.new")}</h3>
          <GroupForm
            // A saved group starts the form over; a refused one keeps what was typed.
            key={fresh}
            initial={EMPTY}
            busy={create.isPending}
            errors={fieldErrors(create.error)}
            submit={(body) =>
              create.mutate(body, {
                onSuccess: (g) => {
                  setFresh((n) => n + 1);
                  toast.ok(t("groups.created", { name: g.name }));
                },
                // A refusal of a field (the name taken, the servers chosen) shows under it; any other is a toast.
                onError: (e) => onFormError(e, toast),
              })
            }
          />
        </section>
        <QueryBoundary
          query={groups}
          pending={
            <div className="mt-5 flex flex-col gap-2" role="status" aria-busy aria-label={t("common.loading")}>
              {[0, 1].map((i) => (
                <Skeleton key={i} style={{ height: 56 }} />
              ))}
            </div>
          }
        >
          {(list) =>
            list.length === 0 ? (
              <p className="mt-5 text-[13px] text-[var(--ink-500)]">{t("groups.none")}</p>
            ) : (
              <ul className="row-list mt-5" aria-label={t("groups.listLabel")}>
                {list.map((g, idx) => (
                  <li key={g.id} className="py-3">
                    <GroupRow
                      group={g}
                      first={idx === 0}
                      last={idx === list.length - 1}
                      onMove={list.length > 1 ? (by) => move(list, idx, by) : undefined}
                      onEdit={() => setEditing(g.id)}
                      onDelete={() => setRemoving(g)}
                    />
                  </li>
                ))}
              </ul>
            )
          }
        </QueryBoundary>
        <p className="sr-only" role="status" aria-live="polite">
          {said}
        </p>
      </div>
      )}
      <Confirm
        open={!!removing}
        onOpenChange={(v) => !v && setRemoving(null)}
        title={t("groups.deleteTitle", { name: removing?.name ?? "" })}
        text={only > 0 ? `${t("groups.deleteText", { n: removing?.users ?? 0 })} ${t("groups.deleteHosts", { n: only })}` : t("groups.deleteText", { n: removing?.users ?? 0 })}
        confirm={t("common.delete")}
        danger
        loading={remove.isPending}
        onConfirm={() =>
          removing &&
          remove.mutate(removing.id, {
            onSuccess: () => {
              setRemoving(null);
              toast.ok(t("groups.deleted", { name: removing.name }));
            },
            onError: (e) => {
              setRemoving(null);
              toast.error(errorText(e));
            },
          })
        }
      />
    </Drawer>
  );
}
