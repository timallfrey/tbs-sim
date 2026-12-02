import { CheckCircle2, CircleDashed, Loader2, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { api } from "../../api/client";
import type { AnalyserState, BankState, DeviceState, GasKey, State } from "../../api/types";
import { fmtAge, fmtGas, fmtTime, GAS_KEYS, GAS_LABEL, GAS_UNIT } from "../../lib/format";
import { deviceControlBlock, deviceOnOf, isBusy, steadiness, type Pending, type Sample } from "../../lib/mimic";
import { useAuth } from "../../live/AuthContext";
import type { Commands } from "../../live/useCommands";
import type { Selection } from "./MimicCanvas";

const CAL_LABEL: Record<string, string> = {
  zero: "Zero",
  span_co: "CO span",
  span_co2: "CO₂ span",
  span_ch4: "CH₄ span",
  air_analyser_room: "Analyser-room air",
  air_pump_room: "Pump-room air",
};

/** The outcome of an operator request, in plain words. */
export function PendingNote({ p, onDismiss, onPick }: { p: Pending | undefined; onDismiss: () => void; onPick?: (deviceId: string) => void }) {
  if (!p) return null;
  const text: Record<string, string> = {
    sending: "Sending to the PLC…",
    confirming: "Accepted. Waiting for the PLC to report it…",
  };
  const busy = isBusy(p);
  return (
    <div className={`pending-note ${busy ? "busy" : "failed"}`} role="status">
      {busy ? <Loader2 size={14} className="spin" /> : <X size={14} />}
      <span>
        <b>{p.label}</b>: {busy ? text[p.phase] : <Linked text={p.message ?? ""} ids={p.blocking ?? []} onPick={onPick} />}
      </span>
      {!busy && (
        <button className="icon-btn" style={{ border: "none", padding: 0, marginLeft: "auto" }} onClick={onDismiss} aria-label="Dismiss">
          <X size={13} />
        </button>
      )}
    </div>
  );
}

/** Message text with the named device IDs as links that select them on the mimic. */
function Linked({ text, ids, onPick }: { text: string; ids: string[]; onPick?: (id: string) => void }) {
  if (!onPick || !ids.length) return <>{text}</>;
  const parts = text.split(new RegExp(`(${ids.map((i) => i.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join("|")})`));
  return (
    <>
      {parts.map((part, i) =>
        ids.includes(part) ? (
          <a key={i} href="#" className="device-link" onClick={(e) => (e.preventDefault(), onPick(part))} title={`Show ${part} on the mimic`}>
            {part}
          </a>
        ) : (
          part
        ),
      )}
    </>
  );
}

/** Bank mode, who holds it, and entering / leaving maintenance. */
export function MaintenancePanel({ bank, state, canOperate, cmds }: { bank: BankState; state: State; canOperate: boolean; cmds: Commands }) {
  const [reason, setReason] = useState("");
  const [confirmLeave, setConfirmLeave] = useState(false);
  const key = `mode:${bank.id}`;
  const p = cmds.pending.get(key);
  const inMaint = bank.mode === "Maintenance";
  const commsOk = state.plc.comms_ok;
  const now = Date.parse(state.plc.clock);

  const { askPin, controlBlock } = useAuth();
  const setMode = async (mode: "maintenance" | "auto", why: string) => {
    // Taking a bank over asks for the PIN again (PLAN.md §18).
    const pin = mode === "maintenance" ? await askPin(`Take bank ${bank.id} into maintenance`) : undefined;
    if (pin === null) return false;
    return cmds.send(
      { code: "SetMode", bank: bank.id, mode, reason: why, pin },
      {
        key,
        label: mode === "maintenance" ? `Put bank ${bank.id} in maintenance` : `Return bank ${bank.id} to auto`,
        confirm: (s) => s.banks.find((b) => b.id === bank.id)?.mode === (mode === "maintenance" ? "Maintenance" : "Auto"),
      },
    );
  };

  return (
    <section className="panel">
      <h2>
        Bank {bank.id} <span className="spacer" style={{ flex: 1 }} />
        <span className={`chip ${inMaint ? "maint-chip" : ""}`}>{bank.mode}</span>
      </h2>
      <div className="panel-body col">
        <dl className="kv">
          <dt>State</dt>
          <dd>{bank.state}</dd>
          {bank.current_point && (
            <>
              <dt>Point</dt>
              <dd>{bank.current_point}</dd>
            </>
          )}
          {bank.route && (
            <>
              <dt>Route</dt>
              <dd>{bank.route.text}</dd>
            </>
          )}
          {bank.maint && (
            <>
              <dt>Held by</dt>
              <dd>
                {bank.maint.user} since {fmtTime(bank.maint.since)} ({fmtAge((now - Date.parse(bank.maint.since)) / 1000)})
              </dd>
            </>
          )}
          {bank.manual_remaining_s > 0 && (
            <>
              <dt>Times out</dt>
              <dd className="num">in {fmtAge(bank.manual_remaining_s)} (returns to auto)</dd>
            </>
          )}
        </dl>
        {!canOperate ? (
          <div className="faint">{controlBlock("technician") ?? "View only."} Taking a bank over needs a technician.</div>
        ) : !commsOk ? (
          <div className="faint">PLC comms lost: mode changes are unavailable.</div>
        ) : !inMaint ? (
          <form
            className="row"
            onSubmit={(e) => {
              e.preventDefault();
              setMode("maintenance", reason.trim()).then((ok) => ok && setReason(""));
            }}
          >
            <input className="text-in" style={{ flex: 1 }} placeholder="Reason (required)" value={reason} onChange={(e) => setReason(e.target.value)} />
            <button className="btn primary" disabled={!reason.trim() || isBusy(p)}>
              Enter maintenance
            </button>
          </form>
        ) : confirmLeave ? (
          <div className="confirm">
            <div>Return bank {bank.id} to auto? Any route ends, device inhibits are cleared and the PLC resumes the sampling sequence.</div>
            <div className="row">
              <button className="btn" onClick={() => setConfirmLeave(false)}>
                Cancel
              </button>
              <button
                className="btn primary"
                onClick={() => {
                  setConfirmLeave(false);
                  setMode("auto", "");
                }}
              >
                Return to auto
              </button>
            </div>
          </div>
        ) : (
          <button className="btn" disabled={isBusy(p)} onClick={() => setConfirmLeave(true)}>
            Leave maintenance…
          </button>
        )}
        <PendingNote p={p} onDismiss={() => cmds.dismiss(key)} />
      </div>
    </section>
  );
}

/** The selected device, instrument or analyser rack, with controls where allowed. */
export function SelectionPanel({
  sel,
  bank,
  state,
  canOperate,
  cmds,
  onClose,
  onPick,
}: {
  sel: Selection;
  bank: BankState;
  state: State;
  canOperate: boolean;
  cmds: Commands;
  onClose: () => void;
  onPick: (deviceId: string) => void;
}) {
  if (!sel) return <section className="panel panel-body faint">Select a device, instrument or the analyser rack for details.</section>;
  const head = (title: string, sub?: string) => (
    <h2>
      <span style={{ textTransform: "none", color: "var(--text)" }}>{title}</span>
      {sub && <span className="faint" style={{ textTransform: "none" }}>{sub}</span>}
      <span style={{ flex: 1 }} />
      <button className="icon-btn" onClick={onClose} aria-label="Close">
        <X size={14} />
      </button>
    </h2>
  );
  if (sel.kind === "device") {
    const d = state.devices.find((x) => x.id === sel.id);
    if (!d) return null;
    return (
      <section className="panel" data-testid="device-panel">
        {head(d.label || d.id, d.id)}
        <div className="panel-body col">
          <DeviceDetail d={d} />
          <DeviceControls d={d} bank={bank} state={state} canOperate={canOperate} cmds={cmds} onPick={onPick} />
        </div>
      </section>
    );
  }
  if (sel.kind === "instrument") {
    const i = state.instruments.find((x) => x.id === sel.id);
    if (!i) return null;
    return (
      <section className="panel">
        {head(i.label || i.id, i.id)}
        <div className="panel-body">
          <dl className="kv">
            <dt>Value</dt>
            <dd className="num">{i.quality === "good" ? `${i.value.toFixed(1)} ${i.unit}` : "—"}</dd>
            <dt>Quality</dt>
            <dd>{i.quality === "inactive" ? "not active (equipment off)" : i.quality}</dd>
            <dt>PLC alarm</dt>
            <dd style={{ color: i.alarm.endsWith("Alarm") ? "var(--bad)" : i.alarm.endsWith("Warning") ? "var(--warn)" : undefined }}>{i.alarm}</dd>
          </dl>
        </div>
      </section>
    );
  }
  const as = state.analysers.filter((a) => a.bank === bank.id);
  return (
    <section className="panel">
      {head(`Analysers, bank ${bank.id}`)}
      <div className="panel-body col">
        {as.map((a) => (
          <AnalyserRow key={a.id} a={a} state={state} canOperate={canOperate} cmds={cmds} />
        ))}
      </div>
    </section>
  );
}

function DeviceDetail({ d }: { d: DeviceState }) {
  const on = deviceOnOf(d);
  return (
    <dl className="kv">
      <dt>Reported</dt>
      <dd>
        <b>{on ? "On" : "Off"}</b>
        {!d.has_fb && <span className="faint"> (no feedback: the command)</span>}
      </dd>
      {d.has_fb && (
        <>
          <dt>Commanded</dt>
          <dd>{d.cmd ? "On" : "Off"}</dd>
        </>
      )}
      <dt>Status</dt>
      <dd>
        {d.fault ? <span style={{ color: "var(--bad)" }}>Fault: feedback doesn't match the command</span> : "Healthy"}
        {d.inhibited && <span className="tag warn" style={{ marginLeft: 6 }}>inhibited</span>}
        {d.manual_override && <span className="tag" style={{ marginLeft: 6 }}>held by maintenance</span>}
      </dd>
      {d.point && (
        <>
          <dt>Point</dt>
          <dd>{d.point}</dd>
        </>
      )}
    </dl>
  );
}

function DeviceControls({ d, bank, state, canOperate, cmds, onPick }: { d: DeviceState; bank: BankState; state: State; canOperate: boolean; cmds: Commands; onPick: (id: string) => void }) {
  const block = deviceControlBlock(bank, canOperate, state.plc.comms_ok);
  const key = `device:${d.id}`;
  const p = cmds.pending.get(key);
  const busy = isBusy(p);
  const on = deviceOnOf(d);
  const find = (s: State) => s.devices.find((x) => x.id === d.id);
  const setDevice = (want: boolean) =>
    cmds.send(
      { code: "SetDevice", device: d.id, arg: want ? 1 : 0 },
      { key, label: `${want ? "Switch on" : "Switch off"} ${d.id}`, confirm: (s) => deviceOnOf(find(s)) === want },
    );
  const setInhibit = (want: boolean) =>
    cmds.send(
      { code: "SetInhibit", device: d.id, arg: want ? 1 : 0, reason: want ? "inhibited from the mimic" : "" },
      { key, label: `${want ? "Inhibit" : "Return to service"} ${d.id}`, confirm: (s) => find(s)?.inhibited === want },
    );
  return (
    <>
      {block ? (
        <div className="faint">{block}</div>
      ) : (
        <div className="row">
          <button className="btn" disabled={busy || d.inhibited || on === true} onClick={() => setDevice(true)}>
            Switch on
          </button>
          <button className="btn" disabled={busy || d.inhibited || on === false} onClick={() => setDevice(false)}>
            Switch off
          </button>
          <span style={{ flex: 1 }} />
          <button className="btn" disabled={busy} onClick={() => setInhibit(!d.inhibited)}>
            {d.inhibited ? "Return to service" : "Inhibit"}
          </button>
        </div>
      )}
      <PendingNote p={p} onDismiss={() => cmds.dismiss(key)} onPick={onPick} />
    </>
  );
}

function AnalyserRow({ a, state, canOperate, cmds }: { a: AnalyserState; state: State; canOperate: boolean; cmds: Commands }) {
  const key = `analyser:${a.id}`;
  const p = cmds.pending.get(key);
  const set = (want: boolean) =>
    cmds.send(
      { code: "SetAnalyserInhibit", analyser: a.id, arg: want ? 1 : 0, reason: want ? "inhibited from the mimic" : "" },
      { key, label: `${want ? "Inhibit" : "Return to service"} ${a.id}`, confirm: (s) => s.analysers.find((x) => x.id === a.id)?.inhibited === want },
    );
  return (
    <div className="analyser-row">
      <div className="row">
        <b>{a.id}</b>
        <span className="tag">{a.range}</span>
        {!a.comms_ok && <span className="tag bad">no comms</span>}
        {a.inhibited && <span className="tag warn">inhibited</span>}
        {a.in_cal && <span className="tag">in cal</span>}
        {a.status.map((s) => (
          <span key={s} className="tag bad">
            {s}
          </span>
        ))}
        <span style={{ flex: 1 }} />
        {canOperate && state.plc.comms_ok && (
          <button className="btn" disabled={isBusy(p)} onClick={() => set(!a.inhibited)}>
            {a.inhibited ? "Return to service" : "Inhibit"}
          </button>
        )}
      </div>
      <div className="row num">
        {GAS_KEYS.map((g) => (
          <span key={g}>
            <span className="faint">{GAS_LABEL[g]}</span> {fmtGas(g, a.live[g])} <span className="faint">{GAS_UNIT[g]}</span>
          </span>
        ))}
      </div>
      <PendingNote p={p} onDismiss={() => cmds.dismiss(key)} />
    </div>
  );
}

/** Maintenance workflows: bag sampling, GC, the manual calibration check. */
export function WorkflowPanel({ bank, state, canOperate, cmds }: { bank: BankState; state: State; canOperate: boolean; cmds: Commands }) {
  const [gases, setGases] = useState<{ name: string; expected: Record<string, number> }[]>([]);
  const points = state.points.filter((p) => p.bank === bank.id && p.enabled);
  const [point, setPoint] = useState(points[0]?.id ?? "");
  const [gas, setGas] = useState("zero");
  const hasGC = state.devices.some((d) => d.bank === bank.id && d.kind === "gc");
  const hasBag = state.devices.some((d) => d.bank === bank.id && d.kind === "bag_in");
  useEffect(() => {
    api.calGases(bank.id).then(setGases).catch(() => setGases([]));
  }, [bank.id]);

  const key = `route:${bank.id}`;
  const p = cmds.pending.get(key);
  const busy = isBusy(p);
  const routeIs = (kind: string | null) => (s: State) => (s.banks.find((b) => b.id === bank.id)?.route?.kind ?? null) === kind;
  const start = (code: string, label: string, kind: string, extra: { point?: string; gas?: string } = {}) =>
    cmds.send({ code, bank: bank.id, ...extra }, { key, label, confirm: routeIs(kind) });
  const end = () => cmds.send({ code: "EndRoute", bank: bank.id }, { key, label: "End the route", confirm: routeIs(null) });

  const blocked = !canOperate
    ? "View only: log in with the operate role."
    : !state.plc.comms_ok
      ? "PLC comms lost."
      : bank.mode !== "Maintenance"
        ? "Enter maintenance to run these."
        : null;

  return (
    <section className="panel">
      <h2>Workflows</h2>
      <div className="panel-body col">
        {blocked ? (
          <div className="faint">{blocked}</div>
        ) : bank.route ? (
          <>
            <div>
              Route active: <b>{bank.route.text}</b>
            </div>
            {bank.route.kind === "Cal" && bank.route.gas ? (
              <CalCheck bank={bank} state={state} gas={gases.find((g) => g.name === bank.route!.gas)} onDone={end} />
            ) : (
              <button className="btn" disabled={busy} onClick={end}>
                End route
              </button>
            )}
          </>
        ) : (
          <>
            <div className="wf">
              <div className="wf-title">Bag sample in</div>
              <div className="faint">Draw a sample bag through the analysers.</div>
              <button className="btn" disabled={busy || !hasBag} onClick={() => start("RouteBagIn", "Route bag in", "BagIn")}>
                Start bag in
              </button>
            </div>
            <div className="wf">
              <div className="wf-title">Fill a bag / send to GC</div>
              <div className="row">
                <select className="text-in" value={point} onChange={(e) => setPoint(e.target.value)} aria-label="Point">
                  {points.map((pt) => (
                    <option key={pt.id} value={pt.id}>
                      {pt.id} {pt.name}
                    </option>
                  ))}
                </select>
                <button className="btn" disabled={busy || !point} onClick={() => start("RouteToBagPort", `Route ${point} to the bag port`, "BagOut", { point })}>
                  Bag out
                </button>
                {hasGC && (
                  <button className="btn" disabled={busy || !point} onClick={() => start("RouteToGC", `Route ${point} to the GC`, "GC", { point })}>
                    To GC
                  </button>
                )}
              </div>
            </div>
            <div className="wf">
              <div className="wf-title">Calibration check</div>
              <div className="row">
                <select className="text-in" value={gas} onChange={(e) => setGas(e.target.value)} aria-label="Cal gas">
                  {(gases.length ? gases.map((g) => g.name) : Object.keys(CAL_LABEL)).map((g) => (
                    <option key={g} value={g}>
                      {CAL_LABEL[g] ?? g}
                    </option>
                  ))}
                </select>
                <button className="btn" disabled={busy} onClick={() => start("StartCalRoute", `Flow ${CAL_LABEL[gas] ?? gas}`, "Cal", { gas })}>
                  Flow gas
                </button>
              </div>
            </div>
          </>
        )}
        <PendingNote p={p} onDismiss={() => cmds.dismiss(key)} />
      </div>
    </section>
  );
}

/**
 * The manual calibration check: each analyser's live reading against the
 * cylinder, how steady it is, and accept / abort (recorded, then the route
 * ends). It records what was seen; it doesn't adjust the analysers.
 */
function CalCheck({ bank, state, gas, onDone }: { bank: BankState; state: State; gas: { name: string; expected: Record<string, number> } | undefined; onDone: () => Promise<boolean> }) {
  const as = state.analysers.filter((a) => a.bank === bank.id && !a.inhibited);
  const hist = useRef(new Map<string, Sample[]>());
  const now = Date.parse(state.plc.clock);
  const [note, setNote] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  // Collect live readings for the steadiness indicator.
  useEffect(() => {
    if (!state.plc.comms_ok) return;
    for (const a of as) {
      for (const g of GAS_KEYS) {
        const v = a.live[g];
        if (v == null) continue;
        const k = `${a.id}.${g}`;
        const arr = (hist.current.get(k) ?? []).filter((s) => now - s.t <= 60_000);
        if (!arr.length || arr[arr.length - 1].t !== now) arr.push({ t: now, v });
        hist.current.set(k, arr);
      }
    }
  });
  const gasCols = useMemo(() => GAS_KEYS.filter((g) => gas?.expected[g] !== undefined), [gas]);

  const record = async (result: "accepted" | "aborted") => {
    if (!gas) return;
    setSaving(true);
    setError(null);
    try {
      const measured: Record<string, Record<string, number>> = {};
      for (const a of as) measured[a.id] = Object.fromEntries(GAS_KEYS.filter((g) => a.live[g] != null).map((g) => [g, a.live[g]!]));
      await api.recordCalibration({ bank: bank.id, gas: gas.name, result, note, measured });
      await onDone();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="col">
      <table className="list cal-table">
        <thead>
          <tr>
            <th>Analyser</th>
            {gasCols.map((g) => (
              <th key={g} className="r">
                {GAS_LABEL[g]} <span className="faint">{GAS_UNIT[g]}</span>
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          <tr className="expected">
            <td className="faint">Cylinder</td>
            {gasCols.map((g) => (
              <td key={g} className="r num faint">
                {fmtGas(g as GasKey, gas?.expected[g])}
              </td>
            ))}
          </tr>
          {as.map((a) => (
            <tr key={a.id}>
              <td>{a.id}</td>
              {gasCols.map((g) => {
                const st = steadiness(hist.current.get(`${a.id}.${g}`) ?? [], g, now);
                return (
                  <td key={g} className="r num" title={st.spread == null ? "Settling: not enough history yet" : `Spread over 30 s: ${fmtGas(g, st.spread)}`}>
                    {fmtGas(g, a.live[g])}{" "}
                    {st.steady ? <CheckCircle2 size={12} color="var(--ok)" aria-label="steady" /> : <CircleDashed size={12} className="faint" aria-label="settling" />}
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
      <div className="faint">Ticks show a reading steady over 30 s. Compare against the cylinder and decide; nothing is adjusted automatically.</div>
      <input className="text-in" placeholder="Note (optional)" value={note} onChange={(e) => setNote(e.target.value)} />
      <div className="row">
        <button className="btn primary" disabled={saving || !gas} onClick={() => record("accepted")}>
          Accept and end
        </button>
        <button className="btn" disabled={saving || !gas} onClick={() => record("aborted")}>
          Abort and end
        </button>
      </div>
      {error && <div style={{ color: "var(--bad)" }}>{error}</div>}
    </div>
  );
}
