/**
 * Runs `load` until it succeeds, `tries` times at most, with `pauseMs` between: the last
 * failure is what the promise rejects with.
 */
export async function retrying<T>(load: () => Promise<T>, tries: number, pauseMs: number): Promise<T> {
  for (let attempt = 1; ; attempt++) {
    try {
      return await load();
    } catch (e) {
      if (attempt >= tries) throw e;
      await new Promise((resolve) => setTimeout(resolve, pauseMs));
    }
  }
}
