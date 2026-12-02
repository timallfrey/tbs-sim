import { useCallback, useEffect, useState } from "react";
import { api } from "../api/client";
import type { AlarmSetting, OpRequest, PointSetting, SettingsView } from "../api/types";
import { Segmented } from "../components/ui";
import { fmtDateTime } from "../lib/format";
import { useAuth } from "../live/AuthContext";
import { useLive } from "../live/LiveContext";

type Tab = "points" | "alarms" | "approvals";
const METRIC: Record<string, string> = { co_ppm: "CO ppm", co2_pct: "CO2 %", ch4_pct: "CH4 %", o2_pct: "O2 %", graham: "Graham's", young: "Young's", co_co2: "CO/CO2" };

/**
 * Operational settings (PLAN.md §15.1): point enable and priority
 * (Technician), alarm levels within the engineered ranges (Site Admin).
 * Disabling a point and safety-gas levels need a second person. Everything
 * else is engineering config, changed only by a config package.
 */
export function Settings() {
  const live = useLive();
  const { me, canControl, controlBlock, askPin } = useAuth();
  const [tab, setTab] = useState<Tab>("points");
  const [v, setV] = useState<SettingsView | null>(null);
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null);
  const reload = useCallback(() => {
    api.settings().then(setV).catch((e) => setMsg({ ok: false, text: (e as Error).message }));
  }, []);
  const pending = live.state?.config.pending_settings ?? 0;
  useEffect(reload, [reload, pending, live.state?.config.app_checksum]);

  const change = async (kind: string, target: string, value: number, label: string) => {
    const reason = window.prompt(`Reason for ${label}:`);
    if (!reason?.trim()) return;
    try {
      const r = await api.changeSetting({ kind, target, value, reason });
      setMsg({ ok: true, text: r.state === "pending" ? `${label}: waiting for a second person to approve.` : `${label}: done.` });
      reload();
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };
  const decide = async (r: OpRequest, approve: boolean) => {
    const mine = r.requested_by === me?.user?.username;
    const pin = approve ? await askPin(`Approve ${r.key}: ${JSON.stringify(r.old)} → ${JSON.stringify(r.new)}`) : "";
    if (pin === null) return;
    const note = approve ? "" : (window.prompt(mine ? "Withdraw: note (optional)" : "Reject: why?") ?? "");
    try {
      await api.decideSetting(r.id, approve, pin, note);
      reload();
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message });
    }
  };

  if (!v) return <div className="empty">{msg?.text ?? "Loading…"}</div>;
  return (
    <div className="panel">
      <div className="panel-head">
        Operational settings
        <Segmented<Tab>
          options={[
            { value: "points", label: "Points" },
            { value: "alarms", label: "Alarm levels" },
            { value: "approvals", label: `Approvals${pending ? ` (${pending})` : ""}` },
          ]}
          value={tab}
          onChange={setTab}
        />
      </div>
      {msg && <div className={msg.ok ? "ok-note" : "refusal"}>{msg.text}</div>}
      {tab === "points" && <Points rows={v.points} block={controlBlock("technician")} can={canControl("technician")} change={change} />}
      {tab === "alarms" && <Alarms rows={v.alarms} block={controlBlock("site_admin")} can={canControl("site_admin")} change={change} />}
      {tab === "approvals" && <Approvals rows={v.requests} me={me?.user?.username} canApprove={canControl("site_admin")} canAct={canControl("technician")} decide={decide} />}
    </div>
  );
}

function Points({ rows, block, can, change }: { rows: PointSetting[]; block: string | null; can: boolean; change: (k: string, t: string, v: number, l: string) => void }) {
  return (
    <>
      <p className="muted" style={{ padding: "0 14px" }}>
        Technicians enable points and set priorities (sampled every N slots instead of in the normal order). Disabling a point needs a second
        person. {block}
      </p>
      <table className="list">
        <thead>
          <tr>
            <th>Point</th>
            <th>Name</th>
            <th>Bank</th>
            <th>Sampled</th>
            <th>Priority</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((p) => (
            <tr key={p.id}>
              <td className="num">{p.id}</td>
              <td>{p.name}</td>
              <td>{p.bank}</td>
              <td>
                <label className="row">
                  <input type="checkbox" disabled={!can} checked={p.enabled} onChange={(e) => change("point_enabled", p.id, e.target.checked ? 1 : 0, `${e.target.checked ? "enable" : "disable"} ${p.id}`)} />
                  {p.enabled !== p.base_enabled && <span className="tag warn">changed</span>}
                </label>
              </td>
              <td>
                <select
                  disabled={!can}
                  value={p.priority}
                  onChange={(e) => change("point_priority", p.id, Number(e.target.value), `${p.id} priority ${e.target.value}`)}
                >
                  {[1, 2, 3, 4, 6, 8].map((n) => (
                    <option key={n} value={n}>
                      {n === 1 ? "normal" : `every ${n} slots`}
                    </option>
                  ))}
                </select>
                {p.priority !== p.base_priority && <span className="tag warn">changed</span>}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </>
  );
}

function Alarms({ rows, block, can, change }: { rows: AlarmSetting[]; block: string | null; can: boolean; change: (k: string, t: string, v: number, l: string) => void }) {
  return (
    <>
      <p className="muted" style={{ padding: "0 14px" }}>
        Site Admins move alarm levels within the range engineered into the config package; levels without a range are fixed. Safety gases (CO,
        CO2, CH4, O2) need a second person. {block}
      </p>
      <table className="list">
        <thead>
          <tr>
            <th>Profile</th>
            <th>Metric</th>
            <th>Level</th>
            <th>Value</th>
            <th>Package</th>
            <th>Allowed range</th>
            <th />
          </tr>
        </thead>
        <tbody>
          {rows.map((a) => {
            const target = `${a.profile}/${a.metric}/${a.level}`;
            return (
              <tr key={target}>
                <td>{a.profile}</td>
                <td>
                  {METRIC[a.metric] ?? a.metric} {a.safety && <span className="tag" title="Needs a second person">2-person</span>}
                </td>
                <td>
                  {a.level} ({a.direction})
                </td>
                <td className="num">
                  {a.value} {a.value !== a.base && <span className="tag warn">changed</span>}
                </td>
                <td className="num muted">{a.base}</td>
                <td className="num muted">{a.adjust ? `${a.adjust[0]} – ${a.adjust[1]}` : "fixed"}</td>
                <td>
                  {a.adjust && (
                    <button
                      className="btn"
                      disabled={!can}
                      onClick={() => {
                        const s = window.prompt(`New ${a.level} level for ${METRIC[a.metric] ?? a.metric} (${a.profile}), ${a.adjust![0]}–${a.adjust![1]}:`, String(a.value));
                        if (s && !Number.isNaN(Number(s))) change("alarm_level", target, Number(s), `${a.profile} ${a.metric} ${a.level} → ${s}`);
                      }}
                    >
                      Change…
                    </button>
                  )}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </>
  );
}

function Approvals({
  rows,
  me,
  canApprove,
  canAct,
  decide,
}: {
  rows: OpRequest[];
  me?: string;
  canApprove: boolean;
  canAct: boolean;
  decide: (r: OpRequest, approve: boolean) => void;
}) {
  return (
    <table className="list">
      <thead>
        <tr>
          <th>Requested</th>
          <th>Setting</th>
          <th>Change</th>
          <th>Reason</th>
          <th>State</th>
          <th />
        </tr>
      </thead>
      <tbody>
        {rows.map((r) => (
          <tr key={r.id} className={r.state === "pending" ? "" : "faint"}>
            <td className="muted">
              {fmtDateTime(r.requested_at)} · {r.requested_by}
            </td>
            <td className="num">{r.key}</td>
            <td className="num">
              {JSON.stringify(r.old)} → {JSON.stringify(r.new)}
            </td>
            <td>{r.reason}</td>
            <td>
              {r.state}
              {r.decided_by && ` (${r.decided_by})`}
              {r.note && <span className="muted"> · {r.note}</span>}
            </td>
            <td>
              {r.state === "pending" &&
                (r.requested_by === me ? (
                  canAct && (
                    <button className="btn" onClick={() => decide(r, false)}>
                      Withdraw
                    </button>
                  )
                ) : (
                  canApprove && (
                    <>
                      <button className="btn primary" onClick={() => decide(r, true)}>
                        Approve
                      </button>{" "}
                      <button className="btn" onClick={() => decide(r, false)}>
                        Reject
                      </button>
                    </>
                  )
                ))}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
