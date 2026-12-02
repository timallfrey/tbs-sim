import type { AlarmRecord, AppEvent, CowardInfo, ReadingMsg, SiteConfig, State } from "../api/types";

export type ConnStatus = "connecting" | "open" | "closed";

export interface LiveData {
  conn: ConnStatus;
  state: State | null;
  /** Wall-clock ms when `state` arrived, to extrapolate the PLC clock between updates. */
  stateAt: number;
  readings: ReadingMsg[]; // newest first
  events: AppEvent[]; // newest first
  config: SiteConfig | null;
  coward: CowardInfo | null;
  alarms: AlarmRecord[]; // current, as ordered by the server
}

export const MAX_READINGS = 2000;
export const MAX_EVENTS = 300;

export const initialLive: LiveData = {
  conn: "connecting",
  state: null,
  stateAt: 0,
  readings: [],
  events: [],
  config: null,
  coward: null,
  alarms: [],
};

export type FeedMessage =
  | { type: "hello"; data: unknown }
  | { type: "state"; data: State }
  | { type: "state_patch"; data: Record<string, unknown> }
  | { type: "reading"; data: ReadingMsg }
  | { type: "event"; data: AppEvent }
  | { type: "alarms"; data: AlarmRecord[] };

export type Action =
  | { type: "conn"; conn: ConnStatus }
  | { type: "feed"; msg: FeedMessage; at: number }
  | { type: "config"; config: SiteConfig }
  | { type: "coward"; coward: CowardInfo }
  | { type: "history"; events: AppEvent[] };

const eventKey = (e: AppEvent) => `${e.time}|${e.kind}|${e.message}`;

export function liveReducer(s: LiveData, a: Action): LiveData {
  switch (a.type) {
    case "conn":
      return { ...s, conn: a.conn };
    case "config":
      return { ...s, config: a.config };
    case "coward":
      return { ...s, coward: a.coward };
    case "history": {
      // Merge REST history under live events, without duplicates.
      const seen = new Set(s.events.map(eventKey));
      const merged = [...s.events, ...a.events.filter((e) => !seen.has(eventKey(e)))];
      merged.sort((x, y) => Date.parse(y.time) - Date.parse(x.time));
      return { ...s, events: merged.slice(0, MAX_EVENTS) };
    }
    case "feed": {
      const m = a.msg;
      switch (m.type) {
        case "state":
          return { ...s, state: m.data, stateAt: a.at };
        case "state_patch":
          return s.state ? { ...s, state: applyPatch(s.state, m.data), stateAt: a.at } : s;
        case "reading":
          return { ...s, readings: [m.data, ...s.readings].slice(0, MAX_READINGS) };
        case "event":
          return { ...s, events: [m.data, ...s.events].slice(0, MAX_EVENTS) };
        case "alarms":
          return { ...s, alarms: m.data ?? [] };
        default:
          return s;
      }
    }
  }
}

/** Current PLC time in ms, extrapolated from the last state at wall rate. */
export function plcNowMs(d: Pick<LiveData, "state" | "stateAt">, wallNow = Date.now()): number | null {
  if (!d.state?.plc.clock || d.state.plc.clock.startsWith("0001-")) return null;
  return Date.parse(d.state.plc.clock) + Math.max(0, wallNow - d.stateAt);
}

/** Annunciated alarms: not suppressed, not shelved. */
export function annunciated(alarms: AlarmRecord[], nowMs = Date.now()): AlarmRecord[] {
  return alarms.filter((a) => !a.suppressed && !(a.shelved_until && Date.parse(a.shelved_until) > nowMs));
}

/** Counts for the alarm summary: annunciated alarms by state. */
export function alarmSummary(alarms: AlarmRecord[], nowMs = Date.now()) {
  const shown = annunciated(alarms, nowMs);
  return {
    unacked: shown.filter((a) => !a.acked).length,
    activeCritical: shown.filter((a) => a.active && a.severity === "critical").length,
    activeAlarm: shown.filter((a) => a.active && a.severity !== "warning").length,
    activeWarning: shown.filter((a) => a.active && a.severity === "warning").length,
    total: shown.length,
  };
}

const LIST_SECTIONS = new Set(["banks", "points", "analysers", "devices", "instruments"]);

/**
 * Merges a state_patch into a State: top-level sections replace; list
 * sections carry only changed elements, keyed by id.
 */
export function applyPatch(st: State, patch: Record<string, unknown>): State {
  const out = { ...st } as unknown as Record<string, unknown>;
  for (const [k, v] of Object.entries(patch)) {
    if (!LIST_SECTIONS.has(k)) {
      out[k] = v;
      continue;
    }
    const changed = v as Record<string, { id: string }>;
    const list = (out[k] as { id: string }[]) ?? [];
    const seen = new Set<string>();
    const merged = list.map((el) => {
      if (changed[el.id]) {
        seen.add(el.id);
        return changed[el.id];
      }
      return el;
    });
    for (const [id, el] of Object.entries(changed)) if (!seen.has(id)) merged.push(el);
    out[k] = merged;
  }
  return out as unknown as State;
}
