import type { AlarmLogEntry, AlarmRecord, AppEvent, CowardInfo, PointValue, SiteConfig } from "./types";

async function get<T>(path: string): Promise<T> {
  const r = await fetch(path);
  if (!r.ok) {
    let msg = `${r.status} ${r.statusText}`;
    try {
      msg = (await r.json()).error ?? msg;
    } catch {
      /* not JSON */
    }
    throw new Error(`${path}: ${msg}`);
  }
  return r.json() as Promise<T>;
}

async function post<T>(path: string, body: unknown): Promise<T> {
  const r = await fetch(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
  const data = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(data.error ?? `${r.status} ${r.statusText}`);
  return data as T;
}

export const api = {
  alarms: () => get<AlarmRecord[]>("/api/alarms"),
  alarmLog: (limit = 200) => get<AlarmLogEntry[]>(`/api/alarms/log?limit=${limit}`),
  alarmAction: (id: string, action: "ack" | "shelve" | "unshelve", body: { user: string; minutes?: number; reason?: string }) =>
    post<AlarmRecord>(`/api/alarms/${encodeURIComponent(id)}/${action}`, body),
  config: () => get<SiteConfig>("/api/config"),
  coward: () => get<CowardInfo>("/api/coward"),
  events: (limit = 50) => get<AppEvent[]>(`/api/events?limit=${limit}`),
  values: (q: { point?: string; from?: Date; to?: Date; limit?: number }) => {
    const p = new URLSearchParams();
    if (q.point) p.set("point", q.point);
    if (q.from) p.set("from", q.from.toISOString().replace(/\.\d+Z$/, "Z"));
    if (q.to) p.set("to", q.to.toISOString().replace(/\.\d+Z$/, "Z"));
    if (q.limit) p.set("limit", String(q.limit));
    return get<PointValue[]>(`/api/values?${p}`);
  },
};
