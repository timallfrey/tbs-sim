import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { BenchInfo } from "../api/types";

/**
 * Polls the bench sim's status (PoC only): what tbs-sim is running. Not
 * available on a real PLC, where the bench page and strip don't show.
 */
export function useBench(everyMs = 3000): [BenchInfo | null, () => void] {
  const [info, setInfo] = useState<BenchInfo | null>(null);
  const load = useCallback(() => {
    api
      .bench()
      .then(setInfo)
      .catch(() => setInfo({ available: false }));
  }, []);
  useEffect(() => {
    load();
    const t = setInterval(load, everyMs);
    return () => clearInterval(t);
  }, [load, everyMs]);
  return [info, load];
}

/** h:mm of plant time, e.g. "2 h 10" or "45 min". */
export function plantDur(s: number): string {
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} min`;
  return `${Math.floor(m / 60)} h ${String(m % 60).padStart(2, "0")}`;
}
