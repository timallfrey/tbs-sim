import type { AppEvent, CowardInfo, ReadingMsg, SiteConfig, State } from "../api/types";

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
};

export type FeedMessage =
  | { type: "hello"; data: unknown }
  | { type: "state"; data: State }
  | { type: "reading"; data: ReadingMsg }
  | { type: "event"; data: AppEvent };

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
        case "reading":
          return { ...s, readings: [m.data, ...s.readings].slice(0, MAX_READINGS) };
        case "event":
          return { ...s, events: [m.data, ...s.events].slice(0, MAX_EVENTS) };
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
