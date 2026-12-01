import { BellOff, Check } from "lucide-react";
import { useState } from "react";
import { api } from "../api/client";
import type { AlarmRecord } from "../api/types";
import { fmtAge, fmtDateTime } from "../lib/format";
import { usePointParam } from "./ui";

/** Operator name for alarm actions. Users and roles arrive in M5; until then it's typed once and remembered. */
export function useOperator(): [string, (n: string) => void] {
  const [name, setName] = useState(() => localStorage.getItem("tbs.operator") ?? "");
  return [
    name,
    (n: string) => {
      localStorage.setItem("tbs.operator", n);
      setName(n);
    },
  ];
}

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
  const [operator, setOperator] = useOperator();
  const [error, setError] = useState<string | null>(null);
  const [shelving, setShelving] = useState<string | null>(null);
  const [minutes, setMinutes] = useState(60);
  const [reason, setReason] = useState("");
  const [, openPoint] = usePointParam();

  const act = async (id: string, action: "ack" | "shelve" | "unshelve", extra: { minutes?: number; reason?: string } = {}) => {
    if (!operator.trim()) {
      setError("Enter your name first: alarm actions are recorded against it.");
      return;
    }
    try {
      setError(null);
      await api.alarmAction(id, action, { user: operator.trim(), ...extra });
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
        <label>
          Acting as{" "}
          <input value={operator} onChange={(e) => setOperator(e.target.value)} placeholder="your name" className="text-in" />
        </label>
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
                  <span className={`sev ${a.severity}`}>{a.severity === "alarm" ? "ALARM" : "WARN"}</span>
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
                  {!a.acked && !a.suppressed && (
                    <button className="btn" onClick={() => act(a.id, "ack")} title="Acknowledge">
                      <Check size={14} /> Ack
                    </button>
                  )}
                  {st === "Shelved" ? (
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
