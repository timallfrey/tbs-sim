import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { LNode } from "../src/api/types";
import { PidSvg, type LookFn } from "../src/pid/PidSvg";
import type { NodeLook } from "../src/pid/Symbols";
import { api } from "./api";
import type { Design, Preview, ScenarioInfo, SimReport, Spec, SpecBank, SpecPoint } from "./types";

type Tab = "config" | "points" | "pid" | "outputs" | "sim";
const TABS: [Tab, string][] = [
  ["config", "Configurator"],
  ["points", "Site details"],
  ["pid", "P&ID"],
  ["outputs", "Outputs"],
  ["sim", "Sim test"],
];
const CAL = ["zero", "span_co", "span_co2", "span_ch4", "air_analyser_room", "air_pump_room"];
const CAL_LABEL: Record<string, string> = {
  zero: "Zero",
  span_co: "CO",
  span_co2: "CO2",
  span_ch4: "CH4",
  air_analyser_room: "Air AR",
  air_pump_room: "Air PR",
};
const PRESETS: [number, number][] = [
  [1, 10],
  [1, 40],
  [2, 20],
  [4, 10],
];

/**
 * The Norditech Engineering Tool (PLAN.md §16): spec a system from a
 * standard design revision, review everything it generates, test it on the
 * bench sim, and export a signed config package for the site server.
 */
export function App() {
  const [designs, setDesigns] = useState<Design[]>([]);
  const [names, setNames] = useState<string[]>([]);
  const [name, setName] = useState("bench-mine");
  const [spec, setSpec] = useState<Spec | null>(null);
  const [parked, setParked] = useState<SpecPoint[]>([]); // details beyond the point total, kept for a re-spec back
  const [preview, setPreview] = useState<Preview | null>(null);
  const [tab, setTabState] = useState<Tab>(() => (TABS.find(([t]) => `#${t}` === location.hash)?.[0] ?? "config"));
  const setTab = (t: Tab) => {
    setTabState(t);
    history.replaceState(null, "", `#${t}`);
  };
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [note, setNote] = useState("");

  useEffect(() => {
    api.designs().then(setDesigns).catch(() => {});
    api.specs().then(setNames).catch(() => {});
  }, []);
  const load = useCallback((n: string) => {
    setMsg(null);
    api
      .spec(n)
      .then((s) => {
        setSpec(s);
        setParked([]);
        setName(n);
      })
      .catch((e) => setMsg({ ok: false, text: (e as Error).message }));
  }, []);
  useEffect(() => load("bench-mine"), [load]);

  // Preview: everything regenerated from the spec, shortly after each edit.
  useEffect(() => {
    if (!spec) return;
    const t = setTimeout(() => api.preview(spec).then(setPreview).catch((e) => setMsg({ ok: false, text: (e as Error).message })), 300);
    return () => clearTimeout(t);
  }, [spec]);

  const design = designs.find((d) => d.name === spec?.design.name && d.revision === spec?.design.revision);
  const total = spec?.banks.reduce((n, b) => n + (b.points || 0), 0) ?? 0;

  // Changing the banks keeps every point's details by number; details beyond
  // the new total are parked, and come back if the total grows again.
  const setBanks = (banks: SpecBank[]) => {
    if (!spec) return;
    const newTotal = banks.reduce((n, b) => n + (b.points || 0), 0);
    const all = [...spec.points, ...parked];
    const changed = JSON.stringify(banks.map((b) => [b.id, b.points])) !== JSON.stringify(spec.banks.map((b) => [b.id, b.points]));
    setSpec({
      ...spec,
      banks: changed ? banks.map((b) => ({ ...b, sequence: undefined })) : banks,
      points: all.filter((p) => p.n <= newTotal).sort((a, b) => a.n - b.n),
    });
    setParked(all.filter((p) => p.n > newTotal));
  };

  if (!spec) {
    return <div className="empty">{msg?.text ?? "Loading spec…"}</div>;
  }
  const problems = preview?.problems ?? [];

  const save = async () => {
    try {
      const r = await api.saveSpec(name, spec);
      setMsg({ ok: true, text: `Saved ${r.saved}` });
      api.specs().then(setNames);
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };
  const exportPkg = async () => {
    try {
      const f = await api.export(spec, note);
      setMsg({ ok: true, text: `Signed and downloaded ${f}. Install it on the site server: Configuration → Install a package.` });
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };

  return (
    <div className="app eng">
      <header className="topbar">
        <span className="brand">Norditech Engineering Tool</span>
        <span className="site">internal · never shipped to sites</span>
        <span className="spacer" />
        <select value={names.includes(name) ? name : ""} onChange={(e) => e.target.value && load(e.target.value)} aria-label="Spec">
          <option value="">spec…</option>
          {names.map((n) => (
            <option key={n}>{n}</option>
          ))}
        </select>
        <span className="pill">{preview?.arrangement ?? "…"}</span>
        <span className={`pill ${problems.length ? "bad" : "ok"}`} title={problems.join("\n")}>
          <span className="dot" />
          {problems.length ? `${problems.length} problem${problems.length > 1 ? "s" : ""}` : "valid"}
        </span>
      </header>
      <nav className="nav">
        {TABS.map(([t, label]) => (
          <a key={t} className={tab === t ? "active" : ""} href="#" onClick={(e) => (e.preventDefault(), setTab(t))}>
            {label}
          </a>
        ))}
      </nav>
      <main>
        <div className="panel eng-actions">
          <label className="field inline">
            Spec name
            <input value={name} onChange={(e) => setName(e.target.value)} />
          </label>
          <button className="btn" onClick={save}>
            Save spec
          </button>
          <span className="spacer" />
          <label className="field inline">
            Package note
            <input value={note} placeholder="e.g. re-spec as 4×10" onChange={(e) => setNote(e.target.value)} />
          </label>
          <button className="btn primary" disabled={problems.length > 0 || !preview?.outputs} onClick={exportPkg}>
            Sign and export package
          </button>
        </div>
        {msg && <div className={msg.ok ? "ok-note" : "refusal"}>{msg.text}</div>}
        {problems.length > 0 && (
          <div className="panel">
            <div className="panel-head">Problems (fix these to export)</div>
            <ul className="problems">
              {problems.map((p) => (
                <li key={p}>{p}</li>
              ))}
            </ul>
          </div>
        )}
        {tab === "config" && <Configurator spec={spec} setSpec={setSpec} setBanks={setBanks} designs={designs} design={design} total={total} parked={parked.length} />}
        {tab === "points" && <SiteDetails spec={spec} setSpec={setSpec} total={total} design={design} />}
        {tab === "pid" && <PidTab spec={spec} setSpec={setSpec} preview={preview} />}
        {tab === "outputs" && <Outputs preview={preview} />}
        {tab === "sim" && <SimTest spec={spec} ok={!problems.length} />}
      </main>
    </div>
  );
}

function Configurator({
  spec,
  setSpec,
  setBanks,
  designs,
  design,
  total,
  parked,
}: {
  spec: Spec;
  setSpec: (s: Spec) => void;
  setBanks: (b: SpecBank[]) => void;
  designs: Design[];
  design?: Design;
  total: number;
  parked: number;
}) {
  const banks = spec.banks;
  const set = (i: number, patch: Partial<SpecBank>) => setBanks(banks.map((b, j) => (j === i ? { ...b, ...patch } : b)));
  const preset = (n: number, pts: number) => {
    const out: SpecBank[] = [];
    for (let i = 0; i < n; i++) {
      const id = String.fromCharCode(65 + i);
      const old = banks.find((b) => b.id === id);
      out.push({ ...(old ?? { id, cabinet: spec.site.cabinets[0]?.id ?? "CAB1", analysers: 2 }), points: pts });
    }
    setBanks(out);
  };
  let first = 1;
  return (
    <>
      <div className="panel">
        <div className="panel-head">Site and design</div>
        <div className="eng-grid">
          <label className="field">
            Site ID
            <input value={spec.site.id} onChange={(e) => setSpec({ ...spec, site: { ...spec.site, id: e.target.value } })} />
          </label>
          <label className="field">
            Site name
            <input value={spec.site.name} onChange={(e) => setSpec({ ...spec, site: { ...spec.site, name: e.target.value } })} />
          </label>
          <label className="field">
            Config version (bump for every package)
            <input type="number" min={1} value={spec.version} onChange={(e) => setSpec({ ...spec, version: Number(e.target.value) })} />
          </label>
          <label className="field">
            Standard design revision
            <select
              value={`${spec.design.name}|${spec.design.revision}`}
              onChange={(e) => {
                const [name, rev] = e.target.value.split("|");
                setSpec({ ...spec, design: { name, revision: Number(rev) } });
              }}
            >
              {designs.map((d) => (
                <option key={`${d.name}|${d.revision}`} value={`${d.name}|${d.revision}`}>
                  {d.name} rev {d.revision}
                </option>
              ))}
            </select>
          </label>
        </div>
        {design && (
          <p className="muted" style={{ padding: "0 14px" }}>
            {design.description}. PLC program v{design.program_version}; up to {design.max_banks} banks and {design.max_points} points; point IO on
            modules of {design.points_per_io_module}.
          </p>
        )}
      </div>
      <div className="panel">
        <div className="panel-head">
          Banks
          <span className="spacer" />
          {PRESETS.map(([n, p]) => (
            <button key={`${n}x${p}`} className="btn" onClick={() => preset(n, p)}>
              {n}×{p}
            </button>
          ))}
        </div>
        <table className="list eng-banks">
          <thead>
            <tr>
              <th>Bank</th>
              <th>Points</th>
              <th>Numbers</th>
              <th>Cabinet</th>
              <th>Analysers</th>
              <th>Bag port</th>
              <th>GC tap</th>
              <th>Crossover</th>
              <th>Cal inlets</th>
              <th>Purge pumps</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {banks.map((b, i) => {
              const from = first;
              first += b.points || 0;
              const cal = b.cal ?? CAL;
              return (
                <tr key={b.id}>
                  <td className="num">{b.id}</td>
                  <td>
                    <input className="num-in" type="number" min={1} max={40} value={b.points} onChange={(e) => set(i, { points: Number(e.target.value) })} />
                  </td>
                  <td className="muted num">
                    {from}–{first - 1}
                  </td>
                  <td>
                    <select value={b.cabinet} onChange={(e) => set(i, { cabinet: e.target.value })}>
                      {spec.site.cabinets.map((c) => (
                        <option key={c.id}>{c.id}</option>
                      ))}
                    </select>
                  </td>
                  <td>
                    <select value={b.analysers} onChange={(e) => set(i, { analysers: Number(e.target.value), analyser_ranges: undefined, range_switch: undefined })}>
                      <option value={1}>1 (single range)</option>
                      <option value={2}>2 (low + high)</option>
                    </select>
                  </td>
                  <td>
                    <input type="checkbox" checked={b.bag_port ?? true} onChange={(e) => set(i, { bag_port: e.target.checked ? undefined : false })} />
                  </td>
                  <td>
                    <input type="checkbox" checked={!!b.gc_tap} onChange={(e) => set(i, { gc_tap: e.target.checked || undefined })} />
                  </td>
                  <td>
                    <select value={b.crossover ?? ""} onChange={(e) => set(i, { crossover: e.target.value || undefined })}>
                      <option value="">none</option>
                      {banks
                        .filter((o) => o.id !== b.id)
                        .map((o) => (
                          <option key={o.id}>{o.id}</option>
                        ))}
                    </select>
                  </td>
                  <td className="cal-boxes">
                    {CAL.map((g) => (
                      <label key={g} title={g}>
                        <input
                          type="checkbox"
                          checked={cal.includes(g)}
                          onChange={(e) => {
                            const next = e.target.checked ? CAL.filter((x) => x === g || cal.includes(x)) : cal.filter((x) => x !== g);
                            set(i, { cal: next.length === CAL.length ? undefined : next });
                          }}
                        />
                        {CAL_LABEL[g]}
                      </label>
                    ))}
                  </td>
                  <td>
                    <input
                      className="num-in"
                      type="number"
                      min={0}
                      max={4}
                      value={b.purge_pumps ?? 0}
                      title="0 = the design default"
                      onChange={(e) => set(i, { purge_pumps: Number(e.target.value) || undefined })}
                    />
                  </td>
                  <td>
                    <button className="btn" disabled={banks.length < 2} onClick={() => setBanks(banks.filter((_, j) => j !== i))}>
                      Remove
                    </button>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
        <div className="row" style={{ padding: "8px 14px" }}>
          <button
            className="btn"
            disabled={banks.length >= (design?.max_banks ?? 4)}
            onClick={() => setBanks([...banks, { id: String.fromCharCode(65 + banks.length), cabinet: spec.site.cabinets[0]?.id ?? "CAB1", points: 10, analysers: 2 }])}
          >
            Add bank
          </button>
          <span className={total > (design?.max_points ?? 40) ? "bad-text" : "muted"}>
            {total} of {design?.max_points ?? 40} points. Points are numbered consecutively through the banks; each keeps its site details by number.
            {parked > 0 && ` ${parked} point(s)' details are kept aside beyond the total.`}
          </span>
        </div>
        <div style={{ display: "flex", alignItems: "center", gap: 16, padding: "8px 14px" }}>
          <label style={{ display: "flex", alignItems: "center", gap: 6, whiteSpace: "nowrap" }} title="A local beacon/siren driven by the PLC whenever a last-resort limit is latched (site output, absent by default)">
            <input type="checkbox" checked={!!spec.lr_beacon} onChange={(e) => setSpec({ ...spec, lr_beacon: e.target.checked || undefined })} />
            Last-resort beacon/siren
          </label>
          <span className="muted">
            PLC last-resort limits come from each point's class (Site details). Classes and levels are VERIFY placeholders from {design ? `${design.name} rev ${design.revision}` : "the design"}.
          </span>
        </div>
      </div>
    </>
  );
}

const DEFAULT_TUBE = { length_m: 1000, bore_mm: 6.35, purge_flow_lpm: 2.0 };

function SiteDetails({ spec, setSpec, total, design }: { spec: Spec; setSpec: (s: Spec) => void; total: number; design?: Design }) {
  const byN = new Map(spec.points.map((p) => [p.n, p]));
  const lrClasses = (spec.last_resort ?? design?.last_resort)?.classes ?? {};
  const classes = Object.keys(lrClasses).sort();
  const classText = (k: string) => {
    const c = lrClasses[k];
    return [c.co_ppm != null && `CO ≥ ${c.co_ppm} ppm`, c.ch4_pct != null && `CH4 ≥ ${c.ch4_pct} %`, c.o2_pct != null && `O2 ≤ ${c.o2_pct} %`].filter(Boolean).join(", ") || "no limits";
  };
  const bankOf: string[] = [];
  for (const b of spec.banks) for (let i = 0; i < (b.points || 0); i++) bankOf.push(b.id);
  const set = (n: number, patch: Partial<SpecPoint>) =>
    setSpec({ ...spec, points: spec.points.map((p) => (p.n === n ? { ...p, ...patch } : p)) });
  const missing = Array.from({ length: total }, (_, i) => i + 1).filter((n) => !byN.has(n));
  const fill = () =>
    setSpec({
      ...spec,
      points: [...spec.points, ...missing.map((n) => ({ n, name: `Point ${n}`, tube: { ...DEFAULT_TUBE } }))].sort((a, b) => a.n - b.n),
    });
  const num = (v: string) => (v === "" ? 0 : Number(v));
  return (
    <div className="panel">
      <div className="panel-head">
        Site details ({spec.points.length} of {total} points described)
        <span className="spacer" />
        {missing.length > 0 && (
          <button className="btn" onClick={fill}>
            Add {missing.length} missing with defaults
          </button>
        )}
      </div>
      <table className="list eng-points">
        <thead>
          <tr>
            <th>#</th>
            <th>ID</th>
            <th>Bank</th>
            <th>Name</th>
            <th>Tube m</th>
            <th>Bore mm</th>
            <th>Purge L/min</th>
            <th>Map x</th>
            <th>Map y</th>
            <th>On</th>
            <th>Priority</th>
            <th>Profile</th>
            <th title="Last-resort point class: sets the PLC's last-resort limits">Class</th>
          </tr>
        </thead>
        <tbody>
          {Array.from({ length: total }, (_, i) => i + 1).map((n) => {
            const p = byN.get(n);
            if (!p)
              return (
                <tr key={n} className="missing">
                  <td className="num">{n}</td>
                  <td colSpan={11} className="bad-text">
                    No site details: name and tube needed
                  </td>
                </tr>
              );
            return (
              <tr key={n}>
                <td className="num">{n}</td>
                <td className="num">{p.id || `P${String(n).padStart(2, "0")}`}</td>
                <td>{bankOf[n - 1]}</td>
                <td>
                  <input value={p.name} onChange={(e) => set(n, { name: e.target.value })} />
                </td>
                <td>
                  <input className="num-in" type="number" value={p.tube.length_m} onChange={(e) => set(n, { tube: { ...p.tube, length_m: num(e.target.value) } })} />
                </td>
                <td>
                  <input className="num-in" type="number" step="0.01" value={p.tube.bore_mm} onChange={(e) => set(n, { tube: { ...p.tube, bore_mm: num(e.target.value) } })} />
                </td>
                <td>
                  <input className="num-in" type="number" step="0.1" value={p.tube.purge_flow_lpm} onChange={(e) => set(n, { tube: { ...p.tube, purge_flow_lpm: num(e.target.value) } })} />
                </td>
                <td>
                  <input className="num-in" type="number" value={p.map?.x ?? ""} onChange={(e) => set(n, { map: { x: num(e.target.value), y: p.map?.y ?? 0 } })} />
                </td>
                <td>
                  <input className="num-in" type="number" value={p.map?.y ?? ""} onChange={(e) => set(n, { map: { x: p.map?.x ?? 0, y: num(e.target.value) } })} />
                </td>
                <td>
                  <input type="checkbox" checked={p.enabled ?? true} onChange={(e) => set(n, { enabled: e.target.checked ? undefined : false })} />
                </td>
                <td>
                  <input className="num-in" type="number" min={0} value={p.priority ?? 0} title="0 or 1 = normal" onChange={(e) => set(n, { priority: num(e.target.value) || undefined })} />
                </td>
                <td>
                  <select value={p.alarm_profile ?? ""} onChange={(e) => set(n, { alarm_profile: e.target.value || undefined })}>
                    <option value="">default</option>
                    {Object.keys(spec.alarm_profiles ?? {})
                      .filter((k) => k !== "default")
                      .map((k) => (
                        <option key={k}>{k}</option>
                      ))}
                  </select>
                </td>
                <td>
                  <select value={p.class ?? ""} className={p.class ? "" : "bad-text"} onChange={(e) => set(n, { class: e.target.value || undefined })}>
                    <option value="">class…</option>
                    {classes.map((k) => (
                      <option key={k} title={classText(k)}>
                        {k}
                      </option>
                    ))}
                  </select>
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

/** The generated P&ID, with the engineer's layout overrides (nudges and notes; never bindings). */
function PidTab({ spec, setSpec, preview }: { spec: Spec; setSpec: (s: Spec) => void; preview: Preview | null }) {
  const sheets = preview?.sheets ?? [];
  const [sheetId, setSheetId] = useState("overview");
  const [sel, setSel] = useState<string | null>(null);
  const [text, setText] = useState("");
  const holder = useRef<HTMLDivElement>(null);
  const sheet = sheets.find((s) => s.id === sheetId) ?? sheets[0];
  const pid = spec.pid ?? {};
  const look: LookFn = useMemo(
    () => (n: LNode) => {
      const l: NodeLook = { selected: n.id === sel, clickable: n.symbol !== "junction" };
      return [l, l.clickable ? () => setSel(n.id) : undefined];
    },
    [sel],
  );
  if (!sheet) return <div className="empty">{preview?.problems.length ? "Fix the problems to see the P&ID." : "Generating…"}</div>;
  const key = sel ? `${sheet.id}/${sel}` : "";
  const nudge = (dx: number, dy: number) => {
    const cur = pid.nudge?.[key] ?? { dx: 0, dy: 0 };
    setSpec({ ...spec, pid: { ...pid, nudge: { ...pid.nudge, [key]: { dx: cur.dx + dx, dy: cur.dy + dy } } } });
  };
  const reset = () => {
    const rest = { ...pid.nudge };
    delete rest[key];
    setSpec({ ...spec, pid: { ...pid, nudge: rest } });
  };
  const notes = (pid.annotations ?? []).map((a, i) => ({ ...a, i })).filter((a) => a.sheet === sheet.id);
  const saveSvg = () => {
    const svg = holder.current?.querySelector("svg");
    if (!svg) return;
    const clone = svg.cloneNode(true) as SVGSVGElement;
    clone.setAttribute("viewBox", `0 0 ${sheet.width} ${sheet.height}`);
    clone.setAttribute("xmlns", "http://www.w3.org/2000/svg");
    const css = [...document.styleSheets].flatMap((s) => [...s.cssRules].map((r) => r.cssText)).filter((r) => r.includes(".mimic") || r.includes(":root")).join("\n");
    const style = document.createElementNS("http://www.w3.org/2000/svg", "style");
    style.textContent = css.replaceAll(".mimic ", "");
    clone.prepend(style);
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([clone.outerHTML], { type: "image/svg+xml" }));
    a.download = `${spec.site.id}-v${spec.version}-${sheet.id}.svg`;
    a.click();
  };
  return (
    <>
      <div className="row">
        <div className="seg" role="tablist" aria-label="Sheet">
          {sheets.map((s) => (
            <button key={s.id} className={s.id === sheet.id ? "on" : ""} onClick={() => (setSheetId(s.id), setSel(null))}>
              {s.id === "overview" ? "Overview" : s.name}
            </button>
          ))}
        </div>
        <span className="spacer" />
        <button className="btn" onClick={saveSvg} title="As-built P&ID (print it to PDF from a browser)">
          Export SVG
        </button>
      </div>
      <div className="split mimic-split">
        <div className="panel mimic-panel" ref={holder}>
          <PidSvg key={sheet.id} sheet={sheet} look={look} label={`P&ID ${sheet.name}`} />
        </div>
        <div className="col">
          <div className="panel">
            <div className="panel-head">Layout overrides</div>
            <div className="panel-body col">
              <p className="muted">Generated from the spec. Click a symbol to nudge it. Bindings never change here.</p>
              {sel ? (
                <>
                  <div>
                    Selected <code>{sel}</code>
                    {pid.nudge?.[key] && (
                      <span className="muted">
                        {" "}
                        (moved {pid.nudge[key].dx}, {pid.nudge[key].dy})
                      </span>
                    )}
                  </div>
                  <div className="row">
                    <button className="btn" onClick={() => nudge(-10, 0)}>
                      ←
                    </button>
                    <button className="btn" onClick={() => nudge(0, -10)}>
                      ↑
                    </button>
                    <button className="btn" onClick={() => nudge(0, 10)}>
                      ↓
                    </button>
                    <button className="btn" onClick={() => nudge(10, 0)}>
                      →
                    </button>
                    <button className="btn" onClick={reset} disabled={!pid.nudge?.[key]}>
                      Reset
                    </button>
                  </div>
                </>
              ) : (
                <p className="faint">Nothing selected.</p>
              )}
              <label className="field">
                Add a note to this sheet
                <input value={text} onChange={(e) => setText(e.target.value)} />
              </label>
              <button
                className="btn"
                disabled={!text}
                onClick={() => {
                  setSpec({ ...spec, pid: { ...pid, annotations: [...(pid.annotations ?? []), { sheet: sheet.id, x: 40, y: sheet.height - 30, text }] } });
                  setText("");
                }}
              >
                Add note
              </button>
              {notes.map((a) => (
                <div key={a.i} className="row">
                  <span>{a.text}</span>
                  <button className="btn" onClick={() => setSpec({ ...spec, pid: { ...pid, annotations: (pid.annotations ?? []).filter((_, j) => j !== a.i) } })}>
                    Delete
                  </button>
                </div>
              ))}
              {preview?.warnings.length ? (
                <div className="refusal">
                  Overrides that no longer apply (they are kept but ignored):
                  <ul>
                    {preview.warnings.map((w) => (
                      <li key={w}>{w}</li>
                    ))}
                  </ul>
                </div>
              ) : null}
            </div>
          </div>
        </div>
      </div>
    </>
  );
}

function Outputs({ preview }: { preview: Preview | null }) {
  const [view, setView] = useState<"io" | "checklist" | "params" | "config">("io");
  const [onlyUsed, setOnlyUsed] = useState(false);
  const o = preview?.outputs;
  if (!o) return <div className="empty">{preview?.problems.length ? "Fix the problems to generate the outputs." : "Generating…"}</div>;
  const rows = onlyUsed ? o.io_list.filter((r) => r.status === "in use") : o.io_list;
  return (
    <div className="panel">
      <div className="panel-head">
        <div className="seg">
          {(
            [
              ["io", "IO list"],
              ["checklist", "Commissioning checklist"],
              ["params", "PLC parameters"],
              ["config", "Engineering config"],
            ] as const
          ).map(([v, l]) => (
            <button key={v} className={view === v ? "on" : ""} onClick={() => setView(v)}>
              {l}
            </button>
          ))}
        </div>
        <span className="spacer" />
        <span className="muted num">
          config v{o.manifest.config_version} · program v{o.manifest.program_version} · parameter checksum {o.manifest.params_checksum}
        </span>
      </div>
      {view === "io" && (
        <>
          <label className="row" style={{ padding: "6px 14px" }}>
            <input type="checkbox" checked={onlyUsed} onChange={(e) => setOnlyUsed(e.target.checked)} /> Only IO in use
          </label>
          <table className="list">
            <thead>
              <tr>
                <th>Module</th>
                <th>Ch</th>
                <th>Signal</th>
                <th>Tag</th>
                <th>Device</th>
                <th>Description</th>
                <th>Status</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((r, i) => (
                <tr key={i} className={r.status === "in use" ? "" : "faint"}>
                  <td>{r.module}</td>
                  <td className="num">{r.channel || ""}</td>
                  <td>{r.signal}</td>
                  <td className="num">{r.tag}</td>
                  <td>{r.device}</td>
                  <td>{r.desc}</td>
                  <td>{r.status}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}
      {view === "checklist" && <pre className="eng-pre">{o.checklist}</pre>}
      {view === "params" && <pre className="eng-pre">{o.params}</pre>}
      {view === "config" && <pre className="eng-pre">{preview?.config}</pre>}
    </div>
  );
}

function SimTest({ spec, ok }: { spec: Spec; ok: boolean }) {
  const [scens, setScens] = useState<ScenarioInfo[]>([]);
  const [scen, setScen] = useState("");
  const [dur, setDur] = useState("");
  const [busy, setBusy] = useState(false);
  const [rep, setRep] = useState<SimReport | null>(null);
  const [err, setErr] = useState<string | null>(null);
  useEffect(() => {
    api.scenarios().then(setScens).catch(() => {});
  }, []);
  const run = async () => {
    setBusy(true);
    setErr(null);
    setRep(null);
    try {
      setRep(await api.simtest(spec, scen, dur));
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const peaks = rep ? Object.entries(rep.peaks).sort((a, b) => b[1].co_ppm - a[1].co_ppm).slice(0, 8) : [];
  return (
    <div className="panel">
      <div className="panel-head">Sim test: run this config on the bench sim before export</div>
      <div className="row" style={{ padding: "10px 14px" }}>
        <label className="field inline">
          Scenario
          <select value={scen} onChange={(e) => setScen(e.target.value)}>
            <option value="">fresh air, cold start</option>
            {scens.map((s) => (
              <option key={s.name} value={s.name} title={s.description}>
                {s.name} ({s.duration})
              </option>
            ))}
          </select>
        </label>
        <label className="field inline">
          Plant time
          <input value={dur} placeholder="default" onChange={(e) => setDur(e.target.value)} style={{ width: 90 }} />
        </label>
        <button className="btn primary" disabled={!ok || busy} onClick={run}>
          {busy ? "Running…" : "Run"}
        </button>
      </div>
      {err && <div className="refusal">{err}</div>}
      {rep && (
        <div className="panel-body col">
          <div className={rep.pass ? "ok-note" : "refusal"}>
            {rep.scenario}, {rep.sim_time} of plant time: {rep.verdict}
          </div>
          <table className="list">
            <thead>
              <tr>
                <th>Bank</th>
                <th>State at end</th>
                <th>Points sampled</th>
                <th>Valid readings</th>
              </tr>
            </thead>
            <tbody>
              {rep.banks.map((b) => (
                <tr key={b.id}>
                  <td>{b.id}</td>
                  <td>{b.state}</td>
                  <td className="num">
                    {b.points_sampled} / {b.points}
                  </td>
                  <td className="num">{b.valid_readings}</td>
                </tr>
              ))}
            </tbody>
          </table>
          {(rep.faults ?? []).length > 0 && (
            <div>
              <h3>Faults</h3>
              <ul>
                {(rep.faults ?? []).map((f) => (
                  <li key={f}>{f}</li>
                ))}
              </ul>
            </div>
          )}
          {(rep.notable ?? []).length > 0 && (
            <div>
              <h3>Scenario events</h3>
              <ul className="muted">
                {(rep.notable ?? []).map((f, i) => (
                  <li key={i}>{f}</li>
                ))}
              </ul>
            </div>
          )}
          {peaks.length > 0 && (
            <div>
              <h3>Highest CO</h3>
              <p className="muted">{peaks.map(([p, v]) => `${p} ${v.co_ppm.toFixed(0)} ppm`).join(" · ")}</p>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
