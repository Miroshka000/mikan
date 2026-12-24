import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ChevronLeft, Copy, KeyRound, Network, Plus, Trash2 } from "lucide-react";
import { lazy, Suspense, useState, type FormEvent } from "react";
import { api, errorText, unwrap, type Schemas } from "../../api/client";
import { meQuery, qk } from "../../api/hooks";
import { useSupportMode } from "../../api/support";
import { ClosedForSupport } from "../support-closed";
import { Drawer, DrawerFooter, useConfirmAction } from "../../components/overlay";
import { QueryBoundary } from "../../components/query";
import { Button, EmptyState, Field, PageHeader, Segmented, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { useCopy } from "../../lib/copy";
import { useRecordDrawer } from "../../lib/opening";
import { fieldErrors } from "../../lib/fields";
import { ago, dateShort } from "../../lib/format";
import { CardHead } from "../../components/layout";
import { Select } from "../../components/select";
import { serverNow } from "../../lib/now";
import { KeyNetworksDrawer, NetworksField, networksOf } from "./api-key-network";

// The reference parses the whole OpenAPI spec: loaded only when the page opens.
const ApiReference = lazy(() => import("./api-reference"));

type APIKey = Schemas["APIKeyView"];
type Scope = APIKey["scope"];

export function ApiPage() {
  // The keys are the admin's own: closed to a support operator, the reference stays open.
  const operator = !!useSupportMode();
  return (
    <>
      <Link to="/settings" search={{ tab: "security" }} className="mb-2 inline-flex items-center gap-1 rounded-lg text-[13px] font-medium text-[var(--ink-500)] hover:text-[var(--ink-900)]">
        <ChevronLeft size={16} aria-hidden /> {t("apiPage.back")}
      </Link>
      <PageHeader title={t("apiPage.title")} sub={t("apiPage.subtitle")} />
      <div className="flex flex-col gap-4">
        {operator ? <ClosedForSupport /> : <KeysCard />}
        <Suspense fallback={<Skeleton style={{ height: 480, borderRadius: 20 }} />}>
          <ApiReference />
        </Suspense>
      </div>
    </>
  );
}

const expiries = [0, 30, 90, 365] as const;

function KeysCard() {
  const keys = useQuery({ queryKey: qk.apiKeys, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/api-keys", { signal })) });
  const [adding, setAdding] = useState(false);
  const adder = useRecordDrawer(adding || null);
  const [made, setMade] = useState<string | null>(null);
  const [bound, setBound] = useState<APIKey | null>(null);
  const binder = useRecordDrawer(bound);
  const revoking = useConfirmAction({
    mutationFn: (k: APIKey) => unwrap(api.DELETE("/api/v1/api-keys/{id}", { params: { path: { id: k.id } } })),
    invalidate: [qk.apiKeys],
    okText: () => t("apiPage.revoked"),
    title: (k) => t("apiPage.revokeTitle", { name: k.name }),
    text: () => t("apiPage.revokeText"),
    confirm: t("apiPage.revoke"),
    danger: true,
  });
  return (
    <section className="card glass reveal">
      <CardHead
        title={t("apiPage.keys")}
        sub={t("apiPage.keysSub")}
        aside={<Button size="sm" variant="primary" onClick={() => setAdding(true)}>
          <Plus size={16} aria-hidden /> {t("apiPage.newKey")}
        </Button>}
      />
      <QueryBoundary query={keys} pending={<Skeleton style={{ height: 96 }} />}>
        {(list) =>
          list.length === 0 ? (
            <EmptyState title={t("apiPage.noKeys")} text={t("apiPage.noKeysText")} />
          ) : (
            <ul className="row-list">
              {list.map((k) => (
                <KeyRow key={k.id} k={k} onNetworks={() => setBound(k)} onRevoke={() => revoking.ask(k)} />
              ))}
            </ul>
          )
        }
      </QueryBoundary>
      {adder.record ? <NewKeyDrawer key={adder.key} open={adder.open} onClose={() => setAdding(false)} onClosed={adder.onClosed} onMade={setMade} /> : null}
      {binder.record ? <KeyNetworksDrawer key={binder.key} apiKey={binder.record} open={binder.open} onClose={() => setBound(null)} onClosed={binder.onClosed} /> : null}
      <MadeKeyDrawer apiKey={made} onClose={() => setMade(null)} />
      {revoking.dialog}
    </section>
  );
}

function KeyRow({ k, onNetworks, onRevoke }: { k: APIKey; onNetworks: () => void; onRevoke: () => void }) {
  const expired = !!k.expires_at && new Date(k.expires_at).getTime() <= serverNow();
  return (
    <li className="flex flex-wrap items-center justify-between gap-3 py-3">
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-2">
          <span className="truncate text-[13px] font-medium">{k.name}</span>
          <span className="tag">{k.scope === "subscription" ? t("apiPage.scopeSubscription") : k.scope === "full" ? t("apiPage.scopeFull") : t("apiPage.scopeRead")}</span>
          {expired ? <span className="pill bad">{t("apiPage.expired")}</span> : null}
        </div>
        <div className="mt-1 text-xs text-[var(--ink-500)]">
          <span className="mono">{k.prefix}…</span> · {t("apiPage.created", { date: dateShort(k.created_at) })}
          {k.expires_at && !expired ? <> · {t("apiPage.expires", { date: dateShort(k.expires_at) })}</> : null}
          {" · "}
          {k.last_used_at ? (
            <>
              {t("apiPage.used", { ago: ago(k.last_used_at) })}
              {k.last_ip ? <span className="mono"> {k.last_ip}</span> : null}
            </>
          ) : (
            t("apiPage.neverUsed")
          )}
        </div>
        {k.allowed_cidrs.length > 0 ? <div className="mt-1 break-words text-xs text-[var(--ink-500)]">{t("apiPage.networksOnly", { list: k.allowed_cidrs.join(", ") })}</div> : null}
      </div>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" variant="ghost" onClick={onNetworks}>
          <Network size={16} aria-hidden /> {t("apiPage.networksEdit")}
        </Button>
        <Button size="sm" variant="danger" onClick={onRevoke}>
          <Trash2 size={16} aria-hidden /> {t("apiPage.revoke")}
        </Button>
      </div>
    </li>
  );
}

/**
 * A new key: mounted anew at each opening (useRecordDrawer) and let go once shut, so the admin's
 * password and code stay no longer than the drawer, and a wider scope or a refusal from before
 * is not carried over.
 */
function NewKeyDrawer({ open, onClose, onClosed, onMade }: { open: boolean; onClose: () => void; onClosed: () => void; onMade: (key: string) => void }) {
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [scope, setScope] = useState<Scope>("read");
  const [days, setDays] = useState<number>(0);
  const [networks, setNetworks] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const me = useQuery(meQuery);
  const totp = !!me.data?.admin.totp_enabled;
  const create = useMutation({
    mutationFn: () => unwrap(api.POST("/api/v1/api-keys", { body: { name: name.trim(), scope, expire_days: days, allowed_cidrs: networksOf(networks), password, totp: code || undefined } })),
    // The key is shown once: it is shown even when the answer comes after the drawer shut.
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: qk.apiKeys });
      onMade(r.key);
    },
  });
  const errors = fieldErrors(create.error);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    // The drawer shuts by the mutate's own callback: a late answer of an opening gone shuts nothing.
    create.mutate(undefined, { onSuccess: onClose });
  };
  return (
    <Drawer
      open={open}
      onOpenChange={(v) => !v && onClose()}
      onClosed={onClosed}
      title={t("apiPage.newKey")}
      footer={
        <DrawerFooter form="new-key" onCancel={onClose} loading={create.isPending} disabled={!name.trim() || !password || (totp && code.length !== 6)}>
          {t("apiPage.create")}
        </DrawerFooter>
      }
    >
      <form id="new-key" onSubmit={submit} className="pt-5" noValidate>
        {create.error && !Object.keys(errors).length ? <div className="banner err mb-4" role="alert">{errorText(create.error)}</div> : null}
        <Field label={t("apiPage.name")} htmlFor="k-name" hint={t("apiPage.nameHint")} error={errors.name}>
          <input id="k-name" className="input" value={name} onChange={(e) => setName(e.target.value)} maxLength={60} placeholder="billing-bot" autoComplete="off" aria-invalid={!!errors.name} />
        </Field>
        <Field label={t("apiPage.scope")} hint={scope === "subscription" ? t("apiPage.scopeSubscriptionHint") : scope === "full" ? t("apiPage.scopeFullHint") : t("apiPage.scopeReadHint")}>
          <Segmented
            label={t("apiPage.scope")}
            value={scope}
            onChange={setScope}
            options={[
              { value: "subscription", label: t("apiPage.scopeSubscription") },
              { value: "read", label: t("apiPage.scopeRead") },
              { value: "full", label: t("apiPage.scopeFull") },
            ]}
          />
        </Field>
        <Field label={t("apiPage.expiry")} htmlFor="k-exp">
          <Select id="k-exp" className="input max-w-[240px]" value={days} onChange={(e) => setDays(Number(e.target.value))}>
            {expiries.map((d) => (
              <option key={d} value={d}>
                {d === 0 ? t("apiPage.expiryNever") : t("apiPage.expiryDays", { d })}
              </option>
            ))}
          </Select>
        </Field>
        <NetworksField id="k-networks" value={networks} error={errors.allowed_cidrs} onChange={setNetworks} />
        <Field label={t("apiPage.password")} htmlFor="k-pw" hint={t("apiPage.passwordHint")} error={errors.password}>
          <input id="k-pw" type="password" className="input" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" aria-invalid={!!errors.password} />
        </Field>
        {totp ? (
          <Field label={t("settings.totpCode")} htmlFor="k-totp" error={errors.totp}>
            <input id="k-totp" className="input mono max-w-[160px] tracking-[0.2em]" inputMode="numeric" maxLength={6} value={code} onChange={(e) => setCode(e.target.value.trim())} autoComplete="one-time-code" aria-invalid={!!errors.totp} />
          </Field>
        ) : null}
      </form>
    </Drawer>
  );
}

/** The key is shown once: the panel keeps only its hash. */
function MadeKeyDrawer({ apiKey, onClose }: { apiKey: string | null; onClose: () => void }) {
  const copyText = useCopy();
  const copy = () => apiKey && copyText(apiKey, t("apiPage.keyCopied"));
  return (
    <Drawer
      open={!!apiKey}
      onOpenChange={(v) => !v && onClose()}
      title={t("apiPage.madeTitle")}
      footer={
        <Button variant="primary" onClick={onClose}>
          {t("apiPage.madeDone")}
        </Button>
      }
    >
      <div className="pt-5">
        <div className="banner warn mb-4">
          <KeyRound size={18} className="shrink-0" aria-hidden />
          <span>{t("apiPage.madeOnce")}</span>
        </div>
        <div className="link-field">
          <span className="mono break-all">{apiKey}</span>
          <button type="button" className="icon-btn" onClick={() => void copy()} aria-label={t("apiPage.copyKey")}>
            <Copy size={18} />
          </button>
        </div>
      </div>
    </Drawer>
  );
}
