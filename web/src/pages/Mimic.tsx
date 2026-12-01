import { useEffect, useState } from "react";
import { Navigate, useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import type { Layout } from "../api/types";
import { MimicCanvas, type Selection } from "../components/mimic/MimicCanvas";
import { MaintenancePanel, SelectionPanel, WorkflowPanel } from "../components/mimic/Panels";
import { FLOW_COLOR, FLOW_LABEL } from "../components/mimic/Symbols";
import { usePointParam } from "../components/ui";
import type { FlowKind } from "../lib/flow";
import { useAuth } from "../live/AuthContext";
import { useLive } from "../live/LiveContext";
import { useCommands } from "../live/useCommands";
import { useFitHeight } from "../lib/useFit";

/**
 * System Maintenance: one bank's pneumatics as the PLC reports them, with
 * maintenance mode, direct device control, and the maintenance workflows.
 */
export function Mimic() {
  const { bank: bankId } = useParams();
  const live = useLive();
  const { can } = useAuth();
  const nav = useNavigate();
  const [, openPoint] = usePointParam();
  const cmds = useCommands();
  const [layout, setLayout] = useState<Layout | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [sel, setSel] = useState<Selection>(null);
  const [split, setSplit] = useState<HTMLDivElement | null>(null);
  const fit = useFitHeight(split);

  const s = live.state;
  const bank = s?.banks.find((b) => b.id === bankId);

  useEffect(() => {
    if (!bankId) return;
    setLayout(null);
    setError(null);
    setSel(null);
    api.layout(bankId).then(setLayout).catch((e) => setError((e as Error).message));
  }, [bankId]);

  if (!s) return <div className="empty">Waiting for the server…</div>;
  if (!bankId && s.banks.length) return <Navigate to={`/mimic/${s.banks[0].id}`} replace />;
  if (!bank) return <div className="empty">No bank {bankId}.</div>;
  const canOperate = can("operate");

  return (
    <>
      <div className="row">
        <div className="seg" role="tablist" aria-label="Bank">
          {s.banks.map((b) => (
            <button key={b.id} className={b.id === bankId ? "on" : ""} onClick={() => nav(`/mimic/${b.id}`)}>
              Bank {b.id}
              {b.mode === "Maintenance" && <span className="maint-dot" title="In maintenance" />}
            </button>
          ))}
        </div>
        <span style={{ flex: 1 }} />
        <Legend />
      </div>
      {bank.mode === "Maintenance" && (
        <div className="maint-banner" role="status">
          Bank {bank.id} is in maintenance{bank.maint ? ` (${bank.maint.user})` : ""}: the PLC isn't sampling it automatically.
          {bank.route ? ` Route: ${bank.route.text}.` : ""}
        </div>
      )}
      <div className={`split mimic-split ${fit ? "fit" : ""}`} ref={setSplit} style={fit ? { height: fit } : undefined}>
        <div className="panel mimic-panel">
          {error ? (
            <div className="empty">Layout: {error}</div>
          ) : !layout ? (
            <div className="empty">Loading layout…</div>
          ) : (
            <MimicCanvas layout={layout} state={s} pending={cmds.pending} selected={sel} onSelect={setSel} onPoint={openPoint} />
          )}
        </div>
        <div className="col">
          <MaintenancePanel bank={bank} state={s} canOperate={canOperate} cmds={cmds} />
          <SelectionPanel sel={sel} bank={bank} state={s} canOperate={canOperate} cmds={cmds} onClose={() => setSel(null)} onPick={(id) => setSel({ kind: "device", id })} />
          <WorkflowPanel key={bank.id} bank={bank} state={s} canOperate={canOperate} cmds={cmds} />
        </div>
      </div>
    </>
  );
}

function Legend() {
  return (
    <div className="legend">
      {(Object.keys(FLOW_COLOR) as FlowKind[]).map((k) => (
        <span key={k}>
          <i style={{ background: FLOW_COLOR[k], height: 4, borderRadius: 2 }} />
          {FLOW_LABEL[k]}
        </span>
      ))}
      <span title="Filled legs show the open path; a filled actuator or pump triangle means energised / running">◆ filled = open / running</span>
      <span title="A tube, cylinder or air inlet whose valve is open while nothing flows from it">
        <i className="legend-open" /> valve open, no flow
      </span>
      <span>
        <i className="legend-pending" /> pending
      </span>
      <span>
        <i className="legend-inh" /> inhibited
      </span>
    </div>
  );
}
