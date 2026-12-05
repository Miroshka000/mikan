// The «Баланс» tab of a node's settings: its balance group with its places, and its server's
// billing at the provider.
import { BalanceFields, useBalance } from "../nodes-balance";
import { BillingFields } from "./billing";
import type { TabProps } from "./edit-model";

export function BalanceTab({ form, edit, errors }: TabProps) {
  // The panel's groups only suggest a name to the field: without them it takes any.
  const balance = useBalance();
  return (
    <>
      <BalanceFields
        group={form.group}
        capacity={form.capacity}
        onGroup={(group) => edit({ group }, "group")}
        // The places' refusal shows under the group (balance.capacityErr): a new number drops it.
        onCapacity={(capacity) => edit({ capacity }, "capacity", "group")}
        error={errors.group}
        groups={(balance.data ?? []).map((g) => g.group)}
      />
      <BillingFields form={form.billing} errors={errors} onChange={(patch) => edit((f) => ({ billing: { ...f.billing, ...patch } }), "billing")} />
    </>
  );
}
