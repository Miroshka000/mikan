// The REALITY site of a protocol and its share of port 443, the same in the protocol's add,
// copy and edit: three copies of them had drifted apart, and a refusal of the site stayed
// under a field already put right in two of them.
import type { Dispatch, SetStateAction } from "react";
import { SwitchRow } from "../../../components/switch";
import { Field } from "../../../components/ui";
import { t } from "../../../i18n";
import { withoutErrors } from "../../../lib/fields";
import { destIsIP } from "../../../lib/format";
import { TargetPicker } from "./target";

type Errors = Record<string, string>;

/**
 * The site (host:port), the name clients send when the site is an IP, and the picker of the
 * sites near the node. Any change, typed or picked, drops the refusals of both fields: they
 * were of what was there. locked (the reason) shows the site as it is and changes nothing
 * here: the edit's config was changed by hand. id prefixes the fields' ids.
 */
export function RealitySite(p: {
  id: string;
  nodeId: number;
  dest: string;
  sni: string;
  errors: Errors;
  setErrors: Dispatch<SetStateAction<Errors>>;
  onChange: (dest: string, sni: string) => void;
  /** What the site's field says of a site by name; the add's and edit's by default. */
  destHint?: string;
  locked?: string;
}) {
  const ip = destIsIP(p.dest);
  const change = (dest: string, sni: string) => {
    p.onChange(dest, sni);
    p.setErrors(withoutErrors("dest", "server_name"));
  };
  return (
    <>
      <Field label={t("inbounds.dest")} htmlFor={`${p.id}-dest`} hint={p.locked ?? (ip ? t("inbounds.destHintIP") : (p.destHint ?? t("inbounds.destHint")))} error={p.errors.dest}>
        <input
          id={`${p.id}-dest`}
          className="input mono"
          value={p.dest}
          onChange={(e) => change(e.target.value, p.sni)}
          placeholder="www.microsoft.com:443"
          aria-invalid={!!p.errors.dest}
          spellCheck={false}
          autoComplete="off"
          disabled={!!p.locked}
        />
      </Field>
      {ip ? (
        <Field label={t("inbounds.sniLabel")} htmlFor={`${p.id}-sni`} hint={t("inbounds.sniHint")} error={p.errors.server_name}>
          <input
            id={`${p.id}-sni`}
            className="input mono"
            value={p.sni}
            onChange={(e) => change(p.dest, e.target.value)}
            placeholder="example.com"
            aria-invalid={!!p.errors.server_name}
            spellCheck={false}
            autoComplete="off"
            disabled={!!p.locked}
          />
        </Field>
      ) : null}
      {p.locked ? null : <TargetPicker dest={p.dest} sni={p.sni} nodeId={p.nodeId} onPick={change} />}
    </>
  );
}

/**
 * «Общий порт 443»: the protocol shares the node's 443 by its TLS name. On while the node's SNI
 * router is off, it says the router is needed. A change drops the refusals of the port (inner
 * behind the router, the clients' own without it) and of the share itself.
 */
export function Sni443Switch(p: { on: boolean; router: boolean; disabled?: boolean; className?: string; setErrors: Dispatch<SetStateAction<Errors>>; onChange: (on: boolean) => void }) {
  return (
    <SwitchRow
      className={p.className}
      label={t("inbounds.sni443.title")}
      sub={p.on && !p.router ? t("inbounds.sni443.routerOff") : t("inbounds.sni443.sub")}
      warn={p.on && !p.router}
      checked={p.on}
      disabled={p.disabled}
      onChange={(on) => {
        p.onChange(on);
        p.setErrors(withoutErrors("port", "sni443"));
      }}
    />
  );
}
