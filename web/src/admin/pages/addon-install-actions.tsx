// What the admin does with an installed addon of v3 as a whole: stops it in one of its ways, brings it
// back, removes it. Each but a plain start is asked about first, with what goes with it.
import { useNavigate } from "@tanstack/react-router";
import { useId, useState } from "react";
import { ApiError, codeText } from "../../api/client";
import { useAddonAction, useBotHolder, type AddonAction, type AddonInstall } from "../../api/hooks";
import { Confirm } from "../../components/overlay";
import { useToast } from "../../components/toast";
import { Button } from "../../components/ui";
import { t } from "../../i18n";
import { useRecordDrawer } from "../../lib/opening";
import { NO_REAUTH, ReauthFields, type Reauth } from "../reauth-fields";
import { haltText } from "./addon-holder-model";
import { actionsOf, asksPassword, isFormer } from "./addon-install-model";

/** The actions that ask first: all but a start, which only lets the addon do what it may already. */
type Asked = Exclude<AddonAction, "start">;

/** What ends the work of the addon, and what it did for the panel with it. */
const HALTS: readonly AddonAction[] = ["stop", "suspend", "emergency_stop", "remove"];
const VARIANTS = { resume: "primary", start: "primary", stop: "glass", suspend: "glass", emergency_stop: "danger", remove: "danger" } as const;

export function InstallActions({ view, name }: { view: AddonInstall; name: string }) {
  const toast = useToast();
  const navigate = useNavigate();
  const run = useAddonAction(view.iid);
  const [asked, setAsked] = useState<Asked | null>(null);
  const [reauth, setReauth] = useState<Reauth>(NO_REAUTH);
  const [errors, setErrors] = useState<Partial<Reauth>>({});
  // The words of the question stay while its dialog fades away.
  const { record } = useRecordDrawer(asked);

  const ask = (next: Asked | null) => {
    setReauth(NO_REAUTH);
    setErrors({});
    setAsked(next);
  };
  const send = (action: AddonAction) =>
    run.mutate(
      { action, password: reauth.password || undefined, totp: reauth.totp || undefined },
      {
        onSuccess: ({ warnings }) => {
          ask(null);
          // What the addon did for the bot and the payments the question said beforehand.
          if (warnings.includes("host_not_stopped")) toast.error(t(action === "stop" ? "addonInstall.stopNotConfirmed" : "addonInstall.notStopped", { name }));
          else toast.ok(t(`addonInstall.done.${action}`, { name }));
          if (action === "remove") void navigate({ to: "/addons" });
        },
        onError: (e) => {
          const { password, totp } = e instanceof ApiError ? e.fields : {};
          if (password || totp) setErrors({ password, totp });
          else toast.error(codeText(e));
        },
        onSettled: run.reset, // forgets the password it sent
      },
    );

  return (
    <>
      <div className="flex flex-wrap gap-2">
        {actionsOf(view).map((action) => (
          <Button key={action} size="sm" variant={VARIANTS[action]} disabled={run.isPending} loading={run.isPending && run.variables.action === action} onClick={() => (action === "start" ? send(action) : ask(action))}>
            {t(`addonInstall.actions.${action}`)}
          </Button>
        ))}
      </div>
      {record ? (
        <Question
          action={record}
          view={view}
          name={name}
          open={asked !== null}
          sending={run.isPending}
          reauth={reauth}
          errors={errors}
          setReauth={setReauth}
          onClose={() => ask(null)}
          onConfirm={() => send(record)}
        />
      ) : null}
    </>
  );
}

type QuestionProps = {
  action: Asked;
  view: AddonInstall;
  name: string;
  open: boolean;
  sending: boolean;
  reauth: Reauth;
  errors: Partial<Reauth>;
  setReauth: (next: Reauth) => void;
  onClose: () => void;
  onConfirm: () => void;
};

/** A stop and a removal pass the bot on, which is said before either; `ends` is one of them. The other halts leave it where it is. */
function useBotAfter(action: Asked, view: AddonInstall) {
  const ends = action === "stop" || action === "remove" ? action : undefined;
  const bot = useBotHolder(ends !== undefined);
  const holds = ends && bot.data ? bot.data.holder?.iid === view.iid : view.holder;
  return { ends, holds, bot };
}

function askText(action: Asked, view: AddonInstall, holds: boolean | undefined): string {
  if (action === "stop" && holds) return t("addonInstall.ask.stop.holderText");
  return t(action === "remove" && isFormer(view) ? "addonInstall.ask.remove.formerText" : `addonInstall.ask.${action}.text`);
}

function Question({ action, view, name, open, sending, reauth, errors, setReauth, onClose, onConfirm }: QuestionProps) {
  const id = useId();
  const { ends, holds, bot } = useBotAfter(action, view);
  const withPassword = action === "resume" && (asksPassword(view) || !!errors.password || !!errors.totp);
  return (
    <Confirm
      open={open}
      // An order on its way is not taken back by shutting the question: its answer has to be seen.
      onOpenChange={(v) => !v && !sending && onClose()}
      title={t(`addonInstall.ask.${action}.title`, { name })}
      text={askText(action, view, holds)}
      confirm={t(`addonInstall.actions.${action}`)}
      danger={action === "emergency_stop" || action === "remove"}
      loading={sending}
      confirmDisabled={(withPassword && reauth.password === "") || (!!ends && bot.isPending)}
      onConfirm={onConfirm}
    >
      {HALTS.includes(action) ? (
        <>
          {holds ? <p className="banner warn mt-4">{ends ? haltText(ends, bot.data?.official_returns) : t("addonInstall.warn.holder")}</p> : null}
          {view.payment ? <p className="banner warn mt-4">{t(action === "remove" ? "addonInstall.warn.paymentRemoved" : "addonInstall.warn.payment")}</p> : null}
        </>
      ) : null}
      {withPassword ? (
        <div className="mt-4 text-[13px]">
          <p className="mb-3">{t("addonInstall.warn.reauth")}</p>
          <ReauthFields id={id} reauth={reauth} errors={errors} disabled={sending} set={setReauth} />
        </div>
      ) : null}
    </Confirm>
  );
}
