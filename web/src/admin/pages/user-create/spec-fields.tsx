import { ChevronRight } from "lucide-react";
import { useId } from "react";
import type { Tariff } from "../../../api/client";
import { useFolders, useGroups } from "../../../api/hooks";
import { Select } from "../../../components/select";
import { SwitchRow } from "../../../components/switch";
import { MAX_TAGS } from "../../../components/tags";
import { Field } from "../../../components/ui";
import { t } from "../../../i18n";
import { bytes, days, emojiName, GiB, inputDateTime } from "../../../lib/format";
import { ResetPicker } from "../reset-picker";
import { tariffTerm } from "../tariffs/card-model";
import { LimitPicker } from "../user/limit-picker";
import type { Draft, Errors, Limit } from "./model";

type SetDraft = (f: (d: Draft) => Draft) => void;
type LimitKey = "traffic" | "devices" | "ipLimit" | "speed" | "term";

/** A limit's own value in words, or none: what the folded section says it holds. */
function limitWord(v: Limit, word: (n: number) => string): string | null {
  if (v === undefined) return null;
  return v === null ? "∞" : word(v);
}

const devicesWord = (n: number) => t("userDrawer.devicesShort", { n });
const ipWord = (n: number) => t("userDrawer.ipLimitShort", { n });
const speedWord = (n: number) => t("tariffs.speedShort", { n });

function TermFields({
  draft,
  setDraft,
  tariff,
  inherit,
  onPickTerm,
  error,
}: {
  draft: Draft;
  setDraft: SetDraft;
  tariff?: Tariff;
  inherit?: { label: string; onPick: () => void };
  onPickTerm: (n: number | null, done: () => void) => void;
  error?: string;
}) {
  // The wait means nothing to a term that never ends, nor to an end set by its date.
  const hasTerm = !draft.expiresAt && draft.term !== null && (draft.term !== undefined || (tariff?.duration_days ?? 0) > 0);
  return (
    <>
      <LimitPicker
        label={t("userCreate.term")}
        value={draft.expiresAt ? undefined : draft.term}
        idle={!!draft.expiresAt}
        presets={[7, 30, 90, 365]}
        min={1}
        max={3650}
        format={days}
        fieldUnit={t("userCreate.daysUnit")}
        inherit={inherit}
        onChange={onPickTerm}
      />
      <Field label={t("userCreate.exactExpiry")} hint={t("userCreate.exactExpiryHint")} error={error}>
        <input
          type="datetime-local"
          className="input max-w-[260px]"
          value={draft.expiresAt}
          min={inputDateTime(new Date().toISOString())}
          max="9999-12-31T23:59"
          onChange={(e) => setDraft((d) => ({ ...d, expiresAt: e.target.value, ...(e.target.value ? { term: undefined } : {}) }))}
        />
      </Field>
      {hasTerm ? (
        <SwitchRow label={t("userCreate.wait")} sub={t("userCreate.waitSub")} checked={draft.wait ?? tariff?.starts_on_connect ?? false} onChange={(v) => setDraft((d) => ({ ...d, wait: v }))} />
      ) : null}
    </>
  );
}

/**
 * What a new client gets over its tariff: the traffic, the devices, the speed and the term,
 * each as in the tariff unless set here, and whether the term waits for the first connection.
 * Folded away while everything is as in the tariff: the usual case needs none of it.
 */
export function OverTariff({ draft, setDraft, tariff, error }: { draft: Draft; setDraft: SetDraft; tariff?: Tariff; error?: string }) {
  const noTariff = draft.tariffId === null;
  // The first choice of each limit says what the tariff gives: "as in the tariff · 150 GB".
  const inherit = (k: LimitKey, said: (tr: Tariff) => string) =>
    noTariff
      ? undefined
      : {
          label: t("userCreate.asTariff", { v: tariff ? said(tariff) : "…" }),
          onPick: () => setDraft((d) => ({ ...d, [k]: undefined, ...(k === "term" ? { expiresAt: "" } : {}) })),
        };
  const orNone = (v: number | null, word: (n: number) => string) => (v == null ? "∞" : word(v));
  const pick = (k: LimitKey, scale = 1) => (n: number | null, done: () => void) => {
    setDraft((d) => ({
      ...d,
      [k]: n === null ? null : n * scale,
      ...(k === "term" ? { expiresAt: "" } : {}),
      ...(k === "traffic" && n === null ? { resetStrategy: undefined } : {}),
    }));
    done();
  };
  const own = [
    limitWord(draft.traffic, bytes),
    limitWord(draft.devices, devicesWord),
    limitWord(draft.ipLimit, ipWord),
    limitWord(draft.speed, speedWord),
    draft.expiresAt ? draft.expiresAt.replace("T", " ") : limitWord(draft.term, days),
  ].filter((x): x is string => x !== null);
  const trafficLimited = draft.traffic != null || (!noTariff && draft.traffic === undefined && tariff?.traffic_limit != null);
  const showReset = (noTariff && trafficLimited) || draft.resetStrategy !== undefined;
  const open = noTariff || own.length > 0 || draft.wait !== undefined || !!error;
  return (
    <details className="disclosure" open={open || undefined}>
      <summary>
        <ChevronRight size={16} aria-hidden />
        <span className="disclosure-title">{noTariff ? t("userCreate.customConditions") : t("userCreate.overTariff")}</span>
        <span className="disclosure-sub truncate">{own.length ? own.join(" · ") : t(noTariff ? "userCreate.customNone" : "userCreate.overTariffNone")}</span>
      </summary>
      <div className="disclosure-body flex flex-col gap-4">
        <LimitPicker
          label={t("userCreate.traffic")}
          value={draft.traffic == null ? draft.traffic : draft.traffic / GiB}
          presets={[10, 50, 100, 500]}
          min={1}
          max={100_000}
          format={(n) => t("userCreate.gb", { n })}
          fieldUnit={t("userCreate.gbUnit")}
          inherit={inherit("traffic", (tr) => orNone(tr.traffic_limit, bytes))}
          onChange={pick("traffic", GiB)}
        />
        {showReset ? (
          <Field label={t("tariffs.whenReset")}>
            <ResetPicker value={draft.resetStrategy ?? "none"} onChange={(resetStrategy) => setDraft((d) => ({ ...d, resetStrategy }))} billingDay={null} />
          </Field>
        ) : null}
        <LimitPicker
          label={t("userCreate.devices")}
          value={draft.devices}
          presets={[1, 2, 3, 5]}
          min={1}
          max={100}
          inherit={inherit("devices", (tr) => orNone(tr.device_limit, devicesWord))}
          onChange={pick("devices")}
        />
        {tariff?.device_mode !== "online" ? (
          <LimitPicker
            label={t("userCreate.ipLimit")}
            value={draft.ipLimit}
            presets={[2, 3, 5, 10]}
            min={1}
            max={1000}
            inherit={inherit("ipLimit", (tr) => orNone(tr.ip_limit, ipWord))}
            onChange={pick("ipLimit")}
          />
        ) : null}
        <LimitPicker
          label={t("userCreate.speed")}
          value={draft.speed}
          presets={[10, 50, 100]}
          min={1}
          max={100_000}
          unit={t("userCreate.mbps")}
          inherit={inherit("speed", (tr) => orNone(tr.speed_limit, speedWord))}
          onChange={pick("speed")}
        />
        <TermFields draft={draft} setDraft={setDraft} tariff={tariff} inherit={inherit("term", tariffTerm)} onPickTerm={pick("term")} error={error} />
      </div>
    </details>
  );
}

/** A folder or a group of the new client: none of them, or one of the list by its icon and name. */
function PlaceSelect({
  id,
  label,
  hint,
  error,
  none,
  list,
  value,
  onChange,
}: {
  id: string;
  label: string;
  hint?: string;
  error?: string;
  none: string;
  list: { id: number; emoji: string; name: string }[];
  value: number | null;
  onChange: (id: number | null) => void;
}) {
  // A folder or a group deleted since the template was saved is none.
  const chosen = list.some((x) => x.id === value) ? String(value) : "";
  return (
    <Field label={label} htmlFor={id} hint={hint} error={error}>
      <Select id={id} className="input" value={chosen} onChange={(e) => onChange(e.target.value ? Number(e.target.value) : null)}>
        <option value="">{none}</option>
        {list.map((x) => (
          <option key={x.id} value={x.id}>
            {emojiName(x)}
          </option>
        ))}
      </Select>
    </Field>
  );
}

/** Where a new client is put: the folder, the group, the labels and the note. */
export function Placement({ draft, setDraft, errors }: { draft: Draft; setDraft: SetDraft; errors: Errors }) {
  const uid = useId();
  const folders = useFolders().data ?? [];
  const groups = useGroups().data ?? [];
  const folder = folders.find((f) => f.id === draft.folderId);
  const group = groups.find((g) => g.id === draft.groupId);
  const said = [folder?.name, group?.name, draft.tags.trim()].filter((x): x is string => !!x);
  // Open while it holds something, or when the server refused what it holds.
  const open = said.length > 0 || !!draft.note.trim() || !!(errors.folder_id || errors.group_id || errors.tags);
  return (
    <details className="disclosure" open={open || undefined}>
      <summary>
        <ChevronRight size={16} aria-hidden />
        <span className="disclosure-title">{t("userCreate.placement")}</span>
        <span className="disclosure-sub truncate">{said.length ? said.join(" · ") : t(draft.tariffId === null ? "userCreate.placementNoTariff" : "userCreate.placementNone")}</span>
      </summary>
      <div className="disclosure-body">
        <div className="grid gap-x-3 sm:grid-cols-2">
          <PlaceSelect
            id={`${uid}-folder`}
            label={t("userCreate.folder")}
            error={errors.folder_id}
            none={t("userCreate.noFolder")}
            list={folders}
            value={draft.folderId}
            onChange={(folderId) => setDraft((d) => ({ ...d, folderId }))}
          />
          <PlaceSelect
            id={`${uid}-group`}
            label={t("userCreate.group")}
            hint={t("userCreate.groupHint")}
            error={errors.group_id}
            none={t("userCreate.groupOfTariff")}
            list={groups}
            value={draft.groupId}
            onChange={(groupId) => setDraft((d) => ({ ...d, groupId }))}
          />
        </div>
        <Field label={t("tags.label")} htmlFor={`${uid}-tags`} hint={t("userCreate.tagsHint", { n: MAX_TAGS })} error={errors.tags}>
          <input id={`${uid}-tags`} className="input" value={draft.tags} onChange={(e) => setDraft((d) => ({ ...d, tags: e.target.value }))} placeholder={t("userCreate.tagsPlaceholder")} autoComplete="off" aria-invalid={!!errors.tags} />
        </Field>
        <Field label={t("userCreate.note")} htmlFor={`${uid}-note`} error={errors.note}>
          <textarea id={`${uid}-note`} className="input min-h-[72px]" value={draft.note} maxLength={2000} onChange={(e) => setDraft((d) => ({ ...d, note: e.target.value }))} />
        </Field>
      </div>
    </details>
  );
}
