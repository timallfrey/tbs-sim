import { useMemo } from "react";
import { fmtTime } from "../lib/format";

export interface TrendPoint {
  t: number; // ms
  v: number;
  valid: boolean;
  overRange?: boolean;
}

const W = 560;
const H = 120;
const M = { l: 44, r: 8, t: 18, b: 20 };

/** Nice tick values covering [lo, hi]. */
export function ticks(lo: number, hi: number, n = 4): number[] {
  if (!(hi > lo)) return [lo];
  const raw = (hi - lo) / n;
  const mag = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map((m) => m * mag).find((s) => s >= raw) ?? raw;
  const out: number[] = [];
  for (let v = Math.ceil(lo / step) * step; v <= hi + 1e-9; v += step) out.push(+v.toFixed(10));
  return out;
}

const MIN = 60_000;
const TIME_STEPS = [5, 10, 15, 30, 60, 120, 180, 360, 720, 1440].map((m) => m * MIN);

/** Round local-time ticks (e.g. every 30 min, on the half hour) across [from, to]. */
export function timeTicks(from: number, to: number, max = 6): number[] {
  const step = TIME_STEPS.find((s) => (to - from) / s <= max) ?? TIME_STEPS[TIME_STEPS.length - 1];
  const offset = -new Date(from).getTimezoneOffset() * MIN; // local time, incl. half-hour zones
  const out: number[] = [];
  for (let t = Math.ceil((from + offset) / step) * step - offset; t <= to; t += step) out.push(t);
  return out;
}

/** A single-gas trend over [from, to]. Invalid readings are hollow; over-range ones marked. */
/** A lab or GC result on a trend: plotted at fill time, marked as lab data. */
export interface LabMark {
  t: number; // fill time (ms)
  v: number;
  id: string; // sample ID
  source: string;
}

export function TrendChart({ label, unit, data, from, to, lab = [] }: { label: string; unit: string; data: TrendPoint[]; from: number; to: number; lab?: LabMark[] }) {
  const marks = lab.filter((m) => m.t >= from && m.t <= to);
  const { path, ys, sx, sy } = useMemo(() => {
    const vs = [...data.map((d) => d.v), ...marks.map((m) => m.v)];
    let lo = Math.min(0, ...vs);
    let hi = Math.max(...vs, lo + 1e-6);
    const pad = (hi - lo) * 0.1 || 1;
    hi += pad;
    if (lo < 0) lo -= pad;
    const sx = (t: number) => M.l + ((t - from) / (to - from)) * (W - M.l - M.r);
    const sy = (v: number) => H - M.b - ((v - lo) / (hi - lo)) * (H - M.t - M.b);
    const valid = data.filter((d) => d.valid).sort((a, b) => a.t - b.t);
    const path = valid.map((d, i) => `${i ? "L" : "M"}${sx(d.t).toFixed(1)},${sy(d.v).toFixed(1)}`).join("");
    return { path, ys: ticks(lo, hi), sx, sy };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [data, from, to, marks.length]);

  const xs = timeTicks(from, to).filter((t) => t > from && t < to);
  return (
    <svg viewBox={`0 0 ${W} ${H}`} width="100%" role="img" aria-label={`${label} trend`}>
      <text x={M.l + 4} y={12}>
        <tspan style={{ fill: "var(--text)", fontWeight: 600 }}>{label}</tspan> {unit}
      </text>
      {ys.map((v) => (
        <g key={v}>
          <line className="gridline" x1={M.l} x2={W - M.r} y1={sy(v)} y2={sy(v)} />
          <text x={M.l - 4} y={sy(v) + 4} textAnchor="end">
            {v}
          </text>
        </g>
      ))}
      {xs.map((t) => (
        <text key={t} x={sx(t)} y={H - 5} textAnchor="middle">
          {fmtTime(t).slice(0, 5)}
        </text>
      ))}
      <path d={path} fill="none" stroke="var(--accent)" strokeWidth={1.5} />
      {data.map((d) => (
        <circle
          key={d.t}
          cx={sx(d.t)}
          cy={sy(d.v)}
          r={d.valid ? 2 : 2.5}
          fill={d.valid ? (d.overRange ? "var(--bad)" : "var(--accent)") : "none"}
          stroke={d.valid ? "none" : "var(--muted)"}
        >
          <title>
            {fmtTime(d.t)}: {d.v}
            {d.overRange ? " (over range)" : ""}
            {d.valid ? "" : " (invalid reading)"}
          </title>
        </circle>
      ))}
      {!data.length && (
        <text x={W / 2} y={H / 2} textAnchor="middle">
          no readings in this window
        </text>
      )}
      {marks.map((m) => (
        <g key={m.id + m.t} className="lab-mark">
          <title>{`${m.source === "gc_direct" ? "GC" : "Lab"} ${m.id}: ${m.v} ${unit} (plotted at fill time)`}</title>
          <polygon points={`${sx(m.t)},${sy(m.v) - 5} ${sx(m.t) + 5},${sy(m.v)} ${sx(m.t)},${sy(m.v) + 5} ${sx(m.t) - 5},${sy(m.v)}`} />
        </g>
      ))}
    </svg>
  );
}
