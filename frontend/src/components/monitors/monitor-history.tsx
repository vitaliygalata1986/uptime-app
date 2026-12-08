"use client";

import { useEffect, useId, useMemo, useRef, useState } from "react";
import { monitorAvailability, type Availability, type HistoryPeriod } from "@/lib/monitors";
import { refreshVisible } from "./refresh-visible";
import styles from "./dashboard.module.css";

const chartHeight = 112;
const formatTime = new Intl.DateTimeFormat("ru-RU", { dateStyle: "short", timeStyle: "short" });
const plural = new Intl.PluralRules("ru-RU");
const checkForms: Partial<Record<Intl.LDMLPluralRule, string>> = { one: "проверка", few: "проверки" };
const formatPercent = new Intl.NumberFormat("ru-RU", { style: "percent", maximumFractionDigits: 2 });

/** Loads and renders the selected monitor's current history window on demand. */
export function MonitorHistory({ id, revision }: { id: number; revision: number }) {
  const [period, setPeriod] = useState<HistoryPeriod>("24h");
  return <div className={styles.history}>
    <div className={styles.historyPeriods} role="group" aria-label="Период истории">
      <button type="button" className="secondary" aria-pressed={period === "24h"}
        onClick={() => setPeriod("24h")}>24 часа</button>
      <button type="button" className="secondary" aria-pressed={period === "30d"}
        onClick={() => setPeriod("30d")}>30 дней</button>
    </div>
    <HistoryWindow key={period} id={id} revision={revision} period={period} />
  </div>;
}

function HistoryWindow({ id, revision, period }: { id: number; revision: number; period: HistoryPeriod }) {
  const [data, setData] = useState<Availability>();
  const [error, setError] = useState(false);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => refreshVisible(30000, async (signal) => {
    try {
      const history = await monitorAvailability(id, period, signal);
      if (signal.aborted) return;
      if (history.revision !== revision) {
        setError(true);
        return;
      }
      setData(history);
      setError(false);
    } catch {
      if (!signal.aborted) setError(true);
    }
  }), [id, period, revision, attempt]);

  return <>
    {error ? <div className={styles.historyPeriods}>
      <p className="error" role="status">Не удалось обновить историю.</p>
      <button type="button" className="secondary" onClick={() => setAttempt((value) => value + 1)}>Повторить</button>
    </div> : null}
    {data ? <HistoryChart data={data} />
      : error ? null : <p className="muted" role="status">Загружаем историю…</p>}
  </>;
}

function HistoryChart({ data }: { data: Availability }) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const detailId = useId();
  const [selection, setSelection] = useState<number>();
  const start = Date.parse(data.from);
  const step = data.bucket_seconds * 1000;
  const count = Math.round((Date.parse(data.to) - start) / step);
  const points = useMemo(() => new Map(data.buckets.map((bucket) => [Date.parse(bucket.bucket_start), bucket])), [data.buckets]);
  const totals = data.buckets.reduce((sum, bucket) => ({
    successful: sum.successful + bucket.successful,
    count: sum.count + bucket.successful + bucket.failed,
  }), { successful: 0, count: 0 });

  useEffect(() => {
    const element = canvas.current;
    if (!element) return;
    function draw() {
      if (!element) return;
      const context = element.getContext("2d");
      if (!context) return;
      const width = Math.round(element.getBoundingClientRect().width * window.devicePixelRatio);
      const height = Math.round(chartHeight * window.devicePixelRatio);
      element.width = width;
      element.height = height;
      const column = width / count;
      // Preserve failures when several time buckets occupy the same screen pixel.
      const columns = new Map<number, number>();
      for (const point of points.values()) {
        const portion = point.successful / (point.successful + point.failed);
        const x = Math.floor((Date.parse(point.bucket_start) - start) / step * column);
        columns.set(x, Math.min(columns.get(x) ?? 1, portion));
      }
      for (const [x, portion] of columns) {
        const bar = Math.max(2, Math.round(height * portion));
        context.fillStyle = portion === 1 ? "#007660" : "#b33b47";
        context.fillRect(x, height - bar, Math.max(1, Math.floor(column)), bar);
      }
    }
    draw();
    const observer = new ResizeObserver(draw);
    observer.observe(element);
    return () => observer.disconnect();
  }, [count, points, start, step]);

  const selectedTime = selection !== undefined && selection >= start && selection < Date.parse(data.to)
    ? selection : undefined;
  const selected = selectedTime === undefined ? undefined : points.get(selectedTime);
  const selectedTotal = selected ? selected.successful + selected.failed : 0;
  function selectColumn(index: number) {
    setSelection(start + Math.max(0, Math.min(count - 1, index)) * step);
  }

  if (!totals.count) return <p className="muted">За этот период пока нет результатов проверок.</p>;

  return <>
    <p className={styles.historyTotal}>
      <strong>{formatPercent.format(totals.successful / totals.count)}</strong>
      {" "}доступности · успешно {totals.successful} из {totals.count}
    </p>
    <div className={styles.historyPlot}>
      <div className={styles.historyScale} aria-hidden="true"><span>100%</span><span>0%</span></div>
      <div className={styles.historyCanvas}>
        <canvas ref={canvas} tabIndex={0} aria-label="График доступности. Стрелки выбирают интервал."
          aria-describedby={detailId}
          onPointerMove={(event) => {
            const { left, width } = event.currentTarget.getBoundingClientRect();
            selectColumn(Math.floor((event.clientX - left) / width * count));
          }}
          onPointerDown={(event) => {
            const { left, width } = event.currentTarget.getBoundingClientRect();
            selectColumn(Math.floor((event.clientX - left) / width * count));
          }}
          onKeyDown={(event) => {
            const direction = event.key === "ArrowLeft" ? -1 : event.key === "ArrowRight" ? 1 : 0;
            if (!direction) return;
            event.preventDefault();
            const newest = data.buckets.at(-1)?.bucket_start;
            const next = selectedTime === undefined && newest ? (Date.parse(newest) - start) / step
              : ((selectedTime ?? start) - start) / step + direction;
            selectColumn(next);
          }} />
        <div className={styles.historyAxis} aria-hidden="true">
          <span>{formatTime.format(start)}</span>
          <span>{formatTime.format(Date.parse(data.to) - step)}</span>
        </div>
      </div>
    </div>
    <p className={styles.historyDetail} id={detailId} aria-live="polite">
      {selectedTime === undefined ? "Выберите интервал на графике."
        : `${formatTime.format(selectedTime)} · ${selected
          ? `${formatPercent.format(selected.successful / selectedTotal)} · ${selectedTotal} ${checkForms[plural.select(selectedTotal)] ?? "проверок"}`
          : "без результатов"}`}
    </p>
  </>;
}
