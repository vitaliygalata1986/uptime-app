/** Runs one refresh at a time while the page is visible and aborts outstanding work on teardown. */
export function refreshVisible(interval: number, refresh: (signal: AbortSignal) => Promise<void>) {
  let timer: ReturnType<typeof setTimeout>;
  const lifetime = new AbortController();
  let refreshing = false;

  async function run() {
    clearTimeout(timer);
    if (lifetime.signal.aborted || document.hidden || refreshing) return;
    refreshing = true;
    try {
      await refresh(lifetime.signal);
    } catch {
      // Background refresh keeps the last successful observation.
    } finally {
      refreshing = false;
      if (!lifetime.signal.aborted && !document.hidden) {
        timer = setTimeout(run, interval);
      }
    }
  }

  document.addEventListener("visibilitychange", run);
  void run();
  return () => {
    lifetime.abort();
    clearTimeout(timer);
    document.removeEventListener("visibilitychange", run);
  };
}
