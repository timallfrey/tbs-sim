import { Maximize, Minus, Plus } from "lucide-react";
import { useRef, useState, type PointerEvent, type ReactNode, type WheelEvent } from "react";
import type { Layout, LNode, LPipe } from "../api/types";
import type { FlowKind } from "./flow";
import { FLOW_COLOR, MimicNode, type NodeLook } from "./Symbols";

interface View {
  x: number;
  y: number;
  w: number;
  h: number;
}

export type LookFn = (n: LNode) => [NodeLook, (() => void) | undefined];

interface Props {
  sheet: Layout;
  /** Each node's look and click action; omitted for a static drawing (Engineering Tool preview). */
  look?: LookFn;
  /** What a pipe carries, for live flow colouring. */
  pipeFlow?: (p: LPipe) => FlowKind | undefined;
  label: string;
  className?: string;
  /** Rendered above the drawing (e.g. a stale-data banner). */
  overlay?: ReactNode;
}

const still: LookFn = () => [{}, undefined];

/**
 * The P&ID renderer shared by the site HMI and the Engineering Tool
 * (PLAN.md §17): draws a generated sheet's pipes and symbols, wheel to
 * zoom, drag to pan. It knows nothing about the PLC; the caller supplies
 * each node's look.
 */
export function PidSvg({ sheet, look = still, pipeFlow, label, className, overlay }: Props) {
  const fit: View = { x: 0, y: 0, w: sheet.width, h: sheet.height };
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
      const w = Math.min(sheet.width * 1.5, Math.max(sheet.width / 8, v.w * f));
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
  const d = (pts: { x: number; y: number }[]) => pts.map((p, i) => `${i ? "L" : "M"}${p.x},${p.y}`).join(" ");

  return (
    <div className={`mimic ${className ?? ""}`}>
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
      {overlay}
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
        aria-label={label}
      >
        <defs>
          <pattern id="mimic-hatch" width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
            <line x1="0" y1="0" x2="0" y2="6" className="hatch-line" />
          </pattern>
        </defs>
        <g className="pipes">
          {sheet.pipes.map((p) => {
            const k = p.kind === "gas" ? pipeFlow?.(p) : undefined;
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
          {sheet.nodes.map((n) => {
            const sym = sheet.symbols[n.symbol];
            if (!sym) return null;
            const [l, act] = look(n);
            return <MimicNode key={n.id} n={n} sym={sym} look={l} onClick={act ? click(act) : undefined} />;
          })}
        </g>
      </svg>
    </div>
  );
}
