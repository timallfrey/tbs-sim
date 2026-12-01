import { useSearchParams } from "react-router-dom";
import type { CowardZone, GasKey, GasValue } from "../api/types";
import { fmtAge, fmtGas, freshness, ZONE_COLOR, ZONE_HELP, ZONE_LABEL } from "../lib/format";

export function ZoneChip({ zone }: { zone: CowardZone | undefined }) {
  const z = zone ?? "unknown";
  return (
    <span className="chip" style={{ color: ZONE_COLOR[z] }} title={ZONE_HELP[z]}>
      {ZONE_LABEL[z]}
    </span>
  );
}

/** Age of a timestamp against the PLC clock, coloured by how overdue it is. */
export function Age({ time, now, revisitS }: { time: string | null | undefined; now: number | null; revisitS?: number | null }) {
  if (!time || now == null) return <span className="fresh-never">never</span>;
  const age = (now - Date.parse(time)) / 1000;
  const f = freshness(age, revisitS ?? null);
  const title =
    f === "stale" ? "Stale: well past when this point should have been sampled again" : f === "due" ? "Overdue for a new reading" : undefined;
  return (
    <span className={`num fresh-${f}`} title={title}>
      {fmtAge(age)}
    </span>
  );
}

/** Source/quality tags for one reported gas value. */
export function GasTags({ g }: { g: GasValue }) {
  return (
    <>
      <span className="tag" title={`From ${g.analyser} (${g.source} range)`}>
        {g.source === "high" ? "HI" : g.source === "low" ? "LO" : g.analyser}
      </span>
      {g.degraded && (
        <span className="tag warn" title="Only one of the bank's two analysers was usable">
          degraded
        </span>
      )}
      {g.over_range && (
        <span className="tag bad" title="At the top of the analyser's range: the true value may be higher">
          over range
        </span>
      )}
      {g.cross_check_fail && (
        <span className="tag warn" title="Low and high range analysers disagree beyond tolerance">
          cross-check
        </span>
      )}
    </>
  );
}

/** A gas value for tables: value, ≥ when clamped, faint when missing. */
export function GasCell({ g, gas }: { g: GasValue | undefined; gas: GasKey }) {
  if (!g) return <span className="faint">—</span>;
  const marks = [g.degraded ? "degraded" : "", g.cross_check_fail ? "cross-check failed" : ""].filter(Boolean).join(", ");
  return (
    <span className="num" title={`${g.analyser} (${g.source})${marks ? ": " + marks : ""}`} style={g.degraded || g.cross_check_fail ? { color: "var(--warn)" } : undefined}>
      {g.over_range ? "≥" : ""}
      {fmtGas(gas, g.value)}
    </span>
  );
}

/** The point drawer is opened by ?point=ID on any page. */
export function usePointParam(): [string | null, (id: string | null) => void] {
  const [params, setParams] = useSearchParams();
  const set = (id: string | null) =>
    setParams(
      (p) => {
        const n = new URLSearchParams(p);
        if (id) n.set("point", id);
        else n.delete("point");
        return n;
      },
      { replace: false },
    );
  return [params.get("point"), set];
}

export function Segmented<T extends string | number>({
  options,
  value,
  onChange,
}: {
  options: { value: T; label: string }[];
  value: T;
  onChange: (v: T) => void;
}) {
  return (
    <span className="seg">
      {options.map((o) => (
        <button key={String(o.value)} className={o.value === value ? "on" : ""} onClick={() => onChange(o.value)}>
          {o.label}
        </button>
      ))}
    </span>
  );
}
