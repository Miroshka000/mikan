// The groups and channels an addon that holds the bot publishes in. The panel asks Telegram of a chat
// first and shows what the addon could send there; the admin grants what he was shown.
import { useId, useState, type FormEvent } from "react";
import { codeText } from "../../api/client";
import { useAddonChats, useCheckAddonChat, useGrantAddonChat, useRevokeAddonChat, type AddonInstall, type ChatRef } from "../../api/hooks";
import { Card } from "../../components/layout";
import { Confirm, Drawer, DrawerFooter } from "../../components/overlay";
import { QueryBoundary } from "../../components/query";
import { useToast } from "../../components/toast";
import { Button, Field, Pill, Skeleton } from "../../components/ui";
import { t } from "../../i18n";
import { dateTime } from "../../lib/format";
import { useRecordDrawer } from "../../lib/opening";
import { NO_REAUTH, ReauthFields } from "../reauth-fields";
import { chatFacts, chatKey, chatRefusalOf, lostText, readRef, readsOf, type Chat, type ChatCheck, type ChatRefusal } from "./addon-chats-model";
import { DangerPill } from "./addon-consent-scopes";
import { ShieldBanner } from "./market-parts";

const SCOPE = "bot:chats";

export function ChatsTab({ view, readOnly }: { view: AddonInstall; readOnly: boolean }) {
  const { iid, grant } = view;
  const chats = useAddonChats(iid);
  const isGiven = !!grant?.scopes.some((s) => s.scope === SCOPE && s.given);
  return (
    <Card title={t("addonChats.title")} sub={t("addonChats.sub")}>
      <QueryBoundary query={chats} pending={<Skeleton style={{ height: 160 }} />}>
        {(list) => <ChatList iid={iid} chats={list} readOnly={readOnly} />}
      </QueryBoundary>
      {!isGiven ? <p className="muted mt-4 text-[13px]">{t("addonChats.notGiven")}</p> : readOnly ? <p className="muted mt-4 text-[13px]">{t("addonChats.readOnly")}</p> : <GrantForm iid={iid} />}
    </Card>
  );
}

function ChatList({ iid, chats, readOnly }: { iid: string; chats: readonly Chat[]; readOnly: boolean }) {
  const toast = useToast();
  const revoke = useRevokeAddonChat(iid);
  const [asked, setAsked] = useState<Chat | null>(null);
  // The words of the question stay while its dialog fades away.
  const { record } = useRecordDrawer(asked);
  const send = (chat: Chat) =>
    revoke.mutate(chat, {
      onSuccess: () => toast.ok(t("addonChats.revoked", { title: chat.title })),
      onError: (e) => toast.error(codeText(e)),
      onSettled: () => setAsked(null),
    });
  if (chats.length === 0) return <p className="muted text-[13px]">{t("addonChats.none")}</p>;
  return (
    <>
      <ul className="flex flex-col gap-3 text-[13px]">
        {chats.map((c) => (
          <ChatRow key={chatKey(c)} chat={c} busy={revoke.isPending} onRevoke={readOnly ? undefined : () => (lostText(c) ? send(c) : setAsked(c))} />
        ))}
      </ul>
      {record ? (
        <Confirm
          open={asked !== null}
          onOpenChange={(v) => !v && !revoke.isPending && setAsked(null)}
          title={t("addonChats.revokeTitle", { title: record.title })}
          text={t("addonChats.revokeText")}
          confirm={t("addonChats.revoke")}
          danger
          loading={revoke.isPending}
          onConfirm={() => send(record)}
        />
      ) : null}
    </>
  );
}

function ChatRow({ chat, busy, onRevoke }: { chat: Chat; busy: boolean; onRevoke?: () => void }) {
  const lost = lostText(chat);
  return (
    <li className="panel-soft flex flex-wrap items-start gap-3 p-4">
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-2">
          <bdi className="min-w-0 font-semibold break-words">{chat.title}</bdi>
          {lost ? <Pill tone="bad">{t("addonChats.lost")}</Pill> : null}
        </div>
        <p className="text-xs break-words text-[var(--ink-500)]">
          {chatFacts(chat)} · <span className="mono">{chat.id}</span>
        </p>
        <p className="text-xs text-[var(--ink-500)]">{chat.revoked_at ? t("addonChats.lostAt", { when: dateTime(chat.revoked_at) }) : t("addonChats.granted", { when: dateTime(chat.granted_at) })}</p>
        {lost ? <p className="mt-1 text-[var(--berry-600)]">{lost}</p> : null}
      </div>
      {onRevoke ? (
        <Button size="sm" disabled={busy} aria-label={`${t(lost ? "addonChats.forget" : "addonChats.revoke")}: ${chat.title}`} onClick={onRevoke}>
          {t(lost ? "addonChats.forget" : "addonChats.revoke")}
        </Button>
      ) : null}
    </li>
  );
}

/** A checked chat, with the words the admin named it by: it is granted by the same ones. */
type Checked = { ref: ChatRef; check: ChatCheck };

const NOT_REFUSED: ChatRefusal = { reauth: {} };

function GrantForm({ iid }: { iid: string }) {
  const id = useId();
  const check = useCheckAddonChat(iid);
  const [chat, setChat] = useState("");
  const [topic, setTopic] = useState("");
  const [refusal, setRefusal] = useState(NOT_REFUSED);
  const [checked, setChecked] = useState<Checked | null>(null);
  const drawer = useRecordDrawer(checked);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!chat.trim() || check.isPending) return;
    const typed = readRef(chat, topic);
    if ("error" in typed) return setRefusal({ reauth: {}, thread: typed.error });
    setRefusal(NOT_REFUSED);
    check.mutate(typed.ref, {
      onSuccess: (answer) => setChecked({ ref: typed.ref, check: answer }),
      onError: (why) => setRefusal(chatRefusalOf(why)),
    });
  };
  const granted = () => {
    setChecked(null);
    setChat("");
    setTopic("");
  };
  return (
    <>
      <form onSubmit={submit} noValidate className="mt-6">
        <Field label={t("addonChats.chat")} htmlFor={`${id}-chat`} hint={t("addonChats.chatHint")} error={refusal.chat}>
          <input id={`${id}-chat`} className="input" autoComplete="off" spellCheck={false} maxLength={256} value={chat} disabled={check.isPending} aria-invalid={!!refusal.chat} onChange={(e) => setChat(e.target.value)} />
        </Field>
        <Field label={t("addonChats.thread")} htmlFor={`${id}-thread`} hint={t("addonChats.threadHint")} error={refusal.thread}>
          <input id={`${id}-thread`} className="input num max-w-[160px]" inputMode="numeric" autoComplete="off" value={topic} disabled={check.isPending} aria-invalid={!!refusal.thread} onChange={(e) => setTopic(e.target.value)} />
        </Field>
        {refusal.text ? (
          <p role="alert" className="mb-3 text-[13px] text-[var(--berry-600)]">
            {refusal.text}
          </p>
        ) : null}
        <Button type="submit" variant="primary" size="sm" loading={check.isPending} disabled={!chat.trim()}>
          {t("addonChats.check")}
        </Button>
      </form>
      {drawer.record ? <GrantDrawer key={drawer.key} iid={iid} checked={drawer.record} open={drawer.open} onClose={() => setChecked(null)} onClosed={drawer.onClosed} onGranted={granted} /> : null}
    </>
  );
}

type GrantDrawerProps = { iid: string; checked: Checked; open: boolean; onClose: () => void; onClosed: () => void; onGranted: () => void };

/** What the check showed, for the admin's word to be of that chat and nothing else. */
function GrantDrawer({ iid, checked: { ref, check }, open, onClose, onClosed, onGranted }: GrantDrawerProps) {
  const id = useId();
  const toast = useToast();
  const grant = useGrantAddonChat(iid);
  const [reauth, setReauth] = useState(NO_REAUTH);
  const [refusal, setRefusal] = useState(NOT_REFUSED);
  const said = refusal.chat ?? refusal.thread ?? refusal.text;
  const withPassword = check.requires_reauth;
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (grant.isPending) return;
    setRefusal(NOT_REFUSED);
    grant.mutate(
      { ...ref, chat_sha256: check.chat_sha256, password: reauth.password || undefined, totp: reauth.totp || undefined },
      {
        onSuccess: () => {
          toast.ok(t("addonChats.grantedDone", { title: check.chat.title }));
          onGranted();
        },
        onError: (why) => {
          const refused = chatRefusalOf(why);
          if (!refused.changed) return setRefusal(refused);
          toast.error(codeText(why));
          onClose(); // the chat is checked anew
        },
        onSettled: grant.reset, // forgets the password it sent
      },
    );
  };
  const close = () => {
    if (!grant.isPending) onClose();
  };
  return (
    <Drawer
      open={open}
      onOpenChange={(v) => !v && close()}
      onClosed={onClosed}
      title={t("addonChats.grantTitle")}
      footer={
        <DrawerFooter form={id} onCancel={close} loading={grant.isPending} disabled={withPassword && reauth.password === ""}>
          {t("addonChats.grant")}
        </DrawerFooter>
      }
    >
      <form id={id} onSubmit={submit} noValidate className="flex flex-col gap-4 pt-1 text-[13px]">
        <CheckFacts check={check} />
        {withPassword ? (
          <div>
            <p className="mb-3">{t("addonChats.reauth")}</p>
            <ReauthFields id={id} reauth={reauth} errors={refusal.reauth} disabled={grant.isPending} set={setReauth} />
          </div>
        ) : null}
        {said ? (
          <p role="alert" className="text-[var(--berry-600)]">
            {said}
          </p>
        ) : null}
      </form>
    </Drawer>
  );
}

function CheckFacts({ check }: { check: ChatCheck }) {
  const { chat, danger } = check;
  const reads = readsOf(check);
  return (
    <>
      <div className="panel-soft p-4">
        <bdi className="font-semibold break-words">{chat.title}</bdi>
        <p className="text-xs break-words text-[var(--ink-500)]">
          {chatFacts(chat)} · <span className="mono">{chat.id}</span>
        </p>
      </div>
      {chat.username ? <ShieldBanner>{t("addonChats.public")}</ShieldBanner> : null}
      <div>
        <h3 className="mb-1 font-semibold">{t("addonChats.reads")}</h3>
        {reads.none ? (
          <p>{reads.none}</p>
        ) : (
          <ul className="list-disc space-y-1 pl-4">
            {reads.lines.map((line, i) => (
              <li key={i} className="break-words">
                {line}
              </li>
            ))}
          </ul>
        )}
      </div>
      <p className="flex flex-wrap items-center gap-2">
        {t("addonChats.level")}: <DangerPill danger={danger} />
      </p>
    </>
  );
}
