import type { AlarmRecord } from "../api/types";

/** What the station's horn should do (PLAN.md §19). */
export type Tone = "critical" | "alarm" | "warning" | null;

/** Alarms that need someone's attention: unacknowledged, not suppressed or shelved. */
export function loudAlarms(alarms: AlarmRecord[], nowMs: number): AlarmRecord[] {
  return alarms.filter((a) => !a.acked && !a.suppressed && !(a.shelved_until && Date.parse(a.shelved_until) > nowMs));
}

/**
 * The tone to sound: the worst loud alarm not silenced at this station.
 * Silencing is local and lasts until a new alarm (a new ID, or an
 * escalation to alarm) arrives; acknowledging is what ends it for good.
 */
export function toneFor(loud: AlarmRecord[], silenced: Set<string>): Tone {
  const fresh = loud.filter((a) => !silenced.has(`${a.id}|${a.severity}`));
  if (fresh.some((a) => a.severity === "critical")) return "critical";
  if (fresh.some((a) => a.severity === "alarm")) return "alarm";
  if (fresh.length) return "warning";
  return null;
}

/** The keys Silence covers: every loud alarm as it is now. */
export function silenceKeys(loud: AlarmRecord[]): Set<string> {
  return new Set(loud.map((a) => `${a.id}|${a.severity}`));
}
