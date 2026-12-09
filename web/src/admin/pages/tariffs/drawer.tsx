// The form of a tariff: what it gives, its terms and prices, what it includes, and what a
// buyer sees of it in the bot.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Check, Gift, Plus, X } from "lucide-react";
import { useState, type FormEvent } from "react";
import { api, errorText, unwrap, type Schemas, type Tariff } from "../../../api/client";
import { qk, useGroups, useInbounds, usePackages, usePaymentSettings, usePools } from "../../../api/hooks";
import { Drawer, DrawerFooter } from "../../../components/overlay";
import { SwitchRow } from "../../../components/switch";
import { useToast } from "../../../components/toast";
import { Button, Field, Pill, Segmented, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { useFields } from "../../../lib/draft";
import { onFormError } from "../../../lib/fields";
import { bytes, days, GiB, months } from "../../../lib/format";
import { parseDecimal } from "../../../lib/validate";
import { packageLine } from "../packages";
import { canBuy, fitsTariff, servedGroups, serversHas, type TariffQuotas } from "../sale-rules";
import { draftOf, GroupModesField, type GroupDraft } from "../pools";
import { ResetPicker } from "../reset-picker";
import { renewsTraffic } from "../reset-rules";
import { byNode, TariffServersTree } from "../servers-tree";
import { DeviceModePicker } from "../user/device-mode";
import { ClientGroupField } from "./client-group";
import { DESCRIPTION_MAX, formOf, newTerm, tariffBody, termEnds, type ExtraTerm } from "./model";

/** A new tariff, or one to change: mounted anew at each opening (useRecordDrawer), its form starts from tariff. */
export function TariffDrawer({ tariff, open, onClose, onClosed }: { tariff: Tariff | "new"; open: boolean; onClose: () => void; onClosed: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const saved = tariff === "new" ? null : tariff;
  const [form, set] = useFields(() => formOf(saved));
  const { name, gb, unlimited, duration, term, monthsN, billingDay, devices, devicesUnlimited, deviceMode, speed, speedUnlimited, reset, price, description, onSale, servers, groups, gifts, clientGroup, stars, rub, more, devMax, devStars, devRub, carry, waits } =
    form;
  // A term with an end is one a subscription can wait to start.
  const ends = termEnds(form);
  const allPools = usePools();
  // With selling off the sale block is hidden; its values stay as they were.
  const selling = usePaymentSettings().data?.enabled === true;
  const allPackages = usePackages();
  const inbounds = useInbounds();
  const clientGroups = useGroups();
  const [errors, setErrors] = useState<Record<string, string>>({});
  // The clients' group stands in for the tariff's servers once it chose its own: what a
  // client of the tariff stands on, which the gifts are held to (as the server holds them).
  const byGroup = clientGroups.data?.find((g) => g.id === clientGroup && !g.servers.as_tariff);
  const stands = byGroup ? { all: false, nodes: byGroup.servers.nodes, inbounds: byGroup.servers.inbounds } : servers;
  // What the form gives now: the packages that add to it can be gifts and be bought.
  const draft: TariffQuotas = { trafficLimited: !unlimited, groups, served: inbounds.data ? servedGroups(stands, inbounds.data) : undefined };
  // When to reset is asked while a period has traffic to give anew: the main traffic with a
  // limit, or a group with a limit of its own (with the main traffic unlimited, only these).
  const renews = renewsTraffic(draft);
  const tariffId = saved?.id ?? 0;
  const giftable = (allPackages.data ?? []).filter((p) => fitsTariff(p, draft));
  const buyable = (allPackages.data ?? []).filter((p) => canBuy(p, fitsTariff(p, draft), tariffId));

  const save = useMutation({
    mutationFn: (body: Schemas["TariffBody"]) =>
      saved ? unwrap(api.PUT("/api/v1/tariffs/{id}", { params: { path: { id: saved.id } }, body })) : unwrap(api.POST("/api/v1/tariffs", { body })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.tariffs });
      void qc.invalidateQueries({ queryKey: qk.paymentSettings });
      toast.ok(saved ? t("tariffs.saved") : t("tariffs.created"));
    },
    onError: (e) => {
      onFormError(e, toast, setErrors);
    },
  });

  const submit = (e: FormEvent) => {
    e.preventDefault();
    const made = tariffBody(form, {
      pools: allPools.isSuccess ? allPools.data : undefined,
      packages: allPackages.isSuccess ? allPackages.data : undefined,
      draft,
      savedGroup: saved?.group_id ?? 0,
    });
    if ("errors" in made) {
      setErrors(made.errors);
      return;
    }
    setErrors({});
    // The drawer shuts by the mutate's own callback: a late answer of an opening gone shuts nothing.
    save.mutate(made.body, { onSuccess: onClose });
  };

  return (
    <Drawer
      open={open}
      onOpenChange={(v) => !v && onClose()}
      onClosed={onClosed}
      title={saved ? t("users.colTariff") : t("tariffs.new")}
      meta={t("tariffs.drawerMeta")}
      footer={
        <DrawerFooter form="tariff-form" onCancel={onClose} loading={save.isPending}>
          {t("common.save")}
        </DrawerFooter>
      }
    >
      <form id="tariff-form" onSubmit={submit} className="pt-5" noValidate>
        <Field label={t("tariffs.name")} htmlFor="t-name" error={errors.name}>
          <input id="t-name" className="input" value={name} onChange={(e) => set.name(e.target.value)} maxLength={60} placeholder={t("tariffs.namePlaceholder")} autoFocus />
        </Field>
        <Field
          label={t("tariffs.description")}
          htmlFor="t-description"
          hint={
            <>
              {t("tariffs.descriptionHint")} <span className="num">{[...description.trim()].length}/{DESCRIPTION_MAX}</span>
            </>
          }
          error={errors.description}
        >
          <textarea id="t-description" className="input min-h-[96px]" rows={3} value={description} onChange={(e) => set.description(e.target.value)} placeholder={t("tariffs.descriptionPlaceholder")} aria-invalid={!!errors.description} />
        </Field>
        <Field label={t("tariffs.trafficPerPeriod")} htmlFor="t-gb" error={errors.traffic_limit}>
          <div className="flex items-center gap-2">
            <input id="t-gb" className="input max-w-[140px]" inputMode="decimal" value={unlimited ? "" : gb} disabled={unlimited} onChange={(e) => set.gb(e.target.value)} aria-invalid={!!errors.traffic_limit} />
            <span className="text-[var(--ink-500)]">{t("units.gb")}</span>
            <label className="ml-auto flex items-center gap-2 text-[13px]">
              <input type="checkbox" className="check" checked={unlimited} onChange={(e) => set.unlimited(e.target.checked)} /> {t("users.unlimited")}
            </label>
          </div>
        </Field>
        <Field label={t("users.colExpiry")} htmlFor={term === "day" ? "t-months" : "t-days"} hint={term === "day" ? t("tariffs.monthsHint") : t("tariffs.durationHint")} error={errors.duration_days}>
          <Segmented
            label={t("tariffs.termKind")}
            value={term}
            onChange={set.term}
            options={[
              { value: "days", label: t("tariffs.termDays") },
              { value: "day", label: t("tariffs.termToDate") },
            ]}
          />
          {term === "day" ? (
            <div className="mt-2 flex flex-wrap items-center gap-2">
              <input id="t-months" className="input max-w-[80px]" inputMode="numeric" value={monthsN} onChange={(e) => set.monthsN(e.target.value)} aria-invalid={!!errors.duration_days} />
              {[1, 3, 6, 12].map((n) => (
                <button key={n} type="button" className="chip-btn" onClick={() => set.monthsN(String(n))}>
                  {n === 12 ? t("userDrawer.year") : months(n)}
                </button>
              ))}
            </div>
          ) : (
            <div className="mt-2 flex flex-wrap items-center gap-2">
              <input id="t-days" className="input max-w-[100px]" inputMode="numeric" value={duration} onChange={(e) => set.duration(e.target.value)} aria-invalid={!!errors.duration_days} />
              {[3, 7, 30, 90, 365].map((n) => (
                <button key={n} type="button" className="chip-btn" onClick={() => set.duration(String(n))}>
                  {n === 365 ? t("userDrawer.year") : days(n)}
                </button>
              ))}
            </div>
          )}
        </Field>
        {ends ? <SwitchRow className="mb-4 py-0" label={t("tariffs.waits")} sub={t("tariffs.waitsSub")} checked={waits} onChange={set.waits} /> : null}
        {term === "day" ? (
          <Field label={t("tariffs.billingDay")} htmlFor="t-bday" hint={t("tariffs.billingDayHint")} error={errors.billing_day}>
            <div className="flex items-center gap-2">
              <input id="t-bday" className="input max-w-[100px]" inputMode="numeric" value={billingDay} onChange={(e) => set.billingDay(e.target.value)} aria-invalid={!!errors.billing_day} />
              <span className="text-[var(--ink-500)]">{t("tariffs.dayOfEveryMonth")}</span>
            </div>
          </Field>
        ) : null}
        <Field label={t("tariffs.devicesAtOnce")} htmlFor="t-dev" error={errors.device_limit}>
          <div className="flex items-center gap-2">
            <input id="t-dev" className="input max-w-[100px]" inputMode="numeric" value={devicesUnlimited ? "" : devices} disabled={devicesUnlimited} onChange={(e) => set.devices(e.target.value)} />
            <label className="ml-auto flex items-center gap-2 text-[13px]">
              <input type="checkbox" className="check" checked={devicesUnlimited} onChange={(e) => set.devicesUnlimited(e.target.checked)} /> {t("users.unlimited")}
            </label>
          </div>
        </Field>
        {devicesUnlimited ? null : (
          <Field label={t("deviceMode.label")}>
            <DeviceModePicker value={deviceMode} onChange={set.deviceMode} />
          </Field>
        )}
        <Field label={t("tariffs.speed")} htmlFor="t-speed" hint={t("tariffs.speedHint")} error={errors.speed_limit}>
          <div className="flex items-center gap-2">
            <label className="input-unit max-w-[160px] flex-1">
              <input id="t-speed" className="input" inputMode="numeric" value={speedUnlimited ? "" : speed} disabled={speedUnlimited} onChange={(e) => set.speed(e.target.value)} aria-invalid={!!errors.speed_limit} />
              <span>{t("tariffs.mbps")}</span>
            </label>
            <label className="ml-auto flex items-center gap-2 text-[13px]">
              <input type="checkbox" className="check" checked={speedUnlimited} onChange={(e) => set.speedUnlimited(e.target.checked)} /> {t("users.unlimited")}
            </label>
          </div>
        </Field>
        {renews ? (
          <Field label={t("tariffs.whenReset")} hint={unlimited ? t("tariffs.whenResetGroupsHint") : t("tariffs.whenResetHint")}>
            <ResetPicker value={reset} onChange={set.reset} billingDay={term === "day" && Number(billingDay) >= 1 && Number(billingDay) <= 31 ? Number(billingDay) : null} />
          </Field>
        ) : null}
        {!unlimited ? (
          <Field label={t("tariffs.carry")} hint={t("tariffs.carryHint")}>
            <Segmented
              label={t("tariffs.carry")}
              value={carry}
              onChange={set.carry}
              options={[
                { value: "inherit", label: t("tariffs.carryInherit") },
                { value: "on", label: t("tariffs.carryOn") },
                { value: "off", label: t("tariffs.carryOff") },
              ]}
            />
          </Field>
        ) : null}
        <div className="border-t border-[var(--hairline)] pt-4" role="group" aria-labelledby="t-contents">
          <div className="mb-3">
            <div id="t-contents" className="text-[13px] font-semibold">
              {t("tariffs.contents")}
            </div>
            <div className="text-xs text-[var(--ink-500)]">{t("tariffs.contentsSub")}</div>
          </div>
          <Field label={t("servers.label")} hint={t("servers.hint")} error={errors.servers ?? errors["servers.nodes"] ?? errors["servers.inbounds"]}>
            <Segmented
              label={t("servers.label")}
              value={servers.all ? "all" : "chosen"}
              onChange={(v) => set.servers({ ...servers, all: v === "all" })}
              options={[
                { value: "all", label: t("servers.all") },
                { value: "chosen", label: t("servers.chosen") },
              ]}
            />
            {servers.all ? null : inbounds.isPending ? (
              <Skeleton className="mt-2" style={{ height: 96 }} />
            ) : (inbounds.data ?? []).length === 0 ? (
              <p className="mt-2 text-xs text-[var(--ink-500)]">{t("pools.noInbounds")}</p>
            ) : (
              <div className="mt-2">
                <TariffServersTree nodes={byNode(inbounds.data)} value={servers} onChange={set.servers} />
              </div>
            )}
          </Field>
          <ClientGroupField value={clientGroup} onChange={set.clientGroup} error={errors.group_id} />
          {allPools.isPending ? (
            <Field label={t("pools.tariffLimits")}>
              <Skeleton style={{ height: 88 }} />
            </Field>
          ) : allPools.isError ? (
            <Field label={t("pools.tariffLimits")}>
              <p className="text-xs text-[var(--berry-600)]" role="alert">
                {errorText(allPools.error)}
              </p>
            </Field>
          ) : allPools.data.length ? (
            <Field label={t("pools.tariffLimits")} hint={`${t("pools.tariffLimitsHint")} ${t("pools.closeHint")}`} error={errors.pools}>
              <GroupModesField groups={allPools.data} value={groups} onChange={set.groups} />
            </Field>
          ) : null}
          <Field label={t("tariffs.gifts")} hint={t("tariffs.giftsHint")} error={errors.gifts}>
            {allPackages.isPending ? (
              <Skeleton style={{ height: 44 }} />
            ) : (allPackages.data ?? []).length === 0 ? (
              <p className="text-xs text-[var(--ink-500)]">{t("tariffs.giftsNone")}</p>
            ) : (
              <ul className="row-list rounded-2xl border border-[var(--hairline)] px-3">
                {(allPackages.data ?? []).map((p) => {
                  const fits = giftable.includes(p);
                  return (
                    <li key={p.id}>
                      <label className={`flex items-center gap-2 py-2 text-[13px] ${fits ? "" : "text-[var(--ink-400)]"}`}>
                        <input
                          type="checkbox"
                          className="check"
                          checked={fits && gifts.has(p.id)}
                          disabled={!fits}
                          aria-label={t("tariffs.giftOf", { name: p.name })}
                          onChange={(e) => {
                            const next = new Set(gifts);
                            if (e.target.checked) next.add(p.id);
                            else next.delete(p.id);
                            set.gifts(next);
                          }}
                        />
                        <span className="min-w-0 flex-1">
                          <span className="font-medium">{p.name}</span>
                          <span className="block truncate text-xs text-[var(--ink-500)]">{packageLine(p, allPools.data)}</span>
                        </span>
                        {fits ? null : <span className="text-xs">{t("packages.notFit")}</span>}
                      </label>
                    </li>
                  );
                })}
              </ul>
            )}
          </Field>
          <Field label={t("tariffs.buyable")}>
            {buyable.length ? (
              <ul className="flex flex-wrap gap-1.5">
                {buyable.map((p) => (
                  <li key={p.id}>
                    <Pill tone="ok">
                      {p.name} · {bytes(p.bytes)}
                    </Pill>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="text-xs text-[var(--ink-500)]">{t("tariffs.buyableNone")}</p>
            )}
          </Field>
          <TariffPreview
            name={name.trim() || t("tariffs.namePlaceholder")}
            traffic={unlimited ? null : Math.round(Number(gb.replace(",", ".")) * GiB) || null}
            devices={devicesUnlimited ? null : Number(devices) || null}
            online={deviceMode === "online"}
            speed={speedUnlimited ? null : Number(speed) || null}
            groups={(allPools.data ?? []).map((g) => ({
              name: g.name,
              draft: groups[g.id] ?? draftOf(undefined),
              // A group shows when the tariff includes a server of it.
              // As the bot shows it (billing.contents): a group with a protocol that is on.
              serving: (inbounds.data ?? []).some((i) => i.enabled && g.inbound_ids.includes(i.id) && serversHas(servers, i)),
            }))}
            gifts={(allPackages.data ?? []).filter((p) => gifts.has(p.id) && giftable.includes(p)).map((p) => packageLine(p, allPools.data))}
            description={description.trim()}
          />
        </div>
        <div className="border-t border-[var(--hairline)] pt-4" role="group" aria-label={t("tariffs.sale")}>
          {selling ? (
            <>
              <SwitchRow className="mb-3 py-0" title={t("tariffs.sale")} label={t("tariffs.onSale")} sub={t("tariffs.saleSub")} checked={onSale} onChange={set.onSale} />
              {errors.on_sale ? (
                <p className="mb-3 text-xs text-[var(--berry-600)]" role="alert">
                  {errors.on_sale}
                </p>
              ) : null}
              <div className="grid gap-x-3 sm:grid-cols-2">
                <Field label={t("tariffs.priceStars")} htmlFor="t-stars" hint={t("tariffs.priceStarsHint")} error={errors.price_stars}>
                  <div className="flex items-center gap-2">
                    <input id="t-stars" className="input max-w-[140px]" inputMode="numeric" value={stars} onChange={(e) => set.stars(e.target.value)} placeholder="150" aria-invalid={!!errors.price_stars} />
                    <span className="text-[var(--ink-500)]">⭐</span>
                  </div>
                </Field>
                <Field label={t("tariffs.priceRub")} htmlFor="t-rub" hint={t("tariffs.priceRubHint")} error={errors.price_rub}>
                  <div className="flex items-center gap-2">
                    <input id="t-rub" className="input max-w-[140px]" inputMode="decimal" value={rub} onChange={(e) => set.rub(e.target.value)} placeholder="199" aria-invalid={!!errors.price_rub} />
                    <span className="text-[var(--ink-500)]">₽</span>
                  </div>
                </Field>
              </div>
              <MoreTerms value={more} onChange={set.more} toDay={term === "day"} errors={errors} />
              {devicesUnlimited ? null : (
                <div className="mb-4" role="group" aria-label={t("tariffs.extraDevices.title")}>
                  <div className="text-[13px] font-semibold">{t("tariffs.extraDevices.title")}</div>
                  <div className="mb-2 text-xs text-[var(--ink-500)]">{t("tariffs.extraDevices.sub")}</div>
                  <div className="grid gap-x-3 sm:grid-cols-3">
                    <Field label={t("tariffs.extraDevices.max")} htmlFor="t-dev-max" error={errors["extra_devices.max"]}>
                      <input id="t-dev-max" className="input max-w-[100px]" inputMode="numeric" value={devMax} onChange={(e) => set.devMax(e.target.value)} aria-invalid={!!errors["extra_devices.max"]} />
                    </Field>
                    <Field label={t("tariffs.extraDevices.stars")} htmlFor="t-dev-stars" error={errors["extra_devices.price_stars"]}>
                      <div className="flex items-center gap-2">
                        <input id="t-dev-stars" className="input max-w-[120px]" inputMode="numeric" value={devStars} onChange={(e) => set.devStars(e.target.value)} placeholder="40" aria-invalid={!!errors["extra_devices.price_stars"]} />
                        <span className="text-[var(--ink-500)]">⭐</span>
                      </div>
                    </Field>
                    <Field label={t("tariffs.extraDevices.rub")} htmlFor="t-dev-rub" error={errors["extra_devices.price_rub"]}>
                      <div className="flex items-center gap-2">
                        <input id="t-dev-rub" className="input max-w-[120px]" inputMode="decimal" value={devRub} onChange={(e) => set.devRub(e.target.value)} placeholder="49" aria-invalid={!!errors["extra_devices.price_rub"]} />
                        <span className="text-[var(--ink-500)]">₽</span>
                      </div>
                    </Field>
                  </div>
                </div>
              )}
            </>
          ) : null}
          <Field label={t("tariffs.price")} htmlFor="t-price" hint={t("tariffs.priceHint")}>
            <input id="t-price" className="input" value={price} onChange={(e) => set.price(e.target.value)} maxLength={40} placeholder={t("tariffs.pricePlaceholder")} />
          </Field>
        </div>
      </form>
    </Drawer>
  );
}

/** The terms a tariff is sold for after its first: each its own days (or months up to the
 * billing day) and prices. The bot and the Mini App let the buyer pick one. */
function MoreTerms({ value, onChange, toDay, errors }: { value: ExtraTerm[]; onChange: (v: ExtraTerm[]) => void; toDay: boolean; errors: Record<string, string> }) {
  const set = (i: number, k: "days" | "stars" | "rub", v: string) => onChange(value.map((m, j) => (j === i ? { ...m, [k]: v } : m)));
  return (
    <div className="mb-4" role="group" aria-label={t("tariffs.moreTerms")}>
      <div className="text-[13px] font-semibold">{t("tariffs.moreTerms")}</div>
      <div className="mb-2 text-xs text-[var(--ink-500)]">{t("tariffs.moreTermsSub")}</div>
      {value.map((m, i) => {
        const at = `terms[${i + 1}]`;
        const err = errors[`${at}.days`] ?? errors[`${at}.price_stars`] ?? errors[`${at}.price_rub`];
        return (
          <div key={m.key} className="mb-2">
            <div className="grid grid-cols-[1fr_1fr_1fr_auto] items-center gap-2">
              <label className="input-unit min-w-0">
                <input
                  className="input num"
                  inputMode="numeric"
                  value={m.days}
                  onChange={(e) => set(i, "days", e.target.value)}
                  aria-label={t(toDay ? "tariffs.termMonthsLabel" : "tariffs.termDaysLabel", { n: i + 2 })}
                  aria-invalid={!!errors[`${at}.days`]}
                />
                <span>{t(toDay ? "tariffs.monthsShort" : "tariffs.daysShort")}</span>
              </label>
              <label className="input-unit min-w-0">
                <input className="input num" inputMode="numeric" value={m.stars} onChange={(e) => set(i, "stars", e.target.value)} aria-label={t("tariffs.priceStars")} aria-invalid={!!errors[`${at}.price_stars`]} />
                <span>⭐</span>
              </label>
              <label className="input-unit min-w-0">
                <input className="input num" inputMode="decimal" value={m.rub} onChange={(e) => set(i, "rub", e.target.value)} aria-label={t("tariffs.priceRub")} aria-invalid={!!errors[`${at}.price_rub`]} />
                <span>₽</span>
              </label>
              <button type="button" className="icon-btn" aria-label={t("tariffs.removeTerm")} onClick={() => onChange(value.filter((_, j) => j !== i))}>
                <X size={16} />
              </button>
            </div>
            {err ? (
              <p className="mt-1 text-xs text-[var(--berry-600)]" role="alert">
                {err}
              </p>
            ) : null}
          </div>
        );
      })}
      {value.length < 11 ? (
        <Button type="button" size="sm" variant="ghost" onClick={() => onChange([...value, newTerm()])}>
          <Plus size={16} aria-hidden /> {t("tariffs.addTerm")}
        </Button>
      ) : null}
    </div>
  );
}

/** The tariff as the buyer reads it in the bot and the Mini App: the line of its limits, its
 * server groups (the ones with servers in them), its gifts and the admin's description. */
function TariffPreview({
  name,
  traffic,
  devices,
  online,
  speed,
  groups,
  gifts,
  description,
}: {
  name: string;
  traffic: number | null;
  devices: number | null;
  online: boolean;
  speed: number | null;
  groups: { name: string; draft: GroupDraft; serving: boolean }[];
  gifts: string[];
  description: string;
}) {
  const limits = [
    traffic != null ? bytes(traffic) : t("users.unlimited"),
    ...(devices != null ? [t(online ? "deviceMode.shortOnline" : "userDrawer.devicesShort", { n: devices })] : []),
    ...(speed != null ? [t("tariffs.speedShort", { n: speed })] : []),
  ].join(" · ");
  const line = (g: { name: string; draft: GroupDraft }) => {
    switch (g.draft.mode) {
      case "own": {
        const gb = parseDecimal(g.draft.gb.trim());
        return t("tariffs.groupOwn", { name: g.name, gb: gb > 0 ? bytes(Math.round(gb * GiB)) : "—" });
      }
      case "unlimited":
        return t("tariffs.groupUnlimited", { name: g.name });
      case "closed":
        return t("tariffs.groupClosed", { name: g.name });
      default:
        return t("tariffs.groupIn", { name: g.name });
    }
  };
  const shown = groups.filter((g) => g.serving);
  return (
    <section className="panel-soft p-4" aria-labelledby="t-preview">
      <div id="t-preview" className="text-[13px] font-semibold">
        {t("tariffs.preview")}
      </div>
      <div className="mb-3 text-xs text-[var(--ink-500)]">{t("tariffs.previewHint")}</div>
      <div className="rounded-2xl border border-[var(--hairline)] bg-[var(--surface)] p-3">
        <div className="text-[13px] font-semibold">{name}</div>
        <div className="text-xs text-[var(--ink-600)]">{limits}</div>
        {shown.length || gifts.length ? (
          <ul className="mt-2 flex flex-col gap-1 text-xs text-[var(--ink-700)]">
            {shown.map((g) => (
              <li key={g.name} className="flex items-center gap-1.5">
                {g.draft.mode === "closed" ? <X size={14} className="shrink-0 text-[var(--ink-400)]" aria-hidden /> : <Check size={14} className="shrink-0 text-[var(--leaf-500)]" aria-hidden />}
                {line(g)}
              </li>
            ))}
            {gifts.map((what, i) => (
              <li key={i} className="flex items-center gap-1.5">
                <Gift size={14} className="shrink-0 text-[var(--mikan-600)]" aria-hidden />
                {t("tariffs.previewGift", { what })}
              </li>
            ))}
          </ul>
        ) : null}
        {description ? <p className="mt-2 whitespace-pre-line text-xs text-[var(--ink-600)]">{description}</p> : null}
      </div>
    </section>
  );
}
