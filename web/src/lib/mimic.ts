import type { BankState, CommandResult, DeviceState, LNode, LSymbol, State } from "../api/types";

/** A device's state as the PLC reports it: feedback where fitted, else the command. */
export function deviceOnOf(d: DeviceState | undefined): boolean | undefined {
  if (!d) return undefined;
  return d.has_fb ? d.fb : d.cmd;
}

/** Device lookup by ID for one state snapshot. */
export function deviceIndex(s: State | null): Map<string, DeviceState> {
  return new Map((s?.devices ?? []).map((d) => [d.id, d]));
}

/** A node's bounding box after rotation (w, h swap at 90/270). */
export function nodeSize(n: LNode, sym: LSymbol): [number, number] {
  const [w, h] = sym.size;
  return n.rotation % 180 === 0 ? [w, h] : [h, w];
}

/**
 * Whether an operator may operate this bank's devices directly: the bank is
 * in maintenance mode and no route is holding it. Returns the reason not,
 * or null when allowed. The PLC enforces the same; this only avoids
 * offering buttons that can't work.
 */
export function deviceControlBlock(b: BankState | undefined, canOperate: boolean, commsOk: boolean): string | null {
  if (!canOperate) return "View only: log in as a user with the operate role to control devices.";
  if (!commsOk) return "PLC comms lost: device control is unavailable.";
  if (!b) return "Unknown bank.";
  if (b.mode !== "Maintenance") return "Put the bank in maintenance mode to operate devices.";
  if (b.route) return `A route (${b.route.text}) is holding the bank. End it first.`;
  return null;
}

// --- Pending commands -------------------------------------------------------
//
// A request is pending from when it's sent until the PLC has both
// acknowledged it AND reported the state it asked for. Nothing on the mimic
// changes because the operator clicked: only the PLC's report changes it.

export type PendingPhase = "sending" | "confirming" | "refused" | "no-ack" | "unconfirmed" | "error";

export interface Pending {
  key: string; // what it's about, e.g. "device:A-SAMPLE-PUMP"
  label: string; // "Switch A-SAMPLE-PUMP on"
  phase: PendingPhase;
  sentAt: number; // wall ms
  ackedAt?: number;
  message?: string; // refusal / error text
  blocking?: string[]; // devices behind an interlock refusal
  /** True once the reported state matches what was asked for. */
  confirm?: (s: State) => boolean;
}

/** How long after an accepted ack the reported state may take to match. */
export const CONFIRM_TIMEOUT_MS = 15_000;

export const isBusy = (p: Pending | undefined) => !!p && (p.phase === "sending" || p.phase === "confirming");

/** Applies an HTTP outcome to a pending request. */
export function onAck(p: Pending, res: CommandResult | null, err: { status?: number; message: string } | null, now: number): Pending {
  if (err) {
    if (err.status === 504) return { ...p, phase: "no-ack", message: "No acknowledgement from the PLC: the request may not have been carried out." };
    return { ...p, phase: "error", message: err.message };
  }
  if (!res!.accepted) return { ...p, phase: "refused", message: res!.message, blocking: res!.blocking };
  if (!p.confirm) return { ...p, phase: "confirming", ackedAt: now, confirm: () => true };
  return { ...p, phase: "confirming", ackedAt: now };
}

/**
 * Settles confirming requests against the latest state: matched ones are
 * dropped; ones that haven't matched in time become "unconfirmed". Returns
 * the same map when nothing changed.
 */
export function settle(pending: Map<string, Pending>, s: State | null, now: number): Map<string, Pending> {
  let out = pending;
  const set = (k: string, v: Pending | null) => {
    if (out === pending) out = new Map(pending);
    if (v) out.set(k, v);
    else out.delete(k);
  };
  for (const [k, p] of pending) {
    if (p.phase !== "confirming") continue;
    if (s && s.plc.comms_ok && p.confirm?.(s)) set(k, null);
    else if (now - (p.ackedAt ?? p.sentAt) > CONFIRM_TIMEOUT_MS) {
      set(k, { ...p, phase: "unconfirmed", message: "The PLC accepted the request but hasn't reported the new state. Check the device for a fault." });
    }
  }
  return out;
}

// --- Calibration steadiness -------------------------------------------------

/**
 * A display aid for the manual calibration check, not a pass/fail: a gas
 * reads "steady" when its spread over the window is within this fraction of
 * the larger of the reading and the floor. The operator decides to accept.
 * VERIFY: window and tolerance with the domain team (PLAN.md §12).
 */
export const STEADY_WINDOW_S = 30;
export const STEADY_FRACTION = 0.02;
export const STEADY_FLOOR: Record<string, number> = { co_ppm: 5, co2_pct: 0.02, ch4_pct: 0.02, o2_pct: 0.1 };

export interface Sample {
  t: number; // ms
  v: number;
}

/** Spread (max − min) over the window and whether it counts as steady. */
export function steadiness(samples: Sample[], gas: string, now: number): { spread: number | null; steady: boolean } {
  const recent = samples.filter((s) => now - s.t <= STEADY_WINDOW_S * 1000);
  if (recent.length < 2 || now - recent[0].t < STEADY_WINDOW_S * 1000 * 0.8) return { spread: null, steady: false };
  const vs = recent.map((s) => s.v);
  const spread = Math.max(...vs) - Math.min(...vs);
  const last = vs[vs.length - 1];
  return { spread, steady: spread <= STEADY_FRACTION * Math.max(Math.abs(last), STEADY_FLOOR[gas] ?? 0) };
}
