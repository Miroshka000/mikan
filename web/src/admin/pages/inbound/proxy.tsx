// The proxy's block of a protocol's form: where the protocol listens, and the address, port and
// name its clients get when a proxy stands before the node.
import type { Inbound } from "../../../api/client";
import { Disclosure } from "../../../components/layout";
import { Field, Segmented } from "../../../components/ui";
import { t } from "../../../i18n";
import { listenOf } from "./edit-model";
import type { InboundEditor } from "./edit-state";
import { hostPort } from "./shared";

type Props = { inbound: Inbound; ed: InboundEditor };

/** Behind a proxy: the listen address, and where clients connect (the CDN's block says that while it is on). */
export function ProxySection({ inbound, ed }: Props) {
  const { errors } = ed;
  const cdnOn = !!ed.form.cdn?.on;
  const clientWrong = !cdnOn && !!(errors["client.server"] || errors["client.port"] || errors["client.sni"]);
  return (
    <Disclosure title={t("inbounds.proxy")} sub={t("inbounds.proxySub")} open={!!errors.listen || clientWrong || ed.form.listenMode !== "all"}>
      <ListenField inbound={inbound} ed={ed} />
      {cdnOn ? (
        <p className="text-xs text-[var(--ink-500)]" role="note">
          {t("inbounds.cdn.proxyNote")}
        </p>
      ) : (
        <ClientFields inbound={inbound} ed={ed} />
      )}
    </Disclosure>
  );
}

/** Where the protocol listens: on every address, on the node's own (Localhost), or on one typed. */
function ListenField({ inbound, ed }: Props) {
  const { form, set, errors, clearError } = ed;
  const { listenMode, listenIP, port } = form;
  const hint =
    listenMode === "all"
      ? t("inbounds.listenAllHint")
      : listenMode === "local"
        ? t("inbounds.listenLocalHint", { addr: hostPort(listenOf(form, inbound), port.trim() || inbound.port) })
        : t("inbounds.listenCustomHint");
  return (
    <Field label={t("inbounds.listen")} htmlFor={listenMode === "custom" ? "ed-listen" : undefined} error={errors.listen} hint={hint}>
      <Segmented
        label={t("inbounds.listen")}
        value={listenMode}
        onChange={(v) => {
          set.listenMode(v);
          clearError("listen");
        }}
        options={[
          { value: "all", label: t("inbounds.listenAll") },
          { value: "local", label: t("inbounds.listenLocal") },
          { value: "custom", label: t("inbounds.listenCustom") },
        ]}
      />
      {listenMode === "custom" ? (
        <input
          id="ed-listen"
          className="input mono mt-2 max-w-[320px]"
          value={listenIP}
          onChange={(e) => {
            set.listenIP(e.target.value);
            clearError("listen");
          }}
          placeholder="10.0.0.5"
          aria-invalid={!!errors.listen}
          spellCheck={false}
          autoComplete="off"
        />
      ) : null}
    </Field>
  );
}

/** The address, port and TLS name clients get; empty, the node's own. The config tab rewriting the template locks them. */
function ClientFields({ inbound, ed }: Props) {
  const { form, set, errors, clearError, configChanged } = ed;
  const { clientServer, clientPort, clientSni, port } = form;
  // Behind a proxy the port is what the proxy forwards to: clients need the proxy's own.
  const portMissing = form.listenMode !== "all" && !clientPort.trim();
  return (
    <>
      <div className="grid gap-x-4 sm:grid-cols-[1fr_160px]">
        <Field label={t("inbounds.clientServer")} htmlFor="ed-client-server" error={errors["client.server"]}>
          <input
            id="ed-client-server"
            className="input mono"
            value={clientServer}
            onChange={(e) => {
              set.clientServer(e.target.value);
              clearError("client.server");
            }}
            placeholder={t("inbounds.clientServerDefault")}
            aria-invalid={!!errors["client.server"]}
            spellCheck={false}
            autoComplete="off"
            disabled={configChanged}
          />
        </Field>
        <Field label={t("inbounds.clientPort")} htmlFor="ed-client-port" error={errors["client.port"]}>
          <input
            id="ed-client-port"
            className="input"
            inputMode="numeric"
            value={clientPort}
            onChange={(e) => {
              set.clientPort(e.target.value);
              clearError("client.port");
            }}
            placeholder={inbound.port}
            aria-invalid={!!errors["client.port"]}
            disabled={configChanged}
          />
        </Field>
      </div>
      {inbound.client_sni ? (
        <Field label={t("inbounds.clientSni")} htmlFor="ed-client-sni" error={errors["client.sni"]}>
          <input
            id="ed-client-sni"
            className="input mono"
            value={clientSni}
            onChange={(e) => {
              set.clientSni(e.target.value);
              clearError("client.sni");
            }}
            placeholder={t("inbounds.clientSniDefault")}
            aria-invalid={!!errors["client.sni"]}
            spellCheck={false}
            autoComplete="off"
            disabled={configChanged}
          />
        </Field>
      ) : null}
      <p className={portMissing && !configChanged ? "text-xs text-[var(--honey-600)]" : "text-xs text-[var(--ink-500)]"} role="note">
        {configChanged
          ? t("inbounds.clientLocked")
          : portMissing
            ? t("inbounds.clientPortWarn", { port: port.trim() || inbound.port })
            : inbound.dest !== undefined
              ? t("inbounds.clientHintReality")
              : t("inbounds.clientHint")}
      </p>
    </>
  );
}
