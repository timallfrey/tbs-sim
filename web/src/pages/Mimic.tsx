import { useEffect, useState } from "react";
import { Navigate, useNavigate, useParams } from "react-router-dom";
import { api } from "../api/client";
import type { Layout, LBind } from "../api/types";
import { MimicCanvas, type Selection } from "../components/mimic/MimicCanvas";
import { OverviewCanvas } from "../components/mimic/OverviewCanvas";
import { MaintenancePanel, SelectionPanel, WorkflowPanel } from "../components/mimic/Panels";
import { FLOW_COLOR, FLOW_LABEL } from "../pid/Symbols";
import { usePointParam } from "../components/ui";
import type { FlowKind } from "../pid/flow";
import { useAuth } from "../live/AuthContext";
import { useLive } from "../live/LiveContext";
import { useCommands } from "../live/useCommands";
import { useFitHeight } from "../lib/useFit";

/**
 * System Maintenance: the P&IDs generated from the site config (PLAN.md
 * §17). The overview shows every bank module and the site-wide states; a
 * bank sheet shows its pneumatics as the PLC reports them, with
 * maintenance mode, direct device control and the maintenance workflows.
 */
export function Mimic() {
  const { bank: param } = useParams();
  const live = useLive();
  const { canControl } = useAuth();
  const nav = useNavigate();
  const [, openPoint] = usePointParam();
  const cmds = useCommands();
  const [layout, setLayout] = useState<Layout | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [sel, setSel] = useState<Selection>(null);
  const [split, setSplit] = useState<HTMLDivElement | null>(null);
  const fit = useFitHeight(split);

  const s = live.state;
  const overview = param === "overview";
  const bank = overview ? undefined : s?.banks.find((b) => b.id === param);
  // The sheets are generated from the active config: fetch again when it changes.
  const cfgKey = s ? `${s.config.app_version}:${s.config.app_checksum}` : "";

  useEffect(() => {
    if (!param || !cfgKey) return;
    setLayout(null);
    setError(null);
    setSel(null);
    api
      .pid(param === "overview" ? "overview" : `bank-${param}`)
      .then(setLayout)
      .catch((e) => setError((e as Error).message));
  }, [param, cfgKey]);

  if (!s) return <div className="empty">Waiting for the server…</div>;
  if (!param) return <Navigate to="/mimic/overview" replace />;
  if (!overview && !bank) return <div className="empty">No bank {param}.</div>;
  const canOperate = canControl("technician");

  const tabs = (
    <div className="seg" role="tablist" aria-label="Sheet">
      <button className={overview ? "on" : ""} onClick={() => nav("/mimic/overview")}>
        Overview
      </button>
      {s.banks.map((b) => (
        <button key={b.id} className={b.id === param ? "on" : ""} onClick={() => nav(`/mimic/${b.id}`)}>
          Bank {b.id}
          {b.mode === "Maintenance" && <span className="maint-dot" title="In maintenance" />}
        </button>
      ))}
    </div>
  );
  const drawing = error ? (
    <div className="empty">P&ID: {error}</div>
  ) : !layout ? (
    <div className="empty">Loading P&ID…</div>
  ) : null;

  if (overview || !bank) {
    return (
      <>
        <div className="row">
          {tabs}
          <span style={{ flex: 1 }} />
          <Legend />
        </div>
        <div className={`panel mimic-panel ${fit ? "fit" : ""}`} ref={setSplit} style={fit ? { height: fit } : undefined}>
          {drawing ?? (layout && <OverviewCanvas sheet={layout} state={s} onOpen={(id) => nav(`/mimic/${id}`)} />)}
        </div>
      </>
    );
  }

  return (
    <>
      <div className="row">
        {tabs}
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
          {drawing ?? (layout && <MimicCanvas layout={layout} state={s} pending={cmds.pending} selected={sel} onSelect={setSel} onPoint={openPoint} />)}
        </div>
        <div className="col">
          <MaintenancePanel bank={bank} state={s} canOperate={canOperate} cmds={cmds} />
          <SelectionPanel sel={sel} bank={bank} state={s} canOperate={canOperate} cmds={cmds} onClose={() => setSel(null)} onPick={(id) => setSel({ kind: "device", id })} />
          {layout?.ancillary?.length ? <AncillaryPanel items={layout.ancillary} onPick={(id) => setSel({ kind: "device", id })} /> : null}
          <WorkflowPanel key={bank.id} bank={bank} state={s} canOperate={canOperate} cmds={cmds} />
        </div>
      </div>
    </>
  );
}

/** Devices and instruments the bank module doesn't draw: still on screen, still selectable. */
function AncillaryPanel({ items, onPick }: { items: LBind[]; onPick: (id: string) => void }) {
  return (
    <div className="panel">
      <h3>Ancillary devices</h3>
      <ul className="plain-list">
        {items.map((b) => (
          <li key={`${b.kind}:${b.id}`}>
            {b.kind === "device" ? (
              <button className="link" onClick={() => onPick(b.id)}>
                {b.id}
              </button>
            ) : (
              b.id
            )}
          </li>
        ))}
      </ul>
    </div>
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
