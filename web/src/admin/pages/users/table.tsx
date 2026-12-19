// The users page's list as it is drawn: a row of the table on a wider screen, a card on a
// phone, and the skeleton while the first page loads.
import clsx from "clsx";
import { ArrowDown, ArrowUp, ArrowUpDown, ChevronRight, EyeOff } from "lucide-react";
import { memo } from "react";
import { basePath, type Tariff, type User } from "../../../api/client";
import { Avatar, Bar, Skeleton, StatePill } from "../../../components/ui";
import { t, useLocale } from "../../../i18n";
import { bytes, dateShort, days, expiryText, waitingDays } from "../../../lib/format";
import type { UserOrder, UserSort } from "../../search";
import { GroupBadge } from "../groups/badge";
import type { Group } from "../groups/model";
import { FolderBadge, type Folder } from "../user-folders";

/** Where a row finds its user's tariff, folder and group. */
export type RowLookups = { tariffById: Map<number, Tariff>; folderById: Map<number, Folder>; groupById: Map<number, Group> };

/** What the table shows of the page's choice of users and changes in it (useUsersSelection). */
export type TableChoice = { selected: ReadonlySet<number>; allSelected: boolean; matching: boolean; toggle: (id: number) => void; clear: () => void; selectAll: () => void };

function SortHeader({ label, column, active, order, onSort }: { label: string; column: UserSort; active: boolean; order: UserOrder; onSort: (column: UserSort) => void }) {
  const Icon = active ? (order === "asc" ? ArrowUp : ArrowDown) : ArrowUpDown;
  return (
    <th role="columnheader" aria-sort={active ? (order === "asc" ? "ascending" : "descending") : "none"}>
      <button type="button" className="inline-flex items-center gap-1 hover:text-[var(--ink-900)]" onClick={() => onSort(column)}>
        <span>{label}</span>
        <Icon size={14} className={active ? "text-[var(--mikan-600)]" : "opacity-45"} aria-hidden />
      </button>
    </th>
  );
}

/**
 * The users loaded, a row each, on a wider screen. Every row loaded is in the page, so the
 * browser's search and a screen reader find them all; a row off the screen skips its layout
 * and paint, as the styles lay rows out as grids (.utable in app.css). Some browsers drop a
 * table's meaning from table elements laid out as blocks and grids, so the roles say it.
 * Below the columns' least widths the table scrolls sideways.
 */
export function UsersTable({
  rows,
  lookups,
  choice,
  binding,
  sort,
  order,
  onSort,
  onOpen,
}: {
  rows: User[];
  lookups: RowLookups;
  choice: TableChoice;
  binding: boolean;
  sort: UserSort;
  order: UserOrder;
  onSort: (column: UserSort) => void;
  onOpen: (id: number) => void;
}) {
  const { tariffById, folderById, groupById } = lookups;
  return (
    <div className="overflow-x-auto">
      <table className="utable" role="table">
        <thead role="rowgroup">
          <tr role="row">
            <th role="columnheader">
              <input type="checkbox" className="check" checked={choice.allSelected || choice.matching} aria-label={t("users.selectAll")} onChange={() => (choice.allSelected || choice.matching ? choice.clear() : choice.selectAll())} />
            </th>
            <SortHeader label={t("users.colUser")} column="name" active={sort === "name"} order={order} onSort={onSort} />
            <th role="columnheader">{t("users.colTariff")}</th>
            <SortHeader label={t("users.colTraffic")} column="traffic" active={sort === "traffic"} order={order} onSort={onSort} />
            <SortHeader label={t("users.colExpiry")} column="expiry" active={sort === "expiry"} order={order} onSort={onSort} />
            <th role="columnheader">{t("users.colDevices")}</th>
            <th role="columnheader">{t("users.colStatus")}</th>
            <th role="columnheader">
              <span className="sr-only">{t("common.open")}</span>
            </th>
          </tr>
        </thead>
        <tbody role="rowgroup">
          {rows.map((u) => (
            <UserRow
              key={u.id}
              u={u}
              tariff={u.tariff_id ? tariffById.get(u.tariff_id) : undefined}
              next={u.next_tariff ? tariffById.get(u.next_tariff.tariff_id) : undefined}
              folder={u.folder_id ? folderById.get(u.folder_id) : undefined}
              group={u.effective_group_id ? groupById.get(u.effective_group_id) : undefined}
              selected={choice.selected.has(u.id)}
              binding={binding}
              onToggle={choice.toggle}
              onOpen={onOpen}
            />
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** The users loaded, a card each, on a phone. */
export function UserCards({ rows, lookups, onOpen }: { rows: User[]; lookups: RowLookups; onOpen: (id: number) => void }) {
  const { tariffById, folderById, groupById } = lookups;
  return (
    <div className="flex flex-col gap-2">
      {rows.map((u) => (
        <UserCard
          key={u.id}
          u={u}
          tariff={u.tariff_id ? tariffById.get(u.tariff_id) : undefined}
          folder={u.folder_id ? folderById.get(u.folder_id) : undefined}
          group={u.effective_group_id ? groupById.get(u.effective_group_id) : undefined}
          onOpen={onOpen}
        />
      ))}
    </div>
  );
}

/** Where a user comes from, folder, group and hidden mark: the small print under the name. */
function Labels({ u, folder, group }: { u: User; folder?: Folder; group?: Group }) {
  return (
    <>
      {u.source !== "admin" ? (
        <span className="tag" title={t(`users.sourceHints.${u.source}`)}>
          {t(`users.sources.${u.source}`)}
        </span>
      ) : null}
      {folder ? <FolderBadge folder={folder} /> : null}
      {group ? <GroupBadge group={group} viaTariff={u.group_id == null} /> : null}
      {u.hidden ? (
        <span className="tag gap-1" title={t("users.hiddenBadge")}>
          <EyeOff size={12} aria-hidden />
          {t("users.hiddenShort")}
        </span>
      ) : null}
    </>
  );
}

function Usage({ u }: { u: User }) {
  const used = u.used_up + u.used_down;
  if (u.traffic_limit == null) {
    return (
      <div className="usage inf min-w-[160px]">
        <div className="usage-txt">
          <span>
            <b className="num">{bytes(used)}</b>
          </span>
          <span>{t("users.unlimited")}</span>
        </div>
        <Bar pct={100} />
      </div>
    );
  }
  // The packages bought are spent after the tariff's traffic: the bar is a share of both, as on the subscription page.
  const cap = Math.max(u.traffic_limit, used) + u.traffic_extra;
  const pct = cap > 0 ? (used / cap) * 100 : 100;
  const total = u.traffic_extra > 0 ? t("grants.plusPackages", { limit: bytes(u.traffic_limit), extra: bytes(u.traffic_extra) }) : bytes(u.traffic_limit);
  return (
    <div className={clsx("usage min-w-[160px]", pct >= 100 ? "bad" : pct >= 85 && "warn")}>
      <div className="usage-txt">
        <span>
          <b className="num">{bytes(used)}</b> {t("users.of", { total })}
        </span>
        <span className="num">{Math.min(100, Math.round(pct))}%</span>
      </div>
      <Bar pct={pct} label={t("users.colTraffic")} />
    </div>
  );
}

function Expiry({ u }: { u: User }) {
  const e = expiryText(u.expires_at);
  // A term that waits for its first connection has no date yet: its end moves on with the clock.
  if (u.starts_on_connect && u.expires_at) {
    return (
      <>
        <div className="font-medium">{t("users.waits")}</div>
        <div className="exp-days">{t("users.waitsTerm", { term: days(waitingDays(u.expires_at)) })}</div>
      </>
    );
  }
  return (
    <>
      <div className="font-medium">{u.expires_at ? t("users.until", { date: dateShort(u.expires_at) }) : t("time.forever")}</div>
      {u.expires_at ? <div className={clsx("exp-days", e.tone)}>{e.text}</div> : null}
    </>
  );
}

/**
 * Props of a plain link to a user that opens the drawer without a page load. The router's
 * own Link works out an address per render from a search function, which adds up over 500
 * rows; here the address is built by hand from the base path (a bare query would resolve
 * against <base href> to the overview) and a plain click is taken over. A click with a
 * modifier is left to the browser, so "open in a new tab" still works.
 */
function openLink(id: number, onOpen: (id: number) => void) {
  return {
    href: `${basePath}/users?user=${id}`,
    onClick: (e: React.MouseEvent) => {
      e.stopPropagation();
      if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
      e.preventDefault();
      onOpen(id);
    },
  };
}

// Rows are memoized: a poll hands back the same objects for users that did not change, and
// a tick in one checkbox then redraws that one row. Text is read at render time, so a row
// subscribes to the language itself.
const UserRow = memo(function UserRow({
  u,
  tariff,
  next,
  folder,
  group,
  selected,
  binding,
  onToggle,
  onOpen,
}: {
  u: User;
  tariff?: Tariff;
  /** The tariff the user moves to when the term ends. */
  next?: Tariff;
  folder?: Folder;
  /** The group the user is in: its own or its tariff's. */
  group?: Group;
  selected: boolean;
  binding: boolean;
  onToggle: (id: number) => void;
  onOpen: (id: number) => void;
}) {
  useLocale();
  // The online mode counts the addresses online at once, not the places taken.
  const devices = binding && u.device_mode !== "online" ? u.bound_devices : u.online_ips.length;
  // The row is clickable for the mouse; the keyboard and screen readers use the link in
  // the name cell and the checkbox, each a control of its own.
  return (
    <tr role="row" className={selected ? "sel" : undefined} onClick={() => onOpen(u.id)}>
      <td role="cell" onClick={(e) => e.stopPropagation()}>
        <input type="checkbox" className="check" checked={selected} onChange={() => onToggle(u.id)} aria-label={t("users.select", { name: u.name })} />
      </td>
      <td role="cell">
        <div className="flex items-center gap-3">
          <Avatar name={u.name} seed={u.id} />
          <div className="min-w-0">
            <div className="truncate font-medium">
              <a className="row-link" {...openLink(u.id, onOpen)}>
                {u.name}
              </a>
              {u.online ? <span className="online-dot" title={t("users.onlineNow")} role="img" aria-label={t("users.onlineNow")} /> : null}
            </div>
            <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-[var(--ink-500)]">
              {u.contact ? <span>{u.contact}</span> : null}
              {u.tags.map((tag) => (
                <span key={tag} className="tag">
                  {tag}
                </span>
              ))}
              <Labels u={u} folder={folder} group={group} />
            </div>
          </div>
        </div>
      </td>
      <td role="cell">
        <div className="font-medium">{tariff?.name ?? "—"}</div>
        <div className="mt-0.5 text-xs text-[var(--ink-500)]">{u.traffic_limit != null ? bytes(u.traffic_limit) : t("users.unlimited")}</div>
        {u.next_tariff ? <div className="mt-0.5 text-xs text-[var(--ink-500)]">{t("users.nextTariff", { name: next?.name ?? `#${u.next_tariff.tariff_id}` })}</div> : null}
      </td>
      <td role="cell">
        <Usage u={u} />
      </td>
      <td role="cell">
        <Expiry u={u} />
      </td>
      <td role="cell">
        <span className={clsx("num font-medium", u.device_limit != null && devices >= u.device_limit && devices > 0 && "text-[var(--honey-600)]")}>
          {devices}
          <small className="font-normal text-[var(--ink-500)]"> {t("users.of", { total: u.device_limit ?? "∞" })}</small>
        </span>
      </td>
      <td role="cell">
        <StatePill state={u.state} />
      </td>
      <td role="cell" className="text-right">
        <span className="icon-btn" aria-hidden>
          <ChevronRight size={18} />
        </span>
      </td>
    </tr>
  );
});

const UserCard = memo(function UserCard({ u, tariff, folder, group, onOpen }: { u: User; tariff?: Tariff; folder?: Folder; group?: Group; onOpen: (id: number) => void }) {
  useLocale();
  const e = expiryText(u.expires_at);
  return (
    <a {...openLink(u.id, onOpen)} className="panel-soft cv-auto grid w-full grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-3 p-3 text-left">
      <Avatar name={u.name} seed={u.id} />
      <div className="min-w-0">
        <div className="truncate font-medium">
          {u.name}
          {u.online ? <span className="online-dot" role="img" aria-label={t("users.onlineNow")} /> : null}
        </div>
        <div className="truncate text-xs text-[var(--ink-500)]">
          {tariff?.name ?? t("users.noTariff")} · {u.starts_on_connect ? t("users.waits") : e.text}
        </div>
        {u.source !== "admin" || folder || group || u.hidden ? (
          <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs">
            <Labels u={u} folder={folder} group={group} />
          </div>
        ) : null}
      </div>
      <StatePill state={u.state} />
      <div className="col-span-3">
        <Usage u={u} />
      </div>
    </a>
  );
});

export function TableSkeleton() {
  return (
    <div role="status" aria-busy aria-label={t("users.loadingList")}>
      {Array.from({ length: 8 }, (_, i) => (
        <div key={i} className="grid grid-cols-[40px_2fr_1fr_1.4fr_1fr_0.8fr_0.9fr] items-center gap-3 border-t border-[var(--hairline)] px-3 py-4 first:border-t-0">
          <Skeleton style={{ width: 18, height: 18, borderRadius: 6 }} />
          <div className="flex items-center gap-3">
            <Skeleton style={{ width: 36, height: 36, borderRadius: "50%" }} />
            <div className="flex flex-1 flex-col gap-2">
              <Skeleton style={{ width: "70%" }} />
              <Skeleton style={{ width: "40%" }} />
            </div>
          </div>
          <Skeleton style={{ width: "60%" }} />
          <Skeleton />
          <Skeleton style={{ width: "50%" }} />
          <Skeleton style={{ width: "40%" }} />
          <Skeleton style={{ width: "70%", height: 24, borderRadius: 12 }} />
        </div>
      ))}
    </div>
  );
}
