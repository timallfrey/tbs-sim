import { useEffect, useMemo, useState } from "react";
import { api } from "../api/client";
import type { PointValue, ReadingMsg } from "../api/types";
import { plcNowMs } from "./store";
import { useLive } from "./LiveContext";

const key = (v: PointValue) => `${v.point_id}|${v.time}`;

/**
 * History is fetched only up to the PLC clock (plus this slack, since the
 * clock is extrapolated between updates and a fast sim runs ahead of it).
 * Anything later was recorded on another timeline: an earlier sped-up sim
 * run, or before the PLC clock was set back. The server reports that as a
 * "clock" event; the readings stay in the historian.
 */
export const FUTURE_SLACK_MS = 3600_000;

/** Merge fetched history with live readings: deduplicated, newest first, within [from, ∞). */
export function mergeValues(fetched: PointValue[], live: ReadingMsg[], point: string | undefined, fromMs: number): PointValue[] {
  const seen = new Set<string>();
  const out: PointValue[] = [];
  const add = (v: PointValue | null) => {
    if (!v || (point && v.point_id !== point) || Date.parse(v.time) < fromMs) return;
    const k = key(v);
    if (seen.has(k)) return;
    seen.add(k);
    out.push(v);
  };
  live.forEach((r) => add(r.value));
  fetched.forEach(add);
  return out.sort((a, b) => Date.parse(b.time) - Date.parse(a.time));
}

/**
 * Reported values for one point (or all), over the last windowS seconds of
 * PLC time: fetched once, then kept current from the live feed.
 */
export function useValues(point: string | undefined, windowS: number) {
  const live = useLive();
  const [fetched, setFetched] = useState<PointValue[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const hasClock = live.state != null;

  useEffect(() => {
    const now = plcNowMs(live);
    if (now == null) return;
    let cancelled = false;
    setLoading(true);
    api
      .values({ point, from: new Date(now - windowS * 1000), to: new Date(now + FUTURE_SLACK_MS), limit: 10000 })
      .then((vs) => {
        if (!cancelled) {
          setFetched(vs);
          setError(null);
        }
      })
      .catch((e: Error) => !cancelled && setError(e.message))
      .finally(() => !cancelled && setLoading(false));
    return () => {
      cancelled = true;
    };
    // Refetch when the selection or window changes, or once the clock is known.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [point, windowS, hasClock]);

  const now = plcNowMs(live);
  const from = (now ?? Date.now()) - windowS * 1000;
  const values = useMemo(() => mergeValues(fetched, live.readings, point, from), [fetched, live.readings, point, Math.floor(from / 10000)]);
  return { values, error, loading, from, to: now ?? Date.now() };
}
