// The «Роутинг» view of the servers page: where the nodes send their own clients' traffic by
// rules. The profiles of rules, the groups of ways out and the external proxies the rules name,
// the profiles each node runs and the route test, under the geo bases the rules read. The page
// loads this module lazily, as a chunk of its own; the address keeps the tab, the profile shown
// and a rule with its form open.
import "./routing.css";
import { FlaskConical, Globe2, Layers, ListOrdered, Server, type LucideIcon } from "lucide-react";
import { Tabs } from "../../../components/tabs";
import { t } from "../../../i18n";
import { ROUTING_TABS, type RoutingAddress, type RoutingTab } from "../../search";
import { AssignTab } from "./assign";
import { GeoBar } from "./geo";
import { GroupsTab } from "./groups";
import { OutboundsTab } from "./outbounds";
import { ProfilesTab } from "./profiles";
import { TesterTab } from "./tester";

export type RoutingViewProps = {
  address: RoutingAddress;
  /** Moves the view: another tab, profile or rule (none given: the default). */
  go: (next: RoutingAddress) => void;
};

const ICONS: Record<RoutingTab, LucideIcon> = { profiles: ListOrdered, groups: Layers, outbounds: Globe2, nodes: Server, test: FlaskConical };

export default function RoutingView({ address, go }: RoutingViewProps) {
  const tab: RoutingTab = address.rtab ?? "profiles";
  const tabs = ROUTING_TABS.map((id) => ({ id, label: t(`serverRouting.tabs.${id}`), icon: ICONS[id] }));
  return (
    <div className="flex flex-col gap-4">
      <GeoBar />
      <Tabs id="routing" label={t("serverRouting.sections")} tabs={tabs} value={tab} onChange={(next) => go(next === "profiles" ? {} : { rtab: next })}>
        {tab === "profiles" ? <ProfilesTab address={address} go={go} /> : null}
        {tab === "groups" ? <GroupsTab /> : null}
        {tab === "outbounds" ? <OutboundsTab /> : null}
        {tab === "nodes" ? <AssignTab go={go} /> : null}
        {tab === "test" ? <TesterTab go={go} /> : null}
      </Tabs>
    </div>
  );
}
