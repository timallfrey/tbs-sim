import { Pause, Play } from "lucide-react";
import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { BenchInfo } from "../api/types";
import { fmtDateTime } from "../lib/format";
import { useAuth } from "../live/AuthContext";
import { plantDur } from "../live/useBench";

const SPEEDS = [1, 20, 60, 120, 300, 600, 0];
const speedText = (v: number) => (v === 0 ? "flat out" : `${v}×`);

/**
 * The bench sim (PoC only, PLAN.md §20): what tbs-sim is running, and
 * starting another scenario on it for a demo, optionally clearing the
 * history first. A real site has no bench, and no page.
 */
export function Bench({ info, reload }: { info: BenchInfo | null; reload: () => void }) {
  const { canControl, controlBlock, askPin } = useAuth();
  const [scenario, setScenario] = useState("");
  const [speed, setSpeed] = useState(60);
  const [duration, setDuration] = useState("");
  const [keep, setKeep] = useState(true);
  const [clear, setClear] = useState(true);
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const st = info?.bench?.status;
  const scens = info?.bench?.scenarios ?? [];
  useEffect(() => {
    if (st && speed === 60 && st.speed) setSpeed(st.speed);
    // only on first load
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [st?.run]);

  if (!info) return <div className="empty">Loading…</div>;
  if (!info.available || !st)
    return (
      <div className="panel">
        <div className="panel-head">Bench sim</div>
        <div className="panel-body">
          <p className="muted">No bench sim is answering{info.error ? `: ${info.error}` : "."}</p>
          <p className="muted">
            Start one with <code>make sim</code> or <code>make scenario S=…</code> (the server finds it at <code>-bench</code>, default
            http://localhost:8091/bench).
          </p>
        </div>
      </div>
    );

  const chosen = scens.find((s) => s.name === scenario);
  const can = canControl("engineer");
  const control = async (action: "pause" | "resume" | "speed", v?: number) => {
    try {
      setMsg(null);
      await api.benchControl(action, v);
      reload();
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };
  const start = async () => {
    const what = scenario || "fresh air";
    if (clear && !window.confirm(`Start "${what}" and clear all recorded history (readings, events, alarms, samples)? Users, packages and settings are kept.`)) return;
    const pin = await askPin(`Start the bench sim on "${what}"${clear ? " and clear the history" : ""}`);
    if (!pin) return;
    setBusy(true);
    setMsg(null);
    try {
      const r = await api.benchRun({ scenario, speed, duration: duration.trim(), keep_running: keep, clear_history: clear, pin });
      reload();
      if (r.cleared) {
        setMsg({ ok: true, text: "Started, and the history is cleared. Reloading the HMI…" });
        setTimeout(() => window.location.reload(), 1200);
      } else {
        setMsg({ ok: true, text: "Started." });
      }
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    } finally {
      setBusy(false);
    }
  };

  const pct = st.duration_s > 0 ? Math.min(100, (100 * st.elapsed_s) / st.duration_s) : null;
  return (
    <>
      <div className="panel">
        <div className="panel-head">
          Now running on the bench
          <span className="spacer" />
          <span className="faint">PoC only: a real site has no bench sim</span>
        </div>
        <div className="panel-body col">
          <dl className="kv">
            <dt>Scenario</dt>
            <dd>
              <b>{st.scenario || "fresh air (no scenario)"}</b>
              {st.description && <span className="muted"> · {st.description}</span>}
            </dd>
            <dt>State</dt>
            <dd>
              <span className={`tag ${st.state === "running" ? "ok" : "warn"}`}>{st.state}</span>
              {st.state === "ended" && <span className="muted"> · paused at its end: the server shows PLC comms lost until you resume or start another</span>}
              {st.state === "paused" && <span className="muted"> · the PLC isn't scanning: the server shows PLC comms lost</span>}
            </dd>
            <dt>Plant time</dt>
            <dd className="num">
              {plantDur(st.elapsed_s)}
              {st.duration_s > 0 ? ` of ${plantDur(st.duration_s)}` : st.keep_running ? " (keeps running)" : ""} · clock {fmtDateTime(st.now)}
            </dd>
            <dt>Speed</dt>
            <dd>{speedText(st.speed)}</dd>
            <dt>Site plant</dt>
            <dd>
              {st.site} <span className="faint">({st.config}; the PLC's arrangement comes from the installed package)</span>
            </dd>
            <dt>Run</dt>
            <dd className="num">
              #{st.run}, started {fmtDateTime(st.started_at)}
            </dd>
          </dl>
          {pct != null && (
            <div className="bench-progress">
              <div style={{ width: `${pct}%` }} />
            </div>
          )}
          <div className="row">
            {st.state === "running" ? (
              <button className="btn" disabled={!can} title={controlBlock("engineer") ?? ""} onClick={() => control("pause")}>
                <Pause size={14} /> Pause
              </button>
            ) : (
              <button className="btn" disabled={!can} title={controlBlock("engineer") ?? ""} onClick={() => control("resume")}>
                <Play size={14} /> {st.state === "ended" ? "Carry on past the end" : "Resume"}
              </button>
            )}
            <label className="row">
              Speed
              <select value={st.speed} disabled={!can} onChange={(e) => control("speed", Number(e.target.value))}>
                {[...new Set([...SPEEDS, st.speed])].map((v) => (
                  <option key={v} value={v}>
                    {speedText(v)}
                  </option>
                ))}
              </select>
            </label>
          </div>
        </div>
      </div>

      <div className="panel">
        <div className="panel-head">Start a run</div>
        <div className="panel-body col">
          <div className="row">
            <label className="row">
              Scenario
              <select value={scenario} onChange={(e) => setScenario(e.target.value)}>
                <option value="">fresh air (no scenario)</option>
                {scens.map((s) => (
                  <option key={s.name} value={s.name}>
                    {s.name} ({plantDur(s.duration_s)})
                  </option>
                ))}
              </select>
            </label>
            <label className="row">
              Speed
              <select value={speed} onChange={(e) => setSpeed(Number(e.target.value))}>
                {SPEEDS.map((v) => (
                  <option key={v} value={v}>
                    {speedText(v)}
                  </option>
                ))}
              </select>
            </label>
            <label className="row" title="Plant time to run, e.g. 90m or 12h. Empty: the scenario's length.">
              Run for
              <input className="text-in" style={{ width: 90 }} placeholder={chosen ? plantDur(chosen.duration_s) : "forever"} value={duration} onChange={(e) => setDuration(e.target.value)} />
            </label>
          </div>
          {chosen && <p className="muted">{chosen.description}</p>}
          {scenario === "server-lost" && speed > 300 && <p className="refusal">server-lost needs 300× or slower: the PLC's heartbeat watchdog runs in real time.</p>}
          <label className="row">
            <input type="checkbox" checked={keep} onChange={(e) => setKeep(e.target.checked)} />
            Keep running after the end (gases hold their final values); otherwise it pauses there
          </label>
          <label className="row">
            <input type="checkbox" checked={clear} onChange={(e) => setClear(e.target.checked)} />
            <span>
              <b>Clear the history first</b>: readings, events, alarms, commands, calibrations and samples. Users, stations, config packages,
              settings and the audit log are kept.
            </span>
          </label>
          {!clear && (
            <p className="muted">
              Without clearing, the old run's readings stay. A sped-up run's clock was ahead of real time, so they look newer than the new run's
              (see the README's "Sped-up runs and the database").
            </p>
          )}
          <p className="muted">
            The new run starts at the current time with fresh plant and gases. The PLC keeps the parameters the server pushed, so the bank
            arrangement stays as installed.
          </p>
          <div className="row">
            <button className="btn primary" disabled={!can || busy} title={controlBlock("engineer") ?? ""} onClick={start}>
              {busy ? "Starting…" : "Start"}
            </button>
            {controlBlock("engineer") && <span className="muted">{controlBlock("engineer")}</span>}
          </div>
          {msg && <div className={msg.ok ? "ok-note" : "refusal"}>{msg.text}</div>}
        </div>
      </div>
    </>
  );
}

/** The strip under the top bar on every page while a bench sim is connected. */
export function BenchStrip({ info }: { info: BenchInfo | null }) {
  const st = info?.available ? info.bench?.status : undefined;
  if (!st) return null;
  return (
    <div className={`bench-strip ${st.state}`}>
      BENCH SIMULATION · {st.scenario || "fresh air"} · {speedText(st.speed)} · {plantDur(st.elapsed_s)}
      {st.duration_s > 0 ? ` of ${plantDur(st.duration_s)}` : ""}
      {st.state !== "running" ? ` · ${st.state.toUpperCase()}` : ""}
    </div>
  );
}
