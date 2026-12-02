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
  fill = false,
  xLabel = "CH₄ %",
}: {
  info: CowardInfo;
  trails: Trail[];
  ch4Max: number;
  width?: number;
  height?: number;
  selected?: string | null;
  onSelect?: (id: string) => void;
  maxHeight?: number;
  /** Drawn at exactly width × height pixels (the caller sized it to fit). */
  fill?: boolean;
  /** x axis: methane (Coward) or total combustibles (combined diagram). */
  xLabel?: string;
}) {
  const o2Max = 22;
  const s = cowardScale(width, height, ch4Max, o2Max);
  const poly = (pts: { ch4_pct: number; o2_pct: number }[]) => pts.map((p) => `${s.x(p.ch4_pct)},${s.y(p.o2_pct)}`).join(" ");
  const clip = `coward-clip-${ch4Max}`;
  const labels = placeLabels(
    trails.flatMap((tr) => {
      const valid = tr.pts.filter((p) => p.valid);
      const last = valid[valid.length - 1];
      return last ? [{ id: tr.id, x: s.x(last.ch4), y: s.y(last.o2), zone: last.zone, text: labelText(tr.id, last.ch4, ch4Max) }] : [];
    }),
    selected,
    { x0: s.x(0), y0: s.y(o2Max), x1: s.x(ch4Max), y1: s.y(0) },
  );

  return (
    <svg
      viewBox={`0 0 ${width} ${height}`}
      width="100%"
      // Scale with the panel, but never taller than the screen allows (or so
      // large the text balloons on wide monitors); centred when capped.
      style={
        fill
          ? { display: "block", width, height, margin: "0 auto" }
          : {
              display: "block",
              margin: "0 auto",
              maxHeight: `min(${maxHeight}px, 70vh)`,
              maxWidth: `calc(min(${maxHeight}px, 70vh) * ${(width / height).toFixed(4)})`,
            }
      }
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
        {xLabel}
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
                <ProjectionLabel
                  text={`${tr.id} explosive in ~${p.etaH < 1 ? `${Math.round(p.etaH * 60)} min` : `${p.etaH.toFixed(1)} h`}`}
                  from={{ x: s.x(p.from.ch4_pct), y: s.y(p.from.o2_pct) }}
                  to={{ x: s.x(p.to.ch4_pct), y: s.y(p.to.o2_pct) }}
                  area={{ x0: s.x(0), x1: s.x(ch4Max) }}
                />
                <title>{`${tr.id} projected to enter the explosive zone in about ${p.etaH.toFixed(1)} h (straight-line trend)`}</title>
              </g>
            );
          })}
        {trails.map((tr) => {
          const valid = tr.pts.filter((p) => p.valid);
          if (!valid.length) return null;
          const last = valid[valid.length - 1];
          const spot = labels.get(tr.id) ?? (selected === tr.id ? SPOTS[0] : undefined);
          const dim = selected && selected !== tr.id;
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
              {spot && (
                <text x={s.x(Math.min(last.ch4, ch4Max)) + spot.dx} y={s.y(last.o2) + spot.dy} textAnchor={spot.anchor} style={{ fill: "var(--text)" }}>
                  {labelText(tr.id, last.ch4, ch4Max)}
                </text>
              )}
            </g>
          );
        })}
      </g>
    </svg>
  );
}

/**
 * A projection's label, kept inside the plot: past the arrow's tip if it
 * fits, else before its start, else centred under the arrow.
 */
function ProjectionLabel({ text, from, to, area }: { text: string; from: { x: number; y: number }; to: { x: number; y: number }; area: { x0: number; x1: number } }) {
  const w = text.length * 6.6 + 2;
  const right = to.x >= from.x;
  const tip = { x: to.x + (right ? 12 : -12), anchor: right ? "start" : "end" } as const;
  const tail = { x: from.x + (right ? -10 : 10), anchor: right ? "end" : "start" } as const;
  const fits = (o: { x: number; anchor: "start" | "end" }) => (o.anchor === "start" ? o.x + w <= area.x1 : o.x - w >= area.x0);
  const o = fits(tip) ? { ...tip, y: to.y + 4 } : fits(tail) ? { ...tail, y: from.y + 4 } : { x: Math.min(Math.max((from.x + to.x) / 2, area.x0 + w / 2), area.x1 - w / 2), anchor: "middle" as const, y: Math.max(from.y, to.y) + 18 };
  return (
    <text x={o.x} y={o.y} textAnchor={o.anchor} style={{ fill: ZONE_COLOR.explosive, fontWeight: 600 }}>
      {text}
    </text>
  );
}

/** A trail's label: its ID, plus the true CH4 when the point is off the scale. */
function labelText(id: string, ch4: number, ch4Max: number) {
  return ch4 >= ch4Max * 0.98 ? `${id} → ${ch4.toFixed(0)} %` : id;
}

export interface LabelSpot {
  dx: number;
  dy: number;
  anchor: "start" | "end" | "middle";
}

/** Where a label may go relative to its point, in order of preference. */
const SPOTS: LabelSpot[] = [
  { dx: 8, dy: -7, anchor: "start" }, // above right
  { dx: -8, dy: -7, anchor: "end" }, // above left
  { dx: 8, dy: 15, anchor: "start" }, // below right
  { dx: -8, dy: 15, anchor: "end" }, // below left
  { dx: 0, dy: -11, anchor: "middle" }, // above
  { dx: 0, dy: 20, anchor: "middle" }, // below
];

const ZONE_RANK: Record<string, number> = { explosive: 0, "fuel-rich": 1, "fuel-lean": 2, "not-explosive": 3, unknown: 4 };

export type Box = { x0: number; y0: number; x1: number; y1: number };
const overlaps = (a: Box, b: Box) => a.x0 < b.x1 && b.x0 < a.x1 && a.y0 < b.y1 && b.y0 < a.y1;

/**
 * Places trail labels (pixel positions of each trail's latest point):
 * each label takes the first spot around its point that clears every
 * point marker and every label already placed; if none does, it's left
 * off (it shows when the point is selected). The most dangerous zones are
 * placed first, so they keep their labels.
 */
export function placeLabels<T extends { id: string; x: number; y: number; zone: string; text: string }>(
  items: T[],
  selected: string | null | undefined,
  area: Box,
): Map<string, LabelSpot> {
  const markers: Box[] = items.map((it) => ({ x0: it.x - 6, y0: it.y - 6, x1: it.x + 6, y1: it.y + 6 }));
  const placed: Box[] = [];
  const out = new Map<string, LabelSpot>();
  const order = [...items].sort((a, b) => (a.id === selected ? -1 : b.id === selected ? 1 : (ZONE_RANK[a.zone] ?? 4) - (ZONE_RANK[b.zone] ?? 4)));
  for (const it of order) {
    const w = it.text.length * 6.6 + 2;
    for (const sp of SPOTS) {
      const tx = it.x + sp.dx;
      const ty = it.y + sp.dy;
      const x0 = sp.anchor === "start" ? tx : sp.anchor === "end" ? tx - w : tx - w / 2;
      const box = { x0, y0: ty - 10, x1: x0 + w, y1: ty + 2 };
      const inside = box.x0 >= area.x0 - 4 && box.x1 <= area.x1 + 4 && box.y0 >= area.y0 - 4 && box.y1 <= area.y1 + 4;
      if (!inside || placed.some((b) => overlaps(b, box)) || markers.some((m, i) => items[i].id !== it.id && overlaps(m, box))) continue;
      placed.push(box);
      out.set(it.id, sp);
      break;
    }
  }
  return out;
}
