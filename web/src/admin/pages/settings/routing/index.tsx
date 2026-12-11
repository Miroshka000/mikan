import { Link, useBlocker } from "@tanstack/react-router";
import { Eye } from "lucide-react";
import { useState } from "react";
import { ApiError, errorText, type Schemas } from "../../../../api/client";
import { useExitDns, useSubTemplates } from "../../../../api/hooks";
import { Card, SaveBar } from "../../../../components/layout";
import { Confirm, Drawer } from "../../../../components/overlay";
import { Button, ErrorState, Pill, Skeleton } from "../../../../components/ui";
import { t } from "../../../../i18n";
import { useDraft } from "../../../../lib/draft";
import { useSaveSettings } from "../shared";
import { AdvancedPart } from "./advanced";
import { DeviceDnsCard, useDeviceDns } from "./dns";
import { ExitDnsFields, exitDnsDraftOf, useSaveExitDns, type ExitDnsDraft } from "./exit-dns";
import { ListsPart } from "./lists";
import { ModePart } from "./mode";
import { partErrors, partOf, tidy, type Routes, type RoutingPart } from "./model";
import { PreviewCard } from "./preview";
import { RulesPart } from "./rules";

export { ROUTING_PARTS, type RoutingPart } from "./model";

/**
 * The routing of the subscriptions, a part at a time: the mode and the services, the own
 * lists and the apps past the tunnel, the own rules, DNS on the device and at the exit, the
 * server groups and fine tuning. One draft for all of it, saved from one bar; the profile a
 * client gets opens beside it on demand. A default Clash template takes its place for the
 * Clash apps, and the section says so.
 */
export function RoutingSection({ s, part, onPart }: { s: Schemas["SettingsView"]; part: RoutingPart; onPart: (p: RoutingPart) => void }) {
  const rs = useRoutingSection(s, part, onPart);
  const { draft, leave } = rs;
  return (
    <div className="flex flex-col gap-4">
      <RoutingHead live={rs.live} onPreview={() => rs.setPreview(true)} />

      <RoutingPartForm part={part} s={s} rs={rs} />
      <p className="px-1 text-xs text-[var(--ink-500)]">{t("settings.routesNote")}</p>

      <SaveBar dirty={rs.dirty} saving={rs.save.isPending || rs.saveExit.isPending} onSave={rs.submit} onReset={rs.discard} />

      <Drawer open={rs.preview} onOpenChange={rs.setPreview} title={t("settings.routesPreview")}>
        <div className="pt-4">{rs.preview ? <PreviewCard mode={draft.mode} routes={draft.routes} rules={draft.rules} /> : null}</div>
      </Drawer>
      <Confirm
        open={leave.status === "blocked"}
        onOpenChange={(open) => !open && leave.reset?.()}
        title={t("settings.page.leaveTitle")}
        text={t("settings.routesLeaveText")}
        confirm={t("settings.page.leaveConfirm")}
        danger
        onConfirm={() => leave.proceed?.()}
      />
    </div>
  );
}

/**
 * The routing's state: its drafts and their saves, where each part shows a refusal, whether a
 * default Clash template takes its place, the profile open beside it and the question on leaving.
 */
function useRoutingSection(s: Schemas["SettingsView"], part: RoutingPart, onPart: (p: RoutingPart) => void) {
  const save = useSaveSettings();
  const exitQ = useExitDns();
  const saveExit = useSaveExitDns();
  const r = useRoutingDraft(s, exitQ);
  const { draft, exit, dirty } = r;
  const [preview, setPreview] = useState(false);
  const submit = () => {
    if (r.routingDirty) {
      save.mutate(
        { sub_routing: draft.mode, sub_routes: draft.routes, sub_rules: draft.rules },
        {
          onError: (e) => {
            const p = e instanceof ApiError ? partOf(e) : null;
            if (p && p !== part) onPart(p);
          },
        },
      );
    }
    if (exit.dirty && exit.draft) {
      saveExit.mutate(exit.draft, { onError: () => part !== "dns" && onPart("dns") });
    }
  };
  const errors = partErrors(save.error instanceof ApiError ? save.error : null, save.variables?.sub_rules, draft.rules);
  const templates = useSubTemplates();
  const live = !!templates.data?.templates.some((x) => x.core === "mihomo" && x.default);
  // The settings show one tab at a time: leaving the routing (or the page) drops the draft,
  // so ask first. Its parts are one draft.
  const leave = useBlocker({
    shouldBlockFn: ({ current, next }) => dirty && (current.pathname !== next.pathname || (next.search as { tab?: string }).tab !== "routing"),
    enableBeforeUnload: () => dirty,
    withResolver: true,
  });
  return { ...r, save, exitQ, saveExit, preview, setPreview, submit, errors, live, leave };
}

type RoutingState = ReturnType<typeof useRoutingSection>;

/** The routing's drafts: the mode, the routes and the rules as one, the DNS at the exit apart, and the text of the device's DNS fields; and their put-back. */
function useRoutingDraft(s: Schemas["SettingsView"], exitQ: ReturnType<typeof useExitDns>) {
  const { draft, setDraft, dirty: routingDirty, reset } = useDraft({ mode: s.sub_routing, routes: s.sub_routes, rules: s.sub_rules });
  const exit = useDraft<ExitDnsDraft | null>(exitQ.data ? exitDnsDraftOf(exitQ.data) : null);
  const routes = draft.routes;
  const setRoutes = (f: (r: Routes) => Routes) => setDraft((d) => ({ ...d, routes: tidy(f(d.routes)) }));
  // The DNS fields keep their own text, so they are put back with the rest.
  const dns = useDeviceDns(routes.dns, setRoutes);
  const discard = () => {
    reset();
    exit.reset();
    dns.reset(s.sub_routes.dns);
  };
  return { draft, setDraft, routingDirty, exit, routes, setRoutes, dns, dirty: routingDirty || exit.dirty, discard };
}

/** The open part of the routing: the mode and the services, the own lists, the rules, DNS on the device and at the exit, or the server groups and fine tuning. */
function RoutingPartForm({ part, s, rs }: { part: RoutingPart; s: Schemas["SettingsView"]; rs: RoutingState }) {
  const { draft, setDraft, routes, setRoutes, errors } = rs;
  return (
    <>
      {part === "mode" ? <ModePart mode={draft.mode} setMode={(mode) => setDraft((d) => ({ ...d, mode }))} routes={routes} setRoutes={setRoutes} /> : null}
      {part === "lists" ? <ListsPart routes={routes} setRoutes={setRoutes} error={errors.lists} /> : null}
      {part === "rules" ? (
        <RulesPart
          value={draft.rules}
          onChange={(f) => setDraft((d) => ({ ...d, rules: f(d.rules) }))}
          error={errors.rules}
          badLine={errors.badLine}
          targets={s.rule_targets}
          sub={t("settings.routingPartsSub.rules")}
        />
      ) : null}
      {part === "dns" ? (
        <>
          <DeviceDnsCard dns={rs.dns} />
          <ExitDnsCard exitQ={rs.exitQ} exit={rs.exit} error={rs.saveExit.error} />
        </>
      ) : null}
      {part === "advanced" ? <AdvancedPart routes={routes} setRoutes={setRoutes} error={errors.servers} /> : null}
    </>
  );
}

/** The button to the profile a client gets, and the word that a default Clash template takes the routing's place. */
function RoutingHead({ live, onPreview }: { live: boolean; onPreview: () => void }) {
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">{live ? <Pill tone="warn">{t("settings.routesTemplateOn")}</Pill> : null}</div>
        <Button size="sm" onClick={onPreview} aria-haspopup="dialog">
          <Eye size={16} aria-hidden /> {t("settings.routesShowProfile")}
        </Button>
      </div>
      {live ? (
        <div className="banner info flex-wrap">
          <span className="min-w-0 flex-1">{t("settings.routesTemplateLive")}</span>
          <Link to="/settings" search={{ tab: "subscription", part: "templates" }} className="btn btn-glass btn-sm">
            {t("settings.routesToTemplates")}
          </Link>
        </div>
      ) : null}
    </>
  );
}

/** The DNS at the exit, saved with the rest of the routing: its fields once they load. error is the refusal of its save. */
function ExitDnsCard({ exitQ, exit, error }: { exitQ: ReturnType<typeof useExitDns>; exit: ReturnType<typeof useDraft<ExitDnsDraft | null>>; error: unknown }) {
  return (
    <Card title={t("settings.exitDns.title")} sub={t("settings.exitDns.lead")} i={2}>
      {exitQ.isError ? <ErrorState text={errorText(exitQ.error)} onRetry={() => void exitQ.refetch()} /> : null}
      {exitQ.data && exit.draft ? (
        <ExitDnsFields v={exitQ.data} draft={exit.draft} setDraft={(f) => exit.setDraft((d) => (d ? f(d) : d))} error={error} />
      ) : exitQ.isPending ? (
        <Skeleton className="h-32 w-full rounded-2xl" />
      ) : null}
    </Card>
  );
}
