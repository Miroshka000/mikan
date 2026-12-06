// The link being drawn on the canvas, for the cards: each one shows whether it takes it.
import { createContext, useContext } from "react";

/** While a link is drawn: the row it starts at (a protocol, a transit or a rule) and the cards it may end on. */
export type Connecting = { key: string; valid: ReadonlySet<string> } | null;

export const ConnectingContext = createContext<Connecting>(null);

/** How the card `id` takes the link being drawn; undefined while none is. */
export function useDropState(id: string): "valid" | "invalid" | undefined {
  const c = useContext(ConnectingContext);
  if (!c) return undefined;
  return c.valid.has(id) ? "valid" : "invalid";
}
