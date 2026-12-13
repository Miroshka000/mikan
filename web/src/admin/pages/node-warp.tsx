// WARP on a node (GitHub issue #4): a Cloudflare WARP account the node runs as a
// WireGuard outbound. Inbounds pick it in their own settings; the lists here send
// domains and networks through it for every inbound of the node.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { RefreshCw, Trash2 } from "lucide-react";
import { useState } from "react";
import { api, errorText, unwrap, type Schemas } from "../../api/client";
import { qk } from "../../api/hooks";
import { Confirm, Drawer } from "../../components/overlay";
import { useToast } from "../../components/toast";
import { QueryBoundary } from "../../components/query";
import { Button, Field, Pill, Segmented, Skeleton } from "../../components/ui";
import { SwitchRow } from "../../components/switch";
import { t } from "../../i18n";
import { commit, useDraft } from "../../lib/draft";
import { fieldErrors } from "../../lib/fields";
import { ago } from "../../lib/format";
import { warpQuery } from "./node-queries";
import { exitText, failedCheck, nodeDown, noReservedHint, setupRefusal, statusPill, whyDown } from "./node-warp-model";

type Warp = Schemas["WarpView"];

export function useWarp(nodeId: number | null, enabled = true) {
  return useQuery({ ...warpQuery(nodeId ?? 0), enabled: enabled && nodeId != null });
}

export function WarpDrawer({ node, onClose }: { node: { id: number; name: string } | null; onClose: () => void }) {
  return (
    <Drawer open={!!node} onOpenChange={(v) => !v && onClose()} title={t("warp.title")} meta={node?.name}>
      {/* A node of its own: a check or a save of another node, still under way, is none of this one's. */}
      {node ? <WarpBody key={node.id} nodeId={node.id} onClose={onClose} /> : null}
    </Drawer>
  );
}

function WarpBody({ nodeId, onClose }: { nodeId: number; onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const warp = useWarp(nodeId);
  // The button asks the node for a new look: a plain refetch would get its minute-old answer.
  // The node's id travels with it: the answer goes to that node's WARP, whatever is open then.
  const check = useMutation({
    mutationFn: (id: number) => unwrap(api.GET("/api/v1/nodes/{id}/warp", { params: { path: { id }, query: { force: true } } })),
    onSuccess: (w, id) => qc.setQueryData(qk.warp(id), w),
    onError: (e) => toast.error(errorText(e)),
  });
  return (
    <div className="pt-5">
      <QueryBoundary query={warp} pending={<Skeleton style={{ height: 240, borderRadius: 16 }} />}>
        {(w) =>
          w.configured ? (
            <Configured nodeId={nodeId} w={w} onCheck={() => check.mutate(nodeId)} checking={warp.isFetching || check.isPending} onClose={onClose} />
          ) : (
            <Setup nodeId={nodeId} />
          )
        }
      </QueryBoundary>
    </div>
  );
}

function Setup({ nodeId }: { nodeId: number }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [how, setHow] = useState<"register" | "import">("register");
  const [license, setLicense] = useState("");
  const [conf, setConf] = useState("");
  const done = (w: Warp) => {
    qc.setQueryData(qk.warp(nodeId), w);
    toast.ok(t("warp.ready"));
  };
  const register = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/nodes/{id}/warp/register", { params: { path: { id: nodeId } }, body: license.trim() ? { license: license.trim() } : {} })),
    onSuccess: done,
  });
  const load = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/nodes/{id}/warp/import", { params: { path: { id: nodeId } }, body: { config: conf } })),
    onSuccess: done,
  });
  const err = (how === "register" ? register.error : load.error) as unknown;
  const fields = fieldErrors(err);
  const refusal = setupRefusal(err);
  return (
    <>
      <p className="mb-4 text-[13px] text-[var(--ink-600)]">{t("warp.intro")}</p>
      <Segmented
        label={t("warp.how")}
        value={how}
        onChange={setHow}
        options={[
          { value: "register", label: t("warp.register") },
          { value: "import", label: t("warp.import") },
        ]}
      />
      <div className="mt-4">
        {refusal ? <div className="banner err mb-4" role="alert">{refusal}</div> : null}
        {how === "register" ? (
          <>
            <p className="mb-3 text-xs text-[var(--ink-500)]">{t("warp.registerHint")}</p>
            <Field label={t("warp.license")} htmlFor="w-lic" hint={t("warp.licenseHint")} error={fields.license}>
              <input id="w-lic" className="input mono" value={license} onChange={(e) => setLicense(e.target.value)} placeholder="xxxxxxxx-xxxxxxxx-xxxxxxxx" autoComplete="off" spellCheck={false} />
            </Field>
            <Button variant="primary" loading={register.isPending} onClick={() => register.mutate()}>
              {t("warp.registerDo")}
            </Button>
          </>
        ) : (
          <>
            <Field label={t("warp.conf")} htmlFor="w-conf" hint={t("warp.confHint")} error={fields.config}>
              <textarea
                id="w-conf"
                className="input mono min-h-[180px] py-2 text-xs"
                value={conf}
                onChange={(e) => setConf(e.target.value)}
                placeholder={"[Interface]\nPrivateKey = …\nAddress = 172.16.0.2/32\n[Peer]\nPublicKey = …\nEndpoint = 162.159.192.1:2408"}
                spellCheck={false}
                aria-invalid={!!fields.config}
              />
            </Field>
            <Button variant="primary" loading={load.isPending} disabled={!conf.trim()} onClick={() => load.mutate()}>
              {t("warp.importDo")}
            </Button>
          </>
        )}
      </div>
    </>
  );
}

/** WARP's state as its last check saw it, and the hint of a config without Reserved. */
function WarpStatus({ w, checking, onCheck }: { w: Warp; checking: boolean; onCheck: () => void }) {
  const s = w.status;
  const pill = statusPill(w);
  const bad = failedCheck(w);
  return (
    <>
      <div className="panel-soft mb-4 p-3" role="status">
        <div className="flex items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2 text-[13px] font-semibold">
            {t("warp.statusTitle")}
            <Pill tone={pill.tone}>{pill.text}</Pill>
          </div>
          <Button size="sm" variant="ghost" loading={checking} onClick={onCheck} aria-label={t("warp.check")}>
            <RefreshCw size={14} aria-hidden /> {t("warp.check")}
          </Button>
        </div>
        {s && w.enabled && !nodeDown(s) ? (
          <div className="mt-2 text-xs text-[var(--ink-500)]">
            {exitText(s)} · {ago(s.checked_at)}
          </div>
        ) : w.enabled && !nodeDown(s) ? (
          <div className="mt-2 text-xs text-[var(--ink-500)]">{t("warp.nodeUnreachable")}</div>
        ) : null}
        {bad ? (
          <div className="mt-2">
            <p className="text-[13px] text-[var(--ink-700)]">{whyDown(bad.error, w.endpoint)}</p>
            {bad.detail ? <p className="mono mt-1 break-words text-xs text-[var(--ink-500)]">{bad.detail}</p> : null}
          </div>
        ) : null}
      </div>
      {noReservedHint(w) ? (
        <div className="banner warn mb-4" role="status">
          {t("warp.noReserved")}
        </div>
      ) : null}
    </>
  );
}

/** A save of WARP's form: the draft and the license sent, which the answer replaces only while they are still in the form. */
type WarpSave = { sent: { enabled: boolean; routes: string }; key: string };

function Configured({ nodeId, w, onCheck, checking, onClose }: { nodeId: number; w: Warp; onCheck: () => void; checking: boolean; onClose: () => void }) {
  const form = useWarpForm(nodeId, w, onClose);
  const { save, fields } = form;
  return (
    <>
      <WarpStatus w={w} checking={checking} onCheck={onCheck} />

      {save.error && !Object.keys(fields).length ? <div className="banner err mb-4" role="alert">{errorText(save.error)}</div> : null}
      <SwitchRow className="mb-4" label={t("warp.enabled")} sub={t("warp.enabledSub")} checked={form.enabled} onChange={form.setEnabled} />

      <WarpFacts w={w} />

      <Field label={t("warp.routes")} htmlFor="w-routes" hint={t("warp.routesHint")} error={fields.routes}>
        <textarea
          id="w-routes"
          className="input mono min-h-[120px] py-2 text-xs"
          value={form.routes}
          onChange={(e) => form.setRoutes(e.target.value)}
          placeholder={"openai.com\nnetflix.com\n104.16.0.0/13"}
          spellCheck={false}
          aria-invalid={!!fields.routes}
        />
      </Field>

      {w.source === "register" && !w.plus ? (
        <Field label={t("warp.license")} htmlFor="w-lic2" hint={t("warp.licenseHint")} error={fields.license}>
          <input id="w-lic2" className="input mono" value={form.license} onChange={(e) => form.setLicense(e.target.value)} placeholder="xxxxxxxx-xxxxxxxx-xxxxxxxx" autoComplete="off" spellCheck={false} />
        </Field>
      ) : null}

      <div className="form-actions">
        <Button variant="danger" className="mr-auto" onClick={() => form.setRemove(true)}>
          <Trash2 size={16} aria-hidden /> {t("warp.delete")}
        </Button>
        <Button variant="primary" loading={save.isPending} onClick={() => save.mutate({ sent: { enabled: form.enabled, routes: form.routes }, key: form.license })}>
          {t("common.save")}
        </Button>
      </div>
      <Confirm open={form.remove} onOpenChange={form.setRemove} title={t("warp.deleteTitle")} text={t("warp.deleteText")} confirm={t("warp.delete")} danger loading={form.del.isPending} onConfirm={form.removeWarp} />
    </>
  );
}

/** WARP's form: on or off and the routes as a draft, a license typed, their save, and the removal of WARP once asked. */
function useWarpForm(nodeId: number, w: Warp, onClose: () => void) {
  const qc = useQueryClient();
  const toast = useToast();
  // The status check refetches `w`: the typed routes survive it.
  const {
    draft: { enabled, routes },
    setDraft,
  } = useDraft({ enabled: w.enabled, routes: w.routes.join("\n") });
  const setEnabled = (v: boolean) => setDraft((d) => ({ ...d, enabled: v }));
  const setRoutes = (v: string) => setDraft((d) => ({ ...d, routes: v }));
  const [license, setLicense] = useState("");
  const [remove, setRemove] = useState(false);
  const save = useMutation({
    mutationFn: ({ sent, key }: WarpSave) =>
      unwrap(
        api.PATCH("/api/v1/nodes/{id}/warp", {
          params: { path: { id: nodeId } },
          body: { enabled: sent.enabled, routes: sent.routes.split(/\n/).map((s) => s.trim()).filter(Boolean), ...(key.trim() ? { license: key.trim() } : {}) },
        }),
      ),
    onSuccess: (v, { sent, key }) => {
      qc.setQueryData(qk.warp(nodeId), v);
      // The routes as the node keeps them (blank lines out): else the form stayed unsaved.
      setDraft(commit({ enabled: v.enabled, routes: v.routes.join("\n") }, sent));
      setLicense(commit("", key));
      toast.ok(t("warp.saved"));
    },
  });
  const del = useWarpDelete(nodeId);
  // The drawer closes only while it is still this node's: the callbacks of mutate() die with the
  // body, which another node's opening replaces.
  const removeWarp = () =>
    del.mutate(undefined, {
      onSuccess: () => {
        setRemove(false);
        onClose();
      },
    });
  return { enabled, setEnabled, routes, setRoutes, license, setLicense, remove, setRemove, save, fields: fieldErrors(save.error), del, removeWarp };
}

/** The removal of the node's WARP. */
function useWarpDelete(nodeId: number) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: () => unwrap(api.DELETE("/api/v1/nodes/{id}/warp", { params: { path: { id: nodeId } } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.warp(nodeId) });
      toast.ok(t("warp.deleted"));
    },
    onError: (e) => toast.error(errorText(e)),
  });
}

/** The account WARP has and its endpoint, and the node's inbounds that pick it. */
function WarpFacts({ w }: { w: Warp }) {
  return (
    <>
      <dl className="mb-4 grid grid-cols-2 gap-3 text-xs">
        <div>
          <dt className="text-[var(--ink-500)]">{t("warp.account")}</dt>
          <dd className="text-[13px]">{w.source === "import" ? t("warp.imported") : w.plus ? "WARP+" : "WARP"}</dd>
        </div>
        <div>
          <dt className="text-[var(--ink-500)]">{t("warp.endpoint")}</dt>
          <dd className="mono">{w.endpoint}</dd>
        </div>
      </dl>

      <div className="mb-4">
        <div className="mb-1 text-[13px] font-semibold">{t("warp.inbounds")}</div>
        <p className="text-xs text-[var(--ink-500)]">{w.inbounds.length ? w.inbounds.join(", ") : t("warp.inboundsNone")}</p>
        <p className="mt-1 text-xs text-[var(--ink-500)]">{t("warp.inboundsHint")}</p>
      </div>
    </>
  );
}
