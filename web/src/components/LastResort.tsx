import { useState } from "react";
import { api } from "../api/client";
import type { PointLRState } from "../api/types";
import { fmtDateTime } from "../lib/format";
import { useAuth } from "../live/AuthContext";

const GAS: Record<string, string> = { CO: "CO high-high", CH4: "CH4 high-high", O2: "O2 low-low" };

/**
 * A point's last-resort limits (PLAN.md §19 layer 1): what the PLC enforces
 * for this point, read only (they change only with a config package), and
 * whether one is latched. A latch clears in the PLC once the reading is
 * back past its hysteresis, or here by a Technician (PIN and reason; a
 * limit still exceeded trips again at the point's next reading).
 */
export function LastResortSection({ point, lr }: { point: string; lr: PointLRState }) {
  const { canControl, controlBlock, askPin } = useAuth();
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const latched = lr.active.length > 0;

  const clear = async () => {
    const reason = window.prompt(`Why clear the last-resort latch on ${point}? (If the gas is still beyond the limit it trips again at the next reading.)`);
    if (!reason?.trim()) return;
    const pin = await askPin(`Clear the last-resort latch on ${point}`);
    if (!pin) return;
    try {
      const res = await api.command({ code: "ClearLastResort", point, reason, pin });
      setMsg({ ok: res.accepted, text: res.accepted ? "Cleared in the PLC." : res.message });
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };

  return (
    <section>
      <h3>Last-resort limits (PLC)</h3>
      {lr.enabled ? (
        <dl className="kv">
          <dt>Class</dt>
          <dd>{lr.class ?? "–"}</dd>
          {lr.co_ppm != null && (
            <>
              <dt>CO high-high</dt>
              <dd className="num">≥ {lr.co_ppm} ppm</dd>
            </>
          )}
          {lr.ch4_pct != null && (
            <>
              <dt>CH4 high-high</dt>
              <dd className="num">≥ {lr.ch4_pct} %</dd>
            </>
          )}
          {lr.o2_pct != null && (
            <>
              <dt>O2 low-low</dt>
              <dd className="num">≤ {lr.o2_pct} %</dd>
            </>
          )}
          <dt>State</dt>
          <dd>
            {latched ? (
              <span className="sev critical">LATCHED: {lr.active.map((g) => GAS[g]).join(", ")}</span>
            ) : (
              "normal"
            )}
          </dd>
          {lr.tripped_at && (
            <>
              <dt>Last trip</dt>
              <dd className="num">
                {fmtDateTime(lr.tripped_at)} · {(lr.trip_gases ?? []).map((g) => GAS[g] ?? g).join(", ")} · CO {lr.trip_values.COPpm.toFixed(0)} ppm, CH4{" "}
                {lr.trip_values.CH4Pct.toFixed(2)} %, O2 {lr.trip_values.O2Pct.toFixed(2)} %
                {lr.cleared_at && <span className="faint"> · cleared {fmtDateTime(lr.cleared_at)}</span>}
              </dd>
            </>
          )}
        </dl>
      ) : (
        <p className="muted">No last-resort limits on this point{lr.class ? ` (class ${lr.class})` : ""}.</p>
      )}
      <p className="faint">
        Set by the point's class in the config package; the PLC enforces them with or without the server. Read only here.
      </p>
      {latched && (
        <div className="row">
          <button className="btn" disabled={!canControl("technician")} title={controlBlock("technician") ?? ""} onClick={clear}>
            Clear latch…
          </button>
        </div>
      )}
      {msg && <div className={msg.ok ? "ok-note" : "refusal"}>{msg.text}</div>}
    </section>
  );
}
