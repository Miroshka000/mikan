// The conditions of a rule's form: where the connection goes (names, categories and codes of
// the geo bases, networks, ports, the network) and whose it is (the protocols of the nodes,
// clients, groups of clients, tariffs). Lists are typed one entry a line; a geo category or
// code is picked from the loaded base, and waits for the base when there is none.
import { X } from "lucide-react";
import { memo, useId, useState, type KeyboardEvent } from "react";
import { useInbounds, useRoutingGeoNames } from "../../../api/hooks";
import { Button, Field, Segmented, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { AudiencePickers, type Audience } from "../audience-pickers";
import { byNode, ServersTree } from "../servers-tree";
import { errorAt, under } from "../../../lib/fields";
import { goneInbounds, parseEntries, type Network, type RuleForm } from "./model";

export type SetField = <K extends keyof RuleForm>(key: K, value: RuleForm[K]) => void;
type Errors = Record<string, string>;

/** Where the API's refusals name each field of the form (body.<path>). */
const ERROR_PATHS: Record<keyof RuleForm, string[]> = {
  name: ["name"],
  note: ["note"],
  enabled: [],
  domains: ["match.domains"],
  suffixes: ["match.domain_suffixes"],
  keywords: ["match.domain_keywords"],
  cidrs: ["match.ip_cidrs"],
  ports: ["match.dst_ports"],
  geosites: ["match.geosites"],
  geoips: ["match.geoips"],
  network: ["match.network"],
  inbounds: ["match.inbound_ids"],
  users: ["match.user_ids"],
  groups: ["match.group_ids"],
  tariffs: ["match.tariff_ids"],
  invert: ["match.invert"],
  target: ["target_id", "target_kind"],
};

/** The refusals without the field the admin just changed: its old word is no longer about it. */
export const withoutErrorsOf = (errors: Errors, field: keyof RuleForm): Errors => Object.fromEntries(Object.entries(errors).filter(([k]) => !ERROR_PATHS[field].some((p) => under(k, p))));

/** The paths the form's fields show the refusals of; the others (the entries of the whole rule, a field the form has not) go over the form. */
export const RULE_FIELDS: readonly string[] = Object.values(ERROR_PATHS).flat();

/** A list typed one entry a line. */
function ListField({ id, label, hint, placeholder, value, onChange, error }: { id: string; label: string; hint: string; placeholder: string; value: string; onChange: (v: string) => void; error?: string }) {
  return (
    <Field label={label} htmlFor={id} hint={hint} error={error}>
      <textarea id={id} className="input mono min-h-[64px] py-2 text-[13px]" rows={2} value={value} placeholder={placeholder} spellCheck={false} autoCapitalize="off" autoComplete="off" onChange={(e) => onChange(e.target.value)} aria-invalid={!!error} />
    </Field>
  );
}

/** The names of a base the field suggests: a geosite base holds thousands, drawn once, not at every key the form takes. */
const GeoNames = memo(function GeoNames({ id, names }: { id: string; names: readonly string[] | undefined }) {
  return (
    <datalist id={id}>
      {(names ?? []).map((n) => (
        <option key={n} value={n} />
      ))}
    </datalist>
  );
});

/** A category of geosite or a code of geoip, added from the loaded base's names; without the base the field waits for it. */
function GeoField({ kind, values, onChange, loaded, error }: { kind: "geosite" | "geoip"; values: string[]; onChange: (v: string[]) => void; loaded: boolean; error?: string }) {
  const id = useId();
  const names = useRoutingGeoNames(kind, loaded);
  const [typed, setTyped] = useState("");
  const add = () => {
    const next = parseEntries(typed.toLowerCase()).filter((v) => !values.includes(v));
    if (next.length) onChange([...values, ...next]);
    setTyped("");
  };
  const onKey = (e: KeyboardEvent<HTMLInputElement>) => {
    // Enter adds the entry: it must not send the whole form.
    if (e.key !== "Enter") return;
    e.preventDefault();
    add();
  };
  return (
    <Field label={t(`serverRouting.rule.${kind}`)} htmlFor={id} hint={loaded ? t(`serverRouting.rule.${kind}Hint`) : t("serverRouting.rule.geoMissing", { kind })} error={error}>
      <div className="flex gap-2">
        <input id={id} className="input mono min-w-0 flex-1" list={`${id}-names`} value={typed} disabled={!loaded} placeholder={kind === "geosite" ? "youtube" : "ru"} spellCheck={false} autoCapitalize="off" autoComplete="off" onChange={(e) => setTyped(e.target.value)} onKeyDown={onKey} aria-invalid={!!error} />
        <Button size="sm" disabled={!loaded || !typed.trim()} onClick={add}>
          {t("common.add")}
        </Button>
      </div>
      <GeoNames id={`${id}-names`} names={names.data?.names} />
      {values.length ? (
        <div className="mt-2 flex flex-wrap gap-1">
          {values.map((v) => (
            <span key={v} className="rt-chip is-picked mono">
              {v}
              <button type="button" className="rt-chip-x" aria-label={t("filters.rules.removeName", { name: v })} onClick={() => onChange(values.filter((x) => x !== v))}>
                <X size={12} aria-hidden />
              </button>
            </span>
          ))}
        </div>
      ) : null}
    </Field>
  );
}

const NETWORKS: Network[] = ["", "tcp", "udp"];

/** Where the connection goes: any destination list that matches is enough; then the port and the network. */
export function DestinationFields({ form, set, errors, geo }: { form: RuleForm; set: SetField; errors: Errors; geo: { geosite: boolean; geoip: boolean } }) {
  const id = useId();
  const list = (key: "domains" | "suffixes" | "keywords" | "cidrs" | "ports", path: string, placeholder: string) => (
    <ListField id={`${id}-${key}`} label={t(`serverRouting.rule.${key}`)} hint={t(`serverRouting.rule.${key}Hint`)} placeholder={placeholder} value={form[key]} onChange={(v) => set(key, v)} error={errorAt(errors, path)} />
  );
  return (
    <>
      {list("suffixes", "match.domain_suffixes", "youtube.com\ngooglevideo.com")}
      {list("domains", "match.domains", "api.example.com")}
      {list("keywords", "match.domain_keywords", "google")}
      <GeoField kind="geosite" values={form.geosites} onChange={(v) => set("geosites", v)} loaded={geo.geosite} error={errorAt(errors, "match.geosites")} />
      {list("cidrs", "match.ip_cidrs", "203.0.113.0/24\n2001:db8::/32")}
      <GeoField kind="geoip" values={form.geoips} onChange={(v) => set("geoips", v)} loaded={geo.geoip} error={errorAt(errors, "match.geoips")} />
      {list("ports", "match.dst_ports", "443\n1000-2000")}
      <Field label={t("serverRouting.rule.network")} error={errorAt(errors, "match.network")}>
        <Segmented<Network> label={t("serverRouting.rule.network")} value={form.network} onChange={(v) => set("network", v)} options={NETWORKS.map((n) => ({ value: n, label: n ? n.toUpperCase() : t("serverRouting.rule.anyNetwork") }))} />
      </Field>
    </>
  );
}

/** The protocols of the nodes the rule is for: a node ticked takes all of its protocols. */
function InboundsField({ value, onChange, error }: { value: number[]; onChange: (v: number[]) => void; error?: string }) {
  const inbounds = useInbounds();
  const chosen = new Set(value);
  const put = (ids: number[], on: boolean) => onChange(on ? [...new Set([...value, ...ids])] : value.filter((x) => !ids.includes(x)));
  return (
    <Field label={t("serverRouting.rule.inbounds")} hint={t("serverRouting.rule.inboundsHint")} error={error}>
      {inbounds.isPending ? (
        <Skeleton style={{ height: 96 }} />
      ) : (
        <ServersTree
          nodes={byNode(inbounds.data)}
          nodeState={(_, list) => (list.every((i) => chosen.has(i.id)) ? "on" : list.some((i) => chosen.has(i.id)) ? "some" : "off")}
          onNode={(_, list, on) => put(list.map((i) => i.id), on)}
          checked={(i) => chosen.has(i.id)}
          onInbound={(i, _, on) => put([i.id], on)}
          nodeHint={t("serverRouting.rule.allInbounds")}
        />
      )}
      <GoneInbounds ids={goneInbounds(value, inbounds.data)} onRemove={(id) => put([id], false)} />
    </Field>
  );
}

/** The protocols the rule names that were deleted: the tree has no box for them, so each is a chip to take out. */
function GoneInbounds({ ids, onRemove }: { ids: number[]; onRemove: (id: number) => void }) {
  if (ids.length === 0) return null;
  return (
    <div className="mt-2 flex flex-wrap gap-1">
      {ids.map((id) => {
        const name = t("serverRouting.rule.inboundGone", { id });
        return (
          <span key={id} className="rt-chip is-picked">
            {name}
            <button type="button" className="rt-chip-x" aria-label={t("filters.rules.removeName", { name })} onClick={() => onRemove(id)}>
              <X size={12} aria-hidden />
            </button>
          </span>
        );
      })}
    </div>
  );
}

const AUDIENCE_KINDS: readonly Audience[] = ["users", "groups", "tariffs"];

/** Whose connections the rule takes: of some protocols, some clients, groups of clients or tariffs; none picked: everyone's. */
export function SourceFields({ form, set, errors }: { form: RuleForm; set: SetField; errors: Errors }) {
  const [userNames, setUserNames] = useState<Record<string, string>>({});
  const keyOf = { users: "users", groups: "groups", tariffs: "tariffs" } as const;
  const audienceError = errorAt(errors, "match.user_ids") ?? errorAt(errors, "match.group_ids") ?? errorAt(errors, "match.tariff_ids");
  return (
    <>
      <InboundsField value={form.inbounds} onChange={(v) => set("inbounds", v)} error={errorAt(errors, "match.inbound_ids")} />
      {audienceError ? (
        <p className="banner err mb-3" role="alert">
          {audienceError}
        </p>
      ) : null}
      <AudiencePickers
        value={{ users: form.users, groups: form.groups, tariffs: form.tariffs }}
        kinds={AUDIENCE_KINDS}
        userNames={userNames}
        rememberUser={(uid, name) => setUserNames((n) => ({ ...n, [uid]: name }))}
        set={(k, ids) => {
          if (k !== "folders") set(keyOf[k], ids);
        }}
      />
    </>
  );
}
