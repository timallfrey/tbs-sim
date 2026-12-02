import type { BankState, MapPos, PointState, SiteConfig } from "../api/types";
import { freshness, ZONE_COLOR } from "../lib/format";

/**
 * 2D mine plan (PoC: polylines from config). Tube routes and sample points
 * are coloured by explosibility zone; tube faults show on the route at
 * once; each bank's "now sampling" point is ringed; stale readings fade.
 */
export function MineMap({
  config,
  points,
  banks,
  plcNow,
  selected,
  onSelect,
}: {
  config: SiteConfig;
  points: PointState[];
  banks: BankState[];
  plcNow: number | null;
  selected: string | null;
  onSelect: (id: string) => void;
}) {
  const map = config.site.map;
  if (!map) return <div className="empty">This site config has no map (site.map).</div>;
  const byId = new Map(points.map((p) => [p.id, p]));
  const sampling = new Set(banks.map((b) => b.current_point).filter(Boolean));
  const pad = 60;
  const line = (ps: MapPos[]) => ps.map((p) => `${p.x},${p.y}`).join(" ");
  const label = Math.max(map.width, map.height) / 90;

  return (
    <svg viewBox={`${-pad} ${-pad} ${map.width + 2 * pad} ${map.height + 2 * pad}`} width="100%" style={{ maxHeight: "72vh" }}>
      {map.roadways.map((r) => (
        <g key={r.name}>
          <polyline points={line(r.line)} fill="none" stroke="#2c3747" strokeWidth={label * 2.2} strokeLinecap="round" strokeLinejoin="round" />
          <text x={r.line[0].x} y={r.line[0].y - label * 1.6} style={{ fontSize: label * 1.1, fill: "var(--faint)" }}>
            {r.name}
          </text>
        </g>
      ))}

      {config.site.points.map((cp) => {
        const p = byId.get(cp.id);
        if (!p || !cp.map) return null;
        const route = cp.route?.length ? cp.route : map.surface ? [map.surface, cp.map] : null;
        if (!route) return null;
        const zone = p.latest?.coward_zone ?? "unknown";
        return (
          <polyline
            key={cp.id}
            points={line(route)}
            fill="none"
            stroke={p.tube_fault ? "var(--bad)" : p.enabled ? ZONE_COLOR[zone] : "var(--faint)"}
            strokeOpacity={p.tube_fault ? 0.9 : 0.35}
            strokeWidth={p.tube_fault ? label * 0.5 : label * 0.25}
            strokeDasharray={p.tube_fault ? `${label} ${label * 0.6}` : undefined}
          />
        );
      })}

      {map.surface && (
        <g>
          <rect x={map.surface.x - label * 2} y={map.surface.y - label * 1.4} width={label * 4} height={label * 2.8} fill="var(--panel-2)" stroke="var(--border)" />
          <text x={map.surface.x + label * 2.6} y={map.surface.y + label * 0.4} style={{ fontSize: label, fill: "var(--muted)" }}>
            Analyser room
          </text>
        </g>
      )}

      {config.site.points.map((cp) => {
        const p = byId.get(cp.id);
        if (!p || !cp.map) return null;
        const zone = p.latest?.coward_zone ?? "unknown";
        const age = p.latest && plcNow != null ? (plcNow - Date.parse(p.latest.time)) / 1000 : null;
        const f = freshness(age, p.revisit_s);
        const r = label * 0.9;
        return (
          <g key={cp.id} onClick={() => onSelect(cp.id)} style={{ cursor: "pointer" }} opacity={!p.enabled ? 0.35 : f === "stale" || f === "never" ? 0.45 : 1}>
            {sampling.has(cp.id) && (
              <circle cx={cp.map.x} cy={cp.map.y} r={r * 2} fill="none" stroke="var(--text)" strokeWidth={label * 0.18}>
                <animate attributeName="r" values={`${r * 1.5};${r * 2.4};${r * 1.5}`} dur="2s" repeatCount="indefinite" />
              </circle>
            )}
            {p.alarm && (
              <circle cx={cp.map.x} cy={cp.map.y} r={r * 1.45} fill="none" stroke={p.alarm === "warning" ? "var(--warn)" : "var(--bad)"} strokeWidth={label * 0.3}>
                <title>{`Active ${p.alarm}`}</title>
              </circle>
            )}
            {selected === cp.id && <circle cx={cp.map.x} cy={cp.map.y} r={r * 1.7} fill="none" stroke="var(--accent)" strokeWidth={label * 0.25} />}
            <circle cx={cp.map.x} cy={cp.map.y} r={r} fill={p.enabled ? ZONE_COLOR[zone] : "var(--faint)"} stroke="var(--bg)" strokeWidth={label * 0.15} />
            {p.tube_fault && (
              <text x={cp.map.x} y={cp.map.y + r * 0.45} textAnchor="middle" style={{ fontSize: r * 1.4, fill: "var(--bg)", fontWeight: 700 }}>
                ✕
              </text>
            )}
            <text x={cp.map.x} y={cp.map.y + r * 2.6} textAnchor="middle" style={{ fontSize: label, fill: "var(--text)" }}>
              {cp.id}
            </text>
            <title>
              {`${cp.id} ${cp.name}${p.tube_fault ? ` (tube fault: ${p.tube_fault_code})` : ""}${p.enabled ? "" : " (disabled)"}`}
            </title>
          </g>
        );
      })}
    </svg>
  );
}
