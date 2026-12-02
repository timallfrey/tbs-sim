import { X } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { api } from "../api/client";
import type { GasKey, LabResultView } from "../api/types";
import { fmtAge, fmtDateTime, fmtGas, GAS_KEYS, GAS_LABEL, GAS_UNIT, ZONE_HELP } from "../lib/format";
import { useAuth } from "../live/AuthContext";
import { useLive, usePlcNow } from "../live/LiveContext";
import { useValues } from "../live/useValues";
import { annunciated } from "../live/store";
import { AlarmTable } from "./AlarmTable";
import { CowardChart, type Trail } from "./CowardChart";
import { TrendChart, type LabMark } from "./TrendChart";
import { LabResultCard } from "./LabResults";
import { LastResortSection } from "./LastResort";
import { Age, GasTags, Segmented, ZoneChip } from "./ui";

const WINDOWS = [
  { value: 3600, label: "1 h" },
  { value: 6 * 3600, label: "6 h" },
  { value: 24 * 3600, label: "24 h" },
];

/** Everything about one point: latest values with provenance and ages, trends, explosibility trail, tube health. */
export function PointDrawer({ id, onClose }: { id: string; onClose: () => void }) {
  const live = useLive();
  const now = usePlcNow();
  const [windowS, setWindowS] = useState(6 * 3600);
  const [lab, setLab] = useState<LabResultView[]>([]);
  const { canControl } = useAuth();
  const nav = useNavigate();
  useEffect(() => {
    api.pointLab(id).then(setLab).catch(() => setLab([]));
  }, [id]);
  const labMarks = (g: GasKey): LabMark[] =>
    lab.filter((r) => r.gases[g] !== undefined).map((r) => ({ t: Date.parse(r.filled_at ?? r.analysed_at), v: r.gases[g], id: r.sample_id, source: r.source }));
  const { values, error, from, to } = useValues(id, windowS);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const p = live.state?.points.find((x) => x.id === id);
  const cp = live.config?.site.points.find((x) => x.id === id);
  const bank = live.state?.banks.find((b) => b.id === p?.bank);
  const latest = p?.latest ?? null;

  const trail: Trail[] = useMemo(() => {
    const pts = values
      .filter((v) => v.gases.ch4_pct && v.gases.o2_pct)
      .map((v) => ({ t: Date.parse(v.time), ch4: v.gases.ch4_pct!.value, o2: v.gases.o2_pct!.value, valid: v.valid, zone: v.coward_zone }))
      .reverse();
    const t = live.state?.points.find((x) => x.id === id)?.trajectory;
    const projection = t?.enters_explosive ? { from: t.from, to: t.to, etaH: (t.eta_ns ?? 0) / 3.6e12 } : undefined;
    return [{ id, pts, projection }];
  }, [values, id, live.state]);
  const maxCH4 = Math.max(0, ...trail[0].pts.map((p) => p.ch4));

  const series = (g: GasKey) =>
    values
      .filter((v) => v.gases[g])
      .map((v) => ({ t: Date.parse(v.time), v: v.gases[g]!.value, valid: v.valid, overRange: v.gases[g]!.over_range }));

  if (!p) return null;
  const sampledAgo = latest && now != null ? (now - Date.parse(latest.time)) / 1000 : null;

  return (
    <>
      <div className="drawer-backdrop" onClick={onClose} />
      <aside className="drawer" aria-label={`Point ${id}`}>
        <div className="drawer-head">
          <div style={{ flex: 1 }}>
            <h2>
              {p.id} · {p.name}
            </h2>
            <div className="muted">
              Bank {p.bank}
              {cp?.description ? ` · ${cp.description}` : ""}
              {!p.enabled && " · disabled"}
              {bank?.current_point === id && <strong style={{ color: "var(--accent)" }}> · sampling now ({bank.step})</strong>}
            </div>
          </div>
          <ZoneChip zone={latest?.coward_zone} />
          <button className="icon-btn" onClick={onClose} aria-label="Close">
            <X size={18} />
          </button>
        </div>

        <div className="drawer-body">
          {(() => {
            const mine = live.alarms.filter((a) => a.point === id);
            if (!mine.length) return null;
            const shown = annunciated(mine, now ?? Date.now());
            return (
              <section>
                <h3>
                  Alarms ({shown.length}
                  {mine.length > shown.length ? ` + ${mine.length - shown.length} shelved/suppressed` : ""})
                </h3>
                <AlarmTable alarms={mine} now={now ?? Date.now()} showPoint={false} />
              </section>
            );
          })()}
          <section>
            <h3>Latest reading</h3>
            {latest ? (
              <>
                <div className="values">
                  {GAS_KEYS.map((g) => {
                    const v = latest.gases[g];
                    return (
                      <div key={g} className="value-card">
                        <div className="muted">
                          {GAS_LABEL[g]} <span className="faint">{GAS_UNIT[g]}</span>
                        </div>
                        <div className="v num">
                          {v?.over_range ? "≥" : ""}
                          {fmtGas(g, v?.value)}
                        </div>
                        <div className="src">{v ? <GasTags g={v} /> : <span className="faint">no usable value</span>}</div>
                      </div>
                    );
                  })}
                </div>
                <dl className="kv" style={{ marginTop: 10 }}>
                  <dt>Reading age</dt>
                  <dd>
                    <Age time={latest.time} now={now} revisitS={p.revisit_s} /> <span className="faint">(analysed {fmtDateTime(latest.time)}</span>
                    {p.revisit_s ? <span className="faint">, sampled about every {fmtAge(p.revisit_s)})</span> : <span className="faint">)</span>}
                  </dd>
                  <dt>Gas age</dt>
                  <dd>
                    {latest.gas_age_s != null ? (
                      <>
                        {fmtAge(latest.gas_age_s)}{" "}
                        <span className="faint">
                          (the gas left the point about {fmtAge(latest.gas_age_s + (sampledAgo ?? 0))} ago)
                        </span>
                      </>
                    ) : (
                      "unknown"
                    )}
                  </dd>
                  <dt>Validity</dt>
                  <dd>{latest.valid ? "valid" : <span style={{ color: "var(--warn)" }}>invalid (flow or analyser fault during the read window)</span>}</dd>
                  <dt>Explosibility</dt>
                  <dd>
                    {ZONE_HELP[latest.coward_zone]} <span className="faint">CH₄–air only; H₂ and CO not included.</span>
                  </dd>
                </dl>
              </>
            ) : (
              <div className="muted">Not sampled yet.</div>
            )}
          </section>

          {latest?.indicators && Object.keys(latest.indicators).length > 0 && (
            <section>
              <h3>Fire indicators</h3>
              <div className="indicators">
                {(
                  [
                    ["graham", "Graham's ratio", 2],
                    ["young", "Young's ratio", 1],
                    ["co_co2", "CO/CO₂ ratio", 2],
                    ["o2_deficiency", "O₂ deficiency %", 2],
                  ] as const
                ).map(([k, label, dp]) => {
                  const ind = latest.indicators![k];
                  return (
                    <div key={k} className="value-card" title={ind?.note}>
                      <div className="muted">{label}</div>
                      <div className="v num" style={{ fontSize: 18 }}>
                        {!ind ? "—" : ind.valid ? ind.value.toFixed(dp) : <span className="faint">n/a</span>}
                      </div>
                      <div className="src">{ind && !ind.valid ? ind.note : ind?.note}</div>
                    </div>
                  );
                })}
              </div>
              {p.trajectory?.valid && (
                <p className={p.trajectory.enters_explosive ? "" : "faint"} style={p.trajectory.enters_explosive ? { color: "var(--bad)", fontWeight: 600 } : undefined}>
                  Trend: CH₄ {p.trajectory.ch4_per_hour >= 0 ? "+" : ""}
                  {p.trajectory.ch4_per_hour.toFixed(2)} %/h, O₂ {p.trajectory.o2_per_hour >= 0 ? "+" : ""}
                  {p.trajectory.o2_per_hour.toFixed(2)} %/h
                  {p.trajectory.enters_explosive
                    ? `: projected to enter the explosive zone in about ${((p.trajectory.eta_ns ?? 0) / 3.6e12).toFixed(1)} h`
                    : ": not heading into the explosive zone within the alarm horizon"}
                </p>
              )}
            </section>
          )}

          <section>
            <h3 style={{ display: "flex", alignItems: "center", gap: 10 }}>
              Trends <Segmented options={WINDOWS} value={windowS} onChange={setWindowS} />
            </h3>
            {error && <div style={{ color: "var(--bad)" }}>{error}</div>}
            {GAS_KEYS.map((g) => (
              <TrendChart key={g} label={GAS_LABEL[g]} unit={GAS_UNIT[g]} data={series(g)} from={from} to={to} lab={labMarks(g)} />
            ))}
          </section>

          <section>
            <h3>Explosibility trail ({WINDOWS.find((w) => w.value === windowS)?.label})</h3>
            {live.coward ? (
              <CowardChart info={live.coward} trails={trail} ch4Max={maxCH4 > 20 ? 100 : 20} selected={id} width={600} height={380} />
            ) : (
              <div className="muted">Loading…</div>
            )}
          </section>

          <section>
            <h3 style={{ display: "flex", alignItems: "center", gap: 10 }}>
              Lab and GC results
              <span className="spacer" style={{ flex: 1 }} />
              <button
                className="btn"
                disabled={!canControl("operator")}
                onClick={() =>
                  api
                    .requestSample(id, "bag", "")
                    .then((smp) => nav(`/samples?sample=${encodeURIComponent(smp.id)}`))
                    .catch((e) => window.alert((e as Error).message))
                }
              >
                Bag sample…
              </button>
            </h3>
            {lab.length ? (
              <>
                <LabResultCard r={lab[0]} />
                {lab.slice(1, 6).map((r) => (
                  <div key={r.id} className="muted num">
                    {r.sample_id} · {fmtDateTime(r.analysed_at)} · {r.indicators.explosibility.label}
                  </div>
                ))}
                <p className="faint">◆ on the trends: lab and GC values, plotted at the time the sample was taken.</p>
              </>
            ) : (
              <p className="muted">No lab or GC results for this point.</p>
            )}
          </section>
          {p.last_resort && <LastResortSection point={p.id} lr={p.last_resort} />}
          <section>
            <h3>Tube</h3>
            <dl className="kv">
              <dt>Status</dt>
              <dd>{p.tube_fault ? <span style={{ color: "var(--bad)" }}>Fault: {p.tube_fault_code} (latched)</span> : "OK"}</dd>
              <dt>Purge flow</dt>
              <dd className="num">{p.purge_flow_lpm.toFixed(2)} L/min</dd>
              <dt>Vacuum</dt>
              <dd className="num">{p.purge_vacuum_kpa.toFixed(1)} kPa</dd>
              {cp && (
                <>
                  <dt>Tube</dt>
                  <dd className="num">
                    {(cp.tube.length_m / 1000).toFixed(2)} km, {cp.tube.bore_mm} mm bore
                  </dd>
                </>
              )}
              <dt>Transit now</dt>
              <dd>{p.gas_age_s != null ? fmtAge(p.gas_age_s) : "no flow"}</dd>
            </dl>
          </section>
        </div>
      </aside>
    </>
  );
}
