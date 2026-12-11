import { Pencil, Plus, Search, Trash2 } from "lucide-react";
import { useEffect, useState, type FormEvent } from "react";
import { errorText } from "../../api/client";
import { promoActions, qk, usePools, usePromoMutations, usePromoRedemptions, usePromocodes, useTariffs, type PromoCode } from "../../api/hooks";
import { pagedItems } from "../../lib/paging";
import { useDebounced } from "../../lib/debounce";
import { Disclosure } from "../../components/layout";
import { Drawer, DrawerFooter, useConfirmAction } from "../../components/overlay";
import { Refusals } from "../../components/refusals";
import { QueryBoundary } from "../../components/query";
import { Switch, SwitchRow } from "../../components/switch";
import { useToast } from "../../components/toast";
import { Button, EmptyState, Field, Pill, Segmented, Skeleton } from "../../components/ui";
import { t, tMaybe } from "../../i18n";
import { formErrors, looseErrors, onFormError } from "../../lib/fields";
import { dateShort, GiB, money, time } from "../../lib/format";
import { PROMO_TABS } from "../search";
import { Select } from "../../components/select";
import { draftErrors, draftOf, isDiscount, LIMIT_FIELDS, promoErrorPaths, promoOf, sumsOf, type PromoDraft, type PromoSave } from "./promocodes-model";

type PromoTab = (typeof PROMO_TABS)[number];

const empty: PromoCode = {
  id: 0, code: "", name: "", description: "", type: "days", value: 30, currency: "", used_count: 0,
  per_user_limit: 1, discount_ttl: 0, min_order: 0, max_discount: 0, tariff_ids: [], first_purchase_only: false,
  new_users_only: false, enabled: true, status: "active", created_at: "",
};

function unitOf(currency: string) {
  return currency === "RUB" ? "₽" : "⭐";
}

// Chrome takes up to six digits for the year and moves on to the time only after them, so
// "2026" and then "00" for the hours makes the year 202600. A max with a four-digit year
// makes it move on after four.
const DATE_MIN = "2000-01-01T00:00";
const DATE_MAX = "9999-12-31T23:59";

function epoch(value?: string) {
  if (!value) return undefined;
  const ms = new Date(value).getTime();
  return Number.isFinite(ms) ? Math.floor(ms / 1000) : undefined;
}

function statusTone(status: string): "ok" | "off" | "warn" {
  return status === "active" ? "ok" : status === "disabled" ? "off" : "warn";
}

function statusText(status: string) {
  return tMaybe(`promocodes.status.${status}`) ?? status;
}

function redemptionStatusText(status: string) {
  return tMaybe(`promocodes.historyStatus.${status}`) ?? status;
}

function valueText(p: PromoCode) {
  if (p.type === "traffic") return `${(p.value / GiB).toFixed(1)} ${t("promocodes.trafficUnit")}`;
  if (p.type === "days") return `${p.value} ${t("promocodes.daysUnit")}`;
  return p.type === "percent" ? `${p.value}%` : money(p.value, p.currency);
}

/** Promo codes: the codes with their switches, and the history of what they gave. */
/**
 * Promo codes, a tab of Payments: the codes and their activations, and the editor. sub is
 * which of the two shows (the address keeps it), onSub switches it.
 */
export function PromoSection({ sub, onSub }: { sub: PromoTab; onSub: (next: PromoTab) => void }) {
  const toast = useToast();
  const { create, update } = usePromoMutations();
  const [edit, setEdit] = useState<PromoCode | null>(null);

  const save = async (p: PromoSave) => {
    const body = {
      code: p.code, name: p.name, description: p.description, type: p.type, value: Number(p.value),
      currency: isDiscount(p.type) ? p.currency : "",
      starts_at: epoch(p.starts_at), ends_at: epoch(p.ends_at), max_uses: p.max_uses ? Number(p.max_uses) : undefined,
      per_user_limit: Number(p.per_user_limit) || 1, discount_ttl: Number(p.discount_ttl) || 0,
      min_order: Number(p.min_order) || 0, max_discount: Number(p.max_discount) || 0, tariff_ids: p.tariff_ids,
      pool_id: p.type === "traffic" ? p.pool_id : undefined,
      first_purchase_only: p.first_purchase_only, new_users_only: p.new_users_only, enabled: p.enabled,
    };
    if (p.id) await update.mutateAsync({ id: p.id, body });
    else await create.mutateAsync(body);
    toast.ok(t("promocodes.saved"));
    setEdit(null);
  };

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Segmented label={t("promocodes.sections")} value={sub} onChange={onSub} options={PROMO_TABS.map((id) => ({ value: id, label: t(`promocodes.${id}`) }))} />
        <Button variant="primary" size="sm" onClick={() => setEdit({ ...empty })}>
          <Plus size={16} aria-hidden />
          {t("promocodes.create")}
        </Button>
      </div>
      {sub === "codes" ? <Codes onEdit={setEdit} onCreate={() => setEdit({ ...empty })} /> : <Redemptions />}
      <PromoEditor value={edit} onClose={() => setEdit(null)} onSave={save} />
    </div>
  );
}

function Codes({ onEdit, onCreate }: { onEdit: (p: PromoCode) => void; onCreate: () => void }) {
  const toast = useToast();
  const codes = usePromocodes();
  const { toggle } = usePromoMutations();
  const removing = useConfirmAction({
    mutationFn: (p: PromoCode) => promoActions.remove(p.id),
    invalidate: [qk.promocodes],
    title: (p) => t("promocodes.deleteTitle", { code: p.code }),
    text: () => t("promocodes.deleteText"),
    confirm: t("common.delete"),
    danger: true,
  });
  return (
    <section className="card glass reveal" aria-busy={codes.isFetching}>
      <QueryBoundary
        query={codes}
        pending={
          <div className="flex flex-col gap-2" role="status" aria-busy aria-label={t("common.loading")}>
            {[0, 1, 2].map((i) => (
              <Skeleton key={i} style={{ height: 56 }} />
            ))}
          </div>
        }
      >
        {(data) => {
          const items = pagedItems(data.pages);
          return items.length === 0 ? (
            <EmptyState title={t("promocodes.empty")} text={t("promocodes.emptyText")}>
              <Button variant="primary" onClick={onCreate}>
                <Plus size={18} aria-hidden /> {t("promocodes.create")}
              </Button>
            </EmptyState>
          ) : (
            <>
              <ul className="row-list">
                {items.map((p) => (
                  <li key={p.id} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3 py-3">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        <b className="mono text-[13px]">{p.code}</b>
                        <Pill tone={statusTone(p.status)}>{statusText(p.status)}</Pill>
                        <span className="text-[13px] font-medium">{valueText(p)}</span>
                      </div>
                      <div className="mt-1 truncate text-xs text-[var(--ink-500)]">
                        {[p.name || p.description, t("promocodes.usedOf", { n: p.used_count, max: p.max_uses ? String(p.max_uses) : "∞" })].filter(Boolean).join(" · ")}
                      </div>
                    </div>
                    <div className="flex items-center gap-1">
                      <Switch
                        checked={p.enabled}
                        label={t("promocodes.toggleLabel", { code: p.code })}
                        disabled={toggle.isPending && toggle.variables?.id === p.id}
                        onChange={(enabled) => toggle.mutate({ id: p.id, enabled }, { onError: (e) => toast.error(errorText(e)) })}
                      />
                      <button type="button" className="icon-btn ml-2" aria-label={t("promocodes.editLabel", { code: p.code })} title={t("promocodes.edit")} onClick={() => onEdit(p)}>
                        <Pencil size={16} aria-hidden />
                      </button>
                      <button type="button" className="icon-btn" aria-label={t("promocodes.deleteLabel", { code: p.code })} title={t("common.delete")} onClick={() => removing.ask(p)}>
                        <Trash2 size={16} aria-hidden />
                      </button>
                    </div>
                  </li>
                ))}
              </ul>
              {codes.hasNextPage ? (
                <Button className="mt-3" size="sm" loading={codes.isFetchingNextPage} onClick={() => void codes.fetchNextPage()}>
                  {t("payments.more")}
                </Button>
              ) : null}
            </>
          );
        }}
      </QueryBoundary>
      {removing.dialog}
    </section>
  );
}

function Redemptions() {
  const [search, setSearch] = useState("");
  // Searched on the server: the whole history, not the page loaded.
  const q = useDebounced(search.trim());
  const history = usePromoRedemptions(q);
  return (
    <section className="card glass reveal" aria-busy={history.isFetching}>
      <label className="search-field mb-4 max-w-[420px]">
        <Search size={16} aria-hidden />
        <input type="search" placeholder={t("promocodes.historySearch")} value={search} onChange={(e) => setSearch(e.target.value)} maxLength={64} aria-label={t("promocodes.historySearch")} />
      </label>
      <QueryBoundary
        query={history}
        pending={
          <div className="flex flex-col gap-2" role="status" aria-busy aria-label={t("common.loading")}>
            {[0, 1, 2].map((i) => (
              <Skeleton key={i} style={{ height: 48 }} />
            ))}
          </div>
        }
      >
        {(data) => {
          const list = pagedItems(data.pages);
          return list.length === 0 ? (
            <EmptyState search={!!q} title={t("promocodes.noHistory")} text={q ? t("promocodes.noHistoryFound") : t("promocodes.noHistoryText")} />
          ) : (
            <>
              <ul className="row-list">
                {list.map((r) => (
                  <li key={r.id} className="py-3">
                    <div className="flex flex-wrap items-center gap-2 text-[13px]">
                      <b className="mono">{r.code}</b>
                      <span className="text-[var(--ink-500)]">{redemptionStatusText(r.status)}</span>
                      {r.days ? <span>+{r.days} {t("promocodes.daysUnit")}</span> : null}
                      {r.bytes ? (
                        <span>
                          +{(r.bytes / GiB).toFixed(1)} {t("promocodes.trafficUnit")}
                        </span>
                      ) : null}
                      {r.discount_amount ? <span>−{money(r.discount_amount, r.currency)}</span> : null}
                    </div>
                    <div className="mt-1 text-xs text-[var(--ink-500)]">
                      {dateShort(r.redeemed_at)} {time(r.redeemed_at)} · {r.user_id != null ? `${t("promocodes.user")} #${r.user_id}` : t("promocodes.noUser")} · {t("promocodes.telegramId")} {r.tg_id}
                    </div>
                  </li>
                ))}
              </ul>
              {history.hasNextPage ? (
                <Button className="mt-3" size="sm" loading={history.isFetchingNextPage} onClick={() => void history.fetchNextPage()}>
                  {t("payments.more")}
                </Button>
              ) : null}
            </>
          );
        }}
      </QueryBoundary>
    </section>
  );
}

/** A promo code in a side sheet: what it gives first, who may use it and when folded below. */
function PromoEditor({ value, onClose, onSave }: { value: PromoCode | null; onClose: () => void; onSave: (p: PromoSave) => Promise<void> }) {
  const [saving, setSaving] = useState(false);
  const [blocked, setBlocked] = useState(false);
  return (
    <Drawer
      open={!!value}
      onOpenChange={(v) => !v && onClose()}
      title={value?.id ? t("promocodes.edit") : t("promocodes.new")}
      footer={
        <DrawerFooter form="promo-form" onCancel={onClose} loading={saving} disabled={blocked}>
          {t("common.save")}
        </DrawerFooter>
      }
    >
      {value ? <PromoForm key={value.id || "new"} value={value} onSave={onSave} onSaving={setSaving} onBlocked={setBlocked} /> : null}
    </Drawer>
  );
}

/**
 * The state of a promo code's form: its draft, the refusals by field and the one of no field,
 * the setters of the fields and the submit.
 */
function usePromoForm(value: PromoCode, onSave: (p: PromoSave) => Promise<void>, onSaving: (v: boolean) => void) {
  const [p, setP] = useState<PromoDraft>(() => draftOf(value));
  // The panel's refusals by field (and the dates the form refuses itself); a refusal of no field.
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [refusal, setRefusal] = useState("");
  // A field changed: its refusal is no longer about what it holds.
  const drop = (key: string) => setErrors(({ [key]: _, ...rest }) => rest);
  const set = (key: keyof PromoDraft) => (e: React.ChangeEvent<HTMLInputElement | HTMLSelectElement>) => {
    setP((x) => ({ ...x, [key]: e.target.value }));
    drop(key);
  };
  const flag = (key: "first_purchase_only" | "new_users_only" | "enabled") => (on: boolean) => {
    setP((x) => ({ ...x, [key]: on }));
    drop(key);
  };
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setRefusal("");
    const sums = sumsOf(p);
    const typed = draftErrors(p, sums);
    setErrors(typed);
    if (Object.keys(typed).length) return;
    onSaving(true);
    try {
      await onSave(promoOf(p, sums));
    } catch (err) {
      // A refusal of a field goes under it; any other is said over the form.
      onFormError(err, { error: setRefusal }, (fields) => setErrors(formErrors(fields)));
    } finally {
      onSaving(false);
    }
  };
  return { p, setP, errors, refusal, drop, set, flag, submit };
}

type PromoFormState = ReturnType<typeof usePromoForm>;

function PromoForm({ value, onSave, onSaving, onBlocked }: { value: PromoCode; onSave: (p: PromoSave) => Promise<void>; onSaving: (v: boolean) => void; onBlocked: (v: boolean) => void }) {
  const pools = usePools();
  const tariffs = useTariffs();
  const form = usePromoForm(value, onSave, onSaving);
  const { p, errors, refusal, set, flag, submit } = form;
  // What the form needs to be saved is missing: the sheet's save button waits.
  const blocked = tariffs.isError || (p.type === "traffic" && pools.isError);
  useEffect(() => onBlocked(blocked), [blocked, onBlocked]);
  const refused = [...(refusal ? [refusal] : []), ...looseErrors(errors, promoErrorPaths(p.type, p.currency))];
  return (
    <form id="promo-form" className="pt-4" onSubmit={(e) => void submit(e)} noValidate>
      <p className="mb-4 text-[13px] text-[var(--ink-500)]">{t("promocodes.createHint")}</p>
      <Refusals list={refused} />
      <Field label={t("promocodes.code")} htmlFor="pc-code" error={errors.code}>
        <input id="pc-code" className="input mono" value={p.code} onChange={set("code")} maxLength={64} autoComplete="off" spellCheck={false} aria-invalid={!!errors.code} />
      </Field>
      <TypeValueFields form={form} />
      {isDiscount(p.type) ? <CurrencyField form={form} /> : null}
      {p.type === "traffic" ? <PoolField form={form} pools={pools} /> : null}
      <Field label={t("promocodes.name")} htmlFor="pc-name" error={errors.name}>
        <input id="pc-name" className="input" value={p.name} onChange={set("name")} aria-invalid={!!errors.name} />
      </Field>
      <SwitchRow label={t("promocodes.enabled")} checked={p.enabled} onChange={flag("enabled")} />
      <LimitsFold form={form} tariffs={tariffs} />
    </form>
  );
}

/** What the code gives: its type, and how much of it. */
function TypeValueFields({ form }: { form: PromoFormState }) {
  const { p, errors, set } = form;
  const step = p.type === "fixed" && p.currency === "RUB" ? "0.01" : "1";
  return (
    <div className="grid gap-x-3 sm:grid-cols-2">
      <Field label={t("promocodes.type")} htmlFor="pc-type" error={errors.type}>
        <Select id="pc-type" className="input" value={p.type} onChange={set("type")}>
          <option value="days">{t("promocodes.days")}</option>
          <option value="traffic">{t("promocodes.traffic")}</option>
          <option value="percent">{t("promocodes.percent")}</option>
          <option value="fixed">{t("promocodes.fixed")}</option>
        </Select>
      </Field>
      <Field label={p.type === "fixed" && p.currency ? `${t("promocodes.value")}, ${unitOf(p.currency)}` : t("promocodes.value")} htmlFor="pc-value" error={errors.value}>
        <input id="pc-value" className="input" type="number" inputMode="decimal" min={step === "0.01" ? "0.01" : "1"} step={step} max={p.type === "days" ? 36500 : undefined} value={p.value} onChange={set("value")} aria-invalid={!!errors.value} />
      </Field>
    </div>
  );
}

/** The currency of a discount: a percent off may take any, a fixed sum is in one. */
function CurrencyField({ form }: { form: PromoFormState }) {
  const { p, errors, set } = form;
  return (
    <Field label={t("promocodes.currency")} htmlFor="pc-currency" hint={p.type === "percent" ? t(p.currency ? "promocodes.oneCurrencyHint" : "promocodes.anyCurrencyHint") : undefined} error={errors.currency}>
      <Select id="pc-currency" className="input" value={p.currency} onChange={set("currency")}>
        {p.type === "percent" || !p.currency ? <option value="">{t("promocodes.anyCurrency")}</option> : null}
        <option value="RUB">RUB</option>
        <option value="XTR">XTR</option>
      </Select>
    </Field>
  );
}

/** The group a traffic bonus adds to, the main traffic or a group's. */
function PoolField({ form, pools }: { form: PromoFormState; pools: ReturnType<typeof usePools> }) {
  const { p, setP, errors, drop } = form;
  return (
    <Field label={t("promocodes.trafficPool")} htmlFor="pc-pool" error={pools.isError ? errorText(pools.error) : errors.pool_id}>
      <Select
        id="pc-pool"
        className="input"
        value={p.pool_id ?? ""}
        disabled={pools.isError}
        onChange={(e) => {
          setP((x) => ({ ...x, pool_id: e.target.value ? Number(e.target.value) : undefined }));
          drop("pool_id");
        }}
      >
        <option value="">{t("promocodes.mainTraffic")}</option>
        {(pools.data ?? []).map((pool) => (
          <option key={pool.id} value={pool.id}>
            {pool.name}
          </option>
        ))}
      </Select>
    </Field>
  );
}

/** Who may use the code and when, folded below what it gives: a refusal of one of its fields (LIMIT_FIELDS) opens the fold. */
function LimitsFold({ form, tariffs }: { form: PromoFormState; tariffs: ReturnType<typeof useTariffs> }) {
  const { p, errors, set, flag } = form;
  const discount = isDiscount(p.type);
  return (
    <Disclosure title={t("promocodes.limits")} sub={t("promocodes.limitsSub")} open={LIMIT_FIELDS.some((k) => errors[k] !== undefined)}>
      <WhenAndHowOften form={form} />
      {discount && p.currency ? <SumLimitFields form={form} /> : null}
      {discount ? (
        <Field label={t("promocodes.discountTtl")} htmlFor="pc-ttl" hint={t("promocodes.discountTtlHint")} error={errors.discount_ttl}>
          <input id="pc-ttl" className="input max-w-[200px]" type="number" min="0" max={30 * 24 * 60 * 60} value={p.discount_ttl} onChange={set("discount_ttl")} aria-invalid={!!errors.discount_ttl} />
        </Field>
      ) : null}
      <TariffsField form={form} tariffs={tariffs} />
      <div className="row-list">
        <SwitchRow label={t("promocodes.firstPurchaseOnly")} sub={errors.first_purchase_only} warn={!!errors.first_purchase_only} checked={p.first_purchase_only} onChange={flag("first_purchase_only")} />
        <SwitchRow label={t("promocodes.newUsersOnly")} sub={errors.new_users_only} warn={!!errors.new_users_only} checked={p.new_users_only} onChange={flag("new_users_only")} />
      </div>
      <Field label={t("promocodes.description")} htmlFor="pc-description" error={errors.description}>
        <input id="pc-description" className="input" value={p.description} onChange={set("description")} aria-invalid={!!errors.description} />
      </Field>
    </Disclosure>
  );
}

/** When the code works and how often: its start, its end, how many uses in all and how many per client. */
function WhenAndHowOften({ form }: { form: PromoFormState }) {
  const { p, errors, set } = form;
  return (
    <div className="grid gap-x-3 sm:grid-cols-2">
      <Field label={t("promocodes.startsAt")} htmlFor="pc-start" error={errors.starts_at}>
        <input
          id="pc-start"
          className="input"
          type="datetime-local"
          min={DATE_MIN}
          max={DATE_MAX}
          value={p.starts_at}
          onChange={set("starts_at")}
          aria-invalid={!!errors.starts_at}
        />
      </Field>
      <Field label={t("promocodes.endsAt")} htmlFor="pc-end" error={errors.ends_at}>
        <input
          id="pc-end"
          className="input"
          type="datetime-local"
          min={DATE_MIN}
          max={DATE_MAX}
          value={p.ends_at}
          onChange={set("ends_at")}
          aria-invalid={!!errors.ends_at}
        />
      </Field>
      <Field label={t("promocodes.maxUses")} htmlFor="pc-max" error={errors.max_uses}>
        <input id="pc-max" className="input" type="number" min="1" placeholder={t("promocodes.noLimit")} value={p.max_uses ?? ""} onChange={set("max_uses")} aria-invalid={!!errors.max_uses} />
      </Field>
      <Field label={t("promocodes.perUserLimit")} htmlFor="pc-per-user" error={errors.per_user_limit}>
        <input id="pc-per-user" className="input" type="number" min="1" value={p.per_user_limit} onChange={set("per_user_limit")} aria-invalid={!!errors.per_user_limit} />
      </Field>
    </div>
  );
}

/** The sums of a discount in its currency: the smallest order it takes and the most it takes off. */
function SumLimitFields({ form }: { form: PromoFormState }) {
  const { p, errors, set } = form;
  return (
    <div className="grid gap-x-3 sm:grid-cols-2">
      <Field label={`${t("promocodes.minOrder")}, ${unitOf(p.currency)}`} htmlFor="pc-min" hint={t("promocodes.zeroNoLimit")} error={errors.min_order}>
        <input id="pc-min" className="input" type="number" min="0" step={p.currency === "RUB" ? "0.01" : "1"} value={p.min_order} onChange={set("min_order")} aria-invalid={!!errors.min_order} />
      </Field>
      <Field label={`${t("promocodes.maxDiscount")}, ${unitOf(p.currency)}`} htmlFor="pc-max-discount" hint={t("promocodes.zeroNoLimit")} error={errors.max_discount}>
        <input id="pc-max-discount" className="input" type="number" min="0" step={p.currency === "RUB" ? "0.01" : "1"} value={p.max_discount} onChange={set("max_discount")} aria-invalid={!!errors.max_discount} />
      </Field>
    </div>
  );
}

/** The tariffs the code is for, none ticked for any; the reason in place of the list when they failed to load. */
function TariffsField({ form, tariffs }: { form: PromoFormState; tariffs: ReturnType<typeof useTariffs> }) {
  const { p, setP, errors, drop } = form;
  return (
    <Field label={t("promocodes.tariffsLabel")} hint={t("promocodes.allTariffsHint")} error={errors.tariff_ids}>
      {tariffs.isError ? (
        <p className="text-[13px] text-[var(--berry-600)]" role="alert">
          {errorText(tariffs.error)}
        </p>
      ) : (
        <div className="panel-soft flex max-h-40 flex-col gap-2 overflow-auto p-3">
          {(tariffs.data ?? []).map((tariff) => (
            <label key={tariff.id} className="flex items-center gap-2 text-[13px]">
              <input
                type="checkbox"
                className="check"
                checked={p.tariff_ids.includes(tariff.id)}
                onChange={(e) => {
                  setP((x) => ({ ...x, tariff_ids: e.target.checked ? [...x.tariff_ids, tariff.id] : x.tariff_ids.filter((id) => id !== tariff.id) }));
                  drop("tariff_ids");
                }}
              />
              {tariff.name}
            </label>
          ))}
        </div>
      )}
    </Field>
  );
}
