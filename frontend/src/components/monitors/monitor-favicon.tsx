"use client";

import Image from "next/image";
import { useEffect, useState } from "react";
import { loadMonitorFavicon } from "@/lib/monitors";
import styles from "./dashboard.module.css";

/** Shows a PNG favicon when available. Key the component by the monitor URL to refresh it on edit. */
export function MonitorFavicon({ id }: { id: number }) {
  const [src, setSrc] = useState("");

  useEffect(() => {
    const controller = new AbortController();
    let objectURL = "";

    void loadMonitorFavicon(id, controller.signal).then((icon) => {
      if (controller.signal.aborted || !icon?.size) return;
      objectURL = URL.createObjectURL(icon);
      setSrc(objectURL);
    }).catch(() => {
      // Favicon availability never blocks the monitor list.
    });

    return () => {
      controller.abort();
      if (objectURL) URL.revokeObjectURL(objectURL);
    };
  }, [id]);

  return <span className={styles.favicon} aria-hidden="true">
    {src ? <Image unoptimized src={src} alt="" width={20} height={20} onError={() => setSrc("")} /> : "🌐"}
  </span>;
}
