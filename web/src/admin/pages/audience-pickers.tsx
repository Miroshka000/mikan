// Whom a rule is for, picked by name: clients (searched on the server), folders of clients,
// groups of clients and tariffs. The scoped egress rules of the filters and the rules of the
// server's routing pick them alike; each asks only for the kinds it takes.
import { useId, useState } from "react";
import { useFolders, useGroups, useTariffs, useUsersPages } from "../../api/hooks";
import { Button, Field } from "../../components/ui";
import { t } from "../../i18n";
import { useDebounced } from "../../lib/debounce";

export const AUDIENCES = ["users", "folders", "groups", "tariffs"] as const;
export type Audience = (typeof AUDIENCES)[number];
/** The ids picked of each kind. */
export type AudienceIds = Partial<Record<Audience, number[]>>;

export function AudiencePickers({
  value,
  kinds = AUDIENCES,
  userNames,
  rememberUser,
  set,
}: {
  value: AudienceIds;
  kinds?: readonly Audience[];
  /** The names of clients picked before, by id: the search shows only some of them. */
  userNames: Record<string, string>;
  rememberUser: (id: number, name: string) => void;
  set: (key: Audience, ids: number[]) => void;
}) {
  const [q, setQ] = useState("");
  const folders = useFolders(kinds.includes("folders"));
  const tariffs = useTariffs(kinds.includes("tariffs"));
  const groups = useGroups(kinds.includes("groups"));
  const query = useDebounced(q.trim());
  const users = useUsersPages({ state: "all", q: query, hidden: "show" }, { limit: 50, poll: false });
  const id = useId();
  const options = {
    users: users.pages?.flatMap((page) => page.items) ?? [],
    folders: folders.data ?? [],
    groups: groups.data ?? [],
    tariffs: tariffs.data ?? [],
  };
  const failed = { users: users.head.isError, folders: folders.isError, groups: groups.isError, tariffs: tariffs.isError };
  const pending = { users: users.head.isPending || users.head.isPlaceholderData || query !== q.trim(), folders: folders.isPending, groups: groups.isPending, tariffs: tariffs.isPending };

  return (
    <div className="space-y-2">
      <Field label={t("filters.rules.search")} htmlFor={id + "-search"}>
        <input id={id + "-search"} className="input" type="search" value={q} onChange={(e) => setQ(e.target.value)} />
      </Field>
      {kinds.map((key) => {
        const ids = value[key] ?? [];
        const choices = options[key];
        const available = choices.filter((item) => !ids.includes(item.id));
        return (
          <Field key={key} label={t(`filters.rules.${key}`)} htmlFor={id + key} error={failed[key] ? t("filters.rules.loadError") : undefined}>
            <select id={id + key} className="input" value="" disabled={pending[key] || failed[key]} onChange={(e) => {
              const item = choices.find((choice) => choice.id === Number(e.target.value));
              if (!item) return;
              if (key === "users") rememberUser(item.id, item.name);
              set(key, [...ids, item.id]);
            }}>
              <option value="" disabled>{t("filters.rules.choose")}</option>
              {available.map((item) => <option key={item.id} value={item.id}>{item.name} · #{item.id}</option>)}
            </select>
            {key === "users" && users.hasNextPage && !pending.users && (
              <Button type="button" size="sm" variant="ghost" loading={users.isFetchingNextPage} onClick={() => void users.fetchNextPage()}>
                {t("filters.rules.more")}
              </Button>
            )}
            {ids.length > 0 && (
              <div className="mt-1 flex flex-wrap gap-1">
                {ids.map((picked) => {
                  const name = choices.find((item) => item.id === picked)?.name ?? (key === "users" ? userNames[String(picked)] : undefined) ?? `#${picked}`;
                  return (
                    <Button key={picked} type="button" size="sm" variant="ghost" onClick={() => set(key, ids.filter((other) => picked !== other))} aria-label={t("filters.rules.removeName", { name })}>
                      {name} ×
                    </Button>
                  );
                })}
              </div>
            )}
          </Field>
        );
      })}
    </div>
  );
}
