import { BellOff, Check } from "lucide-react";
import { useState } from "react";
import { api } from "../api/client";
import type { AlarmRecord } from "../api/types";
import { fmtAge, fmtDateTime } from "../lib/format";
import { useAuth } from "../live/AuthContext";
import { usePointParam } from "./ui";

export function alarmState(a: AlarmRecord, nowMs: number): string {
  if (a.suppressed) return "Suppressed";
  if (a.shelved_until && Date.parse(a.shelved_until) > nowMs) return "Shelved";
  if (a.active) return a.acked ? "Active, acknowledged" : "Active, unacknowledged";
  return "Cleared, unacknowledged";
}

/**
 * Alarm list with acknowledge / shelve / unshelve. Unacknowledged rows are
 * emphasised; acknowledged and cleared rows are quieter. Shelving needs a
 * reason and a time limit.
 */
export function AlarmTable({ alarms, now, showPoint = true }: { alarms: AlarmRecord[]; now: number; showPoint?: boolean }) {
  const { me, canControl } = useAuth();
  const canAct = canControl("operator");
  const [error, setError] = useState<string | null>(null);
  const [shelving, setShelving] = useState<string | null>(null);
  const [minutes, setMinutes] = useState(60);
  const [reason, setReason] = useState("");
  const [, openPoint] = usePointParam();

  const act = async (id: string, action: "ack" | "shelve" | "unshelve", extra: { minutes?: number; reason?: string } = {}) => {
    try {
      setError(null);
      await api.alarmAction(id, action, extra);
      setShelving(null);
      setReason("");
    } catch (e) {
      setError((e as Error).message);
    }
  };

  if (!alarms.length) return <div className="empty">No alarms.</div>;
  return (
    <>
      <div className="alarm-toolbar">
        {canAct ? (
          <span className="muted">Acting as {me?.user?.display_name}</span>
        ) : (
          <span className="faint">View only: log in with the operate role to acknowledge or shelve.</span>
        )}
        {error && <span style={{ color: "var(--bad)" }}>{error}</span>}
      </div>
      <table className="list alarms">
        <thead>
          <tr>
            <th></th>
            <th>Raised</th>
            {showPoint && <th>Where</th>}
            <th>Alarm</th>
            <th>State</th>
            <th></th>
          </tr>
        </thead>
        <tbody>
          {alarms.map((a) => {
            const st = alarmState(a, now);
            const quiet = a.acked || !a.active || st === "Suppressed" || st === "Shelved";
            return (
              <tr key={a.id} className={`alarm-row ${a.severity} ${quiet ? "quiet" : ""} ${!a.acked && !a.suppressed ? "unacked" : ""}`}>
                <td>
                  <span className={`sev ${a.severity}`}>{a.severity === "critical" ? "LAST RESORT" : a.severity === "alarm" ? "ALARM" : "WARN"}</span>
                </td>
                <td className="num" title={fmtDateTime(a.raised_at)}>
                  {fmtAge((now - Date.parse(a.raised_at)) / 1000)} ago
                </td>
                {showPoint && (
                  <td>
                    {a.point ? (
                      <a href="#" onClick={(e) => (e.preventDefault(), openPoint(a.point!))}>
                        {a.point}
                      </a>
                    ) : a.bank ? (
                      `Bank ${a.bank}`
                    ) : (
                      "System"
                    )}
                  </td>
                )}
                <td>
                  {a.message}
                  {a.suppressed && <div className="faint">Suppressed: {a.suppressed}</div>}
                  {st === "Shelved" && (
                    <div className="faint">
                      Shelved by {a.shelved_by} until {fmtDateTime(a.shelved_until!)}: {a.shelve_reason}
                    </div>
                  )}
                  {a.acked_by && <div className="faint">Acknowledged by {a.acked_by}</div>}
                </td>
                <td className="muted">{st}</td>
                <td style={{ whiteSpace: "nowrap" }}>
                  {canAct && !a.acked && !a.suppressed && (
                    <button className="btn" onClick={() => act(a.id, "ack")} title="Acknowledge">
                      <Check size={14} /> Ack
                    </button>
                  )}
                  {!canAct ? null : st === "Shelved" ? (
                    <button className="btn" onClick={() => act(a.id, "unshelve")}>
                      Unshelve
                    </button>
                  ) : (
                    !a.suppressed && (
                      <button className="btn" onClick={() => setShelving(shelving === a.id ? null : a.id)} title="Shelve (temporarily hide)">
                        <BellOff size={14} /> Shelve
                      </button>
                    )
                  )}
                  {shelving === a.id && (
                    <div className="shelve-form">
                      <select value={minutes} onChange={(e) => setMinutes(Number(e.target.value))} className="text-in">
                        {[15, 60, 240, 720].map((m) => (
                          <option key={m} value={m}>
                            {fmtAge(m * 60)}
                          </option>
                        ))}
                      </select>
                      <input className="text-in" placeholder="reason (required)" value={reason} onChange={(e) => setReason(e.target.value)} />
                      <button className="btn" disabled={!reason.trim()} onClick={() => act(a.id, "shelve", { minutes, reason })}>
                        Shelve
                      </button>
                    </div>
                  )}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </>
  );
}
