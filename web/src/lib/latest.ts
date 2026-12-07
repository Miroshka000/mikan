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

/**
 * Loads of the one of several things that is on screen (a subscription, by its address): only
 * its own start, and only its latest lands. show(key) names the one on screen; next(key) is
 * onlyLatest's next() for it and null for any other, which loads nothing: a reload made for a
 * subscription switched from (a device renamed after the switch) neither calls off the load of
 * the one on screen nor puts its own answer in its place.
 */
export function onlyLatestOf<K>() {
  const loads = onlyLatest();
  let shown: K | undefined;
  return {
    show(key: K) {
      shown = key;
    },
    next(key: K): AbortSignal | null {
      return key === shown ? loads.next() : null;
    },
    stop: loads.stop,
  };
}
