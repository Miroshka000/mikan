import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Plus, Trash2 } from "lucide-react";
import { useState, type FormEvent } from "react";
import { api, errorText, unwrap, type SubSnippet } from "../../../../api/client";
import { qk, useSubSnippets } from "../../../../api/hooks";
import { Drawer } from "../../../../components/overlay";
import { Select } from "../../../../components/select";
import { useToast } from "../../../../components/toast";
import { Button, Field } from "../../../../components/ui";
import { t } from "../../../../i18n";
import type { Core } from "./model";

/** text with the top-level section key replaced by block, or block added at the end. */
function putSection(text: string, key: string, block: string): string {
  const lines = text.replace(/\s*$/, "").split("\n");
  const start = lines.findIndex((l) => l.startsWith(`${key}:`));
  if (start < 0) return (text.trim() ? text.replace(/\s*$/, "\n\n") : "") + block.trim() + "\n";
  let end = start + 1;
  while (end < lines.length && (lines[end] === "" || /^[\s#]/.test(lines[end]!))) end++;
  return [...lines.slice(0, start), ...block.trim().split("\n"), ...lines.slice(end)].join("\n") + "\n";
}

/** text with item lines added at the end (or, first, at the start) of the top-level list key. */
function addToList(text: string, key: string, item: string, first = false): string {
  const lines = text.replace(/\s*$/, "").split("\n");
  const start = lines.findIndex((l) => l.startsWith(`${key}:`));
  if (start < 0) return (text.trim() ? text.replace(/\s*$/, "\n\n") : "") + `${key}:\n` + item.replace(/\s*$/, "") + "\n";
  let end = start + 1;
  while (end < lines.length && (lines[end] === "" || /^[\s#]/.test(lines[end]!))) end++;
  while (end > start + 1 && lines[end - 1] === "") end--;
  const at = first ? start + 1 : end;
  return [...lines.slice(0, at), ...item.replace(/\s*$/, "").split("\n"), ...lines.slice(at)].join("\n") + "\n";
}

const DNS_FAKE_IP = `dns:
  enable: true
  ipv6: false
  enhanced-mode: fake-ip
  fake-ip-range: 198.18.0.1/16
  fake-ip-filter:
    - "*.lan"
    - "+.local"
    - "+.ntp.org"
    - "+.msftconnecttest.com"
  default-nameserver:
    - 1.1.1.1
    - 77.88.8.8
  nameserver:
    - https://1.1.1.1/dns-query#PROXY
    - https://8.8.8.8/dns-query#PROXY
  proxy-server-nameserver:
    - 1.1.1.1
    - 77.88.8.8
  nameserver-policy:
    "+.ru": [https://77.88.8.8/dns-query]
    "+.su": [https://77.88.8.8/dns-query]
    "+.xn--p1ai": [https://77.88.8.8/dns-query]`;

const TUN = `tun:
  enable: true
  stack: mixed
  auto-route: true
  auto-detect-interface: true
  strict-route: true
  dns-hijack:
    - any:53`;

const SNIFFER = `sniffer:
  enable: true
  parse-pure-ip: true
  override-destination: true
  sniff:
    HTTP:
      ports: [80, 8080-8880]
    TLS:
      ports: [443, 8443]
    QUIC:
      ports: [443, 8443]`;

/** Ready pieces of a Clash profile, one tap each: DNS, TUN, sniffing, a QUIC block, a group of a country or of a node. */
export function ClashSnippets({ names, current, onApply }: { names: string[]; current: string; onApply: (text: string) => void }) {
  const snippets = [
    { id: "dns", apply: (v: string) => putSection(v, "dns", DNS_FAKE_IP) },
    { id: "tun", apply: (v: string) => putSection(v, "tun", TUN) },
    { id: "sniffer", apply: (v: string) => putSection(v, "sniffer", SNIFFER) },
    { id: "quic", apply: (v: string) => addToList(v, "rules", "  - AND,((NETWORK,UDP),(DST-PORT,443)),REJECT", true) },
    {
      id: "country",
      apply: (v: string) =>
        addToList(
          v,
          "proxy-groups",
          `  - name: ${t("settings.subTemplates.sample.country")}\n    type: url-test\n    include-all-proxies: true\n    filter: "🇩🇪"\n    url: https://www.gstatic.com/generate_204\n    interval: 300`,
        ),
    },
    { id: "node", apply: (v: string) => addToList(v, "proxy-groups", `  - name: 📺 YouTube\n    type: select\n    mikan:\n      nodes: ["${names[0] ?? "1"}"]`) },
  ] as const;
  return (
    <div className="flex flex-wrap gap-2" role="group" aria-label={t("settings.subTemplates.snippets")}>
      {snippets.map((x) => (
        <button key={x.id} type="button" className="chip-btn" onClick={() => onApply(x.apply(current))}>
          + {t(`settings.subTemplates.snippet.${x.id}`)}
        </button>
      ))}
    </div>
  );
}

/** Saved reusable snippets from sub_snippets: insert {{snippet:slug}} reference or manage CRUD. */
export function SavedSnippets({ core, current, onApply }: { core: Core; current: string; onApply: (text: string) => void }) {
  const list = useSubSnippets(core);
  const qc = useQueryClient();
  const toast = useToast();
  const [editing, setEditing] = useState<SubSnippet | "new" | null>(null);

  const remove = useMutation({
    mutationFn: (id: number) => unwrap(api.DELETE("/api/v1/sub-snippets/{id}", { params: { path: { id } } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.subSnippets });
      toast.ok(t("settings.subTemplates.snippetsSaved.deleted"));
    },
    onError: (e) => toast.error(errorText(e)),
  });

  const appendRef = (s: SubSnippet) => {
    const base = current.replace(/\s*$/, "");
    onApply((base ? `${base}\n` : "") + `${s.placeholder}\n`);
  };

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        {(list.data ?? []).map((s) => (
          <div key={s.id} className="inline-flex items-center gap-1">
            <button type="button" className="chip-btn" title={s.description || s.placeholder} onClick={() => appendRef(s)}>
              + {s.name} ({s.placeholder})
            </button>
            {!s.hidden ? (
              <>
                <button type="button" className="chip-btn" onClick={() => setEditing(s)} aria-label={t("nodes.profiles.edit")}>
                  ✎
                </button>
                <button type="button" className="chip-btn" disabled={remove.isPending} onClick={() => remove.mutate(s.id)} aria-label={t("common.delete")}>
                  <Trash2 size={12} aria-hidden />
                </button>
              </>
            ) : null}
          </div>
        ))}
        <button type="button" className="chip-btn" onClick={() => setEditing("new")}>
          <Plus size={12} aria-hidden /> {t("settings.subTemplates.snippetsSaved.new")}
        </button>
      </div>
      <SnippetDrawer
        key={editing === null ? "closed" : editing === "new" ? "new" : String(editing.id)}
        open={editing !== null}
        snippet={editing === "new" ? undefined : editing ?? undefined}
        defaultCore={core}
        onClose={() => setEditing(null)}
      />
    </div>
  );
}

function SnippetDrawer({
  open,
  snippet,
  defaultCore,
  onClose,
}: {
  open: boolean;
  snippet?: SubSnippet;
  defaultCore: Core;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const toast = useToast();
  const [name, setName] = useState(snippet?.name ?? "");
  const [slug, setSlug] = useState(snippet?.slug ?? "");
  const [core, setCore] = useState<"all" | Core>(snippet?.core ?? defaultCore);
  const [description, setDescription] = useState(snippet?.description ?? "");
  const [body, setBody] = useState(snippet?.body ?? "");

  const save = useMutation({
    mutationFn: () =>
      snippet
        ? unwrap(
            api.PATCH("/api/v1/sub-snippets/{id}", {
              params: { path: { id: snippet.id } },
              body: { name: name.trim(), slug: slug.trim(), core, description: description.trim(), body },
            }),
          )
        : unwrap(
            api.POST("/api/v1/sub-snippets", {
              body: { name: name.trim(), slug: slug.trim(), core, description: description.trim(), body },
            }),
          ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.subSnippets });
      toast.ok(t("settings.subTemplates.snippetsSaved.saved"));
      onClose();
    },
    onError: (e) => toast.error(errorText(e)),
  });

  const submit = (e: FormEvent) => {
    e.preventDefault();
    e.stopPropagation();
    save.mutate();
  };

  return (
    <Drawer open={open} onOpenChange={(v) => !v && onClose()} title={snippet ? snippet.name : t("settings.subTemplates.snippetsSaved.newTitle")}>
      <form onSubmit={submit} className="space-y-4">
        <Field label={t("settings.subTemplates.snippetsSaved.nameLabel")} htmlFor="sn-name">
          <input id="sn-name" className="input" value={name} onChange={(e) => setName(e.target.value)} required />
        </Field>
        <Field label={t("settings.subTemplates.snippetsSaved.slugLabel")} htmlFor="sn-slug" hint={t("settings.subTemplates.snippetsSaved.slugHint")}>
          <input id="sn-slug" className="input mono" value={slug} onChange={(e) => setSlug(e.target.value)} placeholder="ru-direct" required />
        </Field>
        <Field label={t("settings.subTemplates.snippetsSaved.coreLabel")} htmlFor="sn-core">
          <Select id="sn-core" className="input" value={core} onChange={(e) => setCore(e.target.value as "all" | Core)}>
            <option value="all">{t("settings.subTemplates.snippetsSaved.coreAll")}</option>
            <option value="mihomo">Clash / Mihomo</option>
            <option value="singbox">sing-box</option>
            <option value="xray">Xray</option>
          </Select>
        </Field>
        <Field label={t("nodes.profiles.descLabel")} htmlFor="sn-desc">
          <input id="sn-desc" className="input" value={description} onChange={(e) => setDescription(e.target.value)} />
        </Field>
        <Field label={t("settings.subTemplates.snippetsSaved.bodyLabel")} htmlFor="sn-body">
          <textarea id="sn-body" className="input mono min-h-[160px]" value={body} onChange={(e) => setBody(e.target.value)} required spellCheck={false} />
        </Field>
        <div className="flex justify-end gap-2 pt-2">
          <Button onClick={onClose}>{t("common.cancel")}</Button>
          <Button type="submit" variant="primary" loading={save.isPending} disabled={!name.trim() || !slug.trim() || !body.trim()}>
            {t("common.save")}
          </Button>
        </div>
      </form>
    </Drawer>
  );
}
