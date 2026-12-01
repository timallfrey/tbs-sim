import { NavLink, Route, Routes, useLocation } from "react-router-dom";
import { PointDrawer } from "./components/PointDrawer";
import { StatusBanner } from "./components/StatusBanner";
import { usePointParam } from "./components/ui";
import { fmtDateTime } from "./lib/format";
import { useLive, usePlcNow } from "./live/LiveContext";
import { Explosibility } from "./pages/Explosibility";
import { MapView } from "./pages/MapView";
import { Overview } from "./pages/Overview";
import { Points } from "./pages/Points";

function TopBar() {
  const live = useLive();
  const now = usePlcNow();
  const s = live.state;
  const plc = !s ? "warn" : s.plc.comms_ok ? "ok" : "bad";
  const cfg = !s ? "warn" : s.config.in_sync ? "ok" : "warn";
  return (
    <header className="topbar">
      <h1>Tube Bundle HMI</h1>
      <span className="site">{s?.site ?? live.config?.site.name}</span>
      <span className="spacer" />
      <span className={`pill ${live.conn === "open" ? "ok" : "bad"}`} title="Connection from this screen to the server">
        <span className="dot" />
        Server
      </span>
      <span className={`pill ${plc}`} title="Server ↔ PLC comms">
        <span className="dot" />
        PLC
      </span>
      <span className={`pill ${cfg}`} title={s?.config.mismatch ?? "PLC parameters match the site configuration"}>
        <span className="dot" />
        Config v{s?.config.app_version ?? "?"}
      </span>
      <span className="clock num" title="PLC clock (local time)">
        {now != null ? fmtDateTime(now) : "—"}
      </span>
    </header>
  );
}

export function App() {
  const live = useLive();
  const [point, setPoint] = usePointParam();
  const { search } = useLocation();
  // Keep ?point= when switching pages so the drawer stays open.
  const to = (path: string) => ({ pathname: path, search });
  return (
    <div className="app">
      <TopBar />
      <StatusBanner conn={live.conn} state={live.state} />
      <nav className="nav">
        <NavLink to={to("/")} end>
          Overview
        </NavLink>
        <NavLink to={to("/points")}>Points</NavLink>
        <NavLink to={to("/map")}>Map</NavLink>
        <NavLink to={to("/explosibility")}>Explosibility</NavLink>
      </nav>
      <main>
        <Routes>
          <Route path="/" element={<Overview />} />
          <Route path="/points" element={<Points />} />
          <Route path="/map" element={<MapView />} />
          <Route path="/explosibility" element={<Explosibility />} />
          <Route path="*" element={<div className="empty">Not found.</div>} />
        </Routes>
      </main>
      {point && <PointDrawer key={point} id={point} onClose={() => setPoint(null)} />}
    </div>
  );
}
