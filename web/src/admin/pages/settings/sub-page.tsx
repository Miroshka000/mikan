// Settings → Subscription page: how the page and the Mini App look, what they show and in
// what order, with the page itself next to the form. One draft for the page's settings,
// saved together; images, instructions and the apps' downloads are saved as they are made
// (the apps' are every page's, #278). With a group (#290) the editor edits the group's own
// page: its clients see it in place of the panel's, with a brand name, colour, logo and
// background of the group's own where it has them (#278); the instructions and the apps stay
// the panel's. The admin's texts have translations into the page's languages: one language is
// picked for the whole editor, and the preview shows the page in it.
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useBlocker } from "@tanstack/react-router";
import { RotateCcw } from "lucide-react";
import { useState, type Dispatch, type SetStateAction } from "react";
import { api, ApiError, errorText, unwrap, type Schemas } from "../../../api/client";
import { groupActions, qk, useGroupPage, useGroups } from "../../../api/hooks";
import { SaveBar, WithPreview } from "../../../components/layout";
import { Confirm } from "../../../components/overlay";
import { QueryBoundary } from "../../../components/query";
import { useToast } from "../../../components/toast";
import { Button, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import { commit, useDraft } from "../../../lib/draft";
import { fieldErrors } from "../../../lib/fields";
import type { Platform } from "../../../sub/apps";
import { PLATFORMS } from "../../../sub/page";
import type { TextLang } from "../../../sub/texts";
import type { SETTINGS_PARTS } from "../../search";
import { GroupBadge } from "../groups/badge";
import { DocsSection } from "./sub-docs";
import { shownPage } from "./sub-page-model";
import { AppsSection } from "./sub-page/apps";
import { BlocksSection } from "./sub-page/blocks";
import { BrandSection } from "./sub-page/brand";
import { CSSSection, LookSection } from "./sub-page/look";
import type { Asset, Form, Set, View } from "./sub-page/parts";
import { Preview } from "./sub-page/preview";
import { langOfField } from "./sub-page/text-edits";

/** The editor's parts, listed under "Subscription page" in the settings' section list. */
export type SubPagePart = (typeof SETTINGS_PARTS.page)[number];

type Section = SubPagePart;

/** The group whose own page the editor edits, as the editor tells it, with its own brand ("": the panel's) and images. */
type PageGroup = { id: number; name: string; own: boolean; brand: string; accent: string; logo?: Asset; background?: Asset };

function useSubPage() {
  return useQuery({ queryKey: qk.subPage, queryFn: ({ signal }) => unwrap(api.GET("/api/v1/sub-page", { signal })) });
}

/** The editor of the subscription page; the open part is kept by the settings page (in the URL), and so is the group whose page it is. */
export function SubPageSettings({ section, onSection, group }: { section: SubPagePart; onSection: (s: SubPagePart) => void; group?: number }) {
  if (group) return <GroupPageSettings group={group} section={section} onSection={onSection} />;
  return <PanelPageSettings section={section} onSection={onSection} />;
}

function PanelPageSettings({ section, onSection }: { section: SubPagePart; onSection: (s: SubPagePart) => void }) {
  const page = useSubPage();
  return (
    <QueryBoundary query={page} pending={<Skeleton style={{ height: 520, borderRadius: 20 }} />} wrap={(state) => <section className="card glass">{state}</section>}>
      {(v) => <Editor v={v} section={section} setSection={onSection} />}
    </QueryBoundary>
  );
}

function GroupPageSettings({ group, section, onSection }: { group: number; section: SubPagePart; onSection: (s: SubPagePart) => void }) {
  const page = useGroupPage(group);
  const groups = useGroups();
  const g = groups.data?.find((x) => x.id === group);
  if (groups.data && !g) {
    // A group deleted meanwhile, or a link to one there never was.
    return (
      <section className="card glass">
        <p className="text-[13px] text-[var(--ink-600)]">{t("settings.page.groupGone")}</p>
        <Link to="/settings" search={{ tab: "page", part: section }} className="btn btn-glass btn-sm mt-3">
          {t("settings.page.groupBack")}
        </Link>
      </section>
    );
  }
  return (
    <QueryBoundary query={page} pending={<Skeleton style={{ height: 520, borderRadius: 20 }} />} wrap={(state) => <section className="card glass">{state}</section>}>
      {(v) => (
        <>
          <div className="banner info mb-3 flex flex-wrap items-center justify-between gap-3" role="status">
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-2">
                {g ? <GroupBadge group={g} /> : null}
                <span className="text-[13px] font-medium">{v.own ? t("settings.page.groupOwn") : t("settings.page.groupNotOwn")}</span>
              </div>
              <p className="mt-1 text-xs">{t("settings.page.groupShared")}</p>
            </div>
            <Link to="/settings" search={{ tab: "page", part: section }} className="btn btn-glass btn-sm">
              {t("settings.page.groupBack")}
            </Link>
          </div>
          <Editor
            key={group}
            v={v}
            section={section}
            setSection={onSection}
            group={{ id: group, name: g?.name ?? "", own: v.own, brand: v.own_brand, accent: v.own_brand_accent, logo: v.own_logo, background: v.own_background }}
          />
        </>
      )}
    </QueryBoundary>
  );
}

function Editor({ v, section, setSection, group }: { v: View; section: Section; setSection: (s: Section) => void; group?: PageGroup }) {
  const ed = useSubPageEditor(v, group, setSection);
  return (
    <>
      <WithPreview title={t("settings.page.preview")} preview={(bare) => <Preview v={ed.shown} draft={ed.shownDraft} platform={section === "apps" ? ed.appsTab : undefined} bare={bare} lang={ed.lang} setLang={ed.setLang} />}>
        <SectionForm section={section} v={v} group={group} ed={ed} />
        <div className="flex flex-wrap items-center gap-2 px-1">
          <Button variant="ghost" size="sm" onClick={() => ed.setResetting(true)}>
            <RotateCcw size={16} aria-hidden /> {t("settings.page.reset")}
          </Button>
          <span className="text-xs text-[var(--ink-500)]">{t("settings.page.resetHint")}</span>
        </div>
      </WithPreview>
      <p className="sr-only" role="status" aria-live="polite">
        {ed.live}
      </p>
      {/* A group that shows the panel's page gets its own with the first save, dirty or not. */}
      <SaveBar dirty={ed.dirty || (!!group && !group.own)} saving={ed.save.isPending} onSave={ed.submit} onReset={ed.reset} label={group && !group.own ? t("settings.page.groupCreate") : undefined} />
      <EditorQuestions v={v} ed={ed} />
    </>
  );
}

/**
 * The editor's state: the draft and its save, the language and the apps' platform the form and
 * the preview share, what the page reads out, the question on resetting and the one on leaving.
 */
function useSubPageEditor(v: View, group: PageGroup | undefined, setSection: (s: Section) => void) {
  const toast = useToast();
  const { draft, setDraft, dirty, reset } = useDraft<Form>({ config: v.config, brand_accent: group ? group.accent : v.brand_accent, brand: group ? group.brand : v.brand });
  // The platform the apps section edits: the preview opens the same tab.
  const [appsTab, setAppsTab] = useState<Platform>("ios");
  // The language the admin's texts are edited in: the preview shows the page in it too.
  const [lang, setLang] = useState<TextLang>("");
  const [live, setLive] = useState("");
  const [resetting, setResetting] = useState(false);
  const save = usePageSave(v, group, setDraft, (field) => {
    // The first field the server refused: its section opens, in the field's language, on the
    // platform of an apps' list.
    setSection(sectionOf(field));
    setLang(langOfField(field));
    const platform = platformOf(field);
    if (platform) setAppsTab(platform);
  });
  const { view: shown, draft: shownDraft, accentMissing } = shownPage(v, draft, group);
  const submit = () => {
    if (accentMissing) {
      setSection("look");
      toast.error(t("errors.api.color_required"));
      return;
    }
    save.mutate(draft);
  };
  // Leaving the page, this section or this page's group drops the draft: ask first.
  const leave = useBlocker({
    shouldBlockFn: ({ current, next }) => {
      const to = next.search as { tab?: string; group?: number };
      return dirty && (current.pathname !== next.pathname || to.tab !== "page" || to.group !== group?.id);
    },
    enableBeforeUnload: () => dirty,
    withResolver: true,
  });
  return { draft, setDraft, dirty, reset, appsTab, setAppsTab, lang, setLang, live, announce: setLive, resetting, setResetting, save, errors: fieldErrors(save.error), shown, shownDraft, accentMissing, submit, leave };
}

type SubPageEditor = ReturnType<typeof useSubPageEditor>;

/** The editor's questions: whether to put the page's settings back to the defaults, and whether to leave with the draft unsaved. */
function EditorQuestions({ v, ed }: { v: View; ed: SubPageEditor }) {
  return (
    <>
      <Confirm
        open={ed.resetting}
        onOpenChange={ed.setResetting}
        title={t("settings.page.resetTitle")}
        text={t("settings.page.resetText")}
        confirm={t("settings.page.resetConfirm")}
        danger
        onConfirm={() => {
          ed.setDraft((d) => ({ ...d, config: structuredClone(v.defaults) }));
          ed.setResetting(false);
        }}
      />
      <Confirm
        open={ed.leave.status === "blocked"}
        onOpenChange={(open) => !open && ed.leave.reset?.()}
        title={t("settings.page.leaveTitle")}
        text={t("settings.page.leaveText")}
        confirm={t("settings.page.leaveConfirm")}
        danger
        onConfirm={() => ed.leave.proceed?.()}
      />
    </>
  );
}

/**
 * The save of the editor's draft: the page, and on a group's own page the group's brand. The
 * draft becomes the page as the server keeps it; onRefused hears of the first field it refused.
 */
function usePageSave(v: View, group: PageGroup | undefined, setDraft: Dispatch<SetStateAction<Form>>, onRefused: (field: string) => void) {
  const qc = useQueryClient();
  const toast = useToast();
  return useMutation({
    mutationFn: async (f: Form): Promise<{ saved: View; next: Form }> => {
      // A group's page goes with the group's own brand; the panel's name is the general settings'.
      if (group) {
        const saved = await groupActions.putPage({ id: group.id, config: f.config, brand: f.brand.trim(), brand_accent: f.brand_accent.trim().toUpperCase() });
        return { saved, next: { config: saved.config, brand_accent: saved.own_brand_accent, brand: saved.own_brand } };
      }
      const body: Schemas["PutSubPageInputBody"] = { config: f.config };
      if (f.brand_accent !== v.brand_accent) body.brand_accent = f.brand_accent.trim().toUpperCase();
      const saved = await unwrap(api.PUT("/api/v1/sub-page", { body }));
      return { saved, next: { config: saved.config, brand_accent: saved.brand_accent, brand: saved.brand } };
    },
    onSuccess: ({ saved, next }, sent) => {
      if (group) {
        qc.setQueryData(qk.groupPage(group.id), saved);
        void qc.invalidateQueries({ queryKey: qk.groups });
      } else {
        qc.setQueryData(qk.subPage, saved);
        void qc.invalidateQueries({ queryKey: qk.settings });
      }
      // The draft as the server keeps it (the colour in capitals, the name trimmed): else the
      // bar and the question on leaving stayed after the save.
      setDraft(commit(next, sent));
      toast.ok(group ? t("settings.page.groupSaved", { name: group.name }) : t("settings.page.saved"));
    },
    onError: (e) => {
      toast.error(errorText(e));
      const field = e instanceof ApiError ? Object.keys(e.fields)[0] : undefined;
      if (!field) return;
      onRefused(field);
    },
  });
}

/** The form of the editor's open section. */
function SectionForm({ section, v, group, ed }: { section: Section; v: View; group?: PageGroup; ed: SubPageEditor }) {
  const { draft, setDraft, errors, lang, setLang, announce } = ed;
  const set: Set = (f) => setDraft((d) => ({ ...d, config: f(d.config) }));
  switch (section) {
    case "look":
      return (
        <LookSection
          draft={draft}
          setDraft={setDraft}
          set={set}
          errors={errors}
          accentMissing={ed.accentMissing}
          background={group ? group.background : v.background}
          group={group ? { id: group.id, accent: v.brand_accent } : undefined}
        />
      );
    case "brand":
      return (
        <BrandSection
          draft={draft}
          setDraft={setDraft}
          set={set}
          errors={errors}
          logo={group ? group.logo : v.logo}
          shownLogo={ed.shown.logo}
          brandName={v.brand}
          group={group?.id}
          lang={lang}
          setLang={setLang}
        />
      );
    case "blocks":
      return <BlocksSection config={draft.config} set={set} errors={errors} announce={announce} lang={lang} setLang={setLang} />;
    case "apps":
      return <AppsSection config={draft.config} set={set} errors={errors} announce={announce} platform={ed.appsTab} setPlatform={ed.setAppsTab} brand={v.brand} lang={lang} setLang={setLang} />;
    case "docs":
      return <DocsSection announce={announce} lang={lang} setLang={setLang} />;
    default:
      return <CSSSection config={draft.config} set={set} error={errors["config.css"]} />;
  }
}

/** The platform of an apps' list a field the API refused is in ("config.apps.android.order"); none for any other field. */
function platformOf(field: string): Platform | undefined {
  const name = /^config\.apps\.([a-z]+)\./.exec(field)?.[1];
  return PLATFORMS.find((p) => p === name);
}

/** The section of the editor a field the API refused is in. */
function sectionOf(field: string): Section {
  if (field.startsWith("config.blocks")) return "blocks";
  if (field.startsWith("config.apps")) return "apps";
  if (field.startsWith("config.css")) return "css";
  if (field.startsWith("config.look") || field === "brand_accent") return "look";
  return "brand";
}
