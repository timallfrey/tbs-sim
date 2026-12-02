import { useMemo } from "react";
import type { Layout, LNode, State } from "../../api/types";
import { PidSvg, type LookFn } from "../../pid/PidSvg";
import type { NodeLook, StatusLook } from "../../pid/Symbols";

/**
 * The site overview P&ID: the bank modules and the site-wide states, live.
 * Clicking a bank opens its sheet.
 */
export function OverviewCanvas({ sheet, state, onOpen }: { sheet: Layout; state: State; onOpen: (bankId: string) => void }) {
  const stale = !state.plc.comms_ok;
  const banks = useMemo(() => new Map(state.banks.map((b) => [b.id, b])), [state.banks]);
  const look: LookFn = (n: LNode) => {
    const l: NodeLook = {};
    if (n.symbol === "bank_block" && n.bind) {
      const id = n.bind.id;
      if (!stale) {
        l.bank = banks.get(id);
        l.analysers = state.analysers.filter((a) => a.bank === id);
        if (l.bank?.state === "Sampling" && l.bank.reading_valid) l.flow = "sample";
      }
      l.clickable = true;
      return [l, () => onOpen(id)];
    }
    if (n.symbol === "tube_bundle" && n.bind && !stale && banks.get(n.bind.id)?.state === "Sampling") l.flow = "purge";
    if (n.symbol === "status_tile" && n.bind) l.status = statusOf(n.bind.id, state);
    if (n.symbol === "beacon" && n.bind && !stale) {
      const d = state.devices.find((x) => x.id === n.bind!.id);
      l.on = l.cmd = d?.cmd;
    }
    return [l, undefined];
  };
  return (
    <PidSvg
      sheet={sheet}
      look={look}
      pipeFlow={(p) => (stale ? undefined : banks.get(p.to.node.replace(/^bank-/, ""))?.state === "Sampling" ? "sample" : undefined)}
      label="Site overview"
      className={stale ? "stale" : ""}
      overlay={stale && <div className="mimic-stale">PLC comms lost: showing the last known state. Nothing here is live.</div>}
    />
  );
}

/** A site-wide status tile's content. The UI only summarises PLC-reported states; it judges nothing itself. */
export function statusOf(id: string, s: State): StatusLook {
  if (id === "plc") {
    if (!s.plc.comms_ok) return { level: "bad", text: "Comms lost" };
    if (s.config.unconfigured) return { level: "bad", text: "Unconfigured" };
    if (!s.config.in_sync) return { level: "warn", text: "Config mismatch" };
    return { level: "ok", text: "OK" };
  }
  if (!s.plc.comms_ok) return { level: "unknown", text: "—" };
  switch (id) {
    case "room":
      if (!s.room.haz_power_ok || !s.room.haz_voltage_present) return { level: "bad", text: "Trip: hazardous power off" };
      if (!s.room.sample_pump_permit) return { level: "bad", text: "Sample pumps inhibited" };
      if (s.room.alarms.length) return { level: "bad", text: s.room.alarms.join(", ") };
      if (!s.room.fan_ok) return { level: "warn", text: "Fan not running" };
      return { level: "ok", text: "Normal" };
    case "power":
      if (s.ups.on_battery) return { level: s.ups.low_battery ? "bad" : "warn", text: `On battery · ${Math.round(s.ups.runtime_min)} min` };
      if (s.ups.bypass) return { level: "warn", text: "UPS in bypass" };
      return { level: "ok", text: "Mains" };
    case "purge": {
      const faults = s.points.filter((p) => p.tube_fault).length;
      return faults ? { level: "warn", text: `${faults} tube fault${faults > 1 ? "s" : ""}` } : { level: "ok", text: "All tubes OK" };
    }
    case "lastresort": {
      const lr = s.last_resort;
      if (!lr) return { level: "unknown", text: "—" };
      if (lr.any_active) return { level: "bad", text: `LATCHED · ${lr.points} point${lr.points === 1 ? "" : "s"}` };
      if (lr.server_alarming_lost) return { level: "warn", text: "PLC reports server alarming lost" };
      return { level: "ok", text: "None latched" };
    }
  }
  return { level: "unknown", text: "—" };
}
