import { AlertOctagon, AlertTriangle } from "lucide-react";
import type { State } from "../api/types";
import type { ConnStatus } from "../live/store";
import { fmtTime } from "../lib/format";

export interface Condition {
  level: "bad" | "warn";
  text: string;
}

/**
 * The first-class system states (PLAN.md §9 "Status displays"), one clear
 * line each, worst first. Knock-on faults are not listed here: the PLC and
 * app suppress them while these states are active.
 */
export function conditions(conn: ConnStatus, s: State | null): Condition[] {
  const out: Condition[] = [];
  if (conn !== "open") {
    out.push({ level: "bad", text: "No connection to the server: this screen is not updating" });
  }
  if (!s) return out;
  if (!s.plc.comms_ok) {
    const since = s.plc.comms_lost_since ? ` since ${fmtTime(s.plc.comms_lost_since)}` : "";
    out.push({ level: "bad", text: `PLC comms lost${since}: all live values are stale` });
    return out; // nothing below can be trusted
  }
  const r = s.room;
  if (!r.haz_power_ok || !r.haz_voltage_present) {
    out.push({ level: "bad", text: "Room trip: hazardous-area power is off, sampling stopped" });
  } else if (!r.sample_pump_permit) {
    out.push({ level: "warn", text: "Sample pump inhibited by the room safety system: readings invalid" });
  }
  if (r.alarms.length) out.push({ level: "bad", text: `Analyser room alarm: ${r.alarms.join(", ")}` });
  if (!r.fan_ok) out.push({ level: "warn", text: "Analyser room fan not running" });
  if (s.ups.on_battery) {
    out.push({
      level: s.ups.low_battery ? "bad" : "warn",
      text: `UPS on battery: ${Math.round(s.ups.runtime_min)} min runtime left${s.ups.low_battery ? " (low)" : ""}`,
    });
  }
  if (s.ups.bypass) out.push({ level: "warn", text: "UPS in bypass" });
  if (s.config.program_version !== s.config.app_program && s.plc.comms_ok) {
    out.push({ level: "bad", text: `PLC runs program v${s.config.program_version}; this site configuration is for v${s.config.app_program}. Parameters are not pushed.` });
  } else if (s.config.unconfigured) {
    out.push({ level: "bad", text: "PLC is unconfigured (no topology): nothing is being sampled" });
  } else if (s.config.running_defaults) {
    out.push({ level: "warn", text: "PLC is running on safe defaults (no site configuration loaded)" });
  } else if (!s.config.in_sync && s.config.mismatch) {
    out.push({ level: "warn", text: `Configuration mismatch: ${s.config.mismatch}` });
  }
  if (!s.plc.app_heartbeat_ok) out.push({ level: "warn", text: "The PLC is not receiving the app heartbeat" });
  return out.sort((a, b) => (a.level === b.level ? 0 : a.level === "bad" ? -1 : 1));
}

export function StatusBanner({ conn, state }: { conn: ConnStatus; state: State | null }) {
  const cs = conditions(conn, state);
  if (!cs.length) return null;
  return (
    <div className="banner" role="alert">
      {cs.map((c) => (
        <div key={c.text} className={c.level}>
          {c.level === "bad" ? <AlertOctagon size={16} /> : <AlertTriangle size={16} />}
          {c.text}
        </div>
      ))}
    </div>
  );
}
