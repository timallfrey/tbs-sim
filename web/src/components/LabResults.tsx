import type { CowardInfo, LabResultView } from "../api/types";
import { fmtDateTime, ZONE_LABEL } from "../lib/format";
import { CowardChart } from "./CowardChart";

const GAS: [string, string, number][] = [
  ["h2_pct", "H2 %", 3],
  ["co_ppm", "CO ppm", 0],
  ["co2_pct", "CO2 %", 2],
  ["ch4_pct", "CH4 %", 2],
  ["o2_pct", "O2 %", 2],
  ["n2_pct", "N2 %", 2],
  ["c2h4_ppm", "C2H4 ppm", 1],
  ["c2h6_ppm", "C2H6 ppm", 1],
  ["ar_pct", "Ar %", 2],
];

const fmt = (v: number | undefined, d: number) => (v === undefined ? "—" : v.toFixed(d));
const ind = (i: { value: number; valid: boolean; note?: string }, d = 2) => (i.valid ? i.value.toFixed(d) : "—");

/**
 * Combined combustibles (CH4 + CO + H2) for one analysis: the mixture's own
 * explosive triangle and zones (from the server, the same geometry it
 * classified with), and the sample on it. Without H2 the title says so.
 */
export function CombinedChart({ r, width = 520, height = 320 }: { r: LabResultView; width?: number; height?: number }) {
  const e = r.indicators.explosibility;
  if (e.zone === "unknown" || !e.regions) return null;
  const info: CowardInfo = {
    triangle: e.triangle,
    regions: e.regions,
    fresh_air: { ch4_pct: 0, o2_pct: 20.95 },
    pure_methane: { ch4_pct: 100, o2_pct: 0 },
    zones: [],
    note: e.label,
  };
  const t = Date.parse(r.filled_at ?? r.analysed_at);
  const max = e.total_pct > 18 || e.triangle[1].ch4_pct > 18 ? 100 : 20;
  return (
    <figure className="combined">
      <figcaption>
        Combined combustibles: {e.label} · {ZONE_LABEL[e.zone]}
      </figcaption>
      <CowardChart
        info={info}
        trails={[{ id: r.sample_id, pts: [{ t, ch4: e.total_pct, o2: e.o2_pct, valid: true, zone: e.zone }] }]}
        ch4Max={max}
        width={width}
        height={height}
        xLabel="CH₄ + CO + H₂ %"
      />
    </figure>
  );
}

/** One lab or GC analysis: gases, the lab-only indicators, checks. */
export function LabResultCard({ r, chart = true }: { r: LabResultView; chart?: boolean }) {
  const i = r.indicators;
  return (
    <div className="lab-card">
      <div className="row">
        <b>{r.source === "gc_direct" ? "Direct GC" : "Lab"}</b>
        <span className="num">{r.sample_id}</span>
        {r.lab_id && <span className="muted">lab ID {r.lab_id}</span>}
        <span className="spacer" />
        <span className="muted">analysed {fmtDateTime(r.analysed_at)}</span>
      </div>
      <table className="list compact">
        <thead>
          <tr>
            {GAS.map(([k, l]) => (
              <th key={k}>{l}</th>
            ))}
          </tr>
        </thead>
        <tbody>
          <tr>
            {GAS.map(([k, , d]) => (
              <td key={k} className="num">
                {fmt(r.gases[k], d)}
              </td>
            ))}
          </tr>
        </tbody>
      </table>
      {!r.sum_ok && <div className="refusal">{r.sum_note}</div>}
      <dl className="kv">
        <dt>Combined combustibles</dt>
        <dd>
          {r.indicators.explosibility.total_pct.toFixed(2)} % · {ZONE_LABEL[i.explosibility.zone]}
          {!i.explosibility.h2_measured && <span className="tag warn" style={{ marginLeft: 6 }}>H2 not measured</span>}
        </dd>
        <dt>Graham's ratio</dt>
        <dd>
          {ind(i.graham)} <span className="faint">{i.graham.note}</span>
        </dd>
        <dt>C2H4</dt>
        <dd>
          {i.c2h4_present.valid ? (i.c2h4_present.value ? <span className="tag bad">present</span> : "not detected") : "—"}{" "}
          <span className="faint">{i.c2h4_present.note}</span>
        </dd>
        <dt>C2H4 / C2H6</dt>
        <dd>{ind(i.c2h4_c2h6)}</dd>
        <dt>H2 / CO</dt>
        <dd>{ind(i.h2_co)}</dd>
        {i.notes?.map((n) => (
          <dd key={n} className="faint" style={{ gridColumn: "1 / 3" }}>
            {n}
          </dd>
        ))}
      </dl>
      {r.cross_check.length > 0 && (
        <div>
          <div className="muted">Against the analysers at fill</div>
          <table className="list compact">
            <tbody>
              {r.cross_check.map((c) => (
                <tr key={c.gas} className={c.flagged ? "bad-row" : ""}>
                  <td>{c.gas}</td>
                  <td className="num">lab {c.lab}</td>
                  <td className="num">analyser {c.analyser.toFixed(2)}</td>
                  <td className="num">{c.flagged ? `differs by ${Math.abs(c.diff).toFixed(2)} (limit ${c.limit.toFixed(2)})` : "agrees"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {chart && <CombinedChart r={r} />}
    </div>
  );
}
