/**
 * Loads of one thing of which only the latest may land: next() cancels the load before it
 * and gives the new one its signal (a load checks `signal.aborted` before it writes), stop()
 * cancels the last one (the page leaves). A late answer of an older load, of another
 * subscription or of the same one, then never takes the place of a fresher one.
 */
export function onlyLatest() {
  let last: AbortController | null = null;
  return {
    next(): AbortSignal {
      last?.abort();
      last = new AbortController();
      return last.signal;
    },
    stop() {
      last?.abort();
    },
  };
}
