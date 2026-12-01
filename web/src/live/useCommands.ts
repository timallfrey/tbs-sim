import { useCallback, useEffect, useRef, useState } from "react";
import { api, ApiError, type OperatorCommand } from "../api/client";
import type { State } from "../api/types";
import { isBusy, onAck, settle, type Pending } from "../lib/mimic";
import { useLive } from "./LiveContext";

export interface SendOpts {
  key: string;
  label: string;
  /** True once the PLC reports what was asked for. Omit for commands with nothing to wait for. */
  confirm?: (s: State) => boolean;
}

/**
 * Operator commands with pending tracking: a request is pending until the
 * PLC acknowledges it and reports the requested state; refusals and missing
 * acks stay visible (keyed by what they were about) until dismissed or
 * replaced. Nothing is shown as done before the PLC says so.
 */
export function useCommands() {
  const live = useLive();
  const [pending, setPending] = useState<Map<string, Pending>>(new Map());
  const stateRef = useRef(live.state);
  stateRef.current = live.state;

  // Settle against every state update, and on a timer so timeouts show
  // even when nothing changes.
  useEffect(() => {
    setPending((m) => settle(m, live.state, Date.now()));
  }, [live.state]);
  useEffect(() => {
    const t = setInterval(() => setPending((m) => settle(m, stateRef.current, Date.now())), 1000);
    return () => clearInterval(t);
  }, []);

  const update = (key: string, f: (p: Pending) => Pending | null) =>
    setPending((m) => {
      const cur = m.get(key);
      if (!cur) return m;
      const next = new Map(m);
      const v = f(cur);
      if (v) next.set(key, v);
      else next.delete(key);
      return next;
    });

  const send = useCallback(async (cmd: OperatorCommand, o: SendOpts) => {
    const sentAt = Date.now();
    setPending((m) => new Map(m).set(o.key, { key: o.key, label: o.label, phase: "sending", sentAt, confirm: o.confirm }));
    try {
      const res = await api.command(cmd);
      update(o.key, (p) => (p.sentAt === sentAt ? onAck(p, res, null, Date.now()) : p));
      if (res.accepted) setPending((m) => settle(m, stateRef.current, Date.now()));
      return res.accepted;
    } catch (e) {
      const err = e instanceof ApiError ? { status: e.status, message: e.message } : { message: (e as Error).message };
      update(o.key, (p) => (p.sentAt === sentAt ? onAck(p, null, err, Date.now()) : p));
      return false;
    }
  }, []);

  const dismiss = useCallback((key: string) => update(key, (p) => (isBusy(p) ? p : null)), []);

  return { pending, send, dismiss };
}

export type Commands = ReturnType<typeof useCommands>;
