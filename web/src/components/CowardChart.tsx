import type { CowardInfo, CowardZone } from "../api/types";
import { fmtDateTime, ZONE_COLOR } from "../lib/format";
import { ticks } from "./TrendChart";

export interface TrailPoint {
  t: number;
  ch4: number;
  o2: number;
  valid: boolean;
  zone: CowardZone;
}

export interface Trail {
  id: string; // point ID
  pts: TrailPoint[]; // oldest first
  /** Straight-line projection, drawn when it enters the explosive zone. */
  projection?: { from: { ch4_pct: number; o2_pct: number }; to: { ch4_pct: number; o2_pct: number }; etaH: number };
}

const M = { l: 44, r: 16, t: 12, b: 34 };

/** Linear scale from Coward coordinates (CH4 %, O2 %) to SVG pixels. */
export function cowardScale(w: number, h: number, ch4Max: number, o2Max: number) {
  return {
    x: (ch4: number) => M.l + (Math.min(ch4, ch4Max) / ch4Max) * (w - M.l - M.r),
    y: (o2: number) => h - M.b - (Math.max(0, Math.min(o2, o2Max)) / o2Max) * (h - M.t - M.b),
  };
}

const REGION_OPACITY: Partial<Record<CowardZone, number>> = { "fuel-lean": 0.1, "fuel-rich": 0.16, explosive: 0.35 };

/**
 * Coward diagram for methane in air, drawn from the server's geometry (the
 * same constants calc classifies with), with each point's history trail.
 */
export function CowardChart({
  info,
  trails,
  ch4Max,
  width = 720,
  height = 460,
  selected,
  onSelect,
  maxHeight = 600,
}: {
  info: CowardInfo;
  trails: Trail[];
  ch4Max: number;
  width?: number;
  height?: number;
  selected?: string | null;
  onSelect?: (id: string) => void;
  maxHeight?: number;
}) {
  const o2Max = 22;
  const s = cowardScale(width, height, ch4Max, o2Max);
  const poly = (pts: { ch4_pct: number; o2_pct: number }[]) => pts.map((p) => `${s.x(p.ch4_pct)},${s.y(p.o2_pct)}`).join(" ");
  const clip = `coward-clip-${ch4Max}`;

  return (
    <svg
      viewBox={`0 0 ${width} ${height}`}
      width="100%"
      // Scale with the panel, but never taller than the screen allows (or so
      // large the text balloons on wide monitors); centred when capped.
      style={{
        display: "block",
        margin: "0 auto",
        maxHeight: `min(${maxHeight}px, 70vh)`,
        maxWidth: `calc(min(${maxHeight}px, 70vh) * ${(width / height).toFixed(4)})`,
      }}
      role="img"
      aria-label="Coward explosibility diagram"
    >
      <defs>
        <clipPath id={clip}>
          <rect x={M.l} y={M.t} width={width - M.l - M.r} height={height - M.t - M.b} />
        </clipPath>
      </defs>
      {ticks(0, ch4Max, ch4Max > 30 ? 10 : 10).map((v) => (
        <g key={`x${v}`}>
          <line className="gridline" x1={s.x(v)} x2={s.x(v)} y1={M.t} y2={height - M.b} />
          <text x={s.x(v)} y={height - M.b + 14} textAnchor="middle">
            {v}
          </text>
        </g>
      ))}
      {ticks(0, o2Max, 11).map((v) => (
        <g key={`y${v}`}>
          <line className="gridline" x1={M.l} x2={width - M.r} y1={s.y(v)} y2={s.y(v)} />
          <text x={M.l - 6} y={s.y(v) + 4} textAnchor="end">
            {v}
          </text>
        </g>
      ))}
      <text x={(width + M.l) / 2} y={height - 4} textAnchor="middle">
        CH₄ %
      </text>
      <text x={12} y={(height - M.b) / 2} textAnchor="middle" transform={`rotate(-90 12 ${(height - M.b) / 2})`}>
        O₂ %
      </text>

      <g clipPath={`url(#${clip})`}>
        {(["fuel-lean", "fuel-rich", "explosive"] as CowardZone[]).map((z) =>
          info.regions[z] ? (
            <polygon key={z} points={poly(info.regions[z]!)} fill={ZONE_COLOR[z]} fillOpacity={REGION_OPACITY[z]} stroke="none" />
          ) : null,
        )}
        <line
          x1={s.x(info.fresh_air.ch4_pct)}
          y1={s.y(info.fresh_air.o2_pct)}
          x2={s.x(info.pure_methane.ch4_pct)}
          y2={s.y(info.pure_methane.o2_pct)}
          stroke="var(--muted)"
          strokeDasharray="4 4"
        />
        <polygon points={poly(info.triangle)} fill="none" stroke={ZONE_COLOR.explosive} strokeWidth={1.5} />

        <defs>
          <marker id="proj-arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
            <path d="M0,0 L10,5 L0,10 z" fill={ZONE_COLOR.explosive} />
          </marker>
        </defs>
        {trails
          .filter((tr) => tr.projection)
          .map((tr) => {
            const p = tr.projection!;
            return (
              <g key={`proj-${tr.id}`}>
                <line
                  x1={s.x(p.from.ch4_pct)}
                  y1={s.y(p.from.o2_pct)}
                  x2={s.x(p.to.ch4_pct)}
                  y2={s.y(p.to.o2_pct)}
                  stroke={ZONE_COLOR.explosive}
                  strokeWidth={2}
                  strokeDasharray="6 4"
                  markerEnd="url(#proj-arrow)"
                />
                <text x={s.x(p.from.ch4_pct) - 8} y={s.y(p.from.o2_pct) + 22} textAnchor="end" style={{ fill: ZONE_COLOR.explosive, fontWeight: 600 }}>
                  {tr.id} explosive in ~{p.etaH < 1 ? `${Math.round(p.etaH * 60)} min` : `${p.etaH.toFixed(1)} h`}
                </text>
                <title>{`${tr.id} projected to enter the explosive zone in about ${p.etaH.toFixed(1)} h (straight-line trend)`}</title>
              </g>
            );
          })}
        {placeLabels(trails, s, ch4Max).map(({ tr, showLabel }) => {
          const valid = tr.pts.filter((p) => p.valid);
          if (!valid.length) return null;
          const last = valid[valid.length - 1];
          const dim = selected && selected !== tr.id;
          const offScale = last.ch4 >= ch4Max * 0.98;
          const t0 = valid[0].t;
          const span = Math.max(1, last.t - t0);
          return (
            <g key={tr.id} opacity={dim ? 0.25 : 1} style={{ cursor: onSelect ? "pointer" : undefined }} onClick={() => onSelect?.(tr.id)}>
              {valid.length > 1 && (
                <polyline
                  points={valid.map((p) => `${s.x(p.ch4)},${s.y(p.o2)}`).join(" ")}
                  fill="none"
                  stroke="var(--text)"
                  strokeOpacity={0.35}
                  strokeWidth={selected === tr.id ? 2 : 1}
                />
              )}
              {valid.slice(0, -1).map((p) => (
                <circle key={p.t} cx={s.x(p.ch4)} cy={s.y(p.o2)} r={2} fill={ZONE_COLOR[p.zone]} opacity={0.25 + (0.6 * (p.t - t0)) / span}>
                  <title>{`${tr.id} ${fmtDateTime(p.t)}: CH₄ ${p.ch4.toFixed(2)} %, O₂ ${p.o2.toFixed(2)} %`}</title>
                </circle>
              ))}
              <circle cx={s.x(last.ch4)} cy={s.y(last.o2)} r={selected === tr.id ? 7 : 5} fill={ZONE_COLOR[last.zone]} stroke="var(--bg)" strokeWidth={1.5}>
                <title>{`${tr.id} latest ${fmtDateTime(last.t)}: CH₄ ${last.ch4.toFixed(2)} %, O₂ ${last.o2.toFixed(2)} %`}</title>
              </circle>
              {(showLabel || selected === tr.id) && (
                <text x={s.x(last.ch4) + (offScale ? -8 : 8)} y={s.y(last.o2) - 7} textAnchor={offScale ? "end" : "start"} style={{ fill: "var(--text)" }}>
                  {tr.id}
                  {offScale ? ` → ${last.ch4.toFixed(0)} %` : ""}
                </text>
              )}
            </g>
          );
        })}
      </g>
    </svg>
  );
}

/** Decide which trail labels to draw: skip any that would overlap one already placed. */
function placeLabels(trails: Trail[], s: { x: (v: number) => number; y: (v: number) => number }, ch4Max: number) {
  const placed: { x: number; y: number }[] = [];
  return trails.map((tr) => {
    const valid = tr.pts.filter((p) => p.valid);
    const last = valid[valid.length - 1];
    if (!last) return { tr, showLabel: false };
    const x = s.x(Math.min(last.ch4, ch4Max));
    const y = s.y(last.o2);
    const clash = placed.some((p) => Math.abs(p.x - x) < 34 && Math.abs(p.y - y) < 13);
    if (!clash) placed.push({ x, y });
    return { tr, showLabel: !clash };
  });
}
