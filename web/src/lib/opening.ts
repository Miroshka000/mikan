import { useEffect, useRef } from "react";

/**
 * Counts the openings of a drawer: each change of what it is open on (another record, or none
 * when it shuts) is a new one. A mutation carries the number it was made at, and its answer
 * closes or fills the drawer only while that opening lasts: a slow save never closes the drawer
 * the admin has opened since, nor puts its errors in that one's form.
 */
export function useOpening(on: unknown): { readonly current: number } {
  const count = useRef(0);
  useEffect(() => {
    count.current += 1;
  }, [on]);
  return count;
}
