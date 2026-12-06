// The small pieces the tabs of the routing share: a rule's conditions as chips, and the
// question before a delete that lists what still refers to the thing when the server says so.
import type { UseMutationResult } from "@tanstack/react-query";
import { TriangleAlert } from "lucide-react";
import { useState } from "react";
import { errorText } from "../../../api/client";
import { Confirm } from "../../../components/overlay";
import { useToast } from "../../../components/toast";
import { t } from "../../../i18n";
import { ruleChips, type RuleMatch } from "./model";
import { chipText, inUseRefs, type Names } from "./text";

export type Choice = { value: string; label: string; disabled?: boolean };

/**
 * One group of a select's options, none when it is empty. A function, not a component: the
 * panel's select reads its options from its children as they are written.
 */
export function optionGroup(label: string, items: readonly Choice[]) {
  return items.length ? (
    <optgroup key={label} label={label}>
      {items.map((o) => (
        <option key={o.value} value={o.value} disabled={o.disabled}>
          {o.label}
        </option>
      ))}
    </optgroup>
  ) : null;
}

/** What the server refused with no field of the form to put it under, above the form. */
export function ErrorNotes({ list }: { list: readonly string[] }) {
  return (
    <>
      {list.map((n) => (
        <p key={n} className="banner err mt-4" role="alert">
          <TriangleAlert size={16} className="shrink-0" aria-hidden /> {n}
        </p>
      ))}
    </>
  );
}

/** A rule's conditions, each a chip; «кроме» first when they are turned around, «все соединения» when there are none. */
export function RuleChips({ match, names, shown }: { match: RuleMatch; names: Names; shown?: number }) {
  const chips = ruleChips(match, shown);
  return (
    <span className="rt-chips">
      {match.invert ? <span className="rt-chip is-not">{t("serverRouting.chip.invert")}</span> : null}
      {chips.length === 0 ? <span className="rt-chip">{t("serverRouting.chip.every")}</span> : null}
      {chips.map((c) => (
        <span key={c.kind} className="rt-chip" data-kind={c.kind}>
          {chipText(c, names)}
        </span>
      ))}
    </span>
  );
}

/**
 * The question before a delete. A refusal because something still refers to the thing
 * (409 routing_in_use) stays in the dialog with the list of what does; any other one is a
 * toast.
 */
export function RemoveConfirm<T>({
  item,
  title,
  text,
  remove,
  onClose,
  onRemoved,
}: {
  item: T | null;
  title: (item: T) => string;
  text: string;
  remove: UseMutationResult<unknown, Error, T>;
  onClose: () => void;
  onRemoved?: (item: T) => void;
}) {
  const toast = useToast();
  const [refs, setRefs] = useState<string[] | null>(null);
  const close = () => {
    setRefs(null);
    onClose();
  };
  return (
    <Confirm
      open={item !== null}
      onOpenChange={(v) => !v && close()}
      title={item !== null ? title(item) : ""}
      text={text}
      confirm={t("common.delete")}
      danger
      loading={remove.isPending}
      confirmDisabled={refs !== null}
      onConfirm={() =>
        item !== null &&
        remove.mutate(item, {
          onSuccess: () => {
            close();
            onRemoved?.(item);
          },
          onError: (e) => {
            const list = inUseRefs(e);
            if (list) return setRefs(list);
            close();
            toast.error(errorText(e));
          },
        })
      }
    >
      {refs ? (
        <div className="banner err mt-4" role="alert">
          <TriangleAlert size={16} className="shrink-0" aria-hidden />
          <div className="min-w-0">
            <p>{t("errors.api.routing_in_use")}</p>
            <ul className="mt-1 list-disc pl-5">
              {refs.map((r) => (
                <li key={r}>{r}</li>
              ))}
            </ul>
          </div>
        </div>
      ) : null}
    </Confirm>
  );
}
