import { FileUp, Upload } from "lucide-react";
import { useId, useRef, useState, type FormEvent } from "react";
import { useAddonsV3, type ConsentTarget } from "../../api/hooks";
import { useSupportMode } from "../../api/support";
import { Drawer, DrawerFooter } from "../../components/overlay";
import { Button, Field } from "../../components/ui";
import { t } from "../../i18n";
import { useRecordDrawer } from "../../lib/opening";
import { AddonConsentDrawer } from "./addon-consent";
import { MANIFEST_MAX, readAddonFile, SIGNATURE_MAX } from "./addon-local-model";
import { ShieldBanner } from "./market-parts";

/** The button that installs an addon of the admin's own, on a panel with the addons v3: it is not for a support operator. */
export function AddonLocalInstall() {
  const hasV3 = useAddonsV3();
  const isOperator = useSupportMode() !== undefined;
  return hasV3 && !isOperator ? <LocalInstall /> : null;
}

/**
 * Installs or updates an addon of the admin's own: the files of its manifest and signature, then the
 * window of consent of what they ask. The panel finds by the manifest whether it is installed already.
 */
function LocalInstall() {
  const [open, setOpen] = useState(false);
  const [target, setTarget] = useState<ConsentTarget | null>(null);
  const files = useRecordDrawer(open || null);
  const close = () => setOpen(false);
  return (
    <>
      <Button onClick={() => setOpen(true)}>
        <FileUp size={16} aria-hidden /> {t("addonLocal.open")}
      </Button>
      {files.record ? (
        <FilesDrawer
          key={files.key}
          open={files.open}
          onClose={close}
          onClosed={files.onClosed}
          onPicked={(manifest, sig) => {
            setTarget({ kind: "local", manifest, sig });
            close();
          }}
        />
      ) : null}
      <AddonConsentDrawer target={target} onClose={() => setTarget(null)} />
    </>
  );
}

type Picked = { name: string; text?: string; error?: string };

function FilesDrawer({ open, onClose, onClosed, onPicked }: { open: boolean; onClose: () => void; onClosed: () => void; onPicked: (manifest: string, sig?: string) => void }) {
  const id = useId();
  const [manifest, setManifest] = useState<Picked>();
  const [sig, setSig] = useState<Picked>();
  const ready = manifest?.text !== undefined && !sig?.error;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (manifest?.text !== undefined && ready) onPicked(manifest.text, sig?.text);
  };
  return (
    <Drawer
      open={open}
      onOpenChange={(v) => !v && onClose()}
      onClosed={onClosed}
      title={t("addonLocal.title")}
      footer={
        <DrawerFooter form={id} onCancel={onClose} disabled={!ready}>
          {t("addonLocal.next")}
        </DrawerFooter>
      }
    >
      <form id={id} onSubmit={submit} noValidate>
        <ShieldBanner className="mb-4">{t("addonLocal.warn")}</ShieldBanner>
        <FileField label={t("addonLocal.manifest")} hint={t("addonLocal.manifestHint")} accept=".json,application/json" max={MANIFEST_MAX} picked={manifest} onPick={setManifest} />
        <FileField label={t("addonLocal.sig")} hint={t("addonLocal.sigHint")} accept=".sig" max={SIGNATURE_MAX} picked={sig} onPick={setSig} />
      </form>
    </Drawer>
  );
}

function FileField({ label, hint, accept, max, picked, onPick }: { label: string; hint: string; accept: string; max: number; picked: Picked | undefined; onPick: (picked: Picked | undefined) => void }) {
  const input = useRef<HTMLInputElement>(null);
  /** The last file picked: a slower read of the one before does not take its place. */
  const last = useRef<File>(undefined);
  const pick = async (file: File | undefined) => {
    if (!file) return;
    last.current = file;
    const read = await readAddonFile(file, max).catch(() => ({ wrong: "notText" }) as const);
    if (last.current !== file) return;
    onPick("text" in read ? { name: file.name, text: read.text } : { name: file.name, error: t(`addonLocal.wrong.${read.wrong}`) });
  };
  const clear = () => {
    last.current = undefined;
    onPick(undefined);
  };
  return (
    <Field label={label} hint={hint} error={picked?.error}>
      <div className="flex flex-wrap items-center gap-2">
        <input
          ref={input}
          type="file"
          accept={accept}
          className="hidden"
          onChange={(e) => {
            void pick(e.target.files?.[0]);
            // Emptied, so that the same file picked again once it is corrected is read again.
            e.target.value = "";
          }}
          aria-hidden
          tabIndex={-1}
        />
        <Button size="sm" aria-label={`${t("addonLocal.pick")}: ${label}`} onClick={() => input.current?.click()}>
          <Upload size={16} aria-hidden /> {t("addonLocal.pick")}
        </Button>
        {picked ? (
          <>
            <bdi className="mono min-w-0 text-xs break-all">{picked.name}</bdi>
            <Button size="sm" variant="ghost" aria-label={`${t("addonLocal.clear")}: ${label}`} onClick={clear}>
              {t("addonLocal.clear")}
            </Button>
          </>
        ) : null}
      </div>
    </Field>
  );
}
