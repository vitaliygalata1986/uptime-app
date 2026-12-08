"use client";

import { useEffect, useRef, useState } from "react";
import { refreshVisible } from "./refresh-visible";
import { listMonitors, monitorErrorMessage, monitorStatuses, type Monitor } from "@/lib/monitors";

/** Owns monitor loading, retries and cursor pagination; mount under a component keyed by account ID. */
export function useMonitors() {
  const [monitors, setMonitors] = useState<Monitor[]>([]);
  const [nextCursor, setNextCursor] = useState("");
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [pageError, setPageError] = useState("");
  const [loadingMore, setLoadingMore] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const mounted = useRef(false);
  const paging = useRef(false);

  useEffect(() => {
    let active = true;
    mounted.current = true;
    listMonitors().then((page) => {
      if (!active) return;
      setMonitors(page.monitors);
      setNextCursor(page.next_cursor);
    }).catch((error: unknown) => {
      if (active) setLoadError(monitorErrorMessage(error));
    }).finally(() => {
      if (active) setLoading(false);
    });
    return () => { active = false; mounted.current = false; };
  }, [attempt]);

  const hasMonitors = monitors.length > 0;
  useEffect(() => {
    if (!hasMonitors) return;
    return refreshVisible(10000, async (signal) => {
      const statuses = new Map((await monitorStatuses(signal)).map((status) => [status.id, status]));
      if (signal.aborted) return;
      setMonitors((current) => current.map((monitor) => {
        const status = statuses.get(monitor.id);
        // A background response may have started before the user's latest save.
        if (status?.revision !== monitor.revision) return monitor;
        if (status.status === monitor.status && status.last_checked_at === monitor.last_checked_at) return monitor;
        return { ...monitor, ...status };
      }));
    });
  }, [hasMonitors]);

  function retry() {
    setLoadError("");
    setLoading(true);
    setAttempt((current) => current + 1);
  }

  async function loadMore() {
    if (paging.current || loading || !nextCursor) return;
    paging.current = true;
    setLoadingMore(true);
    setPageError("");
    try {
      const page = await listMonitors(nextCursor);
      if (!mounted.current) return;
      setMonitors((current) => {
        // A newly created monitor may already be present when a pending page arrives.
        const existing = new Set(current.map((monitor) => monitor.id));
        return [...current, ...page.monitors.filter((monitor) => !existing.has(monitor.id))];
      });
      setNextCursor(page.next_cursor);
    } catch (error) {
      if (mounted.current) setPageError(monitorErrorMessage(error));
    } finally {
      paging.current = false;
      if (mounted.current) setLoadingMore(false);
    }
  }

  function addMonitor(created: Monitor) {
    setMonitors((current) => [created, ...current]);
  }

  function replaceMonitor(updated: Monitor) {
    setMonitors((current) => current.map((monitor) => monitor.id === updated.id ? updated : monitor));
  }

  function removeMonitor(id: number) {
    setMonitors((current) => current.filter((monitor) => monitor.id !== id));
  }

  return { monitors, nextCursor, loading, loadError, pageError, loadingMore, retry, loadMore, addMonitor, replaceMonitor, removeMonitor };
}
