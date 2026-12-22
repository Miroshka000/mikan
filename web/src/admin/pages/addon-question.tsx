// The panel's own dialogs for what an addon's page asks (addon-bridge-model.ts): each says which
// addon asks and shows the very thing it is about, and what leaves the page is done here, by the
// admin's click in the dialog.
import { useEffect, useState, type ReactNode } from "react";
import { Confirm } from "../../components/overlay";
import { t } from "../../i18n";
import { useCopy } from "../../lib/copy";
import { saveBlob } from "../../lib/download";
import { bytes } from "../../lib/format";
import { shownText } from "../../lib/plain-text";
import type { PageFile, Question, Reply, Target } from "./addon-bridge-model";

/** What comes up under the pointer takes no click for so long: a page may ask for a double one, and have the second land where it likes. */
export const CLICK_MS = 500;

type Asked = { question: Question; again: boolean; reply: (r: Reply) => void };

/** Puts the questions of the pages of the addon called name, one at a time. placeOf names where a page asks to go; onLeave closes the page. dialog goes once into the screen. */
export function usePageQuestions({ name, placeOf, onLeave }: { name: string; placeOf: (target: Target) => string; onLeave: () => void }) {
  const [asked, setAsked] = useState<Asked | null>(null);
  const armed = useArmed(asked);
  const copy = useCopy();
  const end = (reply: Reply) => {
    asked?.reply(reply);
    setAsked(null);
  };
  const agree = async ({ question }: Asked) => {
    if (question.kind === "copy") {
      end((await copy(question.text, t("addonPage.copied"))) ? "accepted" : "failed");
      return;
    }
    if (question.kind === "download") saveBlob(question.file.name, blobOf(question.file));
    // A window opened without an opener is never handed back, so the browser's word of it is not known.
    if (question.kind === "open") window.open(question.url, "_blank", "noopener,noreferrer");
    end("accepted");
  };
  const words = asked && wordsOf(asked.question, name, placeOf);
  const dialog = (
    <Confirm
      open={asked !== null}
      onOpenChange={(open) => !open && end("declined")}
      title={words?.title ?? ""}
      text={words?.text ?? ""}
      confirm={words?.confirm ?? ""}
      danger={asked?.question.kind === "confirm" && asked.question.danger}
      confirmDisabled={!armed}
      onConfirm={() => asked && void agree(asked)}
    >
      {words?.about}
      {asked?.again ? (
        <p className="mt-4 text-xs text-[var(--ink-500)]">
          {t("addonPage.asksAgain")}{" "}
          <button type="button" className="link-btn" onClick={onLeave}>
            {t("addonPage.closePage")}
          </button>
        </p>
      ) : null}
    </Confirm>
  );
  return { ask: (question: Question, again: boolean) => new Promise<Reply>((reply) => setAsked({ question, again, reply })), dialog };
}

/** Whether the question has been on the screen long enough to be answered. */
function useArmed(asked: Asked | null): boolean {
  const [seen, setSeen] = useState<Asked | null>(null);
  useEffect(() => {
    if (!asked) return;
    const timer = window.setTimeout(() => setSeen(asked), CLICK_MS);
    return () => window.clearTimeout(timer);
  }, [asked]);
  return asked !== null && seen === asked;
}

function blobOf({ type, content }: PageFile): Blob {
  return new Blob([content], { type: typeof content === "string" ? `${type};charset=utf-8` : type });
}

type Words = { title: string; text: string; confirm: string; about?: ReactNode };

function wordsOf(question: Question, name: string, placeOf: (target: Target) => string): Words {
  switch (question.kind) {
    case "confirm":
      return {
        title: question.title || t("addonPage.confirmTitle"),
        text: t("addonPage.confirmText", { name }),
        confirm: question.action || t("addonPage.confirmDo"),
        about: <p className="mt-3 break-words whitespace-pre-line">{question.text}</p>,
      };
    case "copy":
      return { title: t("addonPage.copyTitle"), text: t("addonPage.copyText", { name }), confirm: t("addonPage.copyDo"), about: <Exactly label={t("addonPage.copyTitle")}>{shownText(question.text)}</Exactly> };
    case "download":
      return {
        title: t("addonPage.fileTitle"),
        text: t("addonPage.fileText", { name }),
        confirm: t("addonPage.fileDo"),
        about: (
          <p className="mt-3 break-all">
            <b className="font-medium">{question.file.name}</b> <span className="muted">{bytes(question.file.size)}</span>
          </p>
        ),
      };
    case "open":
      return { title: t("addonPage.linkTitle", { host: question.host }), text: t("addonPage.linkText", { name }), confirm: t("addonPage.linkDo"), about: <Exactly label={t("addonPage.linkText", { name })}>{question.url}</Exactly> };
    case "go":
      return { title: t("addonPage.goTitle"), text: t("addonPage.goText", { name, to: placeOf(question.target) }), confirm: t("addonPage.goDo") };
  }
}

/** A text as it is, to its last character, in its own scrolling box; left to right, as a command or an address is read. */
function Exactly({ label, children }: { label: string; children: string }) {
  return (
    <pre className="panel-soft mono mt-3 max-h-60 overflow-auto p-3 text-[12px] leading-[1.45] break-all whitespace-pre-wrap" dir="ltr" tabIndex={0} aria-label={label}>
      {children}
    </pre>
  );
}
