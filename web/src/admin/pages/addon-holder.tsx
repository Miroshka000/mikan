// The bot of the service on the card of an addon that asks to hold it: who answers there now, and the
// change of the holder. It gives the addon the chats of every subscriber, so it always takes the password.
import { useId, useState } from "react";
import { codeText } from "../../api/client";
import { useBotHolder, useTakeBotHolder } from "../../api/hooks";
import { Card } from "../../components/layout";
import { Confirm } from "../../components/overlay";
import { useToast } from "../../components/toast";
import { Button } from "../../components/ui";
import { t } from "../../i18n";
import { localized } from "../../lib/localized";
import { useRecordDrawer } from "../../lib/opening";
import { NO_REAUTH, ReauthFields } from "../reauth-fields";
import { holderName, offerRefusal, takeRefusalOf, takeText, type BotHolder, type HolderOffer, type TakeRefusal } from "./addon-holder-model";

/** Nothing for an addon the bot is not offered to: one that does not ask for it, or holds it. */
export function HolderCard({ iid, name, readOnly }: { iid: string; name: string; readOnly: boolean }) {
  const { holder, offers } = useBotHolder().data ?? {};
  const offer = offers?.find((o) => o.iid === iid);
  if (!offer) return null;
  return (
    <Card title={t("botHolder.title")}>
      <div className="flex flex-col gap-4 text-[13px]">
        <p>{holder ? t("botHolder.now", { holder: holderName(holder) }) : t("botHolder.nobody")}</p>
        {offer.refused ? <p className="muted">{offerRefusal(offer.refused)}</p> : null}
        {readOnly ? null : <TakeBot offer={offer} holder={holder} name={name} />}
      </div>
    </Card>
  );
}

/** What the admin was shown when he was asked. */
type Asked = { offer: HolderOffer; hash: string; holder: BotHolder | undefined };

function TakeBot({ offer, holder, name }: { offer: HolderOffer; holder: BotHolder | undefined; name: string }) {
  const id = useId();
  const toast = useToast();
  const take = useTakeBotHolder(offer.iid);
  // The question stays as it was asked: his word is of what he saw, whoever holds the bot by then.
  const [asked, setAsked] = useState<Asked | null>(null);
  const [reauth, setReauth] = useState(NO_REAUTH);
  const [refusal, setRefusal] = useState<TakeRefusal>();
  const { record } = useRecordDrawer(asked);
  const ask = (next: Asked | null) => {
    setReauth(NO_REAUTH);
    setRefusal(undefined);
    setAsked(next);
  };
  const send = ({ hash }: Asked) => {
    setRefusal(undefined);
    take.mutate(
      { consent_sha256: hash, password: reauth.password, totp: reauth.totp || undefined },
      {
        onSuccess: ({ warnings }) => {
          ask(null);
          toast.ok(t("botHolder.taken", { name }));
          if (warnings.includes("bot_face_kept")) toast.error(t("botHolder.faceKept"));
        },
        onError: (e) => {
          const why = takeRefusalOf(e);
          if (!why.changed) return setRefusal(why);
          ask(null); // the card has what is true now
          toast.error(why.text ?? codeText(e));
        },
        onSettled: take.reset, // forgets the password it sent
      },
    );
  };
  const hash = offer.consent_sha256;
  return (
    <>
      <div>
        <Button size="sm" variant="primary" disabled={!hash || take.isPending} onClick={() => hash && ask({ offer, hash, holder })}>
          {t("botHolder.take")}
        </Button>
      </div>
      {record ? (
        <Confirm
          open={asked !== null}
          onOpenChange={(v) => !v && !take.isPending && ask(null)}
          title={t("botHolder.takeTitle", { name })}
          text={takeText(name, record.holder)}
          confirm={t("botHolder.take")}
          loading={take.isPending}
          confirmDisabled={reauth.password === ""}
          onConfirm={() => send(record)}
        >
          <div className="mt-4 text-[13px]">
            <GivesList gives={record.offer.gives} />
            <p className="mb-3">{t("botHolder.reauth")}</p>
            <ReauthFields id={id} reauth={reauth} errors={refusal?.reauth ?? {}} disabled={take.isPending} set={setReauth} />
            {refusal?.text ? (
              <p role="alert" className="text-[var(--berry-600)]">
                {refusal.text}
              </p>
            ) : null}
          </div>
        </Confirm>
      ) : null}
    </>
  );
}

function GivesList({ gives }: { gives: HolderOffer["gives"] }) {
  if (gives.length === 0) return null;
  return (
    <div className="mb-4">
      <p className="mb-1 font-medium">{t("botHolder.gives")}</p>
      <ul className="list-disc space-y-1 pl-4">
        {gives.map((line, i) => (
          <li key={i} className="break-words">
            {localized(line, "")}
          </li>
        ))}
      </ul>
    </div>
  );
}
