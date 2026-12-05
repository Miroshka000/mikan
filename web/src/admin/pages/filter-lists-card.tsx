// The ingress lists on the filters page: lists of the networks scanners come from, which the
// panel downloads and the nodes refuse with the ingress filter's deny list. Here the admin adds
// them by address, turns them on and off, downloads one now and sees how its last download went.
import { Plus, RefreshCw } from "lucide-react";
import { useState, type FormEvent } from "react";
import { errorText } from "../../api/client";
import { CardHead } from "../../components/layout";
import { Confirm } from "../../components/overlay";
import { QueryBoundary } from "../../components/query";
import { Switch } from "../../components/switch";
import { Button, Field, Pill, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { ago, num } from "../../lib/format";
import { fieldErrors } from "../../lib/fields";
import { failureText, listStatus, STATUS_TONE, type IngressList, type IngressLists } from "./filter-list-status";
import { useIngressLists, useListActions, useSaveList } from "./filter-lists";
import { shortAddress } from "./webhooks/common";

export function IngressListsCard() {
  const q = useIngressLists();
  // The list a form was opened for is the one the query had then; it refreshes under the form.
  const [editing, setEditing] = useState<IngressList | "new" | null>(null);
  const full = !!q.data && q.data.items.length >= q.data.limit;
  return (
    <section className="card glass reveal" style={{ "--i": 3 } as React.CSSProperties} aria-labelledby="ingress-lists-title" aria-busy={q.isFetching && !q.isPending}>
      <CardHead
        id="ingress-lists-title"
        title={t("filters.lists.title")}
        sub={t("filters.lists.sub")}
        aside={
          <Button size="sm" variant="primary" disabled={!q.data || full || editing !== null} title={full ? t("filters.lists.full") : undefined} onClick={() => setEditing("new")}>
            <Plus size={16} aria-hidden /> {t("filters.lists.add")}
          </Button>
        }
      />
      <QueryBoundary query={q} pending={<Skeleton style={{ height: 120 }} />}>
        {(v) => (
          <>
            <StateNote state={v.state} />
            <p className="banner warn mb-3 text-xs" role="note">
              {t("filters.lists.falsePositives")}
            </p>
            {v.items.length === 0 && editing === null ? <p className="text-sm text-[var(--ink-500)]">{t("filters.lists.empty")}</p> : null}
            {v.items.length > 0 ? (
              <ul className="row-list">
                {v.items.map((l) => (
                  <ListRow key={l.id} l={l} v={v} editing={editing !== null} onEdit={() => setEditing(l)} />
                ))}
              </ul>
            ) : null}
            {editing !== null ? <ListForm key={editing === "new" ? "new" : editing.id} target={editing} onClose={() => setEditing(null)} /> : null}
            <p className="mt-3 text-xs text-[var(--ink-500)]">
              {t("filters.lists.limits", { lists: v.limit, networks: num(v.max_networks), total: num(v.max_total), hours: v.refresh_hours })}{" "}
              {t("filters.lists.inUse", { n: v.total })}
            </p>
          </>
        )}
      </QueryBoundary>
    </section>
  );
}

/** Why the lists do nothing now, when they do not: the filter is off, or allows its own networks alone. */
function StateNote({ state }: { state: IngressLists["state"] }) {
  if (state === "applied") return null;
  return (
    <p className="banner info mb-3" role="status">
      {state === "ingress_off" ? t("filters.lists.waitIngress") : t("filters.lists.allowList")}
    </p>
  );
}

function ListRow({ l, v, editing, onEdit }: { l: IngressList; v: IngressLists; editing: boolean; onEdit: () => void }) {
  const { toggle, refresh, remove } = useListActions(v);
  const [confirm, setConfirm] = useState(false);
  const status = listStatus(l);
  const meta = [
    l.fetched_at ? t("filters.lists.count", { n: l.count }) : null,
    l.fetched_at ? t("filters.lists.fetched", { ago: ago(l.fetched_at) }) : null,
    l.fetched_at && l.skipped > 0 ? t("filters.lists.skipped", { n: l.skipped }) : null,
  ].filter(Boolean);
  return (
    <li className="grid grid-cols-[minmax(0,1fr)_auto] items-start gap-x-4 gap-y-3 py-4 max-[720px]:grid-cols-1">
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="min-w-0 truncate text-[14px] font-semibold">{l.name}</h3>
          <Pill tone={STATUS_TONE[status]}>{t(`filters.lists.status.${status}`)}</Pill>
        </div>
        <div className="mono mt-1 truncate text-xs text-[var(--ink-600)]">{shortAddress(l.url)}</div>
        {meta.length > 0 ? <p className="mt-1 text-xs text-[var(--ink-500)]">{meta.join(" · ")}</p> : null}
        {l.error && l.checked_at ? (
          <p className="mt-1 text-xs text-[var(--berry-600)]">
            {t("filters.lists.failed", { ago: ago(l.checked_at), reason: failureText(l, v) })}
            {l.fetched_at ? ` ${t("filters.lists.kept")}` : ""}
          </p>
        ) : null}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Switch checked={l.enabled} label={t("filters.lists.enable", { name: l.name })} disabled={toggle.isPending} onChange={(enabled) => toggle.mutate({ id: l.id, enabled })} />
        <Button size="sm" loading={refresh.isPending} onClick={() => refresh.mutate(l.id)}>
          <RefreshCw size={16} aria-hidden /> {t("filters.lists.refresh")}
        </Button>
        <Button size="sm" variant="ghost" disabled={editing} onClick={onEdit}>
          {t("filters.lists.edit")}
        </Button>
        <Button size="sm" variant="danger" onClick={() => setConfirm(true)}>
          {t("common.delete")}
        </Button>
      </div>
      <Confirm
        open={confirm}
        onOpenChange={setConfirm}
        title={t("filters.lists.removeTitle", { name: l.name })}
        text={t("filters.lists.removeText")}
        confirm={t("common.delete")}
        danger
        loading={remove.isPending}
        onConfirm={() => remove.mutate(l.id, { onSuccess: () => setConfirm(false) })}
      />
    </li>
  );
}

/** A new list, or the name and address of one: what the API refuses shows under its field. */
function ListForm({ target, onClose }: { target: IngressList | "new"; onClose: () => void }) {
  const [name, setName] = useState(target === "new" ? "" : target.name);
  const [url, setUrl] = useState(target === "new" ? "" : target.url);
  const save = useSaveList(target);
  const errors = fieldErrors(save.error);
  const other = save.error && Object.keys(errors).length === 0 ? save.error : null;
  const submit = (ev: FormEvent) => {
    ev.preventDefault();
    save.mutate({ name: name.trim(), url: url.trim() }, { onSuccess: onClose });
  };
  return (
    <form onSubmit={submit} noValidate className="panel-soft mt-3 p-4" aria-label={target === "new" ? t("filters.lists.add") : t("filters.lists.edit")}>
      <Field label={t("filters.lists.name")} htmlFor="ingress-list-name" error={errors.name}>
        <input id="ingress-list-name" className="input" value={name} maxLength={60} autoComplete="off" onChange={(ev) => setName(ev.target.value)} />
      </Field>
      <Field label={t("filters.lists.url")} htmlFor="ingress-list-url" hint={t("filters.lists.urlHint")} error={errors.url}>
        <input
          id="ingress-list-url"
          className="input mono"
          value={url}
          maxLength={2048}
          inputMode="url"
          autoComplete="off"
          spellCheck={false}
          placeholder="https://"
          onChange={(ev) => setUrl(ev.target.value)}
        />
      </Field>
      {other ? (
        <p className="banner err mb-3" role="alert">
          {errorText(other)}
        </p>
      ) : null}
      <div className="flex justify-end gap-2">
        <Button variant="ghost" onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" variant="primary" loading={save.isPending} disabled={!name.trim() || !url.trim()}>
          {target === "new" ? t("filters.lists.add") : t("common.save")}
        </Button>
      </div>
    </form>
  );
}
