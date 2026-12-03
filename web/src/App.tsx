import { Bell } from "lucide-react";
import { Link, NavLink, Route, Routes, useLocation } from "react-router-dom";
import { PointDrawer } from "./components/PointDrawer";
import { StatusBanner } from "./components/StatusBanner";
import { AlarmSound } from "./components/AlarmSound";
import { UserMenu } from "./components/UserMenu";
import { usePointParam } from "./components/ui";
import { fmtDateTime } from "./lib/format";
import { useAuth } from "./live/AuthContext";
import { useLive, usePlcNow } from "./live/LiveContext";
import { alarmSummary } from "./live/store";
import { Alarms } from "./pages/Alarms";
import { Bench, BenchStrip } from "./pages/Bench";
import { useBench } from "./live/useBench";
import { Explosibility } from "./pages/Explosibility";
import { MapView } from "./pages/MapView";
import { Configuration } from "./pages/Configuration";
import { Mimic } from "./pages/Mimic";
import { Samples } from "./pages/Samples";
import { Settings } from "./pages/Settings";
import { Users } from "./pages/Users";
import { Overview } from "./pages/Overview";
import { Points } from "./pages/Points";

function TopBar() {
  const live = useLive();
  const now = usePlcNow();
  const s = live.state;
  const plc = !s ? "warn" : s.plc.comms_ok ? "ok" : "bad";
  const cfg = !s ? "warn" : s.config.in_sync ? "ok" : "warn";
  const sum = alarmSummary(live.alarms, now ?? Date.now());
  const level = sum.activeAlarm ? "bad" : sum.activeWarning || sum.total ? "warn" : "ok";
  return (
    <header className="topbar">
      <h1>Tube Bundle HMI</h1>
      <span className="site">{s?.site ?? live.config?.site.name}</span>
      <span className="spacer" />
      <Link to="/alarms" className={`pill alarm-pill ${level} ${sum.unacked ? "unacked" : ""}`} title="Annunciated alarms (excludes shelved and suppressed)">
        <Bell size={13} />
        {sum.total ? `${sum.activeAlarm} alarm · ${sum.activeWarning} warning${sum.unacked ? ` · ${sum.unacked} unacked` : ""}` : "No alarms"}
      </Link>
      {s?.last_resort?.any_active && (
        <Link to="/alarms" className="pill bad lr-pill" title="The PLC's last-resort limits are latched (they work without the server)">
          LAST RESORT · {s.last_resort.points} point{s.last_resort.points === 1 ? "" : "s"}
        </Link>
      )}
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
      <AlarmSound />
      <span className="clock num" title="PLC clock (local time)">
        {now != null ? fmtDateTime(now) : "—"}
      </span>
      <UserMenu />
    </header>
  );
}

export function App() {
  const live = useLive();
  const { can } = useAuth();
  const [point, setPoint] = usePointParam();
  const { search } = useLocation();
  // Keep ?point= when switching pages so the drawer stays open.
  const to = (path: string) => ({ pathname: path, search });
  const [bench, reloadBench] = useBench();
  return (
    <div className="app">
      <TopBar />
      <BenchStrip info={bench} />
      <StatusBanner conn={live.conn} state={live.state} />
      <nav className="nav">
        <NavLink to={to("/")} end>
          Overview
        </NavLink>
        <NavLink to={to("/points")}>Points</NavLink>
        <NavLink to={to("/map")}>Map</NavLink>
        <NavLink to={to("/explosibility")}>Explosibility</NavLink>
        <NavLink to={to("/alarms")}>Alarms</NavLink>
        <NavLink to={to("/mimic")}>Maintenance</NavLink>
        <NavLink to={to("/samples")}>Samples</NavLink>
        <NavLink to={to("/settings")}>
          Settings{live.state?.config.pending_settings ? <span className="badge">{live.state.config.pending_settings}</span> : null}
        </NavLink>
        {can("site_admin") && <NavLink to={to("/users")}>Users</NavLink>}
        {can("engineer") && <NavLink to={to("/configuration")}>Configuration</NavLink>}
        {bench?.available && <NavLink to={to("/bench")}>Bench</NavLink>}
      </nav>
      <main>
        <Routes>
          <Route path="/" element={<Overview />} />
          <Route path="/points" element={<Points />} />
          <Route path="/map" element={<MapView />} />
          <Route path="/explosibility" element={<Explosibility />} />
          <Route path="/alarms" element={<Alarms />} />
          <Route path="/mimic" element={<Mimic />} />
          <Route path="/mimic/:bank" element={<Mimic />} />
          <Route path="/configuration" element={<Configuration />} />
          <Route path="/users" element={<Users />} />
          <Route path="/settings" element={<Settings />} />
          <Route path="/samples" element={<Samples />} />
          <Route path="/bench" element={<Bench info={bench} reload={reloadBench} />} />
          <Route path="*" element={<div className="empty">Not found.</div>} />
        </Routes>
      </main>
      {point && <PointDrawer key={point} id={point} onClose={() => setPoint(null)} />}
    </div>
  );
}
