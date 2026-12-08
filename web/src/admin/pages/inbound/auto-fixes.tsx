// The automatic fixes of a protocol: its port, and for REALITY its site, each with a switch of its
// own under the panel's global one. Behind a proxy both stay off: the proxy forwards to them.
import type { Inbound } from "../../../api/client";
import { Disclosure } from "../../../components/layout";
import { SwitchRow } from "../../../components/switch";
import { t } from "../../../i18n";
import type { InboundEditor } from "./edit-state";

/** globalOff: the panel's own switch of a fix is off. */
export function AutoSection({ inbound, ed, globalOff }: { inbound: Inbound; ed: InboundEditor; globalOff: { port: boolean; sni: boolean } }) {
  const { form, set } = ed;
  const behindProxy = form.listenMode !== "all";
  return (
    <Disclosure title={t("inbounds.auto")} sub={t("settings.autoSub")}>
      <AutoSwitch
        title={t("inbounds.autoPort")}
        sub={t("inbounds.autoPortSub")}
        on={form.autoPort}
        globalOff={globalOff.port}
        locked={behindProxy ? t("inbounds.autoPortProxy") : undefined}
        onChange={set.autoPort}
      />
      {inbound.dest !== undefined ? (
        <AutoSwitch
          title={t("inbounds.autoSni")}
          sub={t("inbounds.autoSniSub")}
          on={form.autoSni}
          globalOff={globalOff.sni}
          locked={behindProxy ? t("inbounds.autoSniProxy") : undefined}
          onChange={set.autoSni}
        />
      ) : null}
    </Disclosure>
  );
}

/** One switch of the automatic fixes; says so when the global switch is off or why it is
 * locked (shown off). */
function AutoSwitch({
  title,
  sub,
  on,
  globalOff,
  locked,
  onChange,
}: {
  title: string;
  sub: string;
  on: boolean;
  globalOff: boolean;
  locked?: string;
  onChange: (v: boolean) => void;
}) {
  const note = locked ?? (globalOff ? t("inbounds.autoOffGlobal") : sub);
  return <SwitchRow label={title} sub={note} warn={!!locked || globalOff} checked={locked ? false : on} onChange={onChange} disabled={!!locked} />;
}
