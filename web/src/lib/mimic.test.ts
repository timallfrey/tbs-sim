import { describe, expect, it } from "vitest";
import type { BankState, DeviceState, State } from "../api/types";
import { CONFIRM_TIMEOUT_MS, deviceControlBlock, deviceOnOf, onAck, settle, steadiness, type Pending } from "./mimic";

const dev = (over: Partial<DeviceState>): DeviceState => ({
  id: "A-SAMPLE-PUMP",
  number: 1,
  kind: "sample_pump",
  bank: "A",
  label: "Sample pump",
  has_fb: true,
  cmd: false,
  fb: false,
  fault: false,
  inhibited: false,
  manual_override: false,
  ...over,
});

const state = (devices: DeviceState[], commsOk = true) => ({ plc: { comms_ok: commsOk }, devices }) as unknown as State;

describe("deviceOnOf", () => {
  it("uses feedback where fitted, the command otherwise", () => {
    expect(deviceOnOf(dev({ cmd: true, fb: false }))).toBe(false);
    expect(deviceOnOf(dev({ has_fb: false, cmd: true, fb: false }))).toBe(true);
    expect(deviceOnOf(undefined)).toBeUndefined();
  });
});

describe("deviceControlBlock", () => {
  const bank = (over: Partial<BankState>) => ({ mode: "Maintenance", route: null, ...over }) as BankState;
  it("allows only operators, with comms, in maintenance, with no route", () => {
    expect(deviceControlBlock(bank({}), true, true)).toBeNull();
    expect(deviceControlBlock(bank({}), false, true)).toMatch(/View only/);
    expect(deviceControlBlock(bank({}), true, false)).toMatch(/comms lost/);
    expect(deviceControlBlock(bank({ mode: "Auto" }), true, true)).toMatch(/maintenance mode/);
    expect(deviceControlBlock(bank({ route: { kind: "BagIn", text: "bag in" } }), true, true)).toMatch(/bag in/);
  });
});

describe("pending commands", () => {
  const p0: Pending = {
    key: "device:A-SAMPLE-PUMP",
    label: "Start the sample pump",
    phase: "sending",
    sentAt: 0,
    confirm: (s) => deviceOnOf(s.devices.find((d) => d.id === "A-SAMPLE-PUMP")) === true,
  };
  const ok = { seq: 1, accepted: true, result: "OK", reason_code: 0, message: "Done." };

  it("stays pending after an accepted ack until the reported state matches", () => {
    const p1 = onAck(p0, ok, null, 100);
    expect(p1.phase).toBe("confirming");
    let m = new Map([[p1.key, p1]]);
    // Commanded but not yet running: still pending (no optimistic UI).
    m = settle(m, state([dev({ cmd: true, fb: false })]), 1000);
    expect(m.get(p1.key)?.phase).toBe("confirming");
    m = settle(m, state([dev({ cmd: true, fb: true })]), 2000);
    expect(m.has(p1.key)).toBe(false);
  });

  it("doesn't confirm from stale data", () => {
    const m = settle(new Map([[p0.key, onAck(p0, ok, null, 0)]]), state([dev({ cmd: true, fb: true })], false), 1000);
    expect(m.get(p0.key)?.phase).toBe("confirming");
  });

  it("goes unconfirmed if the state never matches", () => {
    const m = settle(new Map([[p0.key, onAck(p0, ok, null, 0)]]), state([dev({ cmd: true })]), CONFIRM_TIMEOUT_MS + 1);
    expect(m.get(p0.key)?.phase).toBe("unconfirmed");
  });

  it("reports refusals and missing acks", () => {
    expect(onAck(p0, { ...ok, accepted: false, message: "Interlock" }, null, 0)).toMatchObject({ phase: "refused", message: "Interlock" });
    expect(onAck(p0, { ...ok, accepted: false, message: "Interlock (PV-P01)", blocking: ["PV-P01"] }, null, 0)).toMatchObject({ blocking: ["PV-P01"] });
    expect(onAck(p0, null, { status: 504, message: "x" }, 0)).toMatchObject({ phase: "no-ack" });
    expect(onAck(p0, null, { status: 400, message: "bad" }, 0)).toMatchObject({ phase: "error", message: "bad" });
  });

  it("returns the same map when nothing changed", () => {
    const m = new Map([[p0.key, p0]]);
    expect(settle(m, state([]), 0)).toBe(m);
  });
});

describe("steadiness", () => {
  it("needs most of the window before judging", () => {
    expect(steadiness([{ t: 0, v: 800 }, { t: 5000, v: 800 }], "co_ppm", 5000)).toEqual({ spread: null, steady: false });
  });
  it("is steady within the fraction, not otherwise", () => {
    const flat = Array.from({ length: 31 }, (_, i) => ({ t: i * 1000, v: 800 + (i % 2) * 5 }));
    expect(steadiness(flat, "co_ppm", 30000).steady).toBe(true);
    const rising = Array.from({ length: 31 }, (_, i) => ({ t: i * 1000, v: 600 + i * 5 }));
    expect(steadiness(rising, "co_ppm", 30000).steady).toBe(false);
  });
  it("uses the floor near zero", () => {
    const zero = Array.from({ length: 31 }, (_, i) => ({ t: i * 1000, v: (i % 2) * 0.05 }));
    expect(steadiness(zero, "co_ppm", 30000).steady).toBe(true);
  });
});
