import type { Layout, LNode } from "../api/types";

/** What kind of gas a live pipe carries, for colouring. */
export type FlowKind = "sample" | "purge" | "cal" | "air" | "bag" | "other";

export interface FlowResult {
  /** Live gas pipes and what they carry. */
  pipes: Map<string, FlowKind>;
  /** Sinks receiving gas (node id → kind), e.g. the analyser rack. */
  sinks: Map<string, FlowKind>;
  /** Point IDs whose tube is being drawn to the analysers / bag / GC. */
  sampling: Set<string>;
}

/**
 * Device states as the PLC reports them: true = energised/running, from
 * feedback where the device has it. undefined = unknown.
 */
export type DeviceOn = (deviceId: string) => boolean | undefined;

const SOURCE_KIND: Record<string, FlowKind> = { tube: "sample", cal: "cal", air: "air", bag: "bag", other: "other" };

/**
 * Traces the live gas paths through a resolved layout from the
 * PLC-reported device states: forward from every source, backward from
 * every sink, over the connections each symbol makes in its current state
 * (pumps one way only). A pipe is live when it lies on a path from a
 * source to a sink. With stale data, call with stale = true: nothing is
 * live, because an unknown route must never look like a live one.
 */
export function computeFlow(layout: Layout, deviceOn: DeviceOn, stale = false): FlowResult {
  const result: FlowResult = { pipes: new Map(), sinks: new Map(), sampling: new Set() };
  if (stale) return result;

  // Directed adjacency between "node.port" keys. Connections inside a
  // node (undirected) and pipes / pump passages (edges) are also kept
  // apart for pruning dead ends.
  const fwd = new Map<string, Set<string>>();
  const link = (a: string, b: string) => {
    if (!fwd.has(a)) fwd.set(a, new Set());
    fwd.get(a)!.add(b);
  };
  const inside: [string, string][] = [];
  const edges: { id?: string; a: string; b: string }[] = [];
  const both = (a: string, b: string) => {
    link(a, b);
    link(b, a);
  };

  for (const n of layout.nodes) {
    const sym = layout.symbols[n.symbol];
    if (!sym || sym.medium === "liquid") continue;
    const ports = Object.keys(n.ports);
    const all = (): [string, string][] => ports.flatMap((a, i) => ports.slice(i + 1).map((b) => [a, b] as [string, string]));
    if (n.plain) {
      for (const [a, b] of n.connect ?? []) {
        both(`${n.id}.${a}`, `${n.id}.${b}`);
        inside.push([`${n.id}.${a}`, `${n.id}.${b}`]);
      }
      continue;
    }
    const on = n.bind?.kind === "device" ? deviceOn(n.bind.id) : undefined;
    for (const r of sym.rules ?? []) {
      const active = r.when === "always" || (r.when === "on" && on === true) || (r.when === "off" && on === false);
      if (!active) continue;
      for (const [a, b] of r.connect?.length ? r.connect : all()) {
        if (r.directed) {
          link(`${n.id}.${a}`, `${n.id}.${b}`);
          edges.push({ a: `${n.id}.${a}`, b: `${n.id}.${b}` });
        } else {
          both(`${n.id}.${a}`, `${n.id}.${b}`);
          inside.push([`${n.id}.${a}`, `${n.id}.${b}`]);
        }
      }
    }
  }
  for (const p of layout.pipes) {
    if (p.kind !== "gas") continue;
    const a = `${p.from.node}.${p.from.port}`;
    const b = `${p.to.node}.${p.to.port}`;
    both(a, b);
    edges.push({ id: p.id, a, b });
  }
  const back = new Map<string, Set<string>>();
  for (const [a, bs] of fwd) for (const b of bs) {
    if (!back.has(b)) back.set(b, new Set());
    back.get(b)!.add(a);
  }

  const reach = (starts: string[], adj: Map<string, Set<string>>) => {
    const seen = new Set(starts);
    const stack = [...starts];
    while (stack.length) {
      for (const nb of adj.get(stack.pop()!) ?? []) {
        if (!seen.has(nb)) {
          seen.add(nb);
          stack.push(nb);
        }
      }
    }
    return seen;
  };
  const portsOf = (n: LNode) => Object.keys(n.ports).map((p) => `${n.id}.${p}`);

  // Backward reach from each sink kind. A vent fed through a purge pump is
  // a purge vent: tube gas reaching it is purge flow. Other vents (the
  // analyser bypass, the rack exhaust) carry sample gas.
  const purgePumpPorts = layout.nodes.filter((n) => n.symbol === "purge_pump").flatMap(portsOf);
  const sinkOf = (n: LNode) => {
    const k = layout.symbols[n.symbol].sink!;
    if (k !== "vent") return k;
    const up = reach(portsOf(n), back);
    return purgePumpPorts.some((p) => up.has(p)) ? "purge-vent" : "vent";
  };
  const sinkNodes = layout.nodes.filter((n) => layout.symbols[n.symbol]?.sink && !n.plain);
  const sinkKindOf = new Map(sinkNodes.map((n) => [n.id, sinkOf(n)]));
  const toSink = new Map<string, Set<string>>(); // sink kind → ports that can reach it
  for (const kind of new Set(sinkKindOf.values())) {
    toSink.set(kind, reach(sinkNodes.filter((n) => sinkKindOf.get(n.id) === kind).flatMap(portsOf), back));
  }

  // Forward from each source; label what each live pipe carries. Tube gas
  // that reaches only a vent (through a purge pump) is purge flow.
  const rank: Record<FlowKind, number> = { cal: 5, bag: 4, air: 3, other: 2, sample: 1, purge: 0 };
  const sources = layout.nodes.filter((n) => layout.symbols[n.symbol]?.source && !n.plain);
  for (const src of sources) {
    const from = reach(portsOf(src), fwd);
    for (const [sinkKind, reachSink] of toSink) {
      const live = (k: string) => from.has(k) && reachSink.has(k);
      if (!portsOf(src).some(live)) continue;
      let kind: FlowKind = SOURCE_KIND[layout.symbols[src.symbol].source!] ?? "other";
      if (kind === "sample" && sinkKind === "purge-vent") kind = "purge";
      if (kind === "sample" && src.bind?.kind === "point") result.sampling.add(src.bind.id);
      const terminals = [...portsOf(src), ...sinkNodes.filter((n) => sinkKindOf.get(n.id) === sinkKind).flatMap(portsOf)];
      for (const id of livePipes(live, inside, edges, terminals)) {
        const cur = result.pipes.get(id);
        if (cur === undefined || rank[kind] > rank[cur]) result.pipes.set(id, kind);
      }
      for (const sn of sinkNodes) {
        if (sinkKindOf.get(sn.id) === sinkKind && portsOf(sn).some(live)) {
          const cur = result.sinks.get(sn.id);
          if (cur === undefined || rank[kind] > rank[cur]) result.sinks.set(sn.id, kind);
        }
      }
    }
  }
  return result;
}

/**
 * The pipes on a source→sink path among the live ports: ports joined
 * inside a node are merged, then dead ends (branches that lead nowhere,
 * e.g. the sample header beyond the open point) are pruned back to the
 * terminals.
 */
function livePipes(live: (k: string) => boolean, inside: [string, string][], edges: { id?: string; a: string; b: string }[], terminals: string[]): string[] {
  const parent = new Map<string, string>();
  const find = (k: string): string => {
    let r = k;
    while (parent.has(r) && parent.get(r) !== r) r = parent.get(r)!;
    parent.set(k, r);
    return r;
  };
  for (const [a, b] of inside) {
    if (live(a) && live(b)) {
      const ra = find(a);
      const rb = find(b);
      if (ra !== rb) parent.set(ra, rb);
    }
  }
  const es = edges.filter((e) => live(e.a) && live(e.b)).map((e) => ({ ...e, u: find(e.a), v: find(e.b), gone: false }));
  const deg = new Map<string, number>();
  const at = new Map<string, typeof es>();
  for (const e of es) {
    for (const x of [e.u, e.v]) {
      deg.set(x, (deg.get(x) ?? 0) + 1);
      if (!at.has(x)) at.set(x, []);
      at.get(x)!.push(e);
    }
  }
  const term = new Set(terminals.filter(live).map(find));
  const queue = [...deg.keys()].filter((x) => (deg.get(x) ?? 0) <= 1 && !term.has(x));
  while (queue.length) {
    const x = queue.pop()!;
    for (const e of at.get(x) ?? []) {
      if (e.gone) continue;
      e.gone = true;
      for (const y of [e.u, e.v]) {
        deg.set(y, deg.get(y)! - 1);
        if (y !== x && deg.get(y)! <= 1 && !term.has(y)) queue.push(y);
      }
    }
  }
  return es.filter((e) => !e.gone && e.id).map((e) => e.id!);
}
