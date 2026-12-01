import { Maximize, Minus, Plus } from "lucide-react";
import { useMemo, useRef, useState, type PointerEvent, type WheelEvent } from "react";
import type { Layout, LNode, State } from "../../api/types";
import { computeFlow } from "../../lib/flow";
import { deviceIndex, deviceOnOf, type Pending } from "../../lib/mimic";
import { FLOW_COLOR, MimicNode, type NodeLook } from "./Symbols";

export type Selection = { kind: "device" | "instrument" | "rack"; id: string } | null;

interface Props {
  layout: Layout;
  state: State;
  pending: Map<string, Pending>;
  selected: Selection;
  onSelect: (s: Selection) => void;
  onPoint: (id: string) => void;
}

interface View {
  x: number;
  y: number;
  w: number;
  h: number;
}

/**
 * The System Maintenance mimic: the bank's pneumatics drawn from its
 * layout, every symbol in the state the PLC reports, live gas paths
 * highlighted. Wheel to zoom, drag to pan.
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

  const fit: View = { x: 0, y: 0, w: layout.width, h: layout.height };
  const [view, setView] = useState<View>(fit);
  const svg = useRef<SVGSVGElement>(null);
  const drag = useRef<{ x: number; y: number; v: View; moved: boolean } | null>(null);
  const dragged = useRef(false);

  const toSvg = (cx: number, cy: number) => {
    const m = svg.current?.getScreenCTM();
    if (!m) return { x: 0, y: 0 };
    const p = new DOMPoint(cx, cy).matrixTransform(m.inverse());
    return { x: p.x, y: p.y };
  };
  const zoom = (f: number, at?: { x: number; y: number }) =>
    setView((v) => {
      const w = Math.min(layout.width * 1.5, Math.max(layout.width / 8, v.w * f));
      const k = w / v.w;
      const c = at ?? { x: v.x + v.w / 2, y: v.y + v.h / 2 };
      return { x: c.x - (c.x - v.x) * k, y: c.y - (c.y - v.y) * k, w, h: v.h * k };
    });
  const onWheel = (e: WheelEvent) => zoom(e.deltaY > 0 ? 1.15 : 1 / 1.15, toSvg(e.clientX, e.clientY));
  const onDown = (e: PointerEvent) => {
    drag.current = { x: e.clientX, y: e.clientY, v: view, moved: false };
    dragged.current = false;
  };
  const onMove = (e: PointerEvent) => {
    const d = drag.current;
    if (!d || !svg.current) return;
    const dx = e.clientX - d.x;
    const dy = e.clientY - d.y;
    if (!d.moved && Math.hypot(dx, dy) < 4) return;
    if (!d.moved) svg.current.setPointerCapture(e.pointerId);
    d.moved = dragged.current = true;
    const scale = d.v.w / svg.current.clientWidth;
    setView({ ...d.v, x: d.v.x - dx * scale, y: d.v.y - dy * scale });
  };
  const onUp = () => {
    drag.current = null;
  };
  const click = (f: () => void) => () => {
    if (!dragged.current) f();
  };

  const look = (n: LNode): [NodeLook, (() => void) | undefined] => {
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
      act = () => onSelect({ kind: "rack", id: layout.bank });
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
    return [l, act ? click(act) : undefined];
  };

  const d = (pts: { x: number; y: number }[]) => pts.map((p, i) => `${i ? "L" : "M"}${p.x},${p.y}`).join(" ");

  return (
    <div className={`mimic ${stale ? "stale" : ""}`}>
      <div className="mimic-tools">
        <button className="icon-btn" onClick={() => zoom(1 / 1.3)} aria-label="Zoom in" title="Zoom in">
          <Plus size={15} />
        </button>
        <button className="icon-btn" onClick={() => zoom(1.3)} aria-label="Zoom out" title="Zoom out">
          <Minus size={15} />
        </button>
        <button className="icon-btn" onClick={() => setView(fit)} aria-label="Fit" title="Fit to screen">
          <Maximize size={15} />
        </button>
      </div>
      {stale && <div className="mimic-stale">PLC comms lost: showing the last known state. Nothing here is live.</div>}
      <svg
        ref={svg}
        className="mimic-svg"
        viewBox={`${view.x} ${view.y} ${view.w} ${view.h}`}
        preserveAspectRatio="xMidYMid meet"
        onWheel={onWheel}
        onPointerDown={onDown}
        onPointerMove={onMove}
        onPointerUp={onUp}
        onPointerCancel={onUp}
        role="img"
        aria-label={`System maintenance mimic, bank ${layout.bank}`}
      >
        <defs>
          <pattern id="mimic-hatch" width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
            <line x1="0" y1="0" x2="0" y2="6" className="hatch-line" />
          </pattern>
        </defs>
        <g className="pipes">
          {layout.pipes.map((p) => {
            const k = p.kind === "gas" ? flow.pipes.get(p.id) : undefined;
            return (
              <path
                key={p.id}
                d={d(p.points)}
                className={`pipe ${p.kind} ${k ? "live" : ""}`}
                style={k ? { stroke: FLOW_COLOR[k] } : undefined}
                data-pipe={p.id}
                data-flow={k}
              />
            );
          })}
        </g>
        <g className="nodes">
          {layout.nodes.map((n) => {
            const sym = layout.symbols[n.symbol];
            if (!sym) return null;
            const [l, act] = look(n);
            return <MimicNode key={n.id} n={n} sym={sym} look={l} onClick={act} />;
          })}
        </g>
      </svg>
    </div>
  );
}
