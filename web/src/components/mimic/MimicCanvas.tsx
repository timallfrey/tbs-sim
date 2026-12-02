import { useMemo } from "react";
import type { Layout, LNode, State } from "../../api/types";
import { computeFlow } from "../../pid/flow";
import { deviceIndex, deviceOnOf, type Pending } from "../../lib/mimic";
import { PidSvg, type LookFn } from "../../pid/PidSvg";
import type { NodeLook } from "../../pid/Symbols";

export type Selection = { kind: "device" | "instrument" | "rack"; id: string } | null;

interface Props {
  layout: Layout;
  state: State;
  pending: Map<string, Pending>;
  selected: Selection;
  onSelect: (s: Selection) => void;
  onPoint: (id: string) => void;
}

/**
 * The System Maintenance mimic: the bank's pneumatics drawn from its
 * generated P&ID, every symbol in the state the PLC reports, live gas
 * paths highlighted.
 */
export function MimicCanvas({ layout, state, pending, selected, onSelect, onPoint }: Props) {
  const stale = !state.plc.comms_ok;
  // Before anything has been heard from the PLC, device and instrument
  // states are unknown, not "off" or zero.
  const never = !(Date.parse(state.plc.last_update) > 0);
  const devs = useMemo(() => (never ? new Map() : deviceIndex(state)), [state, never]);
  const flow = useMemo(() => computeFlow(layout, (id) => deviceOnOf(devs.get(id)), stale), [layout, devs, stale]);
  const insts = useMemo(() => new Map(never ? [] : state.instruments.map((i) => [i.id, i])), [state.instruments, never]);
  const points = useMemo(() => new Map(state.points.map((p) => [p.id, p])), [state.points]);
  // Source valves: a tube's select valve, a cylinder's or air inlet's valve.
  const sourceValve = useMemo(() => {
    const m = new Map<string, string>();
    for (const d of state.devices) {
      if (d.kind === "point_valve" && d.point) m.set(`point:${d.point}`, d.id);
      else if (d.bank === layout.bank && d.gas) m.set(`calgas:${d.gas}`, d.id);
    }
    return m;
  }, [state.devices, layout.bank]);
  const blocking = useMemo(() => new Set([...pending.values()].filter((p) => p.phase === "refused").flatMap((p) => p.blocking ?? [])), [pending]);

  const look: LookFn = (n: LNode) => {
    const l: NodeLook = {};
    let act: (() => void) | undefined;
    const b = n.bind;
    if (b?.kind === "device") {
      const d = devs.get(b.id);
      if (d) {
        Object.assign(l, { on: deviceOnOf(d), cmd: d.cmd, hasFb: d.has_fb, fault: d.fault, inhibited: d.inhibited, override: d.manual_override });
      }
      const p = pending.get(`device:${b.id}`);
      l.pending = p?.phase === "sending" || p?.phase === "confirming";
      l.selected = selected?.kind === "device" && selected.id === b.id;
      l.blocking = blocking.has(b.id);
      act = () => onSelect({ kind: "device", id: b.id });
    } else if (b?.kind === "instrument") {
      l.instrument = insts.get(b.id);
      l.selected = selected?.kind === "instrument" && selected.id === b.id;
      act = () => onSelect({ kind: "instrument", id: b.id });
    } else if (b?.kind === "point") {
      l.point = points.get(b.id);
      l.sampling = flow.sampling.has(b.id);
      l.fault = l.point?.tube_fault;
      act = () => onPoint(b.id);
    } else if (n.symbol === "analyser_rack") {
      l.analysers = state.analysers.filter((a) => a.bank === layout.bank);
      l.selected = selected?.kind === "rack";
      l.inhibited = false;
      act = () => onSelect({ kind: "rack", id: layout.bank ?? "" });
    }
    const sym = layout.symbols[n.symbol];
    if (sym?.sink) l.flow = flow.sinks.get(n.id);
    if (sym?.source && !l.flow) {
      // A source is live when a live pipe leaves it.
      const kinds = layout.pipes.filter((p) => p.from.node === n.id || p.to.node === n.id).map((p) => flow.pipes.get(p.id));
      l.flow = kinds.find((k) => k !== undefined);
    }
    if (b?.kind === "point" || b?.kind === "calgas") {
      const v = sourceValve.get(`${b.kind}:${b.id}`);
      l.valveOpen = v !== undefined && deviceOnOf(devs.get(v)) === true;
    }
    l.clickable = !!act;
    return [l, act];
  };

  return (
    <PidSvg
      sheet={layout}
      look={look}
      pipeFlow={(p) => flow.pipes.get(p.id)}
      label={`System maintenance mimic, bank ${layout.bank}`}
      className={stale ? "stale" : ""}
      overlay={stale && <div className="mimic-stale">PLC comms lost: showing the last known state. Nothing here is live.</div>}
    />
  );
}
