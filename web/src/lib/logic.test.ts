import { describe, expect, it } from "vitest";
import type { AppEvent, PointValue, State, Me } from "../api/types";
import { cowardScale, placeLabels } from "../components/CowardChart";
import { conditions } from "../components/StatusBanner";
import { statusOf } from "../components/mimic/OverviewCanvas";
import { controlBlockOf, roleCheck } from "../live/AuthContext";
import { loudAlarms, silenceKeys, toneFor } from "./sound";
import { ticks, timeTicks } from "../components/TrendChart";
import { alarmSummary, annunciated, initialLive, liveReducer, plcNowMs } from "../live/store";
import { alarmState } from "../components/AlarmTable";
import type { AlarmRecord } from "../api/types";
import { mergeValues } from "../live/useValues";
import { buildTrails } from "../pages/Explosibility";
import { fmtAge, fmtGas, freshness } from "./format";

describe("format", () => {
  it("formats ages compactly", () => {
    expect(fmtAge(45)).toBe("45 s");
    expect(fmtAge(12 * 60)).toBe("12 min");
    expect(fmtAge(3 * 3600 + 5 * 60)).toBe("3 h 05 min");
    expect(fmtAge(50 * 3600)).toBe("2 d 2 h");
    expect(fmtAge(null)).toBe("—");
  });
  it("formats gases by unit", () => {
    expect(fmtGas("co_ppm", 4.26)).toBe("4.3");
    expect(fmtGas("co_ppm", 812.4)).toBe("812");
    expect(fmtGas("ch4_pct", 0.354)).toBe("0.35");
    expect(fmtGas("ch4_pct", 35.01)).toBe("35.0");
    expect(fmtGas("o2_pct", undefined)).toBe("—");
    expect(fmtGas("ch4_pct", -0.001)).toBe("0.00");
    expect(fmtGas("co_ppm", -0.04)).toBe("0.0");
    expect(fmtGas("co_ppm", -3.8)).toBe("-3.8");
  });
  it("judges freshness against the revisit interval", () => {
    expect(freshness(null, 600)).toBe("never");
    expect(freshness(600, 600)).toBe("fresh");
    expect(freshness(900, 600)).toBe("due");
    expect(freshness(1300, 600)).toBe("stale");
    expect(freshness(3000, null)).toBe("fresh"); // 1 h default
  });
});

const ev = (time: string, message: string): AppEvent => ({ time, source: "app", kind: "comms", severity: "info", message });

describe("live store", () => {
  it("merges REST history under live events without duplicates", () => {
    let s = liveReducer(initialLive, { type: "feed", at: 0, msg: { type: "event", data: ev("2026-01-01T00:00:03Z", "c") } });
    s = liveReducer(s, { type: "history", events: [ev("2026-01-01T00:00:03Z", "c"), ev("2026-01-01T00:00:01Z", "a")] });
    expect(s.events.map((e) => e.message)).toEqual(["c", "a"]);
  });
  it("extrapolates the PLC clock from when state arrived", () => {
    const state = { plc: { clock: "2026-01-01T00:00:00Z" } } as State;
    expect(plcNowMs({ state, stateAt: 1000 }, 3500)).toBe(Date.parse("2026-01-01T00:00:02.5Z"));
    expect(plcNowMs({ state: null, stateAt: 0 })).toBeNull();
  });
});

function state(over: Partial<State> = {}): State {
  return {
    site: "t",
    plc: { connected: true, comms_ok: true, heartbeat: 1, clock: "2026-01-01T00:00:00Z", app_heartbeat_ok: true, last_update: "" },
    config: { app_version: 1, app_checksum: "", plc_version: 1, plc_checksum: "", running_defaults: false, unconfigured: false, program_version: 3, app_program: 3, in_sync: true, auto_push: true, pending_settings: 0 },
    room: { haz_power_ok: true, haz_voltage_present: true, sample_pump_permit: true, fan_ok: true, alarms: [] },
    ups: { on_battery: false, low_battery: false, bypass: false, runtime_min: 60 },
    last_resort: { any_active: false, server_alarming_lost: false, points: 0 },
    banks: [],
    points: [],
    analysers: [],
    devices: [],
    instruments: [],
    ...over,
  };
}

describe("status banner", () => {
  it("is empty when all is well", () => {
    expect(conditions("open", state())).toEqual([]);
  });
  it("shows comms lost alone: nothing else can be trusted", () => {
    const s = state({ plc: { ...state().plc, comms_ok: false }, ups: { ...state().ups, on_battery: true } });
    const cs = conditions("open", s);
    expect(cs).toHaveLength(1);
    expect(cs[0].text).toMatch(/PLC comms lost/);
  });
  it("lists room trip first and UPS after", () => {
    const s = state({ room: { ...state().room, haz_power_ok: false }, ups: { ...state().ups, on_battery: true } });
    const cs = conditions("open", s);
    expect(cs.map((c) => c.level)).toEqual(["bad", "warn"]);
    expect(cs[0].text).toMatch(/Room trip/);
  });
  it("reports pump inhibit only when not tripped", () => {
    const s = state({ room: { ...state().room, sample_pump_permit: false } });
    expect(conditions("open", s)[0].text).toMatch(/inhibited/);
  });
  it("puts a program version mismatch above everything config-related", () => {
    const s = state({ config: { ...state().config, program_version: 1, unconfigured: true, in_sync: false } });
    const cs = conditions("open", s);
    expect(cs).toHaveLength(1);
    expect(cs[0].level).toBe("bad");
    expect(cs[0].text).toMatch(/program v1.*not pushed/);
  });
  it("shows an unconfigured PLC as bad: nothing is sampled", () => {
    const s = state({ config: { ...state().config, unconfigured: true, in_sync: false } });
    expect(conditions("open", s)[0]).toMatchObject({ level: "bad", text: expect.stringMatching(/unconfigured/) });
  });
});

describe("overview status tiles", () => {
  it("say OK when all is well", () => {
    for (const id of ["plc", "room", "power", "purge"]) expect(statusOf(id, state()).level).toBe("ok");
  });
  it("show a trip, battery and tube faults, and nothing live without comms", () => {
    expect(statusOf("room", state({ room: { ...state().room, haz_power_ok: false } }))).toMatchObject({ level: "bad", text: expect.stringMatching(/Trip/) });
    expect(statusOf("power", state({ ups: { ...state().ups, on_battery: true, low_battery: true, runtime_min: 4 } }))).toEqual({ level: "bad", text: "On battery · 4 min" });
    const lost = state({ plc: { ...state().plc, comms_ok: false } });
    expect(statusOf("plc", lost).level).toBe("bad");
    expect(statusOf("room", lost).level).toBe("unknown");
    expect(statusOf("plc", state({ config: { ...state().config, unconfigured: true } })).text).toBe("Unconfigured");
  });
});

const pv = (point: string, time: string, ch4?: number): PointValue => ({
  time,
  point_id: point,
  bank_id: "A",
  valid: true,
  gases: ch4 == null ? {} : { ch4_pct: { value: ch4, analyser: "A-HI", source: "high" }, o2_pct: { value: 5, analyser: "A-LO", source: "low" } },
  coward_zone: "fuel-rich",
  gas_age_s: null,
  result_seq: 1,
});

describe("values", () => {
  it("merges fetched and live values, newest first, deduplicated and windowed", () => {
    const fetched = [pv("P05", "2026-01-01T00:02:00Z"), pv("P05", "2026-01-01T00:00:00Z")];
    const live = [{ time: "", point: "P05", bank: "A", valid: true, gas_age_s: null, value: pv("P05", "2026-01-01T00:02:00Z") },
      { time: "", point: "P06", bank: "A", valid: true, gas_age_s: null, value: pv("P06", "2026-01-01T00:03:00Z") },
      { time: "", point: "P05", bank: "A", valid: true, gas_age_s: null, value: pv("P05", "2026-01-01T00:04:00Z") }];
    const out = mergeValues(fetched, live, "P05", Date.parse("2026-01-01T00:01:00Z"));
    expect(out.map((v) => v.time)).toEqual(["2026-01-01T00:04:00Z", "2026-01-01T00:02:00Z"]);
  });
  it("builds per-point trails oldest first, skipping values without CH4/O2", () => {
    const tr = buildTrails([pv("P05", "2026-01-01T00:02:00Z", 35), pv("P05", "2026-01-01T00:01:00Z", 34), pv("P02", "2026-01-01T00:01:00Z")]);
    expect(tr).toHaveLength(1);
    expect(tr[0].pts.map((p) => p.ch4)).toEqual([34, 35]);
  });
});

describe("charts", () => {
  it("picks nice ticks", () => {
    expect(ticks(0, 22, 11)).toEqual([0, 2, 4, 6, 8, 10, 12, 14, 16, 18, 20, 22]);
    expect(ticks(0, 1, 4)).toEqual([0, 0.25, 0.5, 0.75, 1]);
  });
  it("puts time ticks on round local times", () => {
    const from = Date.parse("2026-01-01T00:07:00Z");
    const ts = timeTicks(from, from + 6 * 3600_000);
    expect(ts.length).toBeGreaterThan(2);
    expect(ts.length).toBeLessThanOrEqual(6);
    for (const t of ts) expect(new Date(t).getMinutes() % 30).toBe(0);
  });
  it("maps Coward coordinates and clamps off-scale CH4 to the edge", () => {
    const s = cowardScale(100, 100, 20, 22);
    expect(s.x(20)).toBe(s.x(60));
    expect(s.y(0)).toBeGreaterThan(s.y(20));
  });
});

const alarm = (over: Partial<AlarmRecord>): AlarmRecord => ({
  id: "x", kind: "level", severity: "alarm", message: "m", condition: false, active: true, acked: false, raised_at: "2026-01-01T00:00:00Z", ...over,
});

describe("alarms", () => {
  const now = Date.parse("2026-01-01T01:00:00Z");
  it("leaves shelved and suppressed alarms out of the summary", () => {
    const as = [
      alarm({ id: "a" }),
      alarm({ id: "b", severity: "warning", acked: true }),
      alarm({ id: "c", suppressed: "room trip" }),
      alarm({ id: "d", shelved_until: "2026-01-01T02:00:00Z" }),
      alarm({ id: "e", shelved_until: "2026-01-01T00:30:00Z" }), // shelve expired
    ];
    expect(annunciated(as, now).map((a) => a.id)).toEqual(["a", "b", "e"]);
    expect(alarmSummary(as, now)).toEqual({ unacked: 2, activeCritical: 0, activeAlarm: 2, activeWarning: 1, total: 3 });
  });
  it("names alarm states", () => {
    expect(alarmState(alarm({}), now)).toBe("Active, unacknowledged");
    expect(alarmState(alarm({ acked: true }), now)).toBe("Active, acknowledged");
    expect(alarmState(alarm({ active: false }), now)).toBe("Cleared, unacknowledged");
    expect(alarmState(alarm({ suppressed: "x" }), now)).toBe("Suppressed");
    expect(alarmState(alarm({ shelved_until: "2026-01-01T02:00:00Z" }), now)).toBe("Shelved");
  });
  it("stores the alarm list from the feed", () => {
    const s = liveReducer(initialLive, { type: "feed", at: 0, msg: { type: "alarms", data: [alarm({})] } });
    expect(s.alarms).toHaveLength(1);
  });
});

describe("Coward label placement", () => {
  const area = { x0: 0, y0: 0, x1: 700, y1: 400 };
  const pt = (id: string, x: number, y: number, zone = "explosive") => ({ id, x, y, zone, text: id });

  it("labels neighbouring points instead of dropping one", () => {
    // P06 just left of and below P05 (as at 8 %/17 % and 9 %/17.5 %).
    const m = placeLabels([pt("P05", 400, 100), pt("P06", 361, 111)], null, area);
    expect(m.size).toBe(2);
  });

  it("moves a label off a clash rather than dropping it", () => {
    // Q's usual spot (above right) would sit on P's marker.
    const m = placeLabels([pt("P", 400, 100), pt("Q", 385, 104)], null, area);
    expect(m.get("P")?.anchor).toBe("start");
    expect(m.get("Q")).toBeDefined();
    expect(m.get("Q")?.anchor).not.toBe("start");
  });

  it("places the most dangerous zones first", () => {
    const pts = [pt("AIR1", 100, 100, "fuel-lean"), pt("AIR2", 100, 108, "fuel-lean"), pt("AIR3", 104, 104, "fuel-lean"), pt("EXP", 102, 104)];
    const m = placeLabels(pts, null, area);
    expect(m.has("EXP")).toBe(true);
    expect(m.size).toBeLessThan(4); // too crowded for all four
  });

  it("keeps labels inside the plot: a point at the right edge labels to the left", () => {
    const m = placeLabels([{ ...pt("P09", 700, 300), text: "P09 → 60 %" }], null, area);
    expect(m.get("P09")?.anchor).toBe("end");
  });

  it("the selected point keeps its label", () => {
    const pts = [pt("A", 100, 100, "fuel-lean"), pt("B", 100, 108, "fuel-lean"), pt("C", 104, 104, "fuel-lean"), pt("D", 102, 104)];
    expect(placeLabels(pts, "C", area).has("C")).toBe(true);
  });
});

describe("roles and stations", () => {
  const me = (roles: string[], approved = true, mustChange = false): Me => ({
    user: { id: 1, username: "u", display_name: "U", roles, disabled: false, must_change_pin: mustChange },
    station: { approved },
    idle_timeout_s: 900,
  });
  it("orders roles: each includes the ones below", () => {
    expect(roleCheck(me(["technician"]), "operator")).toBe(true);
    expect(roleCheck(me(["technician"]), "site_admin")).toBe(false);
    expect(roleCheck(me(["engineer"]), "site_admin")).toBe(true);
    expect(roleCheck(me(["operate"]), "technician")).toBe(true); // M5 name
    expect(roleCheck({ user: null, station: { approved: true }, idle_timeout_s: 0 }, "operator")).toBe(false);
  });
  it("needs an approved station and the user's own PIN for control", () => {
    expect(controlBlockOf(me(["technician"]), "technician")).toBeNull();
    expect(controlBlockOf(me(["technician"], false), "technician")).toMatch(/station/);
    expect(controlBlockOf(me(["technician"], true, true), "technician")).toMatch(/PIN/);
    expect(controlBlockOf(me(["operator"]), "technician")).toMatch(/Technician/);
  });
});

describe("alarm sound", () => {
  const al = (id: string, severity: "warning" | "alarm" | "critical", extra: Partial<AlarmRecord> = {}) =>
    ({ id, kind: "level", severity, message: id, condition: false, active: true, acked: false, raised_at: "2026-01-01T00:00:00Z", ...extra }) as AlarmRecord;
  it("sounds the worst loud alarm, not acknowledged, suppressed or shelved ones", () => {
    const now = Date.parse("2026-01-01T01:00:00Z");
    const loud = loudAlarms([al("a", "warning"), al("b", "alarm", { acked: true }), al("c", "alarm", { suppressed: "room trip" }), al("d", "alarm", { shelved_until: "2026-01-01T02:00:00Z" })], now);
    expect(loud.map((a) => a.id)).toEqual(["a"]);
    expect(toneFor(loud, new Set())).toBe("warning");
    expect(toneFor([...loud, al("e", "alarm")], new Set())).toBe("alarm");
  });
  it("stays silenced until a new alarm or an escalation", () => {
    const loud = [al("a", "warning")];
    const quiet = silenceKeys(loud);
    expect(toneFor(loud, quiet)).toBeNull();
    expect(toneFor([al("a", "alarm")], quiet)).toBe("alarm");
    expect(toneFor([...loud, al("b", "warning")], quiet)).toBe("warning");
    // The PLC's last-resort limits sound above everything else.
    expect(toneFor([al("c", "critical"), al("d", "alarm")], new Set())).toBe("critical");
  });
});
