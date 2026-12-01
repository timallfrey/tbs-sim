import { useMemo, useState } from "react";
import { useFitHeight, useSize } from "../lib/useFit";
import { CowardChart, type Trail } from "../components/CowardChart";
import { Segmented, usePointParam, ZoneChip } from "../components/ui";
import { fmtGas, ZONE_COLOR, ZONE_HELP, ZONE_LABEL } from "../lib/format";
import { useLive } from "../live/LiveContext";
import { useValues } from "../live/useValues";
import type { CowardZone } from "../api/types";

const WINDOWS = [
  { value: 3600, label: "1 h" },
  { value: 6 * 3600, label: "6 h" },
  { value: 24 * 3600, label: "24 h" },
];

/** Builds per-point trails (oldest first) from values (newest first). */
export function buildTrails(values: { point_id: string; time: string; valid: boolean; coward_zone: CowardZone; gases: { ch4_pct?: { value: number }; o2_pct?: { value: number } } }[]): Trail[] {
  const by = new Map<string, Trail>();
  for (let i = values.length - 1; i >= 0; i--) {
    const v = values[i];
    if (!v.gases.ch4_pct || !v.gases.o2_pct) continue;
    let tr = by.get(v.point_id);
    if (!tr) by.set(v.point_id, (tr = { id: v.point_id, pts: [] }));
    tr.pts.push({ t: Date.parse(v.time), ch4: v.gases.ch4_pct.value, o2: v.gases.o2_pct.value, valid: v.valid, zone: v.coward_zone });
  }
  return [...by.values()];
}

export function Explosibility() {
  const live = useLive();
  const [selected, openPoint] = usePointParam();
  const [windowS, setWindowS] = useState(6 * 3600);
  const [scale, setScale] = useState(20);
  const [hideAir, setHideAir] = useState(true);
  const { values, error } = useValues(undefined, windowS);
  // Fit the page to the window: the chart takes whatever height is left.
  const [page, setPage] = useState<HTMLDivElement | null>(null);
  const [box, setBox] = useState<HTMLDivElement | null>(null);
  const fit = useFitHeight(page);
  const size = useSize(box);
  const projections = live.state?.points.filter((p) => p.trajectory?.enters_explosive) ?? [];
  const trails = useMemo(() => {
    const ts = buildTrails(values);
    for (const p of projections) {
      const t = p.trajectory!;
      const proj = { from: t.from, to: t.to, etaH: (t.eta_ns ?? 0) / 3.6e12 };
      const tr = ts.find((x) => x.id === p.id);
      if (tr) tr.projection = proj;
      else ts.push({ id: p.id, pts: [], projection: proj });
    }
    return ts;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [values, projections.map((p) => `${p.id}:${p.trajectory?.eta_ns}`).join()]);

  if (!live.coward || !live.state) return <div className="empty">Waiting for the server…</div>;
  // Points sitting at fresh air add clutter at the top-left; hide them unless asked.
  const shown = hideAir
    ? trails.filter((t) => {
        const last = t.pts[t.pts.length - 1];
        return last && (last.ch4 >= 0.25 || last.o2 < 20.5);
      })
    : trails;
  const pointsByZone = live.state.points.filter((p) => p.enabled && p.latest);

  return (
    <div className={`split ${fit ? "fit" : ""}`} ref={setPage} style={fit ? { height: fit } : undefined}>
      <div className="panel fit-col">
        <div className="panel-head">
          Coward diagram (methane in air)
          <Segmented options={WINDOWS} value={windowS} onChange={setWindowS} />
          <Segmented
            options={[
              { value: 20, label: "CH₄ 0–20 %" },
              { value: 100, label: "0–100 %" },
            ]}
            value={scale}
            onChange={setScale}
          />
          <label style={{ textTransform: "none", letterSpacing: 0, fontWeight: 400 }}>
            <input type="checkbox" checked={hideAir} onChange={(e) => setHideAir(e.target.checked)} /> hide fresh-air points
          </label>
        </div>
        <div className="panel-body fit-col">
          {error && <div style={{ color: "var(--bad)" }}>{error}</div>}
          <div className="fit-box" ref={setBox}>
            {size && size.w > 0 && (
              <CowardChart
                info={live.coward}
                trails={shown}
                ch4Max={scale}
                selected={selected}
                onSelect={openPoint}
                // Fill the box: never taller than square, never wider than 2.2:1.
                height={Math.min(size.h, size.w)}
                width={Math.min(size.w, Math.min(size.h, size.w) * 2.2)}
                fill
              />
            )}
          </div>
          <div className="legend" style={{ marginTop: 8 }}>
            {live.coward.zones
              .filter((z) => z.id !== "unknown")
              .map((z) => (
                <span key={z.id} title={z.description}>
                  <i style={{ background: ZONE_COLOR[z.id] }} />
                  {z.label}
                </span>
              ))}
            <span>Trails fade with age; click a point for detail.</span>
          </div>
          {projections.length > 0 && (
            <div style={{ color: "var(--bad)", fontWeight: 600, marginTop: 8 }}>
              Trending toward explosive:{" "}
              {projections.map((p) => `${p.id} (~${((p.trajectory!.eta_ns ?? 0) / 3.6e12).toFixed(1)} h)`).join(", ")}
            </div>
          )}
          <p className="faint" style={{ marginBottom: 0 }}>
            {live.coward.note} Dashed arrows are straight-line projections of recent readings. Triangle vertices are placeholders pending
            domain sign-off.
          </p>
        </div>
      </div>
      <div className="panel fit-scroll">
        <h2>Points by zone</h2>
        <table className="list">
          <thead>
            <tr>
              <th>Point</th>
              <th className="r">CH₄ %</th>
              <th className="r">O₂ %</th>
              <th>Zone</th>
              <th></th>
            </tr>
          </thead>
          <tbody>
            {pointsByZone
              .sort((a, b) => zoneRank(a.latest!.coward_zone) - zoneRank(b.latest!.coward_zone) || a.id.localeCompare(b.id))
              .map((p) => (
                <tr key={p.id} onClick={() => openPoint(p.id)} className={selected === p.id ? "selected" : ""} title={ZONE_HELP[p.latest!.coward_zone]}>
                  <td className="mono">{p.id}</td>
                  <td className="r num">{fmtGas("ch4_pct", p.latest!.gases.ch4_pct?.value)}</td>
                  <td className="r num">{fmtGas("o2_pct", p.latest!.gases.o2_pct?.value)}</td>
                  <td>
                    <ZoneChip zone={p.latest!.coward_zone} />
                  </td>
                  <td>{p.trajectory?.enters_explosive && <span className="tag bad">trending</span>}</td>
                </tr>
              ))}
          </tbody>
        </table>
        <p className="faint" style={{ padding: "0 14px" }}>
          {ZONE_LABEL["fuel-rich"]}: {ZONE_HELP["fuel-rich"]}
        </p>
      </div>
    </div>
  );
}

const RANK: Record<CowardZone, number> = { explosive: 0, "fuel-rich": 1, unknown: 2, "not-explosive": 3, "fuel-lean": 4 };
const zoneRank = (z: CowardZone) => RANK[z];
