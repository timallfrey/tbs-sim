import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { AlarmLogEntry } from "../api/types";
import { AlarmTable, alarmState } from "../components/AlarmTable";
import { Segmented } from "../components/ui";
import { fmtDateTime } from "../lib/format";
import { useLive, usePlcNow } from "../live/LiveContext";

type Tab = "current" | "shelved" | "suppressed" | "history";

export function Alarms() {
  const live = useLive();
  const now = usePlcNow() ?? Date.now();
  const [tab, setTab] = useState<Tab>(() => {
    const t = new URLSearchParams(location.search).get("tab");
    return t === "shelved" || t === "suppressed" || t === "history" ? t : "current";
  });
  const [log, setLog] = useState<AlarmLogEntry[]>([]);

  useEffect(() => {
    if (tab === "history") api.alarmLog(500).then(setLog).catch(() => setLog([]));
  }, [tab, live.alarms]);

  const by = (want: (s: string) => boolean) => live.alarms.filter((a) => want(alarmState(a, now)));
  const current = by((s) => s !== "Shelved" && s !== "Suppressed");
  const shelved = by((s) => s === "Shelved");
  const suppressed = by((s) => s === "Suppressed");

  return (
    <div className="panel">
      <div className="panel-head">
        Alarms
        <Segmented<Tab>
          options={[
            { value: "current", label: `Current (${current.length})` },
            { value: "shelved", label: `Shelved (${shelved.length})` },
            { value: "suppressed", label: `Suppressed (${suppressed.length})` },
            { value: "history", label: "History" },
          ]}
          value={tab}
          onChange={setTab}
        />
      </div>
      {tab === "current" && <AlarmTable alarms={current} now={now} />}
      {tab === "shelved" && <AlarmTable alarms={shelved} now={now} />}
      {tab === "suppressed" && (
        <>
          <p className="faint" style={{ padding: "0 14px" }}>
            Knock-on alarms explained by a system state (room trip, pump inhibit, restart, manual mode). They are recorded but not
            annunciated, and clear without needing acknowledgement.
          </p>
          <AlarmTable alarms={suppressed} now={now} />
        </>
      )}
      {tab === "history" && (
        <table className="list">
          <thead>
            <tr>
              <th>Time</th>
              <th>Change</th>
              <th>Severity</th>
              <th>Alarm</th>
              <th>By</th>
            </tr>
          </thead>
          <tbody>
            {log.map((e, i) => (
              <tr key={`${e.time}${e.alarm_id}${i}`}>
                <td className="num">{fmtDateTime(e.time)}</td>
                <td>{e.transition}</td>
                <td>
                  <span className={`sev ${e.severity}`}>{e.severity}</span>
                </td>
                <td>
                  {e.message}
                  {e.note && <span className="faint"> · {e.note}</span>}
                </td>
                <td className="muted">{e.user}</td>
              </tr>
            ))}
            {!log.length && (
              <tr>
                <td colSpan={5} className="empty">
                  No alarm history.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      )}
    </div>
  );
}
