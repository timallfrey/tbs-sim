import { useState } from "react";
import { Age, GasCell, usePointParam, ZoneChip } from "../components/ui";
import { fmtAge, GAS_KEYS, GAS_LABEL, GAS_UNIT } from "../lib/format";
import { useLive, usePlcNow } from "../live/LiveContext";

/** Full-width point list; clicking a row opens the point drawer. */
export function Points() {
  const live = useLive();
  const now = usePlcNow();
  const [selected, openPoint] = usePointParam();
  const [bank, setBank] = useState<string>("");
  const s = live.state;
  if (!s) return <div className="empty">Waiting for the server…</div>;
  const points = s.points.filter((p) => !bank || p.bank === bank);

  return (
    <div className="panel">
      <div className="panel-head">
        Points
        <select value={bank} onChange={(e) => setBank(e.target.value)} style={{ background: "var(--panel-2)", color: "var(--text)", border: "1px solid var(--border)", borderRadius: 4 }}>
          <option value="">All banks</option>
          {s.banks.map((b) => (
            <option key={b.id} value={b.id}>
              Bank {b.id}
            </option>
          ))}
        </select>
      </div>
      <table className="list">
        <thead>
          <tr>
            <th>Point</th>
            <th>Name</th>
            <th>Bank</th>
            {GAS_KEYS.map((g) => (
              <th key={g} className="r">
                {GAS_LABEL[g]} <span className="faint">{GAS_UNIT[g]}</span>
              </th>
            ))}
            <th>Explosibility</th>
            <th className="r">Reading age</th>
            <th className="r">Gas age</th>
            <th>Tube</th>
          </tr>
        </thead>
        <tbody>
          {points.map((p) => {
            const v = p.latest;
            const sampling = s.banks.some((b) => b.current_point === p.id);
            return (
              <tr key={p.id} onClick={() => openPoint(p.id)} className={`${selected === p.id ? "selected" : ""} ${p.enabled ? "" : "disabled"}`}>
                <td className="mono">
                  {p.id}
                  {p.alarm && <span className={`alarm-dot ${p.alarm}`} title={`Active ${p.alarm}`} />}
                  {sampling && (
                    <span title="Being sampled now" style={{ color: "var(--accent)" }}>
                      {" "}
                      ●
                    </span>
                  )}
                </td>
                <td>{p.name}</td>
                <td>{p.bank}</td>
                {GAS_KEYS.map((g) => (
                  <td key={g} className="r">
                    <GasCell g={v?.gases[g]} gas={g} />
                  </td>
                ))}
                <td>{p.enabled ? <ZoneChip zone={v?.coward_zone} /> : <span className="faint">disabled</span>}</td>
                <td className="r">{p.enabled ? <Age time={v?.time} now={now} revisitS={p.revisit_s} /> : ""}</td>
                <td className="r num">{v?.gas_age_s != null ? fmtAge(v.gas_age_s) : "—"}</td>
                <td style={{ color: p.tube_fault ? "var(--bad)" : "var(--muted)" }}>{p.tube_fault ? p.tube_fault_code : "OK"}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
