import type { BenchInfo, BenchRun, BenchStatus, AlarmLogEntry, AlarmRecord, AppEvent, CommandResult, ConfigPackage, CowardInfo, ImportRow, LabResultView, Layout, Me, OpRequest, OutboxEntry, PackageDetail, PidIndex, PointValue, Roster, Sample, SampleDetail, SettingsView, SiteConfig, Station, User } from "./types";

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
  pin?: string; // asked again for a takeover (PLAN.md §18)
}

export const api = {
  bench: () => get<BenchInfo>("/api/bench"),
  benchRun: (r: BenchRun) => post<{ status: BenchStatus; cleared: boolean }>("/api/bench/run", r),
  benchControl: (action: "pause" | "resume" | "speed", speed?: number) =>
    post<{ status: BenchStatus }>(`/api/bench/${action}`, action === "speed" ? { speed } : {}),
  me: (poll = false) => get<Me>(poll ? "/api/auth/me?poll=1" : "/api/auth/me"),
  login: (username: string, pin: string) => post<Me>("/api/auth/login", { username, pin }),
  changePin: (old: string, pin: string) => post<Me>("/api/auth/pin", { old, new: pin }),
  users: () => get<User[]>("/api/users"),
  createUser: (u: { username: string; display_name: string; roles: string; pin: string }) => post<{ user: User; temp_pin: string }>("/api/users", u),
  updateUser: (id: number, u: { display_name?: string; roles?: string; disabled?: boolean; pin: string }) => post<{ user: User }>(`/api/users/${id}`, u),
  resetPin: (id: number, pin: string) => post<{ user: User; temp_pin: string }>(`/api/users/${id}/reset-pin`, { pin }),
  stations: () => get<Station[]>("/api/stations"),
  approveStation: (name: string, pin: string) => post<Station>("/api/stations", { name, pin }),
  revokeStation: (id: number, pin: string) => post<{ result: string }>(`/api/stations/${id}/revoke`, { pin }),
  logout: () => post<Me>("/api/auth/logout", {}),
  command: (c: OperatorCommand) => post<CommandResult>("/api/commands", c),
  pidIndex: () => get<PidIndex>("/api/pid"),
  settings: () => get<SettingsView>("/api/settings"),
  samples: (point = "") => get<Sample[]>(`/api/samples${point ? `?point=${encodeURIComponent(point)}` : ""}`),
  sample: (id: string) => get<SampleDetail>(`/api/samples/${encodeURIComponent(id)}`),
  requestSample: (point: string, kind: "bag" | "gc", note: string) => post<Sample>("/api/samples", { point, kind, note }),
  fillSample: (id: string, note: string) => post<Sample>(`/api/samples/${encodeURIComponent(id)}/filled`, { note }),
  endSampleRoute: (id: string) => post<{ result: string }>(`/api/samples/${encodeURIComponent(id)}/end-route`, {}),
  cancelSample: (id: string, reason: string) => post<{ result: string }>(`/api/samples/${encodeURIComponent(id)}/cancel`, { reason }),
  addLabResult: (id: string, r: { lab_id: string; analysed_at: string; gases: Record<string, number>; note: string }) =>
    post<LabResultView>(`/api/samples/${encodeURIComponent(id)}/results`, r),
  importLab: async (file: File) => {
    const r = await fetch(`/api/lab/import?file=${encodeURIComponent(file.name)}`, { method: "POST", headers: { "Content-Type": "text/csv" }, body: file });
    const data = await r.json().catch(() => ({}));
    if (!r.ok) throw new ApiError(data.error ?? `${r.status} ${r.statusText}`, r.status);
    return data as ImportRow[];
  },
  pointLab: (point: string) => get<LabResultView[]>(`/api/points/${encodeURIComponent(point)}/lab`),
  rosters: () => get<Roster[]>("/api/notify/rosters"),
  setRosters: (rosters: Roster[], reason: string) => post<Roster[]>("/api/notify/rosters", { rosters, reason }),
  testRoster: (roster: string) => post<{ result: string }>("/api/notify/test", { roster }),
  outbox: () => get<OutboxEntry[]>("/api/notify/outbox"),
  changeSetting: (c: { kind: string; target: string; value: number; reason: string }) => post<OpRequest>("/api/settings", c),
  decideSetting: (id: number, approve: boolean, pin: string, note: string) =>
    post<{ result: string }>(`/api/settings/requests/${id}/${approve ? "approve" : "reject"}`, { pin, note }),
  packages: () => get<ConfigPackage[]>("/api/packages"),
  packageDetail: (id: number) => get<PackageDetail>(`/api/packages/${id}`),
  importPackage: async (file: Blob) => {
    const r = await fetch("/api/packages", { method: "POST", headers: { "Content-Type": "application/octet-stream" }, body: file });
    const data = await r.json().catch(() => ({}));
    if (!r.ok) throw new ApiError(data.error ?? `${r.status} ${r.statusText}`, r.status);
    return data as ConfigPackage;
  },
  approvePackage: (id: number) => post<{ result: string }>(`/api/packages/${id}/approve`, {}),
  activatePackage: (id: number, pin: string) => post<{ result: string }>(`/api/packages/${id}/activate`, { pin }),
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
