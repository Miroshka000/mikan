// The names the routing's tabs show in place of ids: nodes, groups of ways out, external
// proxies and the protocols of the nodes, and the tariffs and groups of clients when a rule
// names any (they are not read otherwise).
import { useMemo } from "react";
import { useGroups, useInbounds, useNodes, useRoutingGroups, useRoutingOutbounds, useTariffs } from "../../../api/hooks";
import type { Profile } from "./model";
import type { Names } from "./text";

const NONE: readonly never[] = [];

/** The profiles name tariffs or groups of clients in their rules. */
function audienceNeeds(profiles: readonly Profile[] | undefined) {
  const rules = (profiles ?? []).flatMap((p) => p.rules);
  return { tariffs: rules.some((r) => r.match.tariff_ids?.length), clientGroups: rules.some((r) => r.match.group_ids?.length) };
}

export function useRoutingNames(profiles?: readonly Profile[]): Names {
  const need = audienceNeeds(profiles);
  const nodes = useNodes();
  const groups = useRoutingGroups();
  const outbounds = useRoutingOutbounds();
  const inbounds = useInbounds();
  const tariffs = useTariffs(need.tariffs);
  const clientGroups = useGroups(need.clientGroups);
  return useMemo(
    () => ({ nodes: nodes.data ?? NONE, groups: groups.data ?? NONE, outbounds: outbounds.data ?? NONE, inbounds: inbounds.data, tariffs: tariffs.data, clientGroups: clientGroups.data }),
    [nodes.data, groups.data, outbounds.data, inbounds.data, tariffs.data, clientGroups.data],
  );
}
