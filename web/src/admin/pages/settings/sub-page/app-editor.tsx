// One built-in app of the subscription page: its icon, on every platform, and on one platform
// its download buttons, their texts in the page's languages, and its instruction. They are
// every page's, the groups' pages too, and are saved at once (PUT /api/v1/sub-page/apps), apart
// from the page's draft; a picture picked for the icon is uploaded after them.
import { RotateCcw } from "lucide-react";
import { useState, type FormEvent } from "react";
import { errorText, type Schemas } from "../../../../api/client";
import { useSubPageAppsMutation } from "../../../../api/hooks";
import { Confirm, Drawer } from "../../../../components/overlay";
import { useToast } from "../../../../components/toast";
import { Button } from "../../../../components/ui";
import { t } from "../../../../i18n";
import { fieldErrors } from "../../../../lib/fields";
import type { CatalogApp, Platform } from "../../../../sub/apps";
import type { TextLang } from "../../../../sub/texts";
import { PLATFORM_NAMES, useSubDocs } from "../sub-docs";
import { appChanged, downloadsUntranslated, iconError } from "./app-editor-model";
import { scopedErrors, withAppEdit, withPresetIcon } from "./app-edits";
import { DocField, Downloads, rowErrorOf, rowsOf, shownDoc, type Row } from "./app-fields";
import { IconPicker, iconReady, useIconFile, type IconFile } from "./app-icon";
import { useDiscardGuard } from "./parts";
import { NoTranslation, showRefusal, TextLangBar } from "./text-lang";

type View = Schemas["SubPageAppsView"];
type AppIcon = Schemas["AppIcon"];

const LETTER: AppIcon = { kind: "letter" };

type Props = {
  view: View;
  /** The app on platform as the server has it now: after a save, the catalogue it gave back. */
  app: CatalogApp;
  platform: Platform;
  /** The language of the texts the dialog opens in: the editor's. */
  lang: TextLang;
  onClose: () => void;
};

export function AppEditor(props: Props) {
  const { view, app, platform } = props;
  const ed = useAppEditor(props);
  return (
    <>
      <Drawer
        open
        onOpenChange={(open) => !open && ed.close()}
        title={app.name}
        meta={
          <>
            <span>{PLATFORM_NAMES[platform]}</span>
            {ed.edited ? <span className="tag">{t("settings.page.appEdited")}</span> : null}
          </>
        }
        footer={
          <>
            <Button variant="ghost" onClick={ed.close}>
              {t("common.cancel")}
            </Button>
            <Button variant="primary" type="submit" form="app-edit-form" loading={ed.busy} disabled={!ed.dirty}>
              {t("common.save")}
            </Button>
          </>
        }
      >
        <AppEditorForm view={view} app={app} platform={platform} ed={ed} />
      </Drawer>
      {ed.leaveDialog}
    </>
  );
}

/**
 * The dialog's fields as edited: the language of their texts, the icon and a picture picked for
 * it, the download buttons and the instruction, and what they come to against the app as saved.
 */
function useAppFields({ view, app, platform, lang: editorLang }: Props, docs: ReturnType<typeof useSubDocs>) {
  const [lang, setLang] = useState(editorLang);
  const savedIcon = view.apps.presets[app.id]?.icon ?? LETTER;
  const [icon, setIcon] = useState<AppIcon>(savedIcon);
  const [file, setFile] = useState<IconFile>(null);
  const picture = useIconFile(app.id);
  const [rows, setRows] = useState<Row[]>(() => rowsOf(app.downloads));
  const [doc, setDoc] = useState(app.doc);
  const preset = view.presets[platform].find((a) => a.id === app.id)?.downloads ?? [];
  const downloads = rows.map((r) => r.d);
  const docShown = shownDoc(docs, doc);
  const changed = appChanged(app, savedIcon, icon, { downloads, doc: docShown });
  return {
    docs,
    lang,
    setLang,
    icon,
    setIcon,
    file,
    setFile,
    picture,
    rows,
    setRows,
    setDoc,
    preset,
    downloads,
    docShown,
    changed,
    dirty: changed || file !== null,
    edited: !!view.apps.presets[app.id]?.platforms?.[platform],
    untranslated: downloadsUntranslated(downloads, preset, lang),
    ready: iconReady(icon, view.icons[app.id], file),
  };
}

/** The dialog's state: its fields, the save of the app on this platform with the picture after it, and the way back to the built-in app. */
function useAppEditor(props: Props) {
  const { app, platform, onClose } = props;
  const toast = useToast();
  const docs = useSubDocs();
  const save = useSubPageAppsMutation();
  const f = useAppFields(props, docs);
  // The rows in the order of the last save: the server names a refused one by its place then,
  // and its error stays with it when the rows move.
  const [sent, setSent] = useState<number[]>([]);
  // Once a save was tried, an image icon with no picture is said at the picker as it is put right.
  const [tried, setTried] = useState(false);
  const { close, dialog: leaveDialog } = useDiscardGuard(f.dirty, onClose, t("settings.page.appLeaveText"));
  const prefix = `presets.${app.id}.`;
  const errors = scopedErrors(fieldErrors(save.error), prefix);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setSent(f.rows.map((r) => r.key));
    setTried(true);
    f.picture.reset();
    if (!f.ready) return;
    if (f.changed) {
      try {
        await save.mutateAsync((apps) => withPresetIcon(withAppEdit(apps, app.id, platform, { downloads: f.downloads, doc: f.docShown }, f.preset), app.id, f.icon));
      } catch (err) {
        showRefusal(err, scopedErrors(fieldErrors(err), prefix), toast, f.setLang);
        return;
      }
    }
    if (!(await f.picture.send(f.file))) return;
    f.setFile(null);
    toast.ok(t("settings.page.appSaved", { name: app.name }));
    onClose();
  };
  const reset = () =>
    save.mutate((apps) => withAppEdit(apps, app.id, platform, null, f.preset), {
      onSuccess: () => {
        toast.ok(t("settings.page.appResetDone", { name: app.name }));
        onClose();
      },
      onError: (e) => toast.error(errorText(e)),
    });
  const busy = save.isPending || f.picture.pending;
  return { ...f, save, sent, tried, close, leaveDialog, errors, here: scopedErrors(errors, `platforms.${platform}.`), submit, reset, busy };
}

type AppEditorState = ReturnType<typeof useAppEditor>;

/** The dialog's form: the icon on every platform, and on this one the download buttons, the instruction and the way back to the built-in app. */
function AppEditorForm({ view, app, platform, ed }: { view: View; app: CatalogApp; platform: Platform; ed: AppEditorState }) {
  return (
    <form id="app-edit-form" onSubmit={(e) => void ed.submit(e)} noValidate className="pt-4">
      <p className="text-[13px] text-[var(--ink-600)]">{t("settings.page.appShared")}</p>
      <TextLangBar value={ed.lang} onChange={ed.setLang} className="mt-4" />
      <section className="dr-sec mt-4">
        <h3>{t("settings.page.appEveryPlatform")}</h3>
        <IconPicker
          id="app-icon"
          appId={app.id}
          name={app.name}
          icon={ed.icon}
          setIcon={ed.setIcon}
          uploaded={view.icons[app.id]}
          file={ed.file}
          setFile={ed.setFile}
          error={iconError(ed.tried, ed.ready, ed.picture.error, ed.errors)}
        />
      </section>
      <section className="dr-sec">
        <h3>
          {PLATFORM_NAMES[platform]}
          {ed.untranslated ? <NoTranslation /> : null}
        </h3>
        <Downloads idPrefix="dl" rows={ed.rows} setRows={ed.setRows} platform={platform} lang={ed.lang} rowError={rowErrorOf(ed.sent, ed.here)} listError={ed.here.downloads} />
        <DocField id="app-doc" docs={ed.docs} value={ed.docShown} onChange={ed.setDoc} error={ed.here.doc} />
      </section>
      {ed.edited ? <ResetApp app={app} platform={platform} pending={ed.save.isPending} onReset={ed.reset} /> : null}
    </form>
  );
}

/** "Back to built-in": the app on this platform as it comes, on every page, once asked. */
function ResetApp({ app, platform, pending, onReset }: { app: CatalogApp; platform: Platform; pending: boolean; onReset: () => void }) {
  const [asking, setAsking] = useState(false);
  return (
    <>
      <div className="flex flex-wrap items-center gap-2 border-t border-[var(--hairline)] pt-4">
        <Button variant="ghost" size="sm" disabled={pending} onClick={() => setAsking(true)}>
          <RotateCcw size={16} aria-hidden /> {t("settings.page.appReset")}
        </Button>
        <span className="text-xs text-[var(--ink-500)]">{t("settings.page.appResetHint")}</span>
      </div>
      <Confirm
        open={asking}
        onOpenChange={setAsking}
        title={t("settings.page.appResetTitle", { name: app.name, platform: PLATFORM_NAMES[platform] ?? platform })}
        text={t("settings.page.appResetText")}
        confirm={t("settings.page.resetConfirm")}
        danger
        loading={pending}
        onConfirm={onReset}
      />
    </>
  );
}
