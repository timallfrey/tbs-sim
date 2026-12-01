import { MineMap } from "../components/MineMap";
import { usePointParam } from "../components/ui";
import { ZONE_COLOR, ZONE_LABEL } from "../lib/format";
import { useLive, usePlcNow } from "../live/LiveContext";

export function MapView() {
  const live = useLive();
  const now = usePlcNow();
  const [selected, openPoint] = usePointParam();
  if (!live.state || !live.config) return <div className="empty">Waiting for the server…</div>;
  return (
    <div className="panel">
      <div className="panel-head">
        Mine plan
        <span className="legend" style={{ textTransform: "none", letterSpacing: 0, fontWeight: 400 }}>
          {(Object.keys(ZONE_COLOR) as (keyof typeof ZONE_COLOR)[]).map((z) => (
            <span key={z}>
              <i style={{ background: ZONE_COLOR[z] }} />
              {ZONE_LABEL[z]}
            </span>
          ))}
          <span>
            <i style={{ background: "var(--bad)" }} />
            Tube fault (dashed route)
          </span>
          <span>◯ being sampled · faded = stale</span>
        </span>
      </div>
      <div className="panel-body">
        <MineMap config={live.config} points={live.state.points} banks={live.state.banks} plcNow={now} selected={selected} onSelect={openPoint} />
      </div>
    </div>
  );
}
