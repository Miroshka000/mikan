// Connecting the bot: its token, and how the panel reaches Telegram (directly, through a node or a proxy).
import { Link } from "@tanstack/react-router";
import { ExternalLink, Globe, Link2, Network, Shield, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import { errorText, type Schemas } from "../../../api/client";
import { useAddonsV3, useNodes } from "../../../api/hooks";
import { useSupportMode } from "../../../api/support";
import { CardHead } from "../../../components/layout";
import { Confirm } from "../../../components/overlay";
import { useToast } from "../../../components/toast";
import { Button, Field, Segmented, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { commit, useDraft } from "../../../lib/draft";
import { ownBotDocs } from "../market-common";
import { fieldOrErrorText, pickedNode, routeBody, routeChanged, routeHow, routeNowText, routeReady, tunnels, type RouteEdit, type RouteMode } from "./connect-model";
import { rise, usePatchTelegram, type View } from "./shared";
import { Select } from "../../../components/select";

export function ConnectCard({ v }: { v: View }) {
  const c = useConnectForm();
  const showForm = !v.token_set || c.editing;
  return (
    <section {...rise(0)}>
      <CardHead title={t("telegram.connect")} sub={v.token_set && v.bot ? v.bot.name : t("telegram.connectSub")} />
      {showForm ? (
        <TokenForm first={!v.token_set} c={c} />
      ) : (
        <div className="mt-4 flex flex-wrap gap-2">
          <Button size="sm" onClick={() => c.setEditing(true)}>
            {t("telegram.changeToken")}
          </Button>
          <Button size="sm" variant="danger" onClick={() => c.setRemoving(true)}>
            <Trash2 size={16} aria-hidden /> {t("telegram.removeToken")}
          </Button>
        </div>
      )}
      <OwnBotNote />
      <Confirm
        open={c.removing}
        onOpenChange={c.setRemoving}
        title={t("telegram.removeTitle")}
        text={t("telegram.removeText")}
        confirm={t("telegram.removeToken")}
        danger
        loading={c.patch.isPending}
        onConfirm={c.remove}
      />
    </section>
  );
}

/** The way to a bot of the admin's own code: the form where the addons v3 are, the guide of v2 elsewhere. */
function OwnBotNote() {
  const hasV3 = useAddonsV3();
  const isOperator = useSupportMode() !== undefined;
  if (hasV3 && isOperator) return null; // the form is the admin's own
  return (
    <p className="mt-4 text-xs text-[var(--ink-500)]">
      {hasV3 ? (
        <>
          {t("ownBot.hint")}{" "}
          <Link to="/addons/own-bot" className="link-btn">
            {t("ownBot.open")}
          </Link>
        </>
      ) : (
        <>
          {t("telegram.ownBot")}{" "}
          <a className="link-btn inline-flex items-center gap-1" href={ownBotDocs()} target="_blank" rel="noopener noreferrer">
            {t("telegram.ownBotDocs")} <ExternalLink size={12} aria-hidden />
          </a>
        </>
      )}
    </p>
  );
}

/** The bot's token as typed, the form opened over the token saved, the question before the token goes, a refusal of the save; the save and the removal. */
function useConnectForm() {
  const patch = usePatchTelegram();
  const toast = useToast();
  const [token, setToken] = useState("");
  const [editing, setEditing] = useState(false);
  const [removing, setRemoving] = useState(false);
  const [error, setError] = useState("");
  const submit = (e: FormEvent) => {
    e.preventDefault();
    setError("");
    patch.mutate(
      { token: token.trim(), enabled: true },
      {
        onSuccess: (r) => {
          setToken("");
          setEditing(false);
          toast.ok(t("telegram.connected", { name: r.bot?.username ?? "" }));
        },
        onError: (err) => setError(fieldOrErrorText(err)),
      },
    );
  };
  const remove = () => patch.mutate({ token: "" }, { onSuccess: () => setRemoving(false), onError: (e) => toast.error(errorText(e)) });
  return { patch, token, setToken, editing, setEditing, removing, setRemoving, error, submit, remove };
}

/** The token's form; before the first token, with the steps to get one. */
function TokenForm({ first, c }: { first: boolean; c: ReturnType<typeof useConnectForm> }) {
  const { token, error, editing } = c;
  return (
    <form onSubmit={c.submit} noValidate>
      {first ? (
        <ol className="mb-4 flex list-decimal flex-col gap-1 pl-5 text-[13px] text-[var(--ink-600)]">
          <li>{t("telegram.step1")}</li>
          <li>{t("telegram.step2")}</li>
        </ol>
      ) : null}
      <Field label={t("telegram.token")} htmlFor="tg-token" hint={t("telegram.tokenHint")} error={error}>
        <input id="tg-token" className="input mono" type="password" autoComplete="off" spellCheck={false} value={token} onChange={(e) => c.setToken(e.target.value)} placeholder="123456789:AAH…" aria-invalid={!!error} />
      </Field>
      <div className="flex flex-wrap gap-2">
        <Button variant="primary" type="submit" loading={c.patch.isPending} disabled={!token.trim()}>
          <Link2 size={16} aria-hidden /> {t("telegram.connectButton")}
        </Button>
        {editing ? (
          <Button variant="ghost" onClick={() => c.setEditing(false)}>
            {t("common.cancel")}
          </Button>
        ) : null}
      </div>
    </form>
  );
}

type Node = Schemas["NodeInfo"];

const ROUTE_ICON = { direct: Globe, node: Network, proxy: Shield } as const;

// How the bot reaches Telegram: straight, through a node of the panel or a proxy — for a
// server where Telegram is blocked.
export function RouteCard({ v }: { v: View }) {
  const form = useRouteForm(v.route);
  const { mode, picked, proxy } = form.edit;
  return (
    <section {...rise(1)}>
      <CardHead title={t("telegram.routeTitle")} sub={t("telegram.routeSub")} />
      <RouteNow saved={v.route} remote={form.remote} />
      <form onSubmit={form.submit} noValidate>
        <div className="mb-4">
          <Segmented
            value={mode}
            onChange={form.pickMode}
            label={t("telegram.routeTitle")}
            options={[
              { value: "direct", label: t("telegram.routeDirect") },
              { value: "node", label: t("telegram.routeNode") },
              { value: "proxy", label: t("telegram.routeProxy") },
            ]}
          />
        </div>
        {mode === "direct" ? <p className="mb-4 text-xs text-[var(--ink-500)]">{t("telegram.routeDirectHint")}</p> : null}
        {mode === "node" ? <RouteNodeField pending={form.nodes.isPending} remote={form.remote} picked={picked} onPick={form.setNodeId} error={form.error} /> : null}
        {mode === "proxy" ? <RouteProxyField proxy={proxy} onChange={form.setProxy} saved={v.route.proxy} error={form.error} /> : null}
        {form.error && mode === "direct" ? (
          <p className="mb-3 text-xs text-[var(--berry-600)]" role="alert">
            {form.error}
          </p>
        ) : null}
        {mode === "node" && !form.nodes.isPending && form.remote.length === 0 ? null : (
          <div className="form-actions">
            <Button variant="primary" type="submit" loading={form.saving} disabled={!form.savable}>
              {mode === "direct" ? t("common.save") : t("telegram.routeSave")}
            </Button>
          </div>
        )}
      </form>
    </section>
  );
}

/** The route card's form: the mode and the node as a draft of the saved route, a proxy typed, the refusal under its field, and the save. */
function useRouteForm(saved: View["route"]) {
  const patch = usePatchTelegram();
  const toast = useToast();
  const nodes = useNodes();
  const {
    draft: { mode, nodeId },
    setDraft: setRoute,
  } = useDraft<{ mode: RouteMode; nodeId: number }>({ mode: saved.mode, nodeId: saved.node_id ?? 0 });
  const [proxy, setProxy] = useState("");
  const [error, setError] = useState("");
  const remote = (nodes.data ?? []).filter((n) => !n.local);
  const edit: RouteEdit = { mode, picked: pickedNode(remote, nodeId), proxy };
  const pickMode = (m: RouteMode) => {
    setRoute((d) => ({ ...d, mode: m }));
    setError("");
  };
  const setNodeId = (n: number) => setRoute((d) => ({ ...d, nodeId: n }));
  const submit = (e: FormEvent) => {
    e.preventDefault();
    setError("");
    patch.mutate(
      { route: routeBody(edit) },
      {
        onSuccess: (r) => {
          setProxy(commit("", proxy));
          toast.ok(t("telegram.routeSaved", { how: routeHow(r.route, remote) }));
        },
        onError: (err) => setError(fieldOrErrorText(err)),
      },
    );
  };
  const savable = routeChanged(edit, saved) && routeReady(edit, saved);
  return { nodes, remote, edit, error, savable, saving: patch.isPending, pickMode, setNodeId, setProxy, submit };
}

/** The route the bot takes now, as saved. */
function RouteNow({ saved, remote }: { saved: View["route"]; remote: Node[] }) {
  const Icon = ROUTE_ICON[saved.mode];
  return (
    <div className="panel-soft mb-4 flex items-center gap-3 p-3">
      <span className="grid h-10 w-10 shrink-0 place-items-center rounded-xl bg-[var(--hover)] text-[var(--ink-700)]" aria-hidden>
        <Icon size={20} />
      </span>
      <div className="min-w-0">
        <div className="text-xs text-[var(--ink-500)]">{t("telegram.routeNow")}</div>
        <div className="truncate text-[13px] font-semibold">{routeNowText(saved, remote)}</div>
      </div>
    </div>
  );
}

/** The node to go through: the panel's other nodes, or the way to add one while there is none. */
function RouteNodeField({ pending, remote, picked, onPick, error }: { pending: boolean; remote: Node[]; picked: number; onPick: (id: number) => void; error: string }) {
  if (pending) return <Skeleton style={{ height: 40, borderRadius: 12, maxWidth: 320 }} />;
  if (remote.length === 0) {
    return (
      <div className="banner warn mb-4 flex-wrap" role="status">
        <span className="min-w-0 flex-1">{t("telegram.routeNoNodes")}</span>
        <Link to="/nodes" className="btn btn-glass btn-sm">
          {t("telegram.routeOpenNodes")}
        </Link>
      </div>
    );
  }
  return (
    <Field label={t("telegram.routeNodeLabel")} htmlFor="tg-route-node" hint={t("telegram.routeNodeHint")} error={error}>
      <Select id="tg-route-node" className="input max-w-[320px]" value={picked} onChange={(e) => onPick(Number(e.target.value))} aria-invalid={!!error}>
        <option value={0} disabled>
          {t("telegram.routeNodePick")}
        </option>
        {remote.map((n) => (
          <option key={n.id} value={n.id} disabled={!tunnels(n.version)}>
            {tunnels(n.version) ? n.name : t("telegram.routeNodeOld", { name: n.name })}
          </option>
        ))}
      </Select>
    </Field>
  );
}

/** The proxy to go through: a new address, or none typed to keep the saved one. */
function RouteProxyField({ proxy, onChange, saved, error }: { proxy: string; onChange: (proxy: string) => void; saved?: string; error: string }) {
  return (
    <Field label={t("telegram.routeProxyLabel")} htmlFor="tg-route-proxy" hint={saved ? t("telegram.routeProxyKeep", { proxy: saved }) : t("telegram.routeProxyHint")} error={error}>
      <input
        id="tg-route-proxy"
        className="input mono"
        type="text"
        autoComplete="off"
        spellCheck={false}
        value={proxy}
        onChange={(e) => onChange(e.target.value)}
        placeholder="socks5://user:pass@203.0.113.5:1080"
        maxLength={512}
        aria-invalid={!!error}
      />
    </Field>
  );
}
