import { createContext, useContext, useEffect, useReducer, useState, type ReactNode } from "react";
import { api } from "../api/client";
import { initialLive, liveReducer, plcNowMs, type FeedMessage, type LiveData } from "./store";

const LiveCtx = createContext<LiveData>(initialLive);

/** Connects to /ws/live (reconnecting with backoff) and loads config, Coward info and recent events. */
export function LiveProvider({ children }: { children: ReactNode }) {
  const [data, dispatch] = useReducer(liveReducer, initialLive);

  useEffect(() => {
    let ws: WebSocket | null = null;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let backoff = 500;
    let stopped = false;

    const connect = () => {
      dispatch({ type: "conn", conn: "connecting" });
      const proto = location.protocol === "https:" ? "wss" : "ws";
      ws = new WebSocket(`${proto}://${location.host}/ws/live`);
      ws.onopen = () => {
        backoff = 500;
        dispatch({ type: "conn", conn: "open" });
        api.events(100).then((events) => dispatch({ type: "history", events })).catch(() => {});
      };
      ws.onmessage = (e) => dispatch({ type: "feed", msg: JSON.parse(e.data) as FeedMessage, at: Date.now() });
      ws.onclose = () => {
        dispatch({ type: "conn", conn: "closed" });
        if (!stopped) {
          timer = setTimeout(connect, backoff);
          backoff = Math.min(backoff * 2, 5000);
        }
      };
    };
    connect();
    api.config().then((config) => dispatch({ type: "config", config })).catch(() => {});
    api.coward().then((coward) => dispatch({ type: "coward", coward })).catch(() => {});
    return () => {
      stopped = true;
      clearTimeout(timer);
      ws?.close();
    };
  }, []);

  // A newly activated config package changes the site config: fetch it again.
  const cfgKey = data.state ? `${data.state.config.app_version}:${data.state.config.app_checksum}` : "";
  useEffect(() => {
    if (!cfgKey) return;
    api.config().then((config) => dispatch({ type: "config", config })).catch(() => {});
  }, [cfgKey]);

  return <LiveCtx.Provider value={data}>{children}</LiveCtx.Provider>;
}

export const useLive = () => useContext(LiveCtx);

/** Re-renders every `ms` so ages keep counting between messages. */
export function useTick(ms = 1000) {
  const [, set] = useState(0);
  useEffect(() => {
    const t = setInterval(() => set((n) => n + 1), ms);
    return () => clearInterval(t);
  }, [ms]);
}

/** PLC clock now (ms), ticking. Ages in the UI are measured against this. */
export function usePlcNow(): number | null {
  const d = useLive();
  useTick(1000);
  return plcNowMs(d);
}
