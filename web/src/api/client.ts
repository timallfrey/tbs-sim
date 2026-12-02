import type { AlarmLogEntry, AlarmRecord, AppEvent, CommandResult, ConfigPackage, CowardInfo, Layout, Me, PackageDetail, PidIndex, PointValue, SiteConfig } from "./types";

/** An HTTP error with the server's message and status. */
export class ApiError extends Error {
  constructor(
    message: string,
    public status: number,
  ) {
    super(message);
  }
}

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
  if (!r.ok) throw new ApiError(data.error ?? `${r.status} ${r.statusText}`, r.status);
  return data as T;
}

/** An operator command, by config IDs (see internal/app/operate.go). */
export interface OperatorCommand {
  code: string;
  bank?: string;
  point?: string;
  device?: string;
  analyser?: string;
  mode?: "auto" | "manual" | "maintenance" | "stopped";
  gas?: string;
  arg?: number;
  reason?: string;
}

export const api = {
  me: () => get<Me>("/api/auth/me"),
  login: (username: string, password: string) => post<Me>("/api/auth/login", { username, password }),
  logout: () => post<Me>("/api/auth/logout", {}),
  command: (c: OperatorCommand) => post<CommandResult>("/api/commands", c),
  pidIndex: () => get<PidIndex>("/api/pid"),
  packages: () => get<ConfigPackage[]>("/api/packages"),
  packageDetail: (id: number) => get<PackageDetail>(`/api/packages/${id}`),
  importPackage: async (file: Blob) => {
    const r = await fetch("/api/packages", { method: "POST", headers: { "Content-Type": "application/octet-stream" }, body: file });
    const data = await r.json().catch(() => ({}));
    if (!r.ok) throw new ApiError(data.error ?? `${r.status} ${r.statusText}`, r.status);
    return data as ConfigPackage;
  },
  approvePackage: (id: number) => post<{ result: string }>(`/api/packages/${id}/approve`, {}),
  activatePackage: (id: number, password: string) => post<{ result: string }>(`/api/packages/${id}/activate`, { password }),
  pid: (sheet: string) => get<Layout>(`/api/pid/${encodeURIComponent(sheet)}`),
  calGases: (bank: string) => get<{ name: string; expected: Record<string, number> }[]>(`/api/calgases/${encodeURIComponent(bank)}`),
  recordCalibration: (c: { bank: string; gas: string; result: "accepted" | "aborted"; note?: string; measured: Record<string, Record<string, number>> }) =>
    post<unknown>("/api/calibrations", c),
  alarms: () => get<AlarmRecord[]>("/api/alarms"),
  alarmLog: (limit = 200) => get<AlarmLogEntry[]>(`/api/alarms/log?limit=${limit}`),
  alarmAction: (id: string, action: "ack" | "shelve" | "unshelve", body: { minutes?: number; reason?: string }) =>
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
