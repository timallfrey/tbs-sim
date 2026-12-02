import type { AnalyserState, BankState, InstrumentState, LNode, LSymbol, PointState } from "../api/types";
import { fmtGas, GAS_KEYS, GAS_LABEL } from "../lib/format";
import type { FlowKind } from "./flow";

/** Flow highlight colours: muted, distinct from the alarm colours (red/amber). */
export const FLOW_COLOR: Record<FlowKind, string> = {
  sample: "#5aa9e6",
  purge: "#a78bfa",
  cal: "#2dd4bf",
  air: "#cbd5e1",
  bag: "#f472b6",
  other: "#93c5fd",
};

export const FLOW_LABEL: Record<FlowKind, string> = {
  sample: "Sample gas",
  purge: "Purge",
  cal: "Cal gas",
  air: "Reference air",
  bag: "Bag sample",
  other: "From another bank",
};

/** What the renderer needs to know about one node, all from the PLC's reports. */
export interface NodeLook {
  on?: boolean; // reported state (feedback where fitted)
  cmd?: boolean;
  hasFb?: boolean;
  fault?: boolean;
  inhibited?: boolean;
  override?: boolean; // held by maintenance
  pending?: boolean; // an operator request is awaiting confirmation
  flow?: FlowKind; // a live source or sink: what it carries
  selected?: boolean;
  clickable?: boolean;
  instrument?: InstrumentState;
  point?: PointState;
  sampling?: boolean; // tube: drawn to the analysers / bag / GC
  valveOpen?: boolean; // a source whose valve is open, though nothing is flowing from it
  blocking?: boolean; // named in an interlock refusal
  analysers?: AnalyserState[];
  bank?: BankState; // overview bank block
  status?: StatusLook; // overview status tile
}

/** A status tile's content, worked out by the page from the live state. */
export interface StatusLook {
  level: "ok" | "warn" | "bad" | "unknown";
  text: string;
}

/** A node's bounding box after rotation (w, h swap at 90/270). */
export function nodeSize(n: LNode, sym: LSymbol): [number, number] {
  const [w, h] = sym.size;
  return n.rotation % 180 === 0 ? [w, h] : [h, w];
}

const ALARM_CLASS: Record<string, string> = { HighAlarm: "alarm", LowAlarm: "alarm", HighWarning: "warning", LowWarning: "warning" };

/** Leg of a valve: a triangle from the port to the centre. */
function leg(px: number, py: number, filled: boolean) {
  // Perpendicular half-width 7 at the port end.
  const len = Math.hypot(px, py) || 1;
  const nx = (-py / len) * 7;
  const ny = (px / len) * 7;
  const ex = px * 0.875;
  const ey = py * 0.875;
  return <polygon className={filled ? "body filled" : "body"} points={`${ex + nx},${ey + ny} ${ex - nx},${ey - ny} 0,0`} />;
}

/** The symbol's own drawing, unrotated, centred on 0,0. */
function Glyph({ n, sym, look }: { n: LNode; sym: LSymbol; look: NodeLook }) {
  const on = look.on === true;
  const known = look.on !== undefined;
  switch (n.symbol) {
    case "tube": {
      const fill = look.sampling ? FLOW_COLOR.sample : undefined;
      const ring = !fill && look.valveOpen ? FLOW_COLOR.sample : undefined;
      return (
        <>
          <line x1={0} y1={9} x2={0} y2={11} className="stub" />
          <circle r={10} className="body" style={fill ? { fill, stroke: fill } : ring ? { stroke: ring, strokeWidth: 2.5 } : undefined} />
          <text className="tube-id" y={3.5} textAnchor="middle" style={fill ? { fill: "#06121e" } : ring ? { fill: ring } : undefined}>
            {n.label?.replace(/^P/, "")}
          </text>
        </>
      );
    }
    case "valve2":
      return (
        <>
          {leg(-16, 0, on)}
          {leg(16, 0, on)}
          <line x1={0} y1={0} x2={0} y2={-10} className="stub" />
          <rect x={-6} y={-16} width={12} height={6} className={`body ${on ? "filled" : ""}`} />
        </>
      );
    case "valve3":
      return (
        <>
          {leg(-16, 0, known)}
          {leg(16, 0, on)}
          {leg(0, 16, known && !on)}
          <line x1={0} y1={0} x2={0} y2={-10} className="stub" />
          <rect x={-6} y={-16} width={12} height={6} className={`body ${on ? "filled" : ""}`} />
        </>
      );
    case "pump":
    case "purge_pump":
      return (
        <>
          <circle r={17} className="body" />
          <polygon points="-8,-10 -8,10 12,0" className={`body ${on ? "filled" : ""}`} />
          {n.symbol === "purge_pump" && <circle r={13} className="inner" />}
        </>
      );
    case "condensate_pump":
      return (
        <>
          <circle r={12} className="body liquid" />
          <polygon points="-7,-5 7,-5 0,8" className={`body liquid ${on ? "filled" : ""}`} />
        </>
      );
    case "cooler":
      return (
        <>
          <rect x={-28} y={-14} width={56} height={28} rx={3} className={`body ${on ? "filled-soft" : ""}`} />
          <polyline points="-20,6 -14,-6 -8,6 -2,-6 4,6 10,-6 16,6 20,-2" className="detail" />
        </>
      );
    case "flowmeter":
      return (
        <>
          <circle r={13} className="body" />
          <text y={4} textAnchor="middle" className="glyph-text">
            FT
          </text>
        </>
      );
    case "rotameter":
      return (
        <>
          <polygon points="-5,15 5,15 9,-15 -9,-15" className="body" />
          <rect x={-4} y={-2} width={8} height={4} className="body filled" />
          <line x1={-10} y1={0} x2={-9} y2={0} className="stub" />
          <line x1={9} y1={0} x2={10} y2={0} className="stub" />
        </>
      );
    case "gauge": {
      const i = look.instrument;
      const cls = !i ? "" : i.quality === "bad" ? "bad-q" : i.quality === "inactive" ? "inactive" : (ALARM_CLASS[i.alarm] ?? "");
      const text = !i ? "—" : i.quality === "bad" ? "BAD" : i.quality === "inactive" ? "—" : i.value.toFixed(Math.abs(i.value) < 10 ? 1 : 0);
      return (
        <>
          <rect x={-32} y={-15} width={64} height={30} rx={3} className={`body gauge ${cls}`} />
          <text y={5} x={i?.unit ? -4 : 0} textAnchor="middle" className="gauge-value">
            {text}
          </text>
          {i?.unit && (
            <text y={5} x={30} textAnchor="end" className="gauge-unit">
              {i.unit}
            </text>
          )}
        </>
      );
    }
    case "cylinder": {
      const fill = look.flow ? FLOW_COLOR[look.flow] : undefined;
      const ring = !fill && look.valveOpen ? FLOW_COLOR.cal : undefined;
      return (
        <>
          <rect x={-11} y={-18} width={22} height={43} rx={8} className="body" style={fill ? { stroke: fill } : ring ? { stroke: ring, strokeWidth: 2.5 } : undefined} />
          <rect x={-4} y={-25} width={8} height={7} className="body" style={fill ? { stroke: fill } : undefined} />
          {fill && <rect x={-7} y={-12} width={14} height={33} rx={5} style={{ fill, opacity: 0.6 }} />}
        </>
      );
    }
    case "air_inlet": {
      const fill = look.flow ? FLOW_COLOR[look.flow] : undefined;
      const ring = !fill && look.valveOpen ? FLOW_COLOR.air : undefined;
      return (
        <>
          <polygon points="-13,-11 13,-4 13,4 -13,11" className="body" style={fill ? { stroke: fill } : ring ? { stroke: ring, strokeWidth: 2.5 } : undefined} />
          <text x={-2} y={3.5} textAnchor="middle" className="glyph-text small">
            AIR
          </text>
        </>
      );
    }
    case "bag_in":
    case "bag_out": {
      const fill = look.flow ? FLOW_COLOR[look.flow] : undefined;
      const up = n.symbol === "bag_in";
      return (
        <>
          <path
            d={up ? "M-11,-6 Q-12,12 0,12 Q12,12 11,-6 Z M-3,-6 L-3,-13 L3,-13 L3,-6" : "M-11,6 Q-12,-12 0,-12 Q12,-12 11,6 Z M-3,6 L-3,13 L3,13 L3,6"}
            className="body"
            style={fill ? { stroke: fill, fill, fillOpacity: 0.35 } : undefined}
          />
        </>
      );
    }
    case "gc": {
      const fill = look.flow ? FLOW_COLOR[look.flow] : undefined;
      return (
        <>
          <rect x={-30} y={-20} width={60} height={40} rx={4} className="body" style={fill ? { stroke: fill } : undefined} />
          <text y={5} textAnchor="middle" className="glyph-text">
            GC
          </text>
        </>
      );
    }
    case "vent": {
      const fill = look.flow ? FLOW_COLOR[look.flow] : undefined;
      return (
        <>
          <line x1={0} y1={11} x2={0} y2={-4} className="stub" style={fill ? { stroke: fill } : undefined} />
          <path d="M-9,-2 Q0,-14 9,-2" className="body open" style={fill ? { stroke: fill } : undefined} />
        </>
      );
    }
    case "drain":
      return <polygon points="-8,-4 8,-4 0,8" className="body liquid" />;
    case "offsheet": {
      const fill = look.flow ? FLOW_COLOR[look.flow] : undefined;
      return (
        <>
          <polygon points="-35,0 -25,-12 35,-12 35,12 -25,12" className="body" style={fill ? { stroke: fill } : undefined} />
          <text x={5} y={4} textAnchor="middle" className="glyph-text small">
            {n.label ?? n.bind?.id ?? "off sheet"}
          </text>
        </>
      );
    }
    case "analyser_rack":
      return <Rack look={look} w={sym.size[0]} h={sym.size[1]} />;
    case "bank_block":
      return <BankBlock n={n} look={look} w={sym.size[0]} h={sym.size[1]} />;
    case "status_tile": {
      const st = look.status ?? { level: "unknown", text: "—" };
      const [w, h] = sym.size;
      return (
        <>
          <rect x={-w / 2} y={-h / 2} width={w} height={h} rx={5} className={`body tile ${st.level}`} />
          <text x={-w / 2 + 10} y={-h / 2 + 20} className="tile-title">
            {n.label}
          </text>
          <text x={-w / 2 + 10} y={-h / 2 + 44} className={`tile-text ${st.level}`}>
            {st.text}
          </text>
        </>
      );
    }
    case "tube_bundle": {
      const fill = look.flow ? FLOW_COLOR[look.flow] : undefined;
      return (
        <>
          {[-8, -3, 2, 7].map((y) => (
            <line key={y} x1={-30} y1={y} x2={30} y2={y} className="stub" style={fill ? { stroke: fill } : undefined} />
          ))}
        </>
      );
    }
    case "beacon":
      // Last-resort beacon/siren: a dome on a base, rays when sounding.
      return (
        <>
          <path d="M -12 8 A 12 12 0 0 1 12 8 Z" className={`body ${on ? "filled alarm-fill" : ""}`} />
          <rect x={-15} y={8} width={30} height={6} className="body" />
          {on && [-60, -30, 0, 30, 60].map((a) => <line key={a} x1={0} y1={-14} x2={0} y2={-20} transform={`rotate(${a} 0 4)`} className="stub alarm-ray" />)}
        </>
      );
    case "junction":
      return <circle r={2.5} className="junction" />;
    default:
      return null;
  }
}

/** A bank module on the overview: its state, current point and faults. */
function BankBlock({ n, look, w, h }: { n: LNode; look: NodeLook; w: number; h: number }) {
  const b = look.bank;
  const fill = look.flow ? FLOW_COLOR[look.flow] : undefined;
  const bad = !!b && (b.faults.length > 0 || b.state === "HazTrip" || b.state === "PumpInhibited");
  const busy = !!b && b.state !== "Sampling" && !bad;
  const as = look.analysers ?? [];
  return (
    <>
      <rect x={-w / 2} y={-h / 2} width={w} height={h} rx={6} className={`body bank-block ${bad ? "bad" : busy ? "warn" : ""}`} style={fill ? { stroke: fill, strokeWidth: 2.5 } : undefined} />
      <text x={-w / 2 + 12} y={-h / 2 + 24} className="block-title">
        {n.label}
      </text>
      {b ? (
        <>
          <text x={-w / 2 + 12} y={-h / 2 + 52} className="block-line">
            <tspan className="faint">State </tspan>
            {b.state}
            {b.mode !== "Auto" ? ` · ${b.mode}` : ""}
          </text>
          <text x={-w / 2 + 12} y={-h / 2 + 74} className="block-line">
            <tspan className="faint">Sampling </tspan>
            {b.current_point ?? "—"}
            <tspan className="faint"> next </tspan>
            {b.next_points.join(" ") || "—"}
          </text>
          <text x={-w / 2 + 12} y={-h / 2 + 96} className={`block-line ${b.faults.length ? "bad" : ""}`}>
            <tspan className="faint">Faults </tspan>
            {b.faults.length ? b.faults.join(", ") : "none"}
          </text>
          {as.map((a, i) => (
            <text key={a.id} x={-w / 2 + 12} y={-h / 2 + 120 + i * 20} className="block-line">
              <tspan className="faint">{a.id} </tspan>
              {!a.comms_ok ? "no comms" : a.inhibited ? "inhibited" : a.status.length ? a.status[0] : "ok"}
            </text>
          ))}
        </>
      ) : (
        <text x={-w / 2 + 12} y={-h / 2 + 52} className="block-line faint">
          No data
        </text>
      )}
    </>
  );
}

/** The analyser rack: each analyser's live values and service state. */
function Rack({ look, w, h }: { look: NodeLook; w: number; h: number }) {
  const fill = look.flow ? FLOW_COLOR[look.flow] : undefined;
  const as = look.analysers ?? [];
  return (
    <>
      <rect x={-w / 2} y={-h / 2} width={w} height={h} rx={5} className="body" style={fill ? { stroke: fill, strokeWidth: 2.5 } : undefined} />
      {as.map((a, i) => {
        const y = -h / 2 + 22 + i * 50;
        const status = !a.comms_ok ? "NO COMMS" : a.inhibited ? "INHIBITED" : a.in_cal ? "IN CAL" : a.status.length ? a.status[0].toUpperCase() : "OK";
        const cls = !a.comms_ok || a.status.length ? "bad" : a.inhibited || a.in_cal ? "warn" : "ok";
        return (
          <g key={a.id} className={a.inhibited ? "rack-inh" : undefined}>
            <text x={-w / 2 + 8} y={y} className="rack-id">
              {a.id}
              <tspan className="faint"> {a.range}</tspan>
            </text>
            <text x={w / 2 - 8} y={y} textAnchor="end" className={`rack-status ${cls}`}>
              {status}
            </text>
            {GAS_KEYS.map((g, j) => (
              <text key={g} x={-w / 2 + 8 + j * 48} y={y + 20} className="rack-val">
                <tspan className="faint">{GAS_LABEL[g]} </tspan>
                {fmtGas(g, a.live[g])}
              </text>
            ))}
          </g>
        );
      })}
      {!as.length && (
        <text y={4} textAnchor="middle" className="faint">
          No analysers
        </text>
      )}
    </>
  );
}

/** Label text, kept upright and placed off the symbol. */
function NodeLabel({ n, sym }: { n: LNode; sym: LSymbol }) {
  if (!n.label || n.symbol === "tube" || n.symbol === "offsheet" || n.symbol === "bank_block" || n.symbol === "status_tile") return null;
  const [, h] = nodeSize(n, sym);
  const above = n.symbol === "gauge" || n.symbol === "bag_out" || n.symbol === "vent";
  const y = above ? n.y - h / 2 - 5 : n.y + h / 2 + 12;
  return (
    <text x={n.x} y={y} textAnchor="middle" className="node-label">
      {n.label}
    </text>
  );
}

/** One layout node with its state overlays (fault, inhibited, pending, held, selected). */
export function MimicNode({ n, sym, look, onClick }: { n: LNode; sym: LSymbol; look: NodeLook; onClick?: () => void }) {
  if (n.symbol === "label" || n.symbol === "annotation") {
    return (
      <text x={n.x} y={n.y} className={n.symbol === "label" ? "section-label" : "annotation"} data-node={n.id}>
        {n.label}
      </text>
    );
  }
  const [w, h] = nodeSize(n, sym);
  const moving = look.hasFb && look.cmd !== undefined && look.cmd !== look.on && !look.fault;
  const cls = ["sym", `sym-${n.symbol}`, look.on ? "on" : "", look.fault ? "fault" : "", look.clickable ? "clickable" : "", n.plain ? "plain" : ""];
  const pad = 5;
  const bx = n.x - w / 2 - pad;
  const by = n.y - h / 2 - pad;
  const title = nodeTitle(n, look);
  return (
    <g className={cls.join(" ")} onClick={onClick} data-node={n.id}>
      <title>{title}</title>
      {look.clickable && <rect x={bx} y={by} width={w + 2 * pad} height={h + 2 * pad} className="hit" />}
      <g transform={`translate(${n.x} ${n.y}) rotate(${n.rotation})`}>
        <Glyph n={n} sym={sym} look={look} />
      </g>
      {look.inhibited && (
        <>
          <rect x={bx} y={by} width={w + 2 * pad} height={h + 2 * pad} className="inhibit-hatch" />
          <text x={n.x} y={by - 3} textAnchor="middle" className="badge-text inh">
            INH
          </text>
        </>
      )}
      {look.fault && (
        <g transform={`translate(${bx + w + 2 * pad} ${by})`}>
          <circle r={7} className="fault-badge" />
          <text y={4} textAnchor="middle" className="badge-text">
            !
          </text>
        </g>
      )}
      {look.override && !look.inhibited && (
        <text x={bx} y={by - 2} className="badge-text held">
          M
        </text>
      )}
      {(look.pending || moving) && (
        <rect x={bx} y={by} width={w + 2 * pad} height={h + 2 * pad} rx={4} className={look.pending ? "pending-ring" : "moving-ring"} />
      )}
      {look.blocking && <rect x={bx - 4} y={by - 4} width={w + 2 * pad + 8} height={h + 2 * pad + 8} rx={6} className="blocker-ring" />}
      {look.selected && <rect x={bx - 2} y={by - 2} width={w + 2 * pad + 4} height={h + 2 * pad + 4} rx={5} className="selected-ring" />}
      <NodeLabel n={n} sym={sym} />
    </g>
  );
}

function nodeTitle(n: LNode, look: NodeLook): string {
  const parts = [n.label ?? n.bind?.id ?? n.id];
  if (n.bind?.kind === "device") {
    parts[0] = `${n.label ?? ""} ${n.bind.id}`.trim();
    if (look.on !== undefined) parts.push(look.on ? "energised / running" : "de-energised / stopped");
    if (look.hasFb && look.cmd !== look.on) parts.push(`commanded ${look.cmd ? "on" : "off"}`);
    if (!look.hasFb) parts.push("no feedback: shows the command");
    if (look.fault) parts.push("FAULT: feedback doesn't match the command");
    if (look.inhibited) parts.push("inhibited (out of service)");
    if (look.override) parts.push("held by maintenance");
    if (look.pending) parts.push("request pending");
  }
  if (n.plain) parts.push("not controlled on this bank (fixed path)");
  if (look.instrument) {
    const i = look.instrument;
    parts.push(`${i.value.toFixed(1)} ${i.unit}`, i.quality !== "good" ? `quality ${i.quality}` : i.alarm !== "Normal" ? i.alarm : "normal");
  }
  if (look.flow) parts.push(FLOW_LABEL[look.flow]);
  else if (look.valveOpen) parts.push("valve open, but nothing is flowing from here");
  if (look.blocking) parts.push("named in the interlock refusal: close it first");
  return parts.join(" · ");
}
