import type { BankState, CowardZone } from "../api/types";
import { Age, usePointParam, ZoneChip } from "../components/ui";
import { fmtAge, fmtTime, freshness, ZONE_COLOR, ZONE_LABEL } from "../lib/format";
import { useLive, usePlcNow } from "../live/LiveContext";

const STATE_LEVEL: Record<string, "ok" | "warn" | "bad"> = {
  Sampling: "ok",
  Holding: "warn",
  RestartPurge: "warn",
  RestartStabilise: "warn",
  Manual: "warn",
  Calibrating: "warn",
  BagSampling: "warn",
  GCSampling: "warn",
  Stopped: "warn",
  HazTrip: "bad",
  PumpInhibited: "bad",
  PowerLost: "bad",
};

const STATE_TEXT: Record<string, string> = {
  RestartPurge: "Restart: purging tubes",
  RestartStabilise: "Restart: analysers settling",
  HazTrip: "Tripped (hazardous power off)",
  PumpInhibited: "Sample pump inhibited",
  PowerLost: "Power lost",
};

function BankCard({ b }: { b: BankState }) {
  const live = useLive();
  const [, openPoint] = usePointParam();
  const analysers = live.state?.analysers.filter((a) => a.bank === b.id) ?? [];
  const cur = live.state?.points.find((p) => p.id === b.current_point);
  const level = STATE_LEVEL[b.state] ?? "warn";
  const degraded = analysers.some((a) => !a.comms_ok || a.status.includes("Fault"));
  return (
    <div className="panel">
      <div className="panel-head">
        <span style={{ color: "var(--text)" }}>{b.name || `Bank ${b.id}`}</span>
        <span className={`pill ${level}`}>
          <span className="dot" />
          {STATE_TEXT[b.state] ?? b.state}
        </span>
        {b.mode !== "Auto" && <span className="pill warn">{b.mode}</span>}
        {degraded && <span className="pill warn">Degraded</span>}
      </div>
      <div className="panel-body">
        <dl className="kv">
          <dt>Sampling</dt>
          <dd>
            {cur ? (
              <a href="#" onClick={(e) => (e.preventDefault(), openPoint(cur.id))}>
                {cur.id} {cur.name}
              </a>
            ) : (
              <span className="faint">—</span>
            )}{" "}
            {b.step !== "None" && (
              <span className="muted">
                · {b.step} {Math.floor(b.step_timer_ms / 1000)} s{b.reading_valid ? " · reading" : ""}
              </span>
            )}
          </dd>
          <dt>Next</dt>
          <dd>{b.next_points.join(", ") || <span className="faint">—</span>}</dd>
          <dt>Sample flow</dt>
          <dd className="num">
            {b.sample_flow_lpm.toFixed(2)} L/min · {b.sample_vacuum_kpa.toFixed(0)} kPa · pump {b.sample_pump_fb ? "running" : b.sample_pump_run ? "commanded, no feedback" : "off"}
          </dd>
          <dt>Cycles</dt>
          <dd className="num">{b.cycle_count}</dd>
          {b.mode !== "Auto" && (
            <>
              <dt>Auto-return</dt>
              <dd className="num">{fmtAge(b.manual_remaining_s)}</dd>
            </>
          )}
          <dt>Faults</dt>
          <dd style={{ color: b.faults.length ? "var(--bad)" : undefined }}>{b.faults.join(", ") || "none"}</dd>
          <dt>Analysers</dt>
          <dd>
            {analysers.map((a) => (
              <span key={a.id} className={`pill ${a.comms_ok && !a.status.includes("Fault") ? "ok" : "bad"}`} style={{ marginRight: 6 }} title={a.status.join(", ")}>
                <span className="dot" />
                {a.id} {a.range}
                {!a.comms_ok ? " · no comms" : a.status.includes("Fault") ? " · fault" : a.in_cal ? " · cal" : ""}
              </span>
            ))}
          </dd>
        </dl>
      </div>
    </div>
  );
}

export function Overview() {
  const live = useLive();
  const now = usePlcNow();
  const [, openPoint] = usePointParam();
  const s = live.state;
  if (!s) return <div className="empty">Waiting for the server…</div>;

  const enabled = s.points.filter((p) => p.enabled);
  const zones = new Map<CowardZone, number>();
  for (const p of enabled) {
    const z = p.latest?.coward_zone ?? "unknown";
    zones.set(z, (zones.get(z) ?? 0) + 1);
  }
  const faults = s.points.filter((p) => p.tube_fault);
  const staleAll = enabled.filter((p) => {
    const age = p.latest && now != null ? (now - Date.parse(p.latest.time)) / 1000 : null;
    const f = freshness(age, p.revisit_s);
    return f === "stale" || f === "never";
  });
  // Points in a bank that isn't sampling (trip, restart, inhibit, manual) are
  // explained by the bank's state: one line per bank, not one per point.
  const explained = new Map(s.banks.filter((b) => b.state !== "Sampling").map((b) => [b.id, b]));
  const stale = staleAll.filter((p) => !explained.has(p.bank));
  const staleByBank = [...explained.values()]
    .map((b) => ({ b, n: staleAll.filter((p) => p.bank === b.id).length }))
    .filter((x) => x.n > 0);
  const notable = enabled.filter((p) => p.latest && (p.latest.coward_zone === "explosive" || p.latest.coward_zone === "fuel-rich"));

  return (
    <>
      <div className="tiles">
        <div className="panel tile">
          <div className="label">Points sampling</div>
          <div className="value num">
            {enabled.length} <span className="faint" style={{ fontSize: 14 }}>of {s.points.length}</span>
          </div>
        </div>
        {(["explosive", "fuel-rich", "fuel-lean", "not-explosive", "unknown"] as CowardZone[]).map((z) => (
          <div key={z} className="panel tile">
            <div className="label">{ZONE_LABEL[z]}</div>
            <div className="value num" style={{ color: zones.get(z) ? ZONE_COLOR[z] : "var(--faint)" }}>
              {zones.get(z) ?? 0}
            </div>
          </div>
        ))}
        <div className="panel tile">
          <div className="label">Tube faults</div>
          <div className="value num" style={{ color: faults.length ? "var(--bad)" : "var(--faint)" }}>
            {faults.length}
          </div>
        </div>
        <div className="panel tile">
          <div className="label">Stale or never read</div>
          <div className="value num" style={{ color: stale.length ? "var(--warn)" : "var(--faint)" }}>
            {staleAll.length}
          </div>
        </div>
      </div>

      <div className="banks">
        {s.banks.map((b) => (
          <BankCard key={b.id} b={b} />
        ))}
      </div>

      <div className="split">
        <div className="panel">
          <h2>Recent events</h2>
          <ul className="events">
            {live.events.slice(0, 80).map((e, i) => (
              <li key={`${e.time}${i}`} className={e.severity}>
                <span className="num muted">{fmtTime(e.time)}</span>
                <span className="muted">{e.kind}</span>
                <span>
                  {e.bank_id ? `[${e.bank_id}] ` : ""}
                  {e.message}
                </span>
              </li>
            ))}
            {!live.events.length && <li className="muted">No events yet.</li>}
          </ul>
        </div>
        <div className="panel">
          <h2>Needs attention</h2>
          <div className="panel-body" style={{ display: "flex", flexDirection: "column", gap: 6 }}>
            {faults.map((p) => (
              <a key={`f${p.id}`} href="#" onClick={(e) => (e.preventDefault(), openPoint(p.id))} style={{ color: "var(--bad)" }}>
                {p.id} {p.name}: tube {p.tube_fault_code}
              </a>
            ))}
            {notable.map((p) => (
              <a key={`z${p.id}`} href="#" onClick={(e) => (e.preventDefault(), openPoint(p.id))}>
                {p.id} {p.name} <ZoneChip zone={p.latest?.coward_zone} />
              </a>
            ))}
            {staleByBank.map(({ b, n }) => (
              <span key={`b${b.id}`} className="muted">
                Bank {b.id}: {STATE_TEXT[b.state] ?? b.state}. {n} point{n > 1 ? "s" : ""} will be read again once it is sampling.
              </span>
            ))}
            {stale.map((p) => (
              <a key={`s${p.id}`} href="#" onClick={(e) => (e.preventDefault(), openPoint(p.id))} className="muted">
                {p.id} {p.name}: last reading <Age time={p.latest?.time} now={now} revisitS={p.revisit_s} />
              </a>
            ))}
            {!faults.length && !notable.length && !stale.length && !staleByBank.length && <span className="muted">Nothing right now.</span>}
          </div>
        </div>
      </div>
    </>
  );
}
