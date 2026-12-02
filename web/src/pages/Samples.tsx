import { X } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { api } from "../api/client";
import type { ImportRow, Sample, SampleDetail } from "../api/types";
import { LabResultCard } from "../components/LabResults";
import { fmtDateTime } from "../lib/format";
import { useAuth } from "../live/AuthContext";
import { useLive } from "../live/LiveContext";

const STATE: Record<Sample["state"], string> = {
  routing: "routing to the bag port",
  filled: "filled: awaiting the lab",
  analysing: "at the GC",
  resulted: "results in",
  cancelled: "cancelled",
};
const STATE_TAG: Record<Sample["state"], string> = { routing: "warn", filled: "", analysing: "warn", resulted: "ok", cancelled: "faint" };

/**
 * Bag and GC samples (PLAN.md §9): request a bag of a point (the PLC
 * routes its tube to the bag port), confirm it's filled, print its label,
 * and record the lab's results (entry or CSV import). Results feed the
 * lab-only fire indicators, combined combustibles with H2, and the check
 * against the analysers.
 */
export function Samples() {
  const live = useLive();
  const { canControl, controlBlock } = useAuth();
  const [params, setParams] = useSearchParams();
  const open = params.get("sample");
  const [list, setList] = useState<Sample[] | null>(null);
  const [point, setPoint] = useState("");
  const [kind, setKind] = useState<"bag" | "gc">("bag");
  const [note, setNote] = useState("");
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const [rows, setRows] = useState<ImportRow[] | null>(null);
  const csv = useRef<HTMLInputElement>(null);
  const reload = useCallback(() => {
    api.samples().then(setList).catch((e) => setMsg({ ok: false, text: (e as Error).message }));
  }, []);
  useEffect(reload, [reload]);
  const setOpen = (id: string | null) => {
    const p = new URLSearchParams(params);
    if (id) p.set("sample", id);
    else p.delete("sample");
    setParams(p, { replace: true });
  };
  const points = live.state?.points ?? [];
  const gcBanks = new Set((live.state?.devices ?? []).filter((d) => d.kind === "gc").map((d) => d.bank));

  const request = async () => {
    try {
      setMsg(null);
      const s = await api.requestSample(point, kind, note);
      setNote("");
      reload();
      setOpen(s.id);
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };
  const importCsv = async (f: File) => {
    try {
      setRows(await api.importLab(f));
      reload();
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    } finally {
      if (csv.current) csv.current.value = "";
    }
  };

  return (
    <>
      <div className="panel">
        <div className="panel-head">Take a sample</div>
        <div className="panel-body col">
          <div className="row">
            <select value={point} onChange={(e) => setPoint(e.target.value)} aria-label="Point">
              <option value="">point…</option>
              {points.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.id} {p.name} (bank {p.bank})
                </option>
              ))}
            </select>
            <select value={kind} onChange={(e) => setKind(e.target.value as "bag" | "gc")}>
              <option value="bag">bag (for the lab)</option>
              <option value="gc" disabled={!points.find((p) => p.id === point && gcBanks.has(p.bank))}>
                direct GC
              </option>
            </select>
            <input className="text-in" style={{ flex: 1 }} placeholder="Note (optional)" value={note} onChange={(e) => setNote(e.target.value)} />
            <button className="btn primary" disabled={!point || !canControl("operator")} onClick={request} title={controlBlock("operator") ?? ""}>
              Route to the {kind === "gc" ? "GC" : "bag port"}
            </button>
          </div>
          <p className="muted">
            The PLC holds the bank on this point while the bag is filled (up to the maintenance timeout). Confirm the fill in the sample, then print its
            label. {controlBlock("operator")}
          </p>
          {msg && <div className={msg.ok ? "ok-note" : "refusal"}>{msg.text}</div>}
        </div>
      </div>
      <div className="panel">
        <div className="panel-head">
          Samples
          <span className="spacer" />
          <input ref={csv} type="file" accept=".csv,text/csv" hidden onChange={(e) => e.target.files?.[0] && importCsv(e.target.files[0])} />
          <button className="btn" disabled={!canControl("technician")} title={controlBlock("technician") ?? "Columns: sample_id, lab_id, analysed_at, h2_pct, co_ppm, co2_pct, ch4_pct, o2_pct, n2_pct, c2h4_ppm, c2h6_ppm, ar_pct"} onClick={() => csv.current?.click()}>
            Import lab CSV…
          </button>
        </div>
        {rows && (
          <div className="panel-body">
            <table className="list compact">
              <tbody>
                {rows.map((r) => (
                  <tr key={r.row} className={r.ok ? "" : "bad-row"}>
                    <td className="num">row {r.row}</td>
                    <td className="num">{r.sample_id}</td>
                    <td>{r.ok ? `imported${r.warning ? `: ${r.warning}` : ""}` : r.error}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            <button className="btn" onClick={() => setRows(null)}>
              Close
            </button>
          </div>
        )}
        <table className="list">
          <thead>
            <tr>
              <th>Sample</th>
              <th>Point</th>
              <th>State</th>
              <th>Requested</th>
              <th>Filled</th>
            </tr>
          </thead>
          <tbody>
            {(list ?? []).map((s) => (
              <tr key={s.id} className="clickable" onClick={() => setOpen(s.id)}>
                <td className="num">{s.id}</td>
                <td>{s.point_id}</td>
                <td>
                  <span className={`tag ${STATE_TAG[s.state]}`}>{STATE[s.state]}</span>
                </td>
                <td className="muted">
                  {fmtDateTime(s.requested_at)} · {s.requested_by}
                </td>
                <td className="muted">{s.filled_at ? `${fmtDateTime(s.filled_at)} · ${s.filled_by}` : ""}</td>
              </tr>
            ))}
          </tbody>
        </table>
        {list && !list.length && <div className="empty">No samples yet.</div>}
      </div>
      {open && <SampleDrawer key={open} id={open} onClose={() => setOpen(null)} onChanged={reload} />}
    </>
  );
}

const ENTRY = ["h2_pct", "co_ppm", "co2_pct", "ch4_pct", "o2_pct", "n2_pct", "c2h4_ppm", "c2h6_ppm", "ar_pct"];

function SampleDrawer({ id, onClose, onChanged }: { id: string; onClose: () => void; onChanged: () => void }) {
  const live = useLive();
  const { canControl } = useAuth();
  const [d, setD] = useState<SampleDetail | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [entry, setEntry] = useState<Record<string, string>>({});
  const [labId, setLabId] = useState("");
  const [at, setAt] = useState("");
  const load = useCallback(() => {
    api.sample(id).then(setD).catch((e) => setErr((e as Error).message));
  }, [id]);
  // Follow the route while it's live (the PLC may time it out).
  useEffect(load, [load, live.state?.banks.map((b) => b.route?.kind ?? "").join()]);
  // A GC result arrives on its own: look for it while the sample waits.
  const waiting = d?.state === "analysing";
  useEffect(() => {
    if (!waiting) return;
    const t = setInterval(load, 5000);
    return () => clearInterval(t);
  }, [waiting, load]);
  useEffect(() => {
    if (d?.state === "resulted") onChanged();
  }, [d?.state, onChanged]);

  const act = async (f: () => Promise<unknown>) => {
    try {
      setErr(null);
      await f();
      load();
      onChanged();
    } catch (e) {
      setErr((e as Error).message);
    }
  };
  const save = () => {
    const gases: Record<string, number> = {};
    for (const k of ENTRY) if (entry[k]?.trim()) gases[k] = Number(entry[k]);
    act(async () => {
      await api.addLabResult(id, { lab_id: labId, analysed_at: new Date(at).toISOString(), gases, note: "" });
      setEntry({});
      setLabId("");
    });
  };

  return (
    <>
      <div className="drawer-backdrop" onClick={onClose} />
      <aside className="drawer" aria-label={`Sample ${id}`}>
        <div className="drawer-head">
          <div style={{ flex: 1 }}>
            <h2 className="num">{id}</h2>
            {d && (
              <div className="muted">
                {d.kind === "gc" ? "Direct GC" : "Bag"} · {d.point_id} {d.point_name} · bank {d.bank_id} · {STATE[d.state]}
              </div>
            )}
          </div>
          <button className="icon-btn" onClick={onClose} aria-label="Close">
            <X size={16} />
          </button>
        </div>
        <div className="drawer-body">
          {d && (
            <>
              <dl className="kv">
                <dt>Requested</dt>
                <dd>
                  {fmtDateTime(d.requested_at)} by {d.requested_by}
                </dd>
                {d.filled_at && (
                  <>
                    <dt>{d.kind === "gc" ? "Drawn" : "Filled"}</dt>
                    <dd>
                      {fmtDateTime(d.filled_at)} by {d.filled_by}
                    </dd>
                  </>
                )}
                {d.at_fill && (
                  <>
                    <dt>Analysers at fill</dt>
                    <dd className="num">
                      {Object.entries(d.at_fill.gases)
                        .map(([k, g]) => `${k} ${g.value.toFixed(k === "co_ppm" ? 0 : 2)} (${g.analyser})`)
                        .join(" · ")}{" "}
                      <span className="faint">read {fmtDateTime(d.at_fill.time)}</span>
                    </dd>
                  </>
                )}
                {d.note && (
                  <>
                    <dt>Note</dt>
                    <dd>{d.note}</dd>
                  </>
                )}
                {d.cancel_reason && (
                  <>
                    <dt>Cancelled</dt>
                    <dd>{d.cancel_reason}</dd>
                  </>
                )}
              </dl>
              <div className="row">
                {d.state === "routing" && (
                  <>
                    {d.route_holds ? (
                      <button className="btn primary" disabled={!canControl("operator")} onClick={() => act(() => api.fillSample(id, ""))}>
                        Bag filled
                      </button>
                    ) : (
                      <span className="refusal">The route has ended (timeout or trip): cancel and request again.</span>
                    )}
                  </>
                )}
                {d.kind === "gc" && d.route_holds && (
                  <button
                    className="btn primary"
                    disabled={!canControl("operator")}
                    title="The GC takes one sample per route: end it once the result is in, so the bank goes back to its cycle"
                    onClick={() => act(() => api.endSampleRoute(id))}
                  >
                    End GC route
                  </button>
                )}
                {(d.state === "routing" || d.state === "filled" || d.state === "analysing") && (
                  <button
                    className="btn"
                    disabled={!canControl("operator")}
                    onClick={() => {
                      const why = window.prompt("Why cancel this sample?");
                      if (why?.trim()) act(() => api.cancelSample(id, why));
                    }}
                  >
                    Cancel sample
                  </button>
                )}
                {d.kind === "bag" && d.state !== "routing" && d.state !== "cancelled" && (
                  <a className="btn" href={`/api/samples/${encodeURIComponent(id)}/label`} target="_blank" rel="noreferrer">
                    Print label
                  </a>
                )}
              </div>
              {d.kind === "gc" && d.state === "analysing" && (
                <p className="muted">
                  {d.route_holds
                    ? "The GC flushes its loop with this tube's gas, injects once and reports a few minutes later. The bank is held off its cycle until the route ends."
                    : "The route has ended; waiting for the GC's result."}
                </p>
              )}
              {d.results.map((r) => (
                <LabResultCard key={r.id} r={r} />
              ))}
              {(d.state === "filled" || d.state === "resulted") && canControl("technician") && (
                <div className="lab-card">
                  <b>Enter a lab result</b>
                  <div className="row">
                    <input className="text-in" placeholder="Lab ID" value={labId} onChange={(e) => setLabId(e.target.value)} />
                    <label className="row">
                      analysed
                      <input className="text-in" type="datetime-local" value={at} onChange={(e) => setAt(e.target.value)} />
                    </label>
                  </div>
                  <div className="lab-entry">
                    {ENTRY.map((k) => (
                      <label key={k}>
                        {k.replace("_pct", " %").replace("_ppm", " ppm").toUpperCase()}
                        <input className="text-in num-in" inputMode="decimal" value={entry[k] ?? ""} onChange={(e) => setEntry({ ...entry, [k]: e.target.value })} />
                      </label>
                    ))}
                  </div>
                  <p className="faint">Leave a gas empty if the lab didn't report it (empty is "not measured", never zero).</p>
                  <button className="btn primary" disabled={!at || !Object.values(entry).some((v) => v.trim())} onClick={save}>
                    Save result
                  </button>
                </div>
              )}
            </>
          )}
          {err && <div className="refusal">{err}</div>}
        </div>
      </aside>
    </>
  );
}
