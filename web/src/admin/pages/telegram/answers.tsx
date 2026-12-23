// Who answers in the bot: the addon that holds it, and those it may be handed to on their cards.
import { Link } from "@tanstack/react-router";
import { useAddonsV3, useBotHolder } from "../../../api/hooks";
import { CardHead } from "../../../components/layout";
import { QueryBoundary } from "../../../components/query";
import { Pill, Skeleton } from "../../../components/ui";
import { t } from "../../../i18n";
import type { Schemas } from "../../../api/client";
import { holderName, type BotHolder } from "../addon-holder-model";
import { stateOf } from "../addon-install-model";
import { rise } from "./shared";

/** Nothing on a panel without the addons v3: the addon of the bot is chosen among the installed ones there. */
export function AnswersCard() {
  const isHere = useAddonsV3();
  const holder = useBotHolder(isHere);
  if (!isHere) return null;
  return (
    <section {...rise(1)}>
      <CardHead title={t("botHolder.who")} sub={t("botHolder.whoSub")} />
      <QueryBoundary query={holder} pending={<Skeleton style={{ height: 48 }} />}>
        {(v) => <Answers v={v} />}
      </QueryBoundary>
    </section>
  );
}

function Answers({ v }: { v: Schemas["BotHolderView"] }) {
  const { holder, previous, offers } = v;
  const state = holder?.state && stateOf({ state: holder.state });
  return (
    <div className="flex flex-col gap-3 text-[13px]">
      {holder ? (
        <p className="flex flex-wrap items-center gap-2">
          <AddonName addon={holder} />
          {state ? <Pill tone={state.tone}>{state.text}</Pill> : null}
        </p>
      ) : (
        <p>{t("botHolder.nobodyText")}</p>
      )}
      {previous ? <p className="muted">{t("botHolder.previous", { name: holderName(previous) })}</p> : null}
      {holder ? <p className="muted">{t(v.official_returns ? "botHolder.officialReturns" : "botHolder.officialGone")}</p> : null}
      {offers.length > 0 ? (
        <div>
          <p className="mb-1">{t("botHolder.offers")}:</p>
          <ul className="list-disc space-y-1 pl-4">
            {offers.map((offer) => (
              <li key={offer.iid}>
                <AddonName addon={offer} />
              </li>
            ))}
          </ul>
        </div>
      ) : null}
    </div>
  );
}

/** The addon with the way to its card; one of protocol v2 has none, and stands among the installed. */
function AddonName({ addon }: { addon: BotHolder }) {
  const name = <bdi>{holderName(addon)}</bdi>;
  return addon.ref ? (
    <Link to="/addons/installed/$iid" params={{ iid: addon.iid }} className="link-btn">
      {name}
    </Link>
  ) : (
    <Link to="/addons" className="link-btn">
      {name}
    </Link>
  );
}
