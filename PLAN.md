# Tube Bundle System (TBS) — Proof of Concept Plan

Norditech's own tube bundle gas monitoring system for underground mines: a supervisory app plus PLC logic, replacing the current third-party PLC program and supervisory software on systems Norditech builds.

This document is the PoC plan. It is **bench only** and exploratory. The goal is to learn what we can build, especially on the HMI side, and to collect quality-of-life ideas we can't get from decades-old software.

---

## 1. Goals and non-goals

### Goals
- A believable, fully simulated TBS (1–4 banks, up to 40 points) running on a laptop or bench box.
- A modern operator HMI: mine map, point status, explosibility with history trails, alarms.
- A maintenance HMI: P&ID-style view, manual mode, valve and pump control, calibration helpers.
- Prove the **PLC/app split** and the **tag contract** before any Logix code is written.
- Optional real-device bindings on the bench: SICK S715 (Modbus) and Balluff BNI EIP-508 IO-Link master (REST API).
- Scenario replay for testing and demos (and a possible future operator training mode).
- A demo of the internal **Norditech Engineering Tool** (§16). It specs a system from a standard design, generates its config, P&ID, IO list and PLC parameters, and installs them on a site server as a signed config package (§15). Changing 2×20 to 4×10 must need no code changes anywhere.

### Non-goals
- **No production control.** The Go "sim PLC" is never shipped as a controller. Production control is an Allen-Bradley Logix PLC (§4.1).
- **The Engineering Tool is never shipped to sites**, and nor are its signing keys.
- **The room-condition safety system is out of scope.** The SICK Flexi Soft room PLC, its trip logic, RLY3.x, K1/K2 contactors, the fire suppression system and the external alarm panel stay as they are. We only *listen* to their status.
- No EtherNet/IP implementation in the PoC. See §10.
- No mine-site interface PLC integration in the PoC, beyond a stub (see §9).

### Clean-room rule
This is Norditech's product, designed from process knowledge. **Do not reproduce the existing supervisory software's code, PLC logic, tag names, register maps, screens or documentation.** Ex-Simtars staff contribute domain knowledge and requirements, not internals of the existing product.

---

## 2. System background (what the real systems look like)

- Tubes run from sample points underground to a surface analyser room. **All tubes are purged continuously**, so when a tube is switched to the analysers the gas is as fresh as it can be. The dwell per point is analyser line/cell flush plus stabilisation, *not* tube transit.
- Points are grouped into **banks**. Each bank has its own selector manifold, sample pump and analysers. Configurations seen: 1×40, 2×20; 4×10 is possible. **Max 40 points total.**
- Each bank has **1 or 2 analysers**. With two, typically a high range and a low range (SICK S715: CO, CO2, CH4, O2). The S715 talks Modbus RTU (an Ethernet interface converter option gives Modbus TCP).
- **Bag sampling** is the normal way to get lab GC analysis (H2, C2H4, N2, etc.). A **GC pod** (direct sampling from the tube streams) is rare and optional.
- **Physical layout:**
  - Non-hazardous side: TBS PLC, server, HMI, network switch, mine-interface ("site") PLCs, Flexi Soft room safety controller.
  - Hazardous side (analyser room): analysers, tube terminations, manifolds, sample pump.
  - There may be multiple control cabinets, e.g. two cabinets each with a site PLC.
- **Room safety system (listen only):**
  - Flexi Soft drives RLY3.1 → K1/K2 series contactors (all hazardous-area chassis power).
  - RLY3.2 → Ex d analyser room fan and hazardous area lights.
  - RLY3.3 → **sample pump** (it can stop sampling while the hazardous side stays powered).
  - Room alarm categories: Normal, Ventilation Fail, Flammable Gas, Toxic Gas, Oxygen Deficiency.
- **Power:**
  - The whole building is on a 3-phase APC UPS. It has an AP9641 network card (SNMP; possibly Modbus TCP) and an AP9810 dry-contact module carrying bypass/test switch status.
  - There is a backup genset.
  - The UPS rides through mains interruptions but is not active during a triggered shutdown.
- **24 VDC non-hazardous supply** (one 10 A PSU via an 8-channel electronic circuit breaker) feeds the SafeGas PLC, Flexi Soft, HMI, analog input modules, I.S. barriers, the PLC switch and the site PLC.
- **Mine network:** a single fibre into the same switch (flat network on paper). Our design will separate the networks (see §9).

---

## 3. Architecture

```
┌──────────────────────────── tbs-sim (Go, bench only) ─────────────────────────────┐
│                                                                                    │
│  plc/      "PLC program": per-bank sequencer, manual mode, faults, restart,        │
│            command handshake, heartbeats, parameter validation                     │
│     │                                                                              │
│  io/       IO image + per-tag bindings: each IO point is bound to either           │
│     │      ├── process/  simulated plant (tubes, purge flow, gas scenarios,         │
│     │      │             analysers, pumps, valves, room system, UPS, faults)        │
│     │      └── drivers/  real devices: S715 (Modbus RTU/TCP), Balluff BNI (REST)    │
│     │                                                                              │
│  tagserver/  exposes the tag contract to the app (PoC protocol, see §6.4)          │
└────────────────────────────────────────┬───────────────────────────────────────────┘
                                         │ tag contract
┌──────────────────────────── tbs-server (Go) ───────────────────────────────────────┐
│  plcclient/   driver interface: Sim (PoC) | Logix (later) | OPC UA (later)          │
│  config/      master site config + versioning; pushes parameters to PLC            │
│  historian/   TimescaleDB: readings, events, commands, audit                        │
│  calc/        range selection, explosibility, fire indicators, gas age              │
│  alarms/      alarm engine (levels, trends/trajectory, states, ack/shelve)          │
│  bagsample/   bag sample + lab/GC results workflow                                  │
│  api/         REST + WebSocket for the HMI                                          │
└────────────────────────────────────────┬───────────────────────────────────────────┘
                                         │
┌──────────────────────────── web/ (React + Vite) ───────────────────────────────────┐
│  Operator HMI: overview, map, point drawers, explosibility, alarms, trends          │
│  Maintenance HMI: P&ID view, manual mode, cal helpers, tube health, audit           │
└────────────────────────────────────────────────────────────────────────────────────┘
```

**Engineering side (Norditech internal, §15–16):**

```
tbs-eng (Engineering Tool)                          site
  standard design rev + options + site details        tbs-server
    → engineering config, P&ID layout, IO list,  ──▶   import → verify signature → validate → diff
      PLC parameter defaults, checklist              │   → Engineer approves → activate at a safe point
    → sim test against tbs-sim scenarios             │   → push parameters → verify version + checksum
    → signed config package (.tbspkg) ───────────────┘
```

**Stack:** Go backend, React/Vite frontend, TimescaleDB. Same as Airstream: reuse patterns and code where sensible (transport layer, drawer-based UI, calibration state machine). Native processes with no Docker. MQTT is optional in the PoC.

---

## 4. The PLC/app split

**Rule:** the PLC knows whatever it needs to keep sampling safely if the server disappears. Everything else lives in the app. **The app never changes the PLC program**, only validated parameters.

### 4.1 Production controller (decided 2026-12-02)
- **Production stays on Allen-Bradley Logix.** The mine pays for the hardware, and AB gives the best acceptance and supportability. Our value is the software.
- A soft PLC (CODESYS, WAGO or Beckhoff) is only a possible fallback for budget sites. Nothing in the design may depend on it.
- `tbs-sim` stays bench-only. It is never promoted to a production controller.

### 4.2 One standard PLC program (decided 2026-12-02)
- **The same Logix program runs every install:** 1×10, 1×40, 2×20, 4×10 and so on. Bank arrangements are parameters, never code changes.
- **Arrays are sized to the max:** `Bank[4]`, `Analyser[8]`, `Point[40]`, `Device[128]`, `Analog[32]`.
- **"Option present" flags** cover the bag port, GC tap, crossover and each cal gas, per bank slot.
- **IO layout rule:**
  - **Point IO is fixed by point number.** Point N's selector valve and its purge flow/vacuum signals are always on the same IO, whichever bank the point belongs to. Example: IO-Link masters or valve terminals covering points 1–8, 9–16, … up to 40.
  - **Bank IO is fixed by bank slot (1–4):** sample pump, sample flow/vacuum, analyser comms, cal gas solenoids, bag port, GC tap, purge pumps.
  - **Point-to-bank assignment is a parameter.** Each bank takes a consecutive block of point numbers, in bank order (as §5 numbering already does).
  - The contract's device, analog and analyser numbers follow the same rule (§6.6), so they never shift when the topology changes.
- **Absent hardware must not fault.**
  - In production, IO modules that the config doesn't use are inhibited. Whether the program can do this from parameters at runtime is **to be confirmed on a bench CompactLogix** (§12).
  - In the sim, absent devices are modelled as disabled, never faulted.
- **Program version:** the PLC reports its program version in a tag (`TBS_System.ProgramVersion`). The server refuses to activate a config package that expects a different program version (§15).
- **One source of truth for the tag contract.** A contract definition file generates the Go types and is designed so that Logix L5X UDTs can be generated from it later (§6).

### Fixed in the PLC program (the same for every install)
- IO mapping by the IO layout rule above: valves, pumps, solenoids, flow, pressure and vacuum transmitters, room-system and UPS inputs.
- Logic:
  - sequencer state machine;
  - manual mode with permissives and auto-return;
  - fault detection;
  - trip handling and restart sequence;
  - heartbeats.
- Analyser comms, scaling and status bits.
- **Last-resort limits** (decided 2026-12-03, §19.2): per-point CO/CH4 high-high and O2 low-low on valid readings, latched with hysteresis and a minimum on-time. They drive the optional beacon and the site PLC data set (`TBS_SiteIF`), with or without the server. The PLC also tells the site PLC when it has lost the app heartbeat (`ServerAlarmingLost`).

### Parameters (retained in the PLC, written by the app, validated by the PLC)
- **Topology** (from 2026-12-02; draft in §6.5): banks fitted, point-to-bank assignment, purge pump group per point, analysers fitted per bank slot, options present per bank. This replaces the topology the M1–M5 sim took from the hardware build.
- Point enabled, sequence order, priority (sample every N slots).
- Dwell, stabilisation and read-window times.
- Flow and vacuum fault thresholds and delays.
- **Restart purge time.** The app computes it from tube lengths, bores and purge flows (the longest-tube transit plus a margin).
- Last-resort limits: per point, from its class in the engineering config (enabled, which limits apply, the levels); site hysteresis and minimum on-time (§19.2).

Rules for parameters:
- The PLC range-checks every write and rejects anything out of bounds.
- Changes take effect at the next point change, never mid-reading.

### App only
- Tube lengths, bores, gas age.
- Point names, descriptions, map positions.
- Range switch-over thresholds and hysteresis (the PLC passes both raw analyser values).
- Explosibility, ratios, trends, alarm levels and alarm management.
- Bag sampling, lab/GC results, calibration records.
- Users, roles, audit trail, mine interface mappings.

### Config consistency
- The app holds the master config with a **config version**. From M5.5 it is the active signed config package (§15), not a file.
- The PLC reports back the active version plus a checksum. The app compares them on every connect and flags a mismatch (PLC swap, lost retained memory).
- The PLC also reports its program version. A mismatch with the active package is flagged, and the app never pushes parameters to a program they weren't built for.
- On a cold start with invalid parameters, the PLC **keeps sampling on safe defaults** (all physical points enabled, default timings) and sets a `RunningDefaults` flag until the app pushes the config again.

---

## 5. Site configuration model

Everything topological is configuration. Nothing is hard-coded to 2×20.

**Two kinds of settings (decided 2026-12-02; detail in §15):**
- **Engineering config:** topology, device/IO mapping, tube lengths and bores, map geometry, analyser ranges, alarm philosophy and limits, interface mappings. It comes **only from a signed config package** installed with Engineer rights. Operators can never change device mapping.
- **Operational settings:** point enable/disable, priority points, alarm levels *within the engineered limits*, shelving, notification lists. They are changed in the site HMI by role, with a full audit.

The schema below is the engineering config as built in M0–M5. Today it also carries `enabled`, `priority` and the alarm levels. From M5.6 those values become the engineered defaults and limits, and the live values are operational settings layered on top.

```yaml
version: 1                    # master config version, pushed to the PLC as ConfigVersion
site:
  name: "Bench Mine"
  cabinets:
    - id: CAB1
      name: "Control Cabinet 1"
  banks:                      # 1..4
    - id: A
      cabinet: CAB1
      manifold_ports: 20      # physical ports; total across banks ≤ 40
      analysers:              # 1..2; one → range: single, two → low + high
        - id: A-LO
          model: S715
          range: low
          gases:
            CO:  {min: 0, max: 1000, unit: ppm}
            CO2: {min: 0, max: 2,    unit: "%"}
            CH4: {min: 0, max: 5,    unit: "%"}
            O2:  {min: 0, max: 25,   unit: "%"}
        - id: A-HI
          model: S715
          range: high
          gases: { ... }
      range_switch:           # required for every gas both analysers measure
        CO:  {to_high: 900, to_low: 800}
        CH4: {to_high: 4.5, to_low: 4.0}
        O2:  {use: low}       # fixed choice where switching is meaningless
      sequence: [P01, P03, P02]   # optional; default is manifold port order
      timing:                 # → PLC parameters
        flush_s: 60
        stabilise_s: 20
        read_window_s: 10
        restart_stabilise_s: 300
        manual_timeout_s: 1800
      faults:                 # → PLC parameters
        sample_flow_min_lpm: 1.0
        sample_flow_delay_s: 15
        tube:                 # defaults for every tube in the bank
          purge_flow_min_lpm: 0.5
          purge_flow_max_lpm: 5.0
          purge_vacuum_min_kpa: 5
          purge_vacuum_max_kpa: 80
          delay_s: 120
  points:                     # max 40 total
    - id: P01
      name: "MG 101 Return"
      bank: A
      manifold_port: 1
      tube: {length_m: 4200, bore_mm: 6.35, purge_flow_lpm: 2.0}  # bore = internal
      tube_faults: {purge_vacuum_max_kpa: 90}   # optional per-point override
      map: {x: 1234.5, y: 678.9}
      route: [{x: 1675, y: 40}, {x: 1675, y: 680}, {x: 1234.5, y: 678.9}]  # optional; default: straight from map.surface
      enabled: true           # default true
      priority: 1             # default 1 = normal (base order); N ≥ 2 = every N slots instead
  interface_consumers:        # site PLCs / SCADA
    - id: SITE1
      kind: stub
  gc_pod: null                # optional module, e.g. {banks: [A]}
  map:                        # optional mine plan for the HMI (PoC polylines; DXF import later)
    width: 3500
    height: 1900
    surface: {x: 1675, y: 40} # analyser room / tube entry
    roadways:
      - {name: Main Drift, line: [{x: 1675, y: 40}, {x: 1675, y: 1720}]}
```

Loading is strict: unknown fields are errors, and validation reports every problem with its path (e.g. `site.points[3].bank: unknown bank "C"`). Examples: `configs/1x40.yaml`, `2x20.yaml`, `4x10.yaml`.

**Numbering.** Arrays in the tag contract are sized to the max (`Bank[4]`, `Analyser[8]`, `Point[40]`) with `Enabled` and assignment fields, as Logix prefers. Banks and analysers are numbered in config order. Point numbers are by bank then manifold port, each bank taking a block the size of its manifold: in a 2×20 site, bank B port 1 is point 21. This already meets the IO layout rule for points (§4.2). Analysers, devices and instruments do not yet: they are numbered in config order, so their numbers shift with the topology. §6.6 gives the fixed numbering that replaces it.

All ranges, switch points, timings and thresholds above are placeholders. Get the real values from the domain team.

---

## 6. Tag contract (draft v0)

This is the central artefact. It's written as Logix-style UDTs so it ports directly. Names are ours (clean-room).

**The Go source of truth is `internal/contract`**: types, enum values, bit assignments, parameter limits and the checksum. The listing below is a summary.

**Single source of truth (decided 2026-12-02, built in M5.5):** a contract definition file (`internal/contract/contract.yaml`) holds the UDTs, members, types, comments, enums and bits. `go generate` produces the Go types from it. It is designed so that a later generator can emit Logix L5X UDTs and tag definitions from the same file. Hand-written Go keeps only behaviour: validation, the checksum and limits. Golden tests pin the generated layout and the checksum word order.

Conventions:
- Units are in member names (`Lpm`, `KPa`, `Ppm`, `Pct`, `S`, `Ms`, `Us`). Vacuum is kPa below atmospheric, as a positive number.
- Bank, point, analyser and device *numbers* in DINT members are 1-based; 0 = none. Arrays are 0-based (point n is `TBS_Point[n-1]`).
- `…Us` times are PLC wall-clock µs since the Unix epoch (UTC), as LINT.
- Enum values are fixed once published: append, never renumber.

### 6.1 Status (PLC → app)

```
TBS_System
  Heartbeat          DINT    // increments every scan cycle (~1 s)
  ClockUs            LINT    // PLC wall clock, for skew checks
  ProgramVersion     DINT    // standard program version (M5.5, §4.2); packages name the one they expect
  ConfigVersion      DINT    // of the active parameter block
  ConfigChecksum     DINT    // checksum of the active parameter block (§6.5)
  RunningDefaults    BOOL
  AppHeartbeatOK     BOOL    // PLC's view of the app heartbeat
  RoomHazPowerOK     BOOL    // from room-system status (or voltage monitor)
  RoomSamplePumpPermit BOOL  // RLY3.3 state
  RoomFanOK          BOOL    // RLY3.2 / fan status
  RoomAlarm          DINT    // bits: VentFail, Flammable, Toxic, O2Deficiency
  HazVoltagePresent  BOOL    // independent voltage monitor downstream of K2
  UPSOnBattery       BOOL
  UPSLowBattery      BOOL
  UPSBypass          BOOL
  UPSRuntimeMin      REAL
  LRAnyActive        BOOL    // a last-resort limit is latched on some point (§19.2)
  ServerAlarmingLost BOOL    // no app heartbeat: only last-resort limits are active

TBS_Bank[4]
  Enabled            BOOL    // fitted
  State              DINT    // BankState, see §7.1
  Mode               DINT    // 0 Auto, 1 Manual, 2 Maintenance, 3 Stopped
  Step               DINT    // per-point cycle: 0 None, 1 Select, 2 Flush, 3 Stabilise, 4 Read
  CurrentPoint       DINT    // 0 = none
  NextPoints         DINT[3]
  StepTimerMs        DINT
  SamplePumpRun      BOOL
  SamplePumpFb       BOOL
  SampleFlowLpm      REAL
  SampleVacuumKPa    REAL
  ReadingValid       BOOL    // within read window and stable
  FaultWord          DINT    // bits: PumpNoFb, SampleFlowLow, ValveNoFb, Analyser, NoAnalyser, Device
  CycleCount         DINT
  ManualRemainingS   DINT    // remaining before auto-return
  Route              DINT    // 0 None, 1 BagIn, 2 BagOut, 3 GC, 4 Cal (M5)
  RouteArg           DINT    // BagOut/GC: point; Cal: CalGas
  MaintUser          DINT    // Cmd.User that took the bank over (M5)
  MaintSinceUs       LINT    // when; 0 = not taken over
  Result             TBS_Reading

TBS_Reading                  // latched result of the last completed read window
  Seq                DINT    // increments per read window; the app records on change
  Point              DINT
  TimeUs             LINT    // end of read window = analysis time
  Valid              BOOL    // false if invalidated (trip, inhibit, flow fault)
  Avg                TBS_Gases[2]  // per bank analyser slot
  AnalyserOK         BOOL[2]

TBS_Gases
  COPpm, CO2Pct, CH4Pct, O2Pct   REAL

TBS_Analyser[8]
  Enabled            BOOL
  Bank               DINT
  Slot               DINT    // 1 or 2 within the bank; indexes Reading.Avg
  CommsOK            BOOL
  StatusWord         DINT    // normalised bits: Fault, Maintenance, OutOfRange
  InCal              BOOL
  Live               TBS_Gases   // scaled live values
  Inhibited          BOOL    // out of service: excluded from readings (M5)

TBS_Point[40]
  Enabled            BOOL
  Bank               DINT
  PurgeFlowLpm       REAL
  PurgeVacuumKPa     REAL
  TubeFault          BOOL    // latched
  TubeFaultCode      DINT    // 0 None, 1 Blocked, 2 Leak, 3 LowFlow
  LastSampledUs      LINT    // PLC time of last valid reading
  Selected           BOOL

TBS_Device[128]              // every valve, pump and item of plant, by role
  Kind               DINT    // 0 not fitted, 1 PointValve, 2 BagOut, 3 GCValve, 4 CalZero,
                             // 5 CalSpan, 6 SamplePump, 7 PurgePump, 8 SampleInlet, 9 RefAir,
                             // 10 BagIn, 11 Crossover, 12 AnalyserBypass, 13 CondensatePump, 14 Cooler
  Bank, Point        DINT
  Gas                DINT    // cal and reference-air valves: CalGas (1 Zero, 2 SpanCO, 3 SpanCO2,
                             // 4 SpanCH4, 5 AirAnalyserRm, 6 AirPumpRm)
  Group              DINT    // purge pumps: point group
  Cmd, Fb, HasFb, Fault, ManualOverride, Inhibited   BOOL

TBS_Analog[32]               // equipment instruments (M5)
  Kind               DINT    // 0 not fitted, 1 Vacuum, 2 Flow, 3 MassFlow, 4 Temperature
  Bank, Group        DINT
  Value              REAL
  Quality            DINT    // bits: Bad, NotActive (e.g. mass flow with the pump off)
  AlarmState         DINT    // PLC-evaluated: 0 Normal, Low/High Warning, Low/High Alarm
```

`TBS_Reading` exists so the app never has to catch live values at the right moment. When `Seq` changes, it records the latched averages from both analysers, with `TimeUs` as the analysis time.

### 6.2 Commands (app → PLC)

All commands go through a single handshake, so a lost or duplicated write can never actuate twice or silently do nothing.

```
TBS_Cmd
  Seq                DINT    // app increments per command
  Code               DINT    // see below
  Bank               DINT
  Point              DINT
  Device             DINT
  Arg                REAL
  User               DINT    // app user id (for PLC-side log, optional)

TBS_CmdAck
  Seq                DINT    // PLC echoes the Seq it processed
  Result             DINT    // 0 OK, 1 RejectedPermissive, 2 RejectedRange, 3 RejectedMode,
                             // 4 RejectedCode, 5 RejectedTarget, 6 RejectedParams
  Reason             DINT    // NotImplemented, HazPowerOff, NoAppHeartbeat, PointDisabled,
                             // NoPoint; for RejectedParams, the number of validation errors
```

The app fills every field, then increments `Seq` last. `Device` is a device number (`TBS_Device[Device-1]`); `SetDevice` takes `Arg` 1 = on/open, 0 = off/closed.

Command codes (initial):
- `SetMode`: Auto / Manual / Maintenance, per bank.
- `SampleNow`: jump to a point; the sequence resumes afterwards.
- `HoldPoint` / `Resume`.
- `SetDevice`: valve open/close, pump on/off. Manual mode only, permissives apply.
- `RouteToBagPort`: bag sampling.
- `RouteToGC`: if a GC pod is fitted.
- `StartCalRoute` / `EndCalRoute`: zero/span gas to the analyser(s).
- `ResetTubeFault`.
- `WriteParams`: commits a staged parameter block with a new `ConfigVersion`.

Added in M5 (codes 12–15): `SetInhibit` (device, `Arg` 1 = inhibit), `SetAnalyserInhibit` (`Device` = analyser number), `RouteBagIn`, and `EndRoute` (ends any route). `RouteToBagPort` (6) is bag out; `StartCalRoute`'s `Arg` is a `CalGas`. New refusal reasons: 7 InterlockSources, 8 NoRoute, 9 Inhibited, 10 RouteActive, 11 NotFitted.

### 6.3 Heartbeats
- PLC → app: `TBS_System.Heartbeat`. If it stalls, the app shows **"PLC comms lost"** prominently, marks all live values stale, and raises an alarm.
- App → PLC: `TBS_AppHeartbeat` (DINT). If it stalls past a timeout, the PLC drops any bank in Manual back to Auto (after safe-state handling) and sets `AppHeartbeatOK = false`.

### 6.4 PoC transport
In the PoC, `tbs-sim` exposes the tag contract over a **simple JSON-over-WebSocket tag protocol**: read, subscribe and write by tag path.

As built (M2):
- **Addresses:** `ws://<sim>:8091/tags`; the wire format is in `internal/sim/tagserver`.
- **Paths:** tag paths like `TBS_Bank[1].Result.Avg[0].CH4Pct`, with 0-based arrays.
- **Subscriptions** send every path once, then only paths that changed, checked every 50 ms of real time.
- **Writes** are whole-tag only, and only to `TBS_Cmd`, `TBS_AppHeartbeat` and `TBS_ParamStage`. A command is always written in one piece.
- **Missed readings:** the app subscribes to everything. If a bank's `Result.Seq` jumps by more than one between snapshots, the missed readings are logged as a gap event.

`tbs-server` talks to it through a `plcclient.Client` interface:
- **PoC:** the `sim` implementation.
- **Later:** `opcua` (preferred for production, if the target Logix controller and firmware has an OPC UA server), or `logix` (CIP tag access via libplctag or gologix). The latter has an ODVA licensing question; see §11.

Nothing above `plcclient` may know which implementation is in use.

### 6.5 Parameter block

```
TBS_Params                    // TBS_ParamStage (app → PLC), TBS_ParamActive (PLC → app)
  ConfigVersion      DINT
  Bank               TBS_BankParams[4]
  Point              TBS_PointParams[40]

TBS_BankParams
  FlushS, StabiliseS, ReadWindowS, RestartPurgeS, RestartStabiliseS, ManualTimeoutS   DINT
  SampleFlowMinLpm   REAL
  SampleFlowDelayS   DINT

TBS_PointParams
  Enabled            BOOL
  SeqOrder           DINT    // 1..n within the bank; every fitted point has one
  Priority           DINT    // 1 = normal; N ≥ 2 = also sampled every N slots
  PurgeFlowMinLpm, PurgeFlowMaxLpm, PurgeVacMinKPa, PurgeVacMaxKPa   REAL
  TubeFaultDelayS    DINT
```

- **Write path:** the app writes `TBS_ParamStage`, which is inert, then sends `WriteParams`. The PLC validates the whole block. If it passes, the PLC copies it to `TBS_ParamActive` and it takes effect at the next point change. If not, the result is `RejectedParams`.
- **Validation** (`contract.Params.Validate`, run by both sides): each value against its write-guard limit, min ≤ max for the flow and vacuum bands, each fitted bank's `SeqOrder` a permutation of 1..n, and no unfitted point enabled.
- **Checksum:** CRC-32 (IEEE, as in zlib) over the block encoded as 32-bit little-endian words. BOOL → 0/1, DINT → its bits, REAL → its IEEE 754 bits. Order: `Bank[0..3]` then `Point[0..39]`, members in declaration order. `ConfigVersion` is excluded, so the checksum describes content only. The Logix implementation must reproduce this exactly; golden values are pinned in `internal/contract` tests.

**Topology parameters (draft for M5.5, §4.2).** Topology moves from the hardware build into the block, so one program serves every arrangement. The checksum covers the new members, in declaration order.

```
TBS_BankParams            // added members
  Fitted             BOOL    // bank slot in use
  AnalyserFitted     BOOL[2] // per slot; slot 1 must be fitted in a fitted bank
  Options            DINT    // BankOption bits: BagIn, BagOut, GC, Crossover, CalZero, SpanCO,
                             // SpanCO2, SpanCH4, AirAnalyserRm, AirPumpRm
  CrossoverBank      DINT    // 0 = none
  PurgePumps         DINT    // 1..4 fitted purge pumps in this slot

TBS_PointParams           // added members
  Fitted             BOOL    // a tube is connected to this point number
  Bank               DINT    // 1..4; each bank's points are one consecutive block
  PurgeGroup         DINT    // 1..PurgePumps of its bank
```

- **Validation adds:** at least one bank fitted; a fitted point lies in a fitted bank; each bank's points are one block, banks in order (unfitted spare ports may sit inside or between blocks); each fitted bank has at least one point, a slot-1 analyser and 1–4 purge pumps; purge groups exist in the bank; only known option bits; a crossover names another fitted bank. Unfitted points must have no bank and not be enabled.
- **Applying a topology change** while the PLC is running is an open safety question (§12). Ordinary parameter changes keep their current rule: they take effect at the next point change.

**Program version 3 (2026-12-03, §19.2):** last-resort limits. `PointParams` gain `LREnabled`, `LRApply` (LRGas bits CO/CH4/O2), `LRCOHiHiPpm`, `LRCH4HiHiPct`, `LRO2LoLoPct`; a new `Params.Site` (`SiteParams`) holds `Options` (SiteOption bits: the beacon, which is topology), `LRHyst…` and `LRMinOnS`. Status: `Point.LRActive`, `LRTripCount`, `LRTripUs`, `LRTripBits`, `LRTripValue`, `LRClearUs`; `System.LRAnyActive` and `ServerAlarmingLost` (replacing the reserved `LocalAlarm`); a new tag `TBS_SiteIF` (heartbeat, both flags, `LRActive[40]`) for the site PLC; device kind `LRBeacon` at site device number 121; command `ClearLastResort` (16, `Point`; 0 = every point). Checksum goldens re-checked against Python zlib.

**As built (M5.5 step 1):** the members above are in `contract.yaml` (program version 2), and both sides validate them. The sample pump, purge pumps, inlet, analyser bypass, cooler and condensate pump are standard in every fitted bank, so they have no option bit. The checksum golden values changed with the new members and were re-checked against Python zlib.

### 6.6 Fixed numbering (built in M5.5 step 1, §4.2)

Numbers never depend on the topology, so the same IO is the same tag on every install:
- **Point** N = `TBS_Point[N-1]` (unchanged).
- **Analyser** in bank slot b, analyser slot s = number `2(b−1) + s`.
- **Devices** (`TBS_Device[128]`): 1–40 are the point valves, device N being point N's valve. Bank slot b owns block `41 + 20(b−1)` to `60 + 20(b−1)`, with a fixed member order: sample pump, purge pumps 1–4, sample inlet, zero, span CO, span CO2, span CH4, analyser-room air, pump-room air, bag in, bag out, GC, crossover, analyser bypass, condensate pump, cooler, one spare. That runs to 120; 121–128 are spare.
- **Analogs** (`TBS_Analog[32]`): bank slot b owns `1 + 6(b−1)` to `6b`: sample vacuum, mass flow, purge vacuum 1–4. Site-wide instruments start at 25: analyser-room temperature, then electrical-room temperature.
- An absent item keeps its number, with `Kind = 0` (not fitted). It is disabled, never faulted.
- **As built:** the numbering and the standard bank device block live in `internal/contract/numbering.go` (hand-written, with compile-time checks that the blocks fit), not yet in `contract.yaml`. Moving them into the definition file is a small follow-up when the L5X generator needs them. The config (`PlantDevices`, `PlantInstruments`, analyser numbers) and the sim PLC (`HardwareFromParams`) both use it.

---

## 7. Sim PLC behaviour

### 7.1 Bank state machine

```
Stopped ──start──▶ Purging(restart) ──▶ Stabilising ──▶ Sampling ⇄ (per point cycle)
   ▲                                                       │
   │                                                       ├─▶ Manual / Maintenance (cmd)
   │                                                       ├─▶ Calibrating (cal route)
   │                                                       ├─▶ BagSampling (bag route)
   │                                                       │
   ├──── HazTrip (room system cut haz power) ◀─────────────┤
   ├──── PumpInhibited (RLY3.3 open, haz powered) ◀────────┤
   └──── PowerLost (UPS exhausted / cold start) ◀──────────┘
```

**Per-point cycle:**
1. Select the point's valve and deselect the previous one.
2. Flush: the analyser line and cell flush time.
3. Stabilise: wait for the readings to settle, with an optional stability check.
4. Read window: average the readings and set `ReadingValid`.
5. Advance to the next point, applying the sequence order and priority points.

**Room trip and power handling:** these are first-class states, not faults.
- **HazTrip:** `HazVoltagePresent = false`, or room status says hazardous power is not permitted.
  - Suppress the knock-on faults: analyser comms loss, flow loss, valve feedback.
  - Show **one** event.
- **PumpInhibited:** the room system has opened RLY3.3 while hazardous power is still present.
  - The analysers are reading room air, so mark readings invalid. No tube faults.
- **On reset:** run the restart sequence: pump on, purge for the restart purge time, analyser stabilisation, then resume. Points stay marked "no fresh reading" until each one is sampled again.

**Manual mode:**
- Takeover is per bank and needs permissives (bank not in trip, user role).
- Auto-return after a timeout (default 30 min) or on loss of the app heartbeat.
- Every manual command goes through the handshake and is logged.

### 7.2 Fault detection
- **Tube faults run on every tube, all the time, independent of the sampling cycle.** Purge flow or vacuum outside its band for longer than the delay gives a latched fault (blocked / leak / low flow).
- Sample pump: run command without feedback; flow below threshold while the pump is running.
- Analyser: comms loss, status-word fault, reading out of range.
- Valve: commanded but no feedback (if feedback exists).

### 7.3 Behaviour as built in M1 (sim PLC)

These are interpretations made in the sim. Each one is listed in §12 for the domain team to confirm.

- **Restart sequence:** `RestartPurge` runs the purge pumps with no point selected and the sample pump off, for `RestartPurgeS`. `RestartStabilise` selects the next point and runs the sample pump for `RestartStabiliseS`. Normal cycling then starts at that point, beginning with a flush.
- **Cold vs warm start:** a cold start (PLC power-up) runs the restart sequence. If retained parameters are missing or invalid, the PLC runs on safe defaults with `RunningDefaults` set.
- **PumpInhibited:** the bank holds its position and keeps commanding the sample pump; no readings are published. When the permit returns, the bank re-flushes the same point. The tubes kept purging, so no restart purge is needed.
- **Stopped mode** keeps the purge pumps running so tubes stay fresh. Going back to Auto runs the restart sequence (per the §7.1 diagram).
- **Manual/Maintenance:**
  - Takeover is bumpless: devices keep their states.
  - A hazardous-power trip ends the takeover.
  - Auto-return (timeout, app heartbeat loss, or `SetMode Auto`) puts every device in the bank into its auto safe state.
  - The full restart purge runs only if the purge pump stopped during the takeover. Otherwise sampling resumes at the next point.
- **Tube faults** are judged only while the pump pulling that tube is running (the sample pump if selected, otherwise the purge pump). Trips, inhibits and manual pump stops therefore never create tube faults.
- **Faulted tubes are still sampled.** Their readings are marked invalid when sample flow is low, and `SampleFlowLow` is suppressed for a tube that already has a latched fault.
- **Readings:** `Result.Valid` means sample flow was good for the whole read window and at least one analyser was usable throughout. `AnalyserOK[slot]` covers that analyser's comms, fault and maintenance status over the whole window.
- **Analyser status:** the PLC normalises device status into contract bits (`Fault`, `Maintenance`, `OutOfRange`). `OutOfRange` is informational: a low-range unit clamps whenever a high point comes round.

---

## 8. Process sim

### Plant model
- Banks, manifolds, sample pumps, analysers per the site config.
- **Tubes:** length, bore and purge flow give a transit time. The gas arriving at the analyser left the sample point `transit` seconds ago.
- **Per-point gas sources:** a time series or a scripted profile of CO, CO2, CH4, O2 (and H2, C2H4, N2 for the GC and bag results).
- **Analysers:** first-order response with a time constant, noise, a range clamp, configurable drift, and a status word.
- **Room system:** scriptable hazardous power, RLY3.3 pump permit, fan, room alarms.
- **UPS:** mains state, on battery, runtime countdown, bypass switch.

### Scenarios
Defined in YAML, time-scalable (×1 to ×600) so slow events can be demoed quickly. Initial set:

1. **Normal operation:** fresh-air points, a goaf/seal point with low O2 and elevated CH4, a return.
2. **Slow goaf heating:** CO rises over hours, then CO2, then H2 and C2H4 on the bag/GC path. Graham's ratio climbs. (Built in M5.5 as `goaf-heating`; H2, C2H4 and C2H6 at P09 added in M6, seen only by a bag or the GC.)
3. **Sealed area approaching explosive:** CH4/O2 trajectory moving through the fuel-rich zone toward the explosive region.
4. **Tube blockage:** purge flow drops on one tube mid-cycle.
5. **Tube leak:** O2 reads high and CH4 reads low on one point, with a vacuum change.
6. **Analyser fault** on the low-range unit: the bank degrades to high range only.
7. **Room trip, hazardous side:** power lost, then reset and restart.
8. **Sample pump inhibited** by the room system.
9. **Mains failure:** on battery, the genset doesn't start, low battery, clean server shutdown, cold start, gap recorded.
10. **UPS left in bypass** after maintenance.
11. **PLC comms lost** and recovered.

---

## 9. App features (PoC scope)

### Operator HMI
- **Overview:**
  - system state per bank (sampling / manual / tripped / inhibited / degraded);
  - current point and next points;
  - cycle time;
  - active alarms;
  - power and room status banner.
- **Mine map (2D plan, PoC):**
  - Base layer: simple SVG or polyline geometry from config. DXF survey import comes later.
  - Tube routes and sample points coloured by explosibility zone and alarm state.
  - Per-bank "now sampling" marker.
  - Tube faults shown on the tube's route immediately.
  - Reading age shown on every point; stale readings fade.
- **Point drawer:**
  - latest values with **gas age** and **reading age**;
  - which analyser each value came from (range provenance);
  - trends;
  - ratios;
  - its position on the explosibility diagram with a trail;
  - tube health history;
  - bag and lab results.
- **Explosibility view:**
  - Coward triangle (CH4/O2) with each point's **history trail**, with timestamps.
  - A "trending toward explosive" warning from the trajectory.
  - Ellicott diagram once a lab or GC result with H2 exists for that point.
  - Without H2, show **"H2 not measured"** on every combined-combustible result.
- **Alarms:**
  - levels per gas and per ratio;
  - trajectory alarms;
  - states (active / acknowledged / shelved / cleared);
  - every event logged.
- **Status displays:**
  - one clear state for room trip, pump inhibit, UPS on battery, UPS bypass, PLC comms lost;
  - knock-on alarms suppressed while those states are active.

### Maintenance HMI
- **System Maintenance mimic:** a live SCADA-style process schematic of each bank's analyser-room plant. Technicians use it to:
  - see the path the gas is currently taking;
  - find faults;
  - operate valves and pumps in maintenance mode;
  - run bag in/out and manual calibration.

  Full spec below.
- **Manual mode:** take over a bank, operate devices through the command handshake, auto-return countdown visible, reason required, all logged.
- **Guided procedures** (built on the Airstream calibration state machine):
  - analyser zero/span (per analyser);
  - range cross-check review;
  - tube leak/vacuum test;
  - transit-time verification;
  - filter change;
  - tube blow-back (if applicable; TBD).
- **Tube health:** purge flow and vacuum history per tube, fault counts.
- **Audit log:** who did what, when, why, with old and new values.

#### System Maintenance mimic (spec)

**Clean-room:** a screenshot of the incumbent product's maintenance screen was reviewed **for process content only**. Do not reuse its artwork, layout geometry or wording. Our design should be original and clearly more modern and readable; that is a selling point.

**Plant to represent (per bank; all of it is data, nothing is hard-coded):**
1. **Sample point manifold:**
   - numbered tube points (configurable, up to ~80 per site);
   - each point has a 3-way solenoid that routes its tube to the **sample header** or a **purge header**;
   - **purge pumps serve groups of points** (e.g. 21–30 and 31–40), each with a vacuum reading.
2. **Sample line:**
   - a header/bag-in select valve (**Gas Bag In** port);
   - a vacuum sensor;
   - a **crossover valve** to the other system/bank;
   - the bank's **sample pump**.
3. **Gas select:**
   - a sample inlet valve;
   - **zero gas**;
   - **span gases** (CO, CO2, CH4), each on its own solenoid;
   - **reference/span air** (analyser-room air and pump-room air) for O2.
4. **Conditioning:**
   - a controller bypass line;
   - a bag-out select valve (**Gas Bag Out** port);
   - a **gas cooler** with **condensate pumps** and **drains**;
   - a **mass flow meter**, a **rotameter** and the **analyser bypass valve**.
5. **GC select valve:** to the GC, or on to the analysers.
6. **Analyser rack** with live CO/CO2/CH4/O2.
7. **Environment:** analyser-room and electrical-room temperatures.
8. **Page actions:** readings graph, export readings, cal gas cylinder concentrations.

**Symbols and visual language:**
- Original SVG symbols, loosely ISA-5.1:
  - 2-way and 3-way solenoids (a 3-way shows which port pair is connected);
  - pumps;
  - pressure, vacuum, flow and temperature readouts;
  - cylinder, cooler, condensate pump, drain, bag port, GC, analyser rack;
  - pipes, junctions and off-sheet connectors.
- **ISA-101 high-performance style:**
  - a neutral background and muted equipment, with colour reserved for abnormal and attention states;
  - energised versus de-energised differs by shape or fill, not only colour.
- **Live flow-path highlighting (the key fault-finding aid):**
  - It runs from the PLC-reported valve and pump states over the layout graph. Each symbol defines its port connectivity per state: a 2-way valve connects when open; a 3-way connects common↔A when energised and common↔B otherwise; a pump passes flow one way while running according to feedback.
  - It traces from active sources (tube, zero, span cylinder, bag in, room air) to sinks (analysers, GC, bag out, purge, vent) and highlights the result, coloured by source kind.
  - With stale data nothing is highlighted.
  - It's a pure function, unit-tested.
- **Every element shows:**
  - the PLC-reported actual state;
  - the requested state while it differs (pending or mismatch);
  - fault;
  - **inhibited** (component maintenance);
  - **stale or bad quality** on comms loss or bad tag quality. A stale value must never look live.
- **Readouts are coloured by the alarm owner:** the PLC's alarm state for equipment instruments; the app alarm engine (M4) for gas values. The UI never evaluates thresholds itself.
- **Usability:** pan and zoom; readable on a control-room monitor and usable on a laptop.

**Maintenance mode and control:**
- **Entering:** the mimic is view-only until a user with the **operate** permission requests maintenance mode. The PLC confirms it and holds sequencing.
- **Banner:** a persistent banner shows who, since when, and the PLC auto-return countdown.
- **Operating devices:** click a valve or pump to get a popover (open/close, port A/B, start/stop).
  - Each action is a PLC request through `TBS_Cmd`.
  - It shows *pending* until the PLC acks **and** the reported state matches.
  - An ack timeout is an error; a refusal (e.g. an interlock) shows the PLC's reason.
  - **No optimistic UI.**
- **Guided workflows:**
  - **Bag In / Bag Out:** route, purge, read or fill, driven by PLC requests and PLC status.
  - **Manual calibration:** pick zero, CO span, CO2 span, CH4 span or O2 span/air. The PLC routes it. Show the stabilising readings against the cylinder's expected concentration, then accept or abort.
  - **Component maintenance:** inhibit an analyser or pump, with a distinct inhibited style.
- **Leaving** maintenance mode needs confirmation and returns the bank to Auto.
- **Audit:** every request is recorded: user, time, element, from → to, and the PLC result (accepted, refused with reason, or timed out).
- **Permissions:** view, operate (maintenance) and configure-layout are separate. This brings minimal local users and roles forward into M5. *Superseded by the role model in §18: maintenance control is Technician, layout overrides are Engineer only.*

**Live data:** one subscription per page, sending only changes. The live feed moves from full state snapshots to changed sections, to suit slow site links. Comms loss is shown page-wide at once and on every element.

**Layout as data (two layers):** *superseded from M5.5 by §17: the P&ID is generated from the config by a layout function per module type, and hand-placed layout files go away. The plant-hardware layer below stands, now numbered by §6.6.*
- **Plant hardware, in the site config (PLC side):** each device and instrument has an ID, kind, bank, purge-pump point group, and **role**:
  - valves: point select, sample inlet, zero, span (with gas), reference air, bag in, bag out, GC select, crossover, analyser bypass;
  - pumps and equipment: sample, purge and condensate pumps, the cooler;
  - instruments: vacuum, flow, temperature.

  The sim PLC builds its device table from this and sequences by **role**, never by name.
- **Mimic layout, a separate HMI-only versioned file per bank:**
  - nodes: `{id, symbol, x, y, rotation, label, bind}`, where `bind` is a config ID; the server resolves it to state, request, fault, inhibit and value tags;
  - pipes: `{from: node.port, to: node.port, via}`;
  - **generators:** the manifold expands from `{points, purge_groups, spacing}` rather than being drawn by hand.

  Ship a layout of the reference plant that runs against the sim.
- **Phase 2 (design the model for it now, build later):** a visual editor with palette, drag, snap to grid, port connection, and binding from a picker over config IDs. It writes the same file.

**Tag contract additions (draft):**
- **`TBS_Device`:** gains `Inhibited` and a role; new kinds are appended.
- **New `TBS_Analog[32]`:** kind, value, quality word, and alarm state (PLC-evaluated, equipment instruments only).
- **Bank:** gains `MaintUser` and `MaintSinceUs`, taken from `Cmd.User`.
- **Commands:**
  - `SetInhibit` and `RouteBagIn` are new;
  - `RouteToBagPort` becomes bag out;
  - `RouteToGC` is implemented;
  - `StartCalRoute`/`EndCalRoute` are implemented, with the argument covering zero, CO, CO2 and CH4 span, and O2 span/air.
- **Sim interlocks with reason codes:**
  - one cal gas at a time;
  - no cal gas while a tube is selected;
  - no sample pump without an open route;
  - nothing while the bank is tripped.

**Sim plant additions:** route cylinders, bag in/out, the GC, reference air and condensate, so every highlighted route changes what the analysers actually read.

**Verification (against the sim, in a real browser):**
- Every source routes and highlights correctly: each tube, zero, each span, bag in, room air, and the GC route.
- Requests go pending → confirmed; a refusal shows its reason; a timeout shows an error; no symbol changes before the PLC reports it.
- Stopping comms makes the whole page and every value visibly stale, and it recovers without a reload.
- Pump fault, analyser fault and inhibited states each render distinctly.
- An audit entry exists for every outcome.
- A view-only user can't open control popovers.
- Screenshots of each state, with each behaviour checked before and after the change.

### Bag sampling and lab results
1. Operator picks a point and a bank and requests a bag sample.
2. PLC routes the tube to the bag port.
3. Operator fills the bag, the app prompts for confirmation, and a record is created with the point, fill time, operator and the analyser readings at fill.
4. A label with a QR code and sample ID is generated for chain of custody.
5. Lab results (manual entry or CSV import) are matched to the sample by ID. Fields: H2, CO, CO2, CH4, O2, N2, C2H4, C2H6, Ar, lab ID.
6. Results feed:
   - Ellicott with H2;
   - fire indicators (e.g. C2H4 presence, C2H4/C2H6, H2/CO);
   - the **analyser cross-check** (GC vs S715 for the same gas, flagged beyond a tolerance);
   - trend overlays plotted at fill time, marked as lab data.
7. GC pod (optional module): the same result model with source `gc_direct`. The PLC routes a tube to the GC on demand or on a schedule. PoC: simulated GC results only.

### Range selection (two-analyser banks)
- Report from the low range until the switch-up threshold, from the high range until the switch-down threshold (hysteresis).
- Store both raw values, the reported value, and the source analyser.
- **Cross-check** in the overlap region; flag disagreement beyond a tolerance.
- **Degraded mode:** if one analyser faults, report from the other and mark affected points "degraded" (e.g. high range only means poor low-ppm CO resolution).

### Mine interface (stub)
- A published "Norditech TBS mine interface" data set: point values, alarms, explosibility state, system health, heartbeat.
- Supports 1–N consumers, each with its own mapping and comms/heartbeat status.
- PoC: a stub consumer plus status display only.
- Production design note: separate networks. TBS network ↔ site PLC (dual-IP) and/or an industrial firewall ↔ mine fibre. No direct access from the mine network to the TBS PLC.

### Power and outage handling (app side)
- Read UPS status: AP9641 over SNMP (or Modbus TCP if supported) in production; simulated in the PoC.
- On a low battery, do a clean server shutdown with the reason recorded.
- On restart, record the gap as an event with its cause, and never back-fill.
- An off-site heartbeat watchdog is a production concern (it alerts when the system goes silent). PoC: document only. See §19 for all the alerting layers.

---

### App core as built (M2)

These are interpretations made while building the server. Each is easy to change, and the ones needing review are in §12.

- **Comms state:**
  - Comms count as up only once the PLC heartbeat is seen moving, not merely when the transport connects. A PLC in program mode, or one that hasn't scanned yet, is "connected, stale".
  - A heartbeat stalled for more than 5 s, or a dropped connection, gives one "PLC comms lost" event; live values are marked stale.
  - Recovery gives "comms restored after N (data gap, not back-filled)".
- **Config sync:**
  - On comms up, and whenever the PLC's active version, checksum or `RunningDefaults` change, the app compares them with the master config and records any mismatch.
  - With auto-push on (the default), it pushes once per config per connection: stage, then `WriteParams` through the handshake. It then confirms the push by the PLC reporting the expected version and checksum.
  - A rejected push is not retried automatically. `POST /api/config/push` pushes on request.
- **Command handshake (app side):**
  - One command at a time. Seq continues from `max(TBS_Cmd.Seq, TBS_CmdAck.Seq)` on connect.
  - If no ack arrives within 5 s, the **same** Seq is rewritten once (safe, because the PLC acts at most once per Seq), then the command fails.
  - Every command is recorded with its result.
- **PLC first scan:** a command found unacknowledged on the first scan is rejected with `RejectedMode` / `ReasonNotRunning` ("arrived while the PLC wasn't running; not executed"). It is never executed and never falsely acknowledged as OK.
- **Time base:**
  - Readings and PLC-derived events use the PLC clock (`Result.TimeUs`, `System.ClockUs`); app-raised events use the server's wall clock. In production the two agree via NTP.
  - With an accelerated sim, PLC-time data runs ahead of wall time. That's fine for a bench, but use a fresh database per accelerated run if that's confusing.
  - Ages in the UI are measured against the PLC clock (`state.plc.clock`).
- **Sim app watchdog:** when the sim's tag server is on, the sim PLC times the app heartbeat on the wall clock, because the app writes it in wall time. On a real PLC the two clocks are the same.
- **Historian:**
  - **Readings:** one row per analyser per reading, raw values only. NULL means the analyser doesn't measure that gas or wasn't usable for the whole window. The reported (range-selected) value is computed by calc in M3.
  - **Gas age** is the tube transit at the measured tube flow at read time.
  - **Tube samples:** every 60 s of PLC time.
  - **Write failures** are retried 3 times, then dropped and counted (health reports `degraded`). They are never back-filled.
- **Live feed (`/ws/live`):**
  - The feed sends `hello`, a full `state` snapshot, then `state` (full, at most 4 per second, only when changed), `reading` and `event` messages.
  - A client too slow to keep up is disconnected with a "reconnect" close reason, rather than silently missing messages.
- **API:**
  - `/api/health`, `/api/state`, `/api/config`, `POST /api/config/push`, `/api/readings?point=&from=&to=&limit=`, `/api/events?kind=&from=&to=&limit=`.
  - There's **no authentication** and no general command endpoint yet. Both arrived with users and roles in M5.
- **Ports:** `tbs-server` on :8090, the sim tag server on :8091. Airstream's :8080 stays free.

### Operator HMI as built (M3)

These are interpretations made in M3. The ones needing review are in §12.

- **Range selection** (`calc/rangesel.go`), per gas, for banks with two analysers:
  - Hysteresis state is kept **per point**, because the bank samples other points in between.
  - After a restart, the state is re-seeded from the last stored values.
  - With no history, the gas reports from the low range if its value is below the switch-up point.
  - **Fixed choice:** `use: low|high` gases always use that analyser.
  - **Degraded:** if one analyser is unusable, the other is reported and the value flagged "degraded".
  - **Over range:** a value at its analyser's range top is shown as "≥" (the true value may be higher).
  - **Cross-check:** when both are usable and the low range isn't clamped, they must agree within a per-gas tolerance. **VERIFY.**
  - **Single-analyser banks** report the analyser directly.
- **Reported values** are stored in `point_values` (one row per read window), with per-gas provenance (analyser, range, flags), the Coward zone and the gas age. Raw per-analyser values stay in `readings`.
- **Sequencer change (sim PLC):** a priority point (N ≥ 2) is now sampled **every N slots instead of** in the base order. Before, it was sampled both ways, so it could come round twice a slot apart. A priority point is due immediately at start. If only priority points are enabled, the most overdue one is taken.
- **Ages:**
  - Reading age and gas age are measured against the PLC clock (`state.plc.clock`, extrapolated between updates).
  - The server estimates each point's revisit interval from the parameters and priorities.
  - A reading is **due** at 1.25 × that interval + 60 s, and **stale** (faded) at 2 × + 60 s. Without an estimate: 1 h and 2 h.
- **Status banner:**
  - One line per first-class state, worst first: no server connection, PLC comms lost, room trip, pump inhibit, room alarm, fan, UPS on battery or bypass, safe defaults or config mismatch, app heartbeat not seen.
  - While PLC comms are lost, only that line shows, because nothing else is trustworthy.
- **Map:**
  - Roadways come from `site.map`.
  - Each tube route is the point's `route`, or a straight line from `site.map.surface`.
  - Points are coloured by zone; a tube fault is a red dashed route plus ✕.
  - Each bank's current point is ringed. Disabled, stale or never-read points are faded.
- **HMI stack:** React 19 + Vite + TypeScript in `web/`, no UI kit, hand-drawn SVG charts.
  - `tbs-server -web web/dist` serves the built app at `/`.
  - `make web` runs the dev server with `/api` and `/ws` proxied.
- **API additions:** `GET /api/values?point=&from=&to=&limit=` returns reported values. `GET /api/coward` returns the triangle, the region polygons and the zone definitions.

### Alarms and state handling as built (M4)

These are interpretations made in M4. The ones needing review are in §12.

- **Engine (`internal/alarms`):**
  - **Lifecycle (ISA-18.2 style):** active and unacknowledged → acknowledged → cleared. Cleared and acknowledged returns to normal and is removed. A cleared alarm awaiting acknowledgement stays listed.
  - **Escalation** (warning → alarm) needs a fresh acknowledgement.
  - **Shelving:** 1 min to 12 h, a reason is required, and it expires automatically.
  - **Logging:** every transition goes to `alarm_log`. A changed value or message (e.g. a revised ETA) updates the current alarm without a log entry. Current alarms persist in `alarms_current`, so acknowledgements and shelves survive a restart.
- **Point alarms, per alarm profile in the site config:**
  - **Profiles** (`site.alarm_profiles`, each point picks one with `alarm_profile`, default `default`) hold the level alarms and these zone and trend options.
  - **Level alarms** per gas and fire indicator: warning and alarm limits, `above` or `below`, with a deadband.
  - **Coward zone alarms:** e.g. a ventilated roadway warns on fuel-rich and alarms on explosive; a seal alarms on explosive only.
  - **Trajectory warning** with a horizon.
  - **Rules:** only valid readings are evaluated, and a missing value leaves its alarm unchanged. The example configs ship `default` for ventilated roadways and `seal` for seals and goaf (where 35 % CH4 is normal). **Levels are placeholders.**
- **Condition alarms:**
  - **System:** PLC comms lost; room trip; sample pump inhibited; room alarm bits; room fan; UPS on battery (escalating to an alarm on low battery); UPS bypass; config mismatch; the PLC not seeing the app heartbeat (after a 5 s grace); historian writes lost.
  - **Per bank fault:** analyser degraded is a warning; the rest are alarms.
  - **Per tube fault:** a warning.
  - **Stale reading:** a point not sampled for 2 × its revisit estimate + 60 s.
- **States, not fault floods (suppression):**
  - While a bank is tripped, inhibited, restarting, stopped, in manual, calibrating, bag- or GC-sampling, or holding, its stale-reading, bank-fault and tube alarms are suppressed. The room-fan alarm is suppressed during a room trip.
  - Suppression applies **at raise time**, so a knock-on alarm is never annunciated even briefly. Suppressed alarms are recorded and clear without needing acknowledgement.
  - The stale clock restarts when a bank resumes sampling, so a long restart purge doesn't flood stale alarms afterwards.
  - With PLC comms down, every condition alarm except comms is **frozen** at its last known state; gas alarms stay visible.
- **Time base:** alarm times follow the PLC clock, extrapolated at wall rate between updates (the same as wall time in production).
- **Comms:**
  - On reconnect the app records each bank's current state ("state on comms up: RestartPurge"), because it may have changed unseen during the outage.
  - The client update interval is configurable; accelerated runs need it shorter than a read window, or readings are missed and logged as gaps.
- **Power and outages:**
  - Once the UPS has reported a low battery for `-ups-shutdown` (default 30 s), the server shuts down cleanly and records the reason.
  - Every 10 s it records when it was last alive. On the next start, any downtime over 30 s is recorded as a gap event with its cause ("UPS battery low", "stopped normally", or "did not shut down cleanly").
  - Nothing is back-filled.
- **Sim power model:**
  - When mains fails and the UPS runs flat, the plant goes dark and the PLC stops scanning.
  - On power return the PLC cold-starts from retained memory (parameters survive) with every bank in RestartPurge, because the tubes went stagnant.
  - A scenario `comms` event drops the tag server's link.
- **Scenarios 3, 7–11** (`sealed-area`, `room-trip`, `pump-inhibit`, `mains-failure`, `ups-bypass`, `comms-lost`) run end to end in `internal/app/scenario_test.go` (sim → tag server → client → app), asserting on the alarm log and events. Normal operation must raise nothing at all.
- **HMI:**
  - **Alarms page:** Current, Shelved, Suppressed and History tabs; acknowledge, shelve with a reason, unshelve.
  - **Top bar:** an alarm summary that flashes while anything is unacknowledged.
  - **Severity marks** on the points table and map.
  - **Point drawer:** the point's alarms, fire indicators and trend.
  - **Coward diagram:** projection arrows with ETA.
  - **Overview:** stale points in a non-sampling bank collapse into one line per bank.
  - Until users exist (M5), actions are recorded against a name the operator types once. (M5: alarm actions now use the logged-in user and need the operate role.)

### Maintenance HMI as built (M5)

These are interpretations made in M5. The ones needing review are in §12.

- **Plant hardware** comes from the site config (`internal/config/plant.go`). Each bank gets a standard set of devices and instruments by role; `plant.purge_groups` and `plant.crossover` adjust it. Device IDs are our own descriptive scheme (`PV-P05`, `A-SAMPLE-PUMP`, `A-SPAN-CH4`, `A-PT-PURGE-1`), not taken from any existing system. The sim PLC numbers and sequences them by role, never by name.
  - **Purge pumps** serve point groups (default: groups of 10 points per bank).
  - **Point-select valves have no feedback**: the mimic shows their command, and says so. Pumps, the sample inlet, cal, air and bag valves, the cooler and condensate pump have feedback.
  - **Cal gases** default to single-component cylinders in nitrogen (zero, 800 ppm CO, 1.6 % CO2, 4.0 % CH4) plus two reference-air inlets; a bank's `cal_gases` overrides them. **Placeholders** (§12).
- **Sim PLC:**
  - **Device fault:** feedback disagrees with the command for 5 s (`DeviceFaultDelay`). Sets the device's `Fault` and the bank's `Device` fault bit.
  - **Equipment instruments:** the PLC evaluates warning and alarm limits per role, with a 10 s on-delay (`AnalogAlarmDelay`) so pump starts and route changes don't alarm. Mass flow is `NotActive` while the sample pump is off. **Limits are placeholders** (`sim/plc/hardware.go`).
  - **Interlocks** (refused with a reason code, shown to the operator in plain words): one gas source into the sample line at a time (point valves, cal and air valves, bag in, crossover); no sample pump unless the inlet and a source are open; an inhibited device can't be energised; nothing while a route holds the bank; nothing while tripped.
  - **Routes** (bag in, bag out, GC, cal) set every device in the bank for the path, run until `EndRoute`, and time out with the manual takeover (`ManualRemainingS`). A trip ends any route.
  - **Inhibit:** devices can be inhibited only in Manual/Maintenance, and leaving the takeover returns them all to service. Analysers can be inhibited in any mode and stay inhibited until returned; an inhibited analyser is excluded from readings, range selection and fault judgement, and the bank runs on the other one.
- **Users and roles** (*superseded by §18, planned for M5.6*):
  - Local users (bcrypt), sessions in an HttpOnly, SameSite=Strict cookie for 12 h (the token is stored hashed).
  - Roles: `view`, `operate` (device control, maintenance, routes, alarm actions), `configure` (config push), `admin` (all). Any role includes view.
  - `-public-view` (default on) lets anyone view without logging in; operating always needs a login.
  - On first start with no users, the server creates `admin` from `TBS_ADMIN_PASSWORD`, or generates a password and logs it once. `tbs-server useradd` adds users.
- **Commands:** `POST /api/commands` takes config IDs and the session user, goes through the one command handshake, and waits for the ack. A refusal returns the PLC's reason in plain words; no ack returns 504. **Every outcome is audited** (user, time, target, from → to, reason, result), as are logins, config pushes and calibration records.
- **Live feed:** a full `state` on connect, then `state_patch` messages with only the changed sections (lists keyed by ID).
- **Mimic layout** (*superseded by §17 in M5.5*): a per-bank layout file (`layouts/standard.yaml`) of nodes, pipes and a manifold generator, resolved by the server against the bank's config (`GET /api/layouts/{bank}`). Equipment a bank doesn't have is dropped or drawn as a fixed passthrough. The symbol catalogue (ports and how each symbol connects them on and off) drives both the renderer and the flow trace.
- **Flow trace (HMI):** from the PLC-reported device states, forward from every source and backward from every sink, with dead-end branches pruned. Gas reaching a vent through a purge pump is purge flow. With stale data nothing is shown as flowing.
- **Mimic page (`/mimic/:bank`):**
  - Symbols are our own, in an ISA-101 style: grey by default, colour only for flow and abnormal states. Filled legs show a valve's open path; a filled pump triangle means running. Faults get a red badge, inhibited items an amber hatch, held-by-maintenance items an `M`, pending requests a dashed cyan ring.
  - Device control needs the operate role, the bank in maintenance, and no route. A request stays pending until the PLC acks it **and** reports the requested state; if it doesn't within 15 s it shows as unconfirmed. Refusals and missing acks stay on screen until dismissed. Nothing changes because someone clicked.
  - Comms loss greys the whole mimic, stops all flow highlighting, and shows a banner. It recovers without a reload. Before anything has been heard from the PLC, states are shown as unknown.
  - **Calibration check:** live readings per analyser against the cylinder, a steadiness tick (spread over 30 s within 2 % of the reading, or a per-gas floor), accept or abort (recorded with what each analyser read), then the route ends. It records; it doesn't adjust analysers. The steadiness rule is a display aid and a **placeholder** (§12).

### Bag sampling, lab results and the GC as built (M6)

These are interpretations made in M6. The ones needing review are in §12.

- **Samples** (`internal/app/samples.go`, `internal/historian/samples.go`, migration `0008_samples.sql`):
  - A sample is a **bag** (for the lab) or a **direct GC** sample. IDs are `BS-YYMMDD-NNN` and `GS-YYMMDD-NNN`, numbered per UTC day.
  - States: bag `routing → filled → resulted`; GC `analysing → resulted`; either may be `cancelled` with a reason.
  - **Requesting** sends one command through the handshake (`RouteToBagPort` / `RouteToGC`, operator role, approved station, own PIN). A PLC refusal is returned in plain words, and nothing is recorded.
  - **Filling** a bag is refused unless the PLC still holds that bag route (it may have timed out or tripped). The record takes the fill time (PLC clock), the operator, and the point's reported analyser values at that moment (with analyser and age). Then the route ends through the command path.
  - **Cancelling** ends the route if it still holds.
  - **Label:** a printable page with the sample ID, point, fill time and a QR code (`TBS|site|ID|point|fill time`).
- **Lab results:**
  - Entered by a Technician, or imported from CSV. Columns: `sample_id`, `lab_id`, `analysed_at`, then any of `h2_pct`, `co_ppm`, `co2_pct`, `ch4_pct`, `o2_pct`, `n2_pct`, `c2h4_ppm`, `c2h6_ppm`, `ar_pct`. Local times are taken in the site zone (default Australia/Brisbane).
  - Only the gases the lab reported are stored. An empty cell means "not measured", never zero.
  - Each row is checked on its own: known gases, 0–100 % or 0–10⁶ ppm, analysed no earlier than an hour before the fill.
  - A sum far from 100 % is a warning on the result, not a refusal: the lab's sheet is the record.
- **What a result shows:**
  - lab-only indicators (C2H4 presence, C2H4/C2H6, H2/CO);
  - Graham's and Young's ratios on measured N2 (+Ar) when the lab reports N2;
  - combined combustibles with H2 (Le Chatelier, below);
  - the **cross-check** against the analysers at fill, flagging any gas off by more than its tolerance.

  Results also appear in the point drawer and as diamond markers on the trends, at the analysis time and marked as lab data.
- **Combined combustibles** (`calc/explosibility.go`):
  - CH4, CO and H2 add up as total combustibles against O2.
  - The mixture's triangle comes from each gas's LEL, UEL and nose by Le Chatelier's rule. The nose O2 is weighted by each gas's share of the nose mixture.
  - Zones use the same geometry as the Coward diagram (shared code).
  - Without H2 the label always says "CH4 + CO only: H2 not measured". The live Coward diagram stays CH4–air; combined combustibles are shown only with lab and GC results.
- **Direct GC** (`internal/gcclient`, `internal/app/gc.go`):
  - The GC isn't part of the PLC contract. The PLC only routes a tube to the bank's GC tap.
  - The GC reports its analyses on its own interface. PoC protocol: JSON over HTTP, `GET /gc?after=N`, documented in `gcclient`. Each result gives the tap (bank slot) and injection time; the GC doesn't know points.
  - The server (`-gc URL`) polls it every 5 s. It records each analysis as `gc_direct` against the GC sample on that tap's bank whose route started most recently before the injection, and no longer ago than the bank's route timeout.
  - An analysis already recorded (same tap and injection time) is skipped, so collecting again after a restart is harmless.
  - An analysis that no waiting sample accounts for is reported as an event and **not recorded**: a value is never attached to a point it can't be traced to. Only logged for the backlog found at start.
  - "GC not reachable" and "reachable again" are events.
  - The GC samples once per route. The route then holds the bank off its cycle until an operator ends it (**End GC route** in the sample) or the PLC's route timeout ends it (§12).
- **Bench GC** (`internal/sim/process/gc.go`, served by tbs-sim at `/gc`):
  - It flushes its loop for 90 s of continuous flow through a bank's tap, injects once, and reports 150 s later.
  - It reports H2, CO, CO2, CH4, O2, C2H4 and C2H6 with 1 % noise, and N2 as the balance with argon in it (no separate Ar).
  - The bench gas model carries H2, C2H4 and C2H6, which scenarios can script. The bank analysers never see them.
  - Model values, not domain values.

## 10. Calculations (must be verified by the domain team)

All constants live in **one package** (`calc/constants.go`), each with a source reference and a `// VERIFY` marker until the domain team signs it off. Every calculation needs table-driven tests with reference values supplied by the domain team.

- **Coward triangle (CH4 in air):** (built in M3: `calc/coward.go`)
  - Air dilution line: O2 ≈ 20.95 × (1 − CH4/100).
  - Approximate vertices: LEL ~5.0 % CH4 and UEL ~15 % CH4 on the air line; nose ~6 % CH4 / ~12 % O2. **VERIFY.**
  - Zones are decided by geometry, so they're explainable:
    - **Explosive:** inside the triangle, boundary included.
    - **Fuel-rich:** adding air (moving straight toward fresh air) would cross the triangle.
    - **Fuel-lean:** adding methane (moving toward pure CH4) would cross it. Normal ventilated air is here.
    - **Not explosive:** neither, because there's too little O2.
    - **Unknown:** CH4 or O2 missing, or the reading was invalid.
  - **Input clamp:** CH4 < 0 is taken as 0, and O2 above the air line is taken as on it (just below it, numerically). Analyser noise around fresh air must not flip the zone. **VERIFY.**
  - The HMI's zone shading comes from `calc.CowardRegions()`, so drawing and classification can't disagree.
- **Combined combustibles / Ellicott:** (built in M6: `calc/explosibility.go`)
  - Le Chatelier mixing of CH4, CO, H2.
  - Without H2, label the result "CH4 + CO only: H2 not measured".
  - Method and constants from the domain team. **VERIFY.** As built:
    - CO limits 12.5–74 %, nose 13.5 % at 5.6 % O2;
    - H2 limits 4–75 %, nose 4.2 % at 5.0 % O2;
    - the mixture nose O2 is weighted by each gas's share of the nose mixture.
- **Lab results** (built in M6: `calc/lab.go`; **VERIFY**):
  - C2H4 "present" at ≥ 1 ppm.
  - Gases must add to 100 ± 2 % (checked only when O2, N2, CO2 and CH4 are all reported).
  - Cross-check tolerances against the analysers at fill: the larger of 10 % of the lab value and CO 5 ppm, CO2 0.05 %, CH4 0.1 %, O2 0.3 %.
- **Fire indicators** (built in M4: `calc/fire.go`; formulas to be confirmed; N2 by difference, argon included, noted as an assumption when not measured; O2 deficiency = 0.265 × N2 − O2; ratios not valid below 0.3 % O2 deficiency; Young's uses CO2 above fresh air):
  - Graham's ratio: CO / O2 deficiency.
  - Young's ratio: CO2 / O2 deficiency.
  - CO/CO2 ratio.
  - Trickett ratio, shown with its validity conditions.
  - CO make (needs airflow at the location; config field, optional).
  - Lab/GC only: C2H4 presence, C2H4/C2H6, H2/CO (built in M6). With N2 measured, the O2 deficiency uses N2 + Ar instead of N2 by difference.
- **Gas age:** transit = tube internal volume / purge flow. Shown as metadata; values are timestamped at analysis time.
- **Trajectory:** a fit over the last N readings of a point on the Coward diagram, projected forward. Warn if the projection enters the explosive zone within a configurable horizon. Simple and explainable; no black box.
  - Built in M4 (`calc/trajectory.go`): least squares on CH4 and O2 against time over the last 8 valid readings.
  - It needs at least 5 readings spanning 30 min.
  - The horizon is set per alarm profile. **VERIFY** all of these.
  - In the sealed-area scenario it warned about 7.8 h before the seal went explosive.

---

## 11. Real-device bindings (bench, optional)

### SICK S715
- Modbus RTU over RS485 (or RS232) via the Go transport layer. A USB-RS485 adapter with automatic direction control avoids the deferred RTS direction handling.
- If the unit has SICK's Ethernet interface converter: Modbus TCP gateway mode.
- **Needed:** SICK's Modbus signal list for our configuration (gas registers, status bits, scaling).

### Balluff BNI EIP-508-105-Z015 (BNI006A)
- **Use the REST API, not EtherNet/IP,** for the bench. The configuration guide documents:
  - `http://<ip>/api/balluff/v1/` (Balluff generic);
  - `http://<ip>/iolink/v1/` (JSON for IO-Link standard).
- Check the firmware version on the bench unit, and that REST output writes are permitted.
- MQTT is also available. Optional; it fits the Airstream MQTT pipeline.
- **Production rule (record it now):** in production the AB PLC owns the master over EtherNet/IP (exclusive owner). The app may *read* diagnostics over REST or MQTT (IO-Link device health, serials, port faults) but **never writes outputs** outside the PLC.

### EtherNet/IP and licensing notes (for later)
- EtherNet/IP is software-only on standard Ethernet: TCP 44818 for explicit messaging, UDP 2222 for implicit I/O.
- ODVA licensing for a commercial client product doing Logix tag access is a grey area. **Action:** email ODVA, or prefer OPC UA between app and PLC in production if the target controller supports it.

---

## 12. Open questions

**Hardware and site**
- [ ] Air compressor in the gas cage: what is it for? The Flexi Soft output 407 drives an "Air Compressor Solenoid". Is it part of the safety response? Should it come off the UPS?
- [ ] Why two site PLCs and two control cabinets? What's in each cabinet? Is it a mine standard?
- [ ] Drawing 036402 and the room-system panel drawings: is anything on the non-hazardous side switched by the room system?
- [ ] Spare Flexi Soft XTIO outputs (XTIO.2 Q2?) for dry-contact status (hazardous power permitted, sample pump permitted, any room alarm). Who owns and maintains the Flexi Soft program?
- [ ] Genset status outputs (running, fail-to-start, common alarm).
- [ ] UPS: confirm AP9641 Modbus TCP support on our firmware; confirm wires 300–303 on the AP9810 are the bypass/test status.

**Process and devices**
- [ ] Real analyser ranges and switch-over points per gas.
- [ ] Dwell / flush / stabilisation timings in use today. Also restart stabilisation time, sample flow and tube purge flow/vacuum fault bands, fault delays. (Example configs use placeholders.)
- [ ] Restart purge margin: currently 1.25 × the longest enabled tube's transit (`calc.RestartPurgeMargin`). Factor, fixed time, or both?
- [ ] Tube transit: currently plug flow at nominal purge flow, with no correction for gas expansion under vacuum. Is a correction needed, and where is purge flow measured?
- [ ] Tube bore: internal diameters of the tube bundles we use (examples use 6.35 mm).
- [ ] PLC parameter write-guard bounds (`contract.Limit…`), e.g. flush 1–3600 s, restart purge ≤ 6 h.
- [ ] Priority semantics: is "N ≥ 2 = sampled every N slots instead of in the base order" (M3) how sites want priority points to work? Several priority points can starve the rest of a bank (e.g. two at N = 2). Should validation guard against that?
- [ ] Coward input clamp (§10): treat O2 above the air line as on it, and CH4 < 0 as 0. Should readings well above the line be flagged as suspect instead?
- [ ] Range cross-check tolerances per gas (`calc.CrossCheck…`), and the overlap region to check in.
- [ ] Staleness thresholds in the HMI (due at 1.25 × revisit + 60 s, stale at 2 × + 60 s), and zone names and colours. Walk them through with operators.
- [ ] Should the Coward diagram also show CO and H2 contributions, or stay CH4–air with combined combustibles on Ellicott only? *As built in M6: the live Coward stays CH4–air; combined combustibles only on lab/GC results.*
- [ ] Alarm levels and deadbands in the example profiles (`default`, `seal`): CO, CO2, CH4, O2, Graham's ratio. What profiles do sites actually use?
- [ ] Fire-indicator formulas and validity thresholds (O2 deficiency ≥ 0.3 %, CO2 excess ≥ 0.05 %), and whether Young's ratio uses excess CO2.
- [ ] Trajectory: window (8 readings), minimum samples and span (5, 30 min), horizons (12 h ventilated, 24 h seal). Warning only, or escalate as the ETA shortens?
- [ ] Stale-reading alarm: 2 × revisit + 60 s. Which bank states should suppress it (currently trip, inhibit, restart, stopped, manual, cal, bag, GC, holding)?
- [ ] Shelving rules: maximum duration (12 h), who may shelve, and which alarms must never be shelvable (e.g. explosive).
- [ ] UPS low-battery shutdown delay (30 s) and what else must happen on shutdown (e.g. notify the mine).
- [ ] Should the sequencer skip tubes with a latched fault, or keep sampling them as it does now (readings marked invalid)?
- [x] Purge pump arrangement: **purge pumps serve groups of points** (e.g. 21–30 and 31–40), per the maintenance-screen review. The sim still has one per bank, and M5 fixes that via plant hardware config.
- [ ] Mimic valve and device naming (V51–V60, V102 on the reviewed screen): do these come from Norditech's own build drawings? If so, use them in the example layout; if not, use our own scheme and leave real names to site config.
- [ ] Inhibit policy (M5 decision, review): analysers may be inhibited in any mode (the bank runs degraded on the other one) and stay inhibited until returned; devices only in Manual/Maintenance, and all are returned to service when the takeover ends. Is that right? Should an inhibited analyser's own faults still alarm?
- [ ] Restart sequence (§7.3): confirm the "pump on" in §7.1 means the purge pumps, with the sample pump started only for analyser stabilisation.
- [ ] Behaviour on pump inhibit and return from manual (§7.3): hold and re-flush, and a restart purge only if purge stopped. Is that right?
- [ ] PLC safe defaults (`sim/plc/defaults.go`) and the app heartbeat timeout (15 s).
- [ ] Auto-push policy (§9, "App core as built"): push automatically on any mismatch, once per config per connection? Or only when the PLC reports `RunningDefaults`, with other mismatches needing an operator?
- [ ] Comms-stale threshold: 5 s without a PLC heartbeat change. Command ack timeout: 5 s, with one rewrite of the same Seq.
- [ ] Historian retention and compression (none set yet), and the tube-sample interval (60 s).
- [x] Users and roles (M5, review): local users, 12 h sessions, roles view/operate/configure/admin, public view on by default, bootstrap `admin`. **Answered 2026-12-02 by §18**: viewing never needs a login, named accounts only, five roles, PIN sign-on, inactivity timeout, AD/Entra later with a local fallback. PIN rules as built in M5.6 (§18.1): 6–12 digits, no repeats or straight runs, 5 failures → 15 min lockout, 15 min sliding inactivity timeout. **Review these numbers.**
- [ ] Interlocks in the sim PLC (M5): one gas source at a time, no sample pump against a closed route, inhibited devices can't run, nothing during a route or trip. Are there others on real builds (e.g. cal gas only with the pump off)? Also: point valves, reference air, bag in and the crossover sit before the sample inlet, so with the inlet closed they're isolated from the cylinders. Should they still count as open sources then? (Raised in bench use: inlet closed, zero gas refused because the last point's valve was still open.)
- [ ] Route timeout (M5): routes end with the manual takeover timeout. Should bag and cal routes have their own limits?
- [ ] Equipment instrument limits and the 10 s on-delay (`sim/plc/hardware.go`): sample vacuum 70/85 kPa, mass flow 60/30 L/h, purge vacuum 85/92 kPa, room temperatures. Device fault delay 5 s.
- [ ] Which valves have feedback on real builds? The sim assumes none on point-select valves and feedback on everything else.
- [ ] Cal cylinder compositions (defaults: 800 ppm CO, 1.6 % CO2, 4.0 % CH4, nitrogen zero; reference air 20.95 % O2) and whether the zero gas is nitrogen or zero air.
- [ ] Calibration steadiness aid (`web/src/lib/mimic.ts`): 30 s window, 2 % of reading, per-gas floors. And should accept/abort feed back into analyser health or drift tracking?
- [ ] Mimic layout model (M5): one layout per bank, manifold generated from the config, optional equipment dropped or drawn as a fixed passthrough. Does it fit real builds (e.g. GC pods shared between banks, crossovers)?
- [ ] Is tube blow-back a thing on our systems?
- [ ] S715 Modbus signal list; RS232 vs RS485 on our units; Ethernet converter fitted?
- [ ] Balluff bench unit firmware version and REST write support.
- [ ] Full IO list and P&ID from our hardware builds. This is the ground truth for the tag contract.

**Bag sampling, lab and GC (M6, review §9 "as built")**
- [ ] CO and H2 explosive limits and noses, and the Le Chatelier nose-O2 weighting (`calc/constants.go`, `calc/explosibility.go`). Should CO2 and N2 inerting be taken into account?
- [ ] Lab checks: C2H4 "present" threshold (1 ppm), sum tolerance (±2 %), cross-check tolerances (10 % or CO 5 ppm, CO2 0.05 %, CH4 0.1 %, O2 0.3 %). Should C2H4/C2H6 and H2/CO have alarm or guidance levels?
- [ ] Should lab and GC results raise alarms (e.g. C2H4 present, explosive with H2), or only inform as now?
- [ ] **Ending the GC route** (touches the command path; **deferred 2026-12-03**, left as built for now). As built, the GC samples once per route, but the route holds the bank in GC Sampling until an operator presses **End GC route** or the PLC's route timeout ends it (the manual timeout, 30 min in the examples). Meanwhile the bank's other points aren't sampled, and their stale-reading alarms are suppressed by the GC Sampling state, so a forgotten GC sample is a blind spot of up to 30 min on that bank. Options:
  1. Leave it with the operator (as built).
  2. The app sends `EndRoute` itself when the GC reports it has injected (or its result arrives). Quick, but the server would actuate on an instrument's signal and become part of the sampling sequence (against §4); with the server down it falls back to the timeout.
  3. The PLC ends it on a "sample taken" contact from the GC (a PLC input per bank slot). Deterministic, works without the server, and gives the exact injection time (which also closes the result-matching gap below). Needs a contract change and a GC with such an output.
  4. A per-bank GC route timeout parameter in the PLC (flush + injection + margin, e.g. 5 min; VERIFY). Parameter-only and PLC-owned, but too short a value ends the route before injection and the result is from stale gas.

  Recommendation when picked up: 4, keeping the operator's button; then 3 once the real GC's outputs are known. Scheduled GC sampling (§9 item 7) would sit in the PLC alongside it.
- [ ] GC result matching: by tap and injection time against the latest GC sample routed on that bank within the route timeout. A GC route started from the maintenance mimic (no sample) could be attributed to an earlier sample whose route ended. Should the mimic's GC route create a sample too, or should the app keep each route's end time?
- [ ] Real GC interface (micro-GC model, protocol, what it reports, whether Ar is separated from O2), and scheduled GC sampling (§9 item 7: not built).
- [ ] Sample numbering per UTC day (`BS-`/`GS-YYMMDD-NNN`), label contents, and the lab CSV format: does the lab have its own format we should import instead?

**Standard program, packages and the Engineering Tool (2026-12-02)**
- [x] **Topology change on a running PLC** (§6.5): **agreed 2026-12-02.** The PLC refuses it unless every bank is in Auto with no route (`RejectedMode` / `ReasonTopologyBusy`). It then stops all banks, sets outputs to the auto safe state, and runs the full restart sequence. The in-progress reading is discarded and one event is logged. *As built: applied at once when accepted, not at the next point change (the two can't both hold when the reading in progress is discarded).*
- [ ] **PLC with no valid topology** (M5.5 decision, review): a PLC whose retained block has no usable topology (a swapped PLC) can't know what is plumbed. It reports `Unconfigured`, drives no outputs and samples nothing until the app pushes. A block with a good topology but bad values runs on safe default timings (`RunningDefaults`), as before. Is "sample nothing" right, or should the program carry a factory default topology?
- [x] PoC package decisions (agreed 2026-12-02):
  - The dev signing key lives in `~/.config/tbs-eng/`, never in git. The server trusts only keys in its `-trust` directory.
  - `make server` packs `CONFIG` with the dev key and installs it on first start, so the bench never runs unsigned.
  - The program version is one DINT that must match exactly. Revisit with real Logix releases.
  - One Engineer may import, approve and activate. Separating requester from approver is a role rule for M5.6.
- [ ] Bench CompactLogix: can the program inhibit unused IO modules from parameters at runtime, and does an inhibited module raise its own controller fault? Until confirmed, absent IO is ignored by the program, not inhibited.
- [ ] Program version scheme: one DINT, exact match between package and PLC? Or major.minor, with a package accepting any minor at or above its own?
- [ ] Standard design revision 1: confirm the bank module's equipment list, which items are options, and the IO grouping (IO-Link masters of 8 points? valve terminals?). The §6.6 numbering assumes up to 4 purge pumps per bank slot.
- [ ] Spare manifold ports: are they unfitted point numbers (current numbering), or does every port in a bank's block always have a tube?
- [ ] Design revisions TBS-STD rev 1 and rev 2 (`internal/design/designs/`; rev 2 adds program v3 and the last-resort classes): standard analyser ranges, default range switching, timings, fault bands, and the design envelope bounds are all placeholders copied from the bench configs.
- [ ] Signing: who holds the production signing key, on what (HSM, YubiKey, offline laptop), and how a site's trust list is installed and rotated. The PoC uses a dev Ed25519 key.
- [ ] Two-person approval (M5.6 as built, review §15.4): disabling a point and any CO/CO2/CH4/O2 level change; approver is a different Site Admin or Engineer; requests expire after 24 h. Should priority changes or ratio levels need it too? Should an approval re-check with the requester present (on the same station)?
- [ ] Alarm limits envelope: as built, each profile metric may carry an engineered `adjust: [min, max]` range in the package (Engineer). The example ranges are placeholders: which bounds do sites accept for each profile and gas?
- [ ] Station permissions (M5.6 decision, review): a station is a browser holding a registered token that a Site Admin approves at the station itself; loopback counts as approved on the bench (`-local-station`). Is a browser token enough on site networks, or do sites want client certificates or fixed IPs? Are alarm acknowledgements "control" (approved stations only, as built)?
- [ ] Soft PLC fallback: which sites would qualify, and what would have to change (the contract stays the same).

**Product**
- [ ] Which states (QLD / NSW) we're targeting. Regulatory requirements differ.
- [x] Last-resort alarms in the PLC: **decided 2026-12-03, built (§19.2).**
- [ ] **Last-resort classes and levels** (for the ex-Simtars people and each mine's TARP): which point classes, which limits each class gets (CO / CH4 high-high, O2 low-low), and at what levels. Example configs and TBS-STD rev 2 carry placeholders: working CO 200 ppm, CH4 3 %, O2 17 %; return CO 200, CH4 3; seal_goaf CO 500. Hysteresis 20 ppm / 0.2 % / 0.5 %, minimum on-time 300 s. Write guards CO 1–10000 ppm, CH4 0.1–100 %, O2 1–20.9 %.
- [ ] Last-resort interpretations (§19.2, review): highest CO/CH4 and lowest O2 of the bank's in-service analysers; judged only when every in-service analyser was healthy for the read window; minimum on-time means a latch stays at least that long; the HMI clear needs a Technician, their PIN and a reason, and clears at once (a limit still exceeded trips again at the next reading); a PLC running on safe defaults has no last-resort limits; latches survive a PLC power cycle (retained tags); the beacon follows any latch, with no lamp test from the HMI.
- [ ] Mine interface priorities changed with last-resort alarms: 1 critical (last resort), 2 alarm, 3 warning (was 1 alarm, 2 warning). Confirm with the site PLC mapping.
- [ ] Should `ServerAlarmingLost` also set when the server is up but its alarm engine or historian is failing (a server-side "alarming healthy" bit in the heartbeat)? As built it follows the app heartbeat only.
- [ ] Notifications (M5.6, review §19.1): retry policy (3 tries), escalation semantics (tiers by minutes since raise; escalation and re-raise notify again), respond links (24 h, single use, acknowledge only), SMS gateway and SMTP relay choices for sites, and whether notification failures should escalate to a second roster.
- [x] Production controller family: **Allen-Bradley Logix** (decided 2026-12-02, §4.1).
- [ ] Target controller model (CompactLogix 5380?) and whether its firmware has an OPC UA server.
- [ ] ODVA question re a Logix tag-access client.
- [ ] Mine interface data set v1 contents.
- [ ] Pain-point list from ex-Simtars staff and field techs (what annoys them, what they work around, what they never use).

---

## 13. Milestones

| # | Milestone | Done when |
|---|---|---|
| M0 | Repo, config schema, tag contract v0 | Config loads and validates; tag contract compiles as Go types; this plan reviewed by the domain team |
| M1 | Sim PLC + process sim | Two-bank config sequences points; scenarios 1, 4 and 6 run; CLI/log view shows states |
| M2 | tbs-server core | `plcclient.Sim` connects; readings in TimescaleDB; WebSocket live feed; config push + version check |
| M3 | Operator HMI v1 | Overview, point list and drawers, map (SVG), Coward triangle with trails, reading/gas age |
| M4 | Alarms + state handling | Alarm engine; room trip, pump inhibit, UPS and comms-lost states with suppression; scenarios 7–11 |
| M5 | Maintenance HMI | System Maintenance mimic (layout-as-data, flow-path highlighting, stale/pending/inhibited states); maintenance mode with pending→confirmed device control, bag in/out and manual cal workflows; users and roles (view/operate/configure); audit log; sim plant and contract additions |
| M5.5 | Standard program + Engineering Tool demo | Contract generated from its definition file, with `ProgramVersion`, topology parameters and fixed numbering (§6.5–6.6); the sim PLC takes topology from parameters; P&ID generated from config (§17); signed config packages with import, verify, validate, diff, approve, activate, verify and rollback (§15); `tbs-eng` specs a system and exports a package (§16). Demo: spec 2×20, run a heating scenario, re-spec as 4×10, install it on the server, and the sim and HMI follow with no code changes. Example configs `1x10` (single analyser), `1x40`, `2x20` and `4x10` all load, validate, render and run |
| M5.6 ✅ | Site access + operational settings + alerting | Roles Viewer/Operator/Technician/Site Admin/Engineer with username + PIN and an inactivity timeout to view-only (§18); station permissions; operational settings layer with audit and two-person approval (§15); audible HMI alarms and notifications with rosters (§19) |
| M6 ✅ | Bag sampling + lab results | Bag workflow with QR label, result import, Ellicott with H2, analyser cross-check; direct GC samples from the bench GC (§9 "as built") |
| LR ✅ | PLC last-resort limits | Contract v3; per-point limits by class, latched in the PLC; `ServerAlarmingLost` and `TBS_SiteIF` for the site PLC; optional beacon; critical alarm class with back-fill of unseen trips; scenario `server-lost` (§19.2) |
| M7 | Real devices | S715 over Modbus and Balluff over REST bound to tags on the bench |
| M8 | Feedback round | Put it in front of ex-Simtars staff and techs; build the QoL backlog |

Order: M5.5 and M5.6 come before M6. Within M5.5 the steps are in §16.4.

---

## 14. Suggested repo layout

```
tbs/
  PLAN.md
  CLAUDE.md
  go.mod
  cmd/
    tbs-sim/            # sim PLC + process sim + device bindings
    tbs-server/         # supervisory app backend
    tbs-eng/            # Norditech Engineering Tool (internal; never shipped)
  internal/
    contract/           # tag contract: contract.yaml → generated types, command codes, states
    config/             # site config schema, validation, versioning
    design/             # standard design revisions (embedded, versioned)
    eng/                # Engineering Tool: spec → config, IO list, checklist
    pid/                # P&ID layout functions per module type, overrides, binding checks
    cfgpkg/             # config package format, Ed25519 signing and verification
    sim/
      plc/              # sequencer, modes, faults, restart, handshake
      process/          # plant model, scenarios
      io/               # IO image + per-tag bindings
      tagserver/        # JSON/WebSocket tag protocol
    drivers/
      s715/             # Modbus RTU/TCP
      balluff/          # REST
    plcclient/          # interface + sim impl (later: opcua, logix)
    calc/               # range selection, explosibility, ratios, gas age, trajectory
    alarms/
    bagsample/
    historian/
    api/
  scenarios/            # YAML scenario files
  configs/              # example site configs (1x10, 1x40, 2x20, 4x10)
  specs/                # example Engineering Tool specs
  keys/                 # trusted public keys (dev key for the PoC); private keys never in git
  web/                  # React + Vite: site HMI (src/), Engineering Tool (eng/), shared P&ID renderer (src/pid/)
```

---

## 15. Engineering config, operational settings and config packages (decided 2026-12-02)

### 15.1 Two kinds of settings
- **Engineering config:**
  - Covers topology, device/IO mapping, tube lengths and bores, map geometry, analyser ranges, alarm philosophy and limits, and interface mappings.
  - Comes **only from a signed config package** (§15.3), installed with Engineer rights (§18).
  - **Device mapping can never be changed by operators**, nor through any HMI screen.
- **Operational settings:**
  - Cover point enable/disable, priority points, alarm levels *within the engineered limits*, shelving, and notification lists.
  - Changed in the site HMI by role (§18), each with a full audit: who, when, old value, new value, reason.
  - **Two-person approval** for safety-gas alarm level changes and for disabling a point. One user requests; a Site Admin or Engineer approves.
  - The package supplies their defaults and limits. Activating a new package keeps the operational settings that still fit within the new limits, and lists the ones it resets.

### 15.2 Site server config lifecycle
1. **Import** a package (Engineer).
2. **Verify** its signature against the site's trusted keys. An unsigned or tampered package is refused and audited.
3. **Validate** it: the config schema and rules, the P&ID binding check (§17), the parameter block against `contract.Params.Validate`, and the design revision and program version it expects.
4. **Diff** it against the running version: topology, points, analysers, alarm limits and P&ID, in words a reviewer can check.
5. **Approve** (Engineer).
6. **Activate at a safe point**, between point changes. A topology change follows the PLC rule in §12 (open question).
7. **Push** the parameters to the PLC through the one command path (`TBS_ParamStage` + `WriteParams`).
8. **Verify** that the PLC reports the expected program version, config version and checksum. Only then does the package become the active version, and the HMI re-renders from it.

- **History:** every imported package is kept with its state (imported, rejected, approved, active, superseded) and who moved it there, and when.
- **Rollback** is re-activating a previous version, through the same approve, activate and verify steps. There is no other path.
- A failed push or verify leaves the previous version active and raises an alarm.
- Every step is audited (§18).

### 15.3 Package format (PoC)
- A `.tbspkg` file is a zip holding:
  - `manifest.json`: format version, site ID and name, config version, design revision, expected program version, tool version, created by and when, and the SHA-256 of every other file;
  - `config.yaml`: the engineering config;
  - `pid.json`: the generated P&ID layout with the engineer's overrides applied (§17);
  - `spec.yaml`: the Engineering Tool spec it came from;
  - `params.json` (PLC parameter defaults), `io-list.csv` and `commissioning.md`, for people;
  - `manifest.sig`: an Ed25519 signature over the exact `manifest.json` bytes, with the key ID.
- The server recomputes the parameter block from `config.yaml`. It must match `params.json`, checksum included, or the package is refused.
- **Keys:** the PoC uses a dev signing key. The private key lives outside the repo; the public key is in `keys/`. Tests generate throwaway keys. Production key custody is an open question (§12).

### 15.4 Operational settings as built (M5.6 step 2)

- **What:** point enabled and priority (Technician), and alarm warning/alarm levels (Site Admin). Each is an **override** stored by key (`point/P05/enabled`, `alarm/default/co_ppm/warning`) on top of the active package's config. The app runs the **effective config** (package + overrides): the alarm engine and HMI use it, and its parameter block is what the PLC is pushed and checked against. The package's own config is kept as the base, for diffs and rollbacks.
- **Engineered limits:** an alarm level is adjustable only if its metric has an `adjust: [min, max]` range in the config package, and only within it. Levels still have to validate (warning no more severe than alarm). Point priorities stay within the PLC write guard. Nothing else (device mapping, topology, tubes, profiles) is an operational setting.
- **Two-person rule:** disabling a point, and any level on a safety gas (CO, CO2, CH4, O2), create a pending request. A different Site Admin (or Engineer) approves it with their PIN; the requester can't, but may withdraw it. Requests expire after 24 h. Enabling a point, priorities, and ratio levels (Graham's etc.) apply at once. The live state carries the pending count, shown as a badge on the Settings tab.
- **Applying:** the effective config is rebuilt. If the parameter block changed, it is pushed through the one command path (it takes effect at each bank's next point change). A change made during a push queues another push. Setting a value back to the package's removes the override.
- **Audit:** request, approve, reject, withdraw, apply and reset entries, each with old → new and the reason; events in the log too.
- **Activation:** a new package's effective config (its own plus the overrides that still fit) is what activation pushes and verifies. Overrides that no longer fit (point gone, profile gone, outside the new range) are removed and audited as `setting-reset`. Activation now waits up to 10 s for a push already in flight.
- **HMI:** a **Settings** tab, viewable by anyone, with Points (enable, priority), Alarm levels (value, package value, allowed range, 2-person marks) and Approvals (approve with PIN, reject, withdraw).
- **Placeholders:** the example configs' `adjust` ranges are VERIFY placeholders.

## 16. Norditech Engineering Tool (decided 2026-12-02)

A separate internal app, `tbs-eng`. It is never shipped to sites.

### 16.1 What it does
- **Configurator:**
  - Choose a versioned **standard design revision** (`internal/design`), then the options and counts: number of banks, points per bank, analysers per bank (1–2), bag port, GC tap, cal gases.
  - Specified items are drawn and bound. Unspecified items are left out, and their line is drawn straight through ("bypassed").
- **Site details:** point names, tube lengths and bores, map positions, analyser ranges, alarm levels and limits.
- **Generated from the one spec:**
  - the engineering config;
  - the P&ID layout (§17);
  - the IO list, following the IO layout rule (§4.2);
  - the PLC parameter defaults;
  - the commissioning checklist;
  - the as-built P&ID export (SVG, and PDF by printing it);
  - the BOM (later, not in the PoC).
- **Validation:** at most 40 points, consecutive numbering per bank, required fields, and every value within the design revision's envelope.
- **Sim test:** run the candidate config against `tbs-sim` scenarios, flat out, before export. It reports bank states, events and alarms, and fails on unexpected faults.
- **Export** a signed package (§15.3). Every package records its design revision.

### 16.2 Where it lives
- **Backend:** `cmd/tbs-eng` (port :8092), using `internal/design`, `internal/eng`, `internal/pid`, `internal/cfgpkg`, `internal/config`, `internal/contract` and the sim runner for sim tests.
- **Frontend:** a second Vite entry inside `web/` (`web/eng/`, built to `web/dist-eng/`). It shares `web/src/pid/` (the P&ID symbols and renderer) and the UI basics with the site HMI. A single npm package keeps one React and one test setup, and the site build never includes Engineering Tool code.
- **Shared with the site server:** the contract, the config schema and validation, the P&ID layout functions and binding check, and package verification. Both sides run the same code, so what the engineer previewed is what the site shows.

### 16.3 Demo story (M5.5)
1. Spec a 2×20 system in `tbs-eng`.
2. Run a heating scenario (§8 scenario 2, new in M5.5) in `tbs-sim`.
3. Change the spec to 4×10 and export a signed package.
4. Import it on `tbs-server`, review the diff, approve, activate.
5. The sim PLC takes the new parameters, and the HMI re-renders: P&ID, map, point list. No code changes.

The bench sim plant is built with the full standard hardware (4 bank slots, 2 analysers each, every option), so that only the parameters decide what is in use. The sim plant's tube-to-manifold plumbing follows the PLC's active topology, standing in for a technician re-plumbing the bench. That is a sim-only shortcut, recorded here so nobody mistakes it for PLC behaviour.

### 16.4 Order of work (approved 2026-12-02)
1. ✅ Contract definition file and generator; `ProgramVersion`; topology parameters; fixed numbering (§6.5–6.6). Config numbering, sim PLC, plant and app follow. Add `configs/1x10.yaml` (single analyser). *Done: see §16.5.*
2. ✅ Sim PLC takes topology from parameters, with the topology-change rule once agreed (§12). Full standard bench plant. *Done: the PLC part landed in step 1; the plant in §16.6.*
3. ✅ P&ID layout functions in `internal/pid`, replacing `layouts/standard.yaml`, with the binding check and overrides. The site HMI renders them through `web/src/pid/`. *Done: §16.7.*
4. ✅ `internal/cfgpkg`: package build, sign, verify; dev key tooling. *Done: §16.8.*
5. ✅ Server lifecycle: package store in the historian, API, diff, approve, activate, verify, rollback; app hot-swaps the active config; HMI package pages. *Done: §16.9.*
6. ✅ `internal/design` and `internal/eng`: design revision 1, spec format, generators (config, IO list, parameters, checklist), validation, sim test. *Done: §16.10.*
7. ✅ `tbs-eng` backend and UI: configurator, site details, preview with overrides, outputs, sim test, export. *Done: §16.11.*
8. ✅ Heating scenario and the end-to-end demo test (spec → package → server → sim → HMI), plus README. *Done: §16.12.*

### 16.5 Step 1 as built

- **Contract:** `internal/contract/contract.yaml` → `zz_generated.go` via `internal/contract/def` (`go generate ./internal/contract`). A test regenerates in memory and fails if the file is stale. `ProgramVersion` = 2; `System` gains `ProgramVersion` and `Unconfigured`; `ReasonTopologyBusy` = 12; `BankOption` bits.
- **Config:** a bank's `options: {bag_port, cal: [...]}` (default: everything) gives its option bits. The GC tap still comes from `gc_pod` and the crossover from `plant.crossover`. A `cal_gases` cylinder for an inlet the bank doesn't have is an error. `Params()` fills the topology members.
- **Sim PLC:** `plc.New(retained, warm)` has no hardware argument; `HardwareFromParams` derives everything from the active block. Retained block valid → runs it; topology good but values bad → safe default timings (`RunningDefaults`); no usable topology → `Unconfigured` (§12). The PLC no longer imports `internal/config`.
- **Sim:** `-defaults` keeps the topology and loses the values; the new `-blank` starts with no retained block (a swapped PLC).
- **App:** config sync shows `Unconfigured` and the program version. It never pushes, automatically or on request, to a PLC running a different program version (`ErrProgramVersion`, HTTP 409, audited). The HMI banner shows both as bad states. The watcher logs one event when the PLC's topology changes.
- **Interim:** the bench plant is still built from the site config, and the mimic still uses `layouts/standard.yaml`, now with the cal, air and bag inlets optional. Both are replaced in steps 2 and 3.
- **Housekeeping:** the five duplicate scenario files at the repo root are gone.

### 16.6 Step 2 as built

- **Bench plant = full standard hardware.** `process.New` fits every device slot (40 point valves plus the four bank blocks with every option) and all eight analyser slots. The bench's site config still describes the physical parts: tube lengths and bores, analyser ranges, cal cylinders. An analyser slot it doesn't describe gets a full-scale bench unit, so a slot only a new topology uses never clamps oddly. Cal cylinders for undescribed slots use the defaults.
- **Plumbing follows the PLC (sim only).** `Plant.Replumb` connects each tube to its bank's manifold and purge pump, and each crossover, from a parameter block's topology. The runner calls it whenever the PLC's active topology differs from the bench's, and logs one "bench re-plumbed" sim event. A tube on an unfitted point is left disconnected.
- **Unused hardware is idle, never faulted:** the PLC drives only what its block fits, so the rest of the full bench never appears in its tags.
- **Watcher fix:** a reading from a bank slot the watcher's config doesn't describe no longer crashes it (analysers are now named by fixed number). This also matters in the app between a PLC topology change and the matching config becoming active.
- **Test:** `TestTopologyChangeOnBench` starts a 2×20 bench, pushes the 4×10 block through `WriteParams`, and checks that all four banks sample their own tubes after the restart purge, with no faults and no crossed plumbing (P35's methane shows only on P35).

### 16.7 Step 3 as built

- **`internal/pid`** replaces `internal/layout` and `layouts/standard.yaml`:
  - `BankSheet` is the bank module's layout function. It keeps the old drawing's geometry, but the sample line is a chain of inline elements, so equipment a bank doesn't have is simply not in the chain and the pipe runs straight through.
  - `OverviewSheet` composes the site: status tiles for PLC comms, the room safety system, power/UPS and tube purge, then one block per bank fed by its tube bundle. Clicking a block opens that bank's sheet.
  - Node and pipe IDs are stable (`v-bagin`, `mf-pv-P05`, `pump.out-v-inlet.a`), so overrides and tests survive regeneration.
- **Overrides** (`site.pid` in the config: `nudge`, `annotations`, `point_order`) are applied on top, keyed by sheet and node. One whose node no longer exists is dropped and reported as a *warning*, never an error. Bindings can't be overridden.
- **Binding check** (`pid.Check`): every device and instrument is drawn or listed in its sheet's ancillary panel; every bind resolves to a config ID of the right bank and kind; every symbol that needs a bind has one; every pipe starts and ends on its ports and runs only horizontally and vertically. All four example configs pass. `tbs-server` refuses to start on a config whose P&IDs can't be generated and logs any check problems; package validation (step 5) will refuse them.
- **API:** `GET /api/pid` (sheets plus check result) and `GET /api/pid/{sheet}` replace `/api/layouts/{bank}`; the `-layouts` flag is gone, and so is the bank `layout` config field.
- **HMI:** `web/src/pid/` holds the shared renderer (`PidSvg`, the symbols, the flow trace). The Maintenance tab opens on the overview, with a tab per bank. Sheets are fetched again when the active config changes, so a new package re-renders them. A sheet's ancillary devices appear in a side panel.
- **Interim note:** every bank sheet still repeats the two room temperatures (as the old layout did). They are site-wide, so later they may belong on the overview only.

### 16.8 Step 4 as built

- **`internal/cfgpkg`** is the format in §15.3.
  - `Build` hashes every file into the manifest, signs the exact manifest bytes with Ed25519, and writes a zip.
  - `Read` accepts only flat, unique, bounded file names (20 MB limit), with a manifest (unknown fields rejected) and a signature.
  - `Verify` checks the key is trusted, the signature is valid, every file matches its hash, and no file is missing or extra.
  - `Validate` (only after `Verify`) checks what the package means: the config loads; `params.json` equals the block the config builds, and the manifest's checksum matches it; `pid.json` equals the P&ID this server generates, so a sheet nobody reviewed can't arrive; the P&ID check passes (stale overrides are warnings); the manifest's site and version match the config; and the package needs this server's PLC program version.
- **Keys:** PEM Ed25519 (PKCS#8 private, PKIX public). The key ID is the first 16 hex digits of the public key's SHA-256. A trust directory holds `*.pub` files. `make dev-key` creates `~/.config/tbs-eng/dev-signing.key` (mode 0600, never overwritten) and puts the public key in `keys/`, whose `.gitignore` blocks `*.key`.
- **Site ID:** configs gain `site.id` (default: the name as a slug). The example configs are all `bench-mine`, so 2×20 → 4×10 counts as the same site.
- **CLI:** `tbs-eng keygen | pack | verify`; `make pack CONFIG=…` signs a package with the dev key. A package straight from a config records its design as "none (hand-written config)"; the Engineering Tool fills that in from step 6.

### 16.9 Step 5 as built

- **Store:** `config_packages` (migration 0005) holds every imported package: its bytes, manifest, state (imported → approved → active → superseded) and who moved it there, and when. A unique index allows only one active package. Importing the same bytes twice is refused.
- **Start-up:** `tbs-server` no longer takes `-config`. It loads the active package and re-verifies and re-validates it at every start; one that no longer passes (key removed from the trust list, program version changed) stops the server. With no active package, `-bootstrap PACKAGE` installs one, recorded as imported, approved and activated by "bootstrap". `make server` packs `CONFIG` with the dev key for this.
- **Import:** read, verify, validate (§16.8), and the site ID must match the running site. Refusals are audited and logged as events.
- **Review:** `config.Diff` lists changes in words by section (Site, Topology, Points, Analysers, Timing and faults, Alarms, Map, P&ID), headed by the arrangement ("2×20 → 4×10"). The P&ID part compares sheets and symbol counts.
- **Approve:** imported or superseded packages only; re-verified first. A superseded package must be approved again before a rollback.
- **Activate:** approved only, re-verified, and the user's password is asked again (a PIN from M5.6). Then:
  1. **Safe point:** PLC comms up and the right program. If the topology changes, every bank must be in Auto with no route; otherwise it is refused with the reason (e.g. "bank A is in Maintenance").
  2. **Push:** `TBS_ParamStage` plus `WriteParams` through the commander, the one command path.
  3. **Verify:** wait up to 20 s for the PLC to report exactly the new version and checksum.
  4. **Swap:** only then does the store record it active (the previous one superseded) and the app swap its active config and parameters (atomic pointers) and rebuild everything derived from them: watcher, revisit estimates, range hysteresis, per-point state for points that are gone, bank sampling clocks.
  - While activating, config sync doesn't flag the PLC's change as a mismatch and never pushes the old config back.
  - **On failure** the previous config stays active, an alarm `sys:activation` is raised and stays until the PLC is back in sync, and auto-push restores the PLC to the active config.
  - Every step is audited.
- **Roles:** new `engineer` role (admin has every role, for the bench). All `/api/packages` routes need it.
- **HMI:** a **Configuration** tab for engineers shows the active package, the package list, and a drawer per package: manifest, warnings, changes by section, approve, and activate with the password. The live state carries the active package and any activation in progress. The HMI fetches the site config again whenever the active config changes, so the points list, map, P&ID and drawers follow without a reload.
- **Tests:** `TestPackageLifecycle` runs sim → tag server → client → app: refusals at import, diff, approval gate, safe-point refusal, 2×20 → 4×10 activation, re-install, then rollback. `TestLoadActive` covers bootstrap, restart and trust removal. `TestPackageAPI` covers roles and password re-entry.
- **Live check:** real binaries on scratch ports. A 2×20 bench took a signed 4×10 package over HTTP; the sim re-plumbed, all four banks restarted, the HMI showed four bank modules with "Config v2".
- **Bench note:** `make db-reset` now also clears installed packages, so the next `make server` installs `CONFIG` again.

### 16.10 Step 6 as built

- **Design revisions** (`internal/design`, embedded `designs/tbs-std-r1.yaml`): TBS-STD rev 1 fixes the limits (4 banks, 40 points), the IO module size (8 points), the default purge grouping (10 points per pump), the analyser model and standard ranges (low, high, single), the default range switching, timings and fault bands, and the **design envelope** (tube length 10–8000 m, bore 3–12 mm, purge flow 0.5–10 L/min, flush, stabilise, read window). **Every value is a VERIFY placeholder** copied from the bench configs (§12). A revision records the PLC program version it is built for. *Rev 2 (2026-12-03) is for program v3 and adds the last-resort classes (§19.2); rev 1 is kept as published.*
- **Spec** (`internal/eng`): the design revision, the config version to generate, the site, and the banks as **counts and options** (points, analysers 1–2, bag port, GC tap, crossover, cal inlets, purge pumps, sampling order, plus optional overrides of the design's ranges, switching, timing and faults). Site details are keyed by **point number**, so re-speccing 2×20 → 4×10 keeps every point's name, tube and map position; only the bank assignment moves.
- **Validation:** banks within the design; analysers 1 or 2; at most 40 points; every point number 1..N described once, with a name; unique IDs; tube and timing values inside the envelope. The generated config then passes the config's own validation and the P&ID check.
- **Generators:** `Generate` (spec → engineering config YAML, with a "don't edit" header; analysers named `A-LO`/`A-HI` or `C-1`); `IOList` (rows per channel by the IO layout rule: point modules PT-M1… by point number, bank modules B1-DO/DI/AI/COM by slot, spare channels marked, unused modules listed as not fitted, i.e. inhibited) and CSV; `Checklist` (Markdown, per point, bank, analyser, cal inlet and option); parameters come from the config (`params.json`).
- **`Build`/`Export`:** all outputs plus a manifest that records the design revision, signed as a package with `spec.yaml`, `io-list.csv` and `commissioning.md` alongside the config, P&ID and parameters.
- **Sim test:** runs the candidate config in-process on the bench sim, flat out. Without a scenario it starts cold, so the restart purge counts, and runs long enough for two full cycles after it. It passes when every bank sampled every enabled point with no fault; faults during a scenario's scripted events are listed for review.
- **`SpecFromConfig`** describes an existing config as a spec, keeping only what differs from the design defaults. All four example configs round-trip exactly (spec → config gives no `config.Diff`). `specs/bench-mine.yaml` is the 2×20 bench as a spec.
- **CLI:** `tbs-eng export | simtest | spec-from-config` join `keygen | pack | verify`.

### 16.11 Step 7 as built

- **`tbs-eng serve`** (`make eng`, http://127.0.0.1:8092) serves the tool's UI and a small API over `internal/eng`: designs, specs (list, load, save to `specs/`), **preview** (everything regenerated from the spec being edited, with problems as data), scenarios, **sim test**, and **export** (signed with the dev key, downloaded as `<site>-v<version>.tbspkg`). It's an internal tool with no login, so it binds to localhost by default.
- **UI** (`web/eng/`, a second Vite entry built to `web/dist-eng/` by `make eng-build`; `make eng-web` for the dev server on :5174). It shares `web/src/pid` (renderer) and the stylesheet with the site HMI; the HMI's own build never includes it. Tabs:
  - **Configurator:** site ID and name, config version, design revision; the banks table (points, numbering, cabinet, 1 or 2 analysers, bag port, GC tap, crossover, cal inlets, purge pumps) with presets 1×10, 1×40, 2×20, 4×10. Changing the arrangement keeps every point's details by number. Details beyond the new total are kept aside, and come back if it grows. Sampling orders reset, because the points they named moved.
  - **Site details:** a row per point number with its derived bank; missing details highlighted, and one click fills them with defaults.
  - **P&ID:** the generated sheets in the shared renderer. Click a symbol to nudge it, add notes; overrides that no longer apply are listed. **Export SVG** is the as-built P&ID (PDF by printing it).
  - **Outputs:** IO list (filter to in-use), commissioning checklist, PLC parameters, engineering config.
  - **Sim test:** fresh air (cold start) or any scenario, with a pass/fail verdict per bank, faults, scenario events and peak CO.
  - Problems from the spec, design envelope, config validation and P&ID check show live; export is disabled until there are none.

### 16.12 Step 8 as built: the demo

- **Scenario 2, `goaf-heating`** (12 h): a slow heating behind 102 Goaf Seal (P09: CO 8 → ~160 ppm over 8 h, CO2 up, O2 down, Graham's ratio climbing), then a faster one at the longwall TG corner from 3 h (P31). P31 is in bank B on 2×20 and bank D (one analyser) on 4×10, which makes the re-spec visible in the data. Since M6, H2 climbs at P09 with the heating and ethylene appears from 4 h, on the bag/GC path only.
- **`TestDemoStory`** (`internal/app/demo_test.go`) runs the whole story through the real components in about 10 s:
  1. the `bench-mine` spec is exported as a signed package and bootstrapped;
  2. the bench runs the heating;
  3. the spec is changed to 4×10 and exported;
  4. it is imported (the diff headlines "2×20 → 4×10" and P31's move), approved and activated;
  5. the PLC reports four banks and D-1 fitted, the app shows four banks and five P&ID sheets, and P31's next reading comes from analyser D-1.
- **README** "Demo" walks through the same story by hand: bench, server, Engineering Tool, Configuration tab.
- **M5.5 is complete.** All four example configs load, validate, render (P&ID check), round-trip through a spec, and run in the sim.

## 17. P&ID screens are generated from config (decided 2026-12-02)

- **Never hand-drawn.** A bank is a module: a manifold with N point valves, the sample pump with flow and vacuum, 1–2 analysers, cal gas solenoids, the bag port and the GC tap. A site overview composes the banks plus purge, power and room status, UPS and comms.
- **Layout:** a hand-written layout function per module type (`internal/pid`), not a general auto-layout engine. It produces nodes and pipes for the existing symbol catalogue. The flow trace (`web/src/lib/flow.ts`) is unchanged.
- **Rendering:** React SVG symbol components (`web/src/pid/`). The same renderer serves the Engineering Tool preview and the site HMI.
- **Bound by construction:** each symbol is created from a device in the config, so it can't be unbound. A validation check proves that every device is on screen and every symbol is bound.
- **Bypassed options:** equipment the spec leaves out is not drawn; its line runs straight through.
- **Overrides:** engineers can nudge symbols, add annotations and reorder points. Overrides are stored on top of the generated layout, keyed by stable node IDs. Bindings stay locked to the config. Overrides survive regeneration where their node still exists; the rest are reported and dropped.
- **Ancillary devices:** odd or site-specific devices go in a generic "ancillary devices" panel rather than on the drawing.

## 18. User access (decided 2026-12-02; M5.6)

- **Named accounts only.** No shared logins.
- **Roles:**
  - **Viewer:** no login. Read-only, always visible.
  - **Operator:** acknowledge and shelve alarms, sample a point now, bag samples, notes.
  - **Technician:** manual mode, devices, calibration, tube fault reset, operational settings within limits.
  - **Site Admin:** site user management, second approval, alarm levels within limits.
  - **Engineer:** config package install and activation. Norditech staff only; a unique account per site.
- **Viewing never requires a login.** Logging out or timing out returns to view-only, never to a login screen.
- **Sign-on:** username and PIN. Privileged actions ask for the PIN again. Inactivity returns the station to Viewer.
- **Station permissions:** control actions only from approved stations. Remote access is view-only by default.
- **Passwords and PINs:**
  - Users change their own. A Site Admin resets site users. Norditech manages Engineer accounts.
  - Recovery is a Norditech one-time reset procedure. There is no universal backdoor.
- Optional AD/Entra sign-on later, always with a local-account fallback. Not in the PoC.
- **Audit:** sign-ons, failures, role changes, resets, config activations, and every control action.

### 18.1 As built (M5.6 step 1)

These are interpretations made in M5.6; the ones needing review are in §12.

- **Roles** are a hierarchy: Operator ⊂ Technician ⊂ Site Admin ⊂ Engineer. A user holds a role or any role above it. Viewing needs no role at all. Migration 0006 maps the M5 roles: `operate` → technician, `configure` → site_admin, `admin` → engineer, `view` → none.
- **What each role does** (server-enforced):
  - **Operator:** alarm actions; the commands SampleNow, bag out/in and EndRoute.
  - **Technician:** every other command, and calibration records.
  - **Site Admin:** users, stations and config push.
  - **Engineer:** config packages.
  - A Site Admin manages only users below their own level, and grants no role above it; Engineer accounts are out of a Site Admin's reach. No one changes their own account from the Users page.
- **Sign-on** is username + PIN. A PIN is 6–12 digits, not repeated digits and not a straight run. Five failures in 15 minutes lock the username for 15 minutes; the lockout is held in memory and audited.
- **Sessions:** HttpOnly cookie, **sliding inactivity timeout** (15 min, `-idle-timeout`). Every request extends it except the HMI's background check, and the HMI sends a non-background check only if someone used it locally. An idle station lapses to view-only; a busy one stays signed on. There is no absolute session cap yet.
- **Stations:** control actions need an approved station: a browser holding a station token (HttpOnly cookie, about 10 years, hash stored), which a Site Admin creates *at that station*. With `-local-station` (default on), loopback requests count as approved, for the bench. Turn it off behind a reverse proxy. Remote browsers are view only until approved, and a station can be revoked.
- **PIN re-entry** for privileged actions: maintenance/manual takeover, package activation, and user and station changes. Failures are audited as `pin-check`.
- **Resets:** a Site Admin reset, a new account, and the server-console procedure (`tbs-server pin`, Norditech's) all issue a **one-time PIN** with must-change set. Until the user picks their own PIN, control actions are refused, and the HMI forces the change dialog. Any PIN change ends the user's other sessions. There's no universal backdoor: `tbs-server pin` needs a shell on the server and is audited.
- **Bootstrap:** first start creates `admin` (Engineer) from `TBS_ADMIN_PIN`, or a printed one-time PIN. It is the way in, to create named accounts and then be disabled.
- **Audit:** sign-on accepted/refused/locked; PIN checks, changes and resets; user create/update (with old → new roles and names); station approve/revoke; plus config activations and every control action, as before.
- **HMI:** a sign-on dialog (username, PIN), the station pill (Control / View only), change PIN, sign off, and the forced PIN change. Control buttons say why they're unavailable (role, station or PIN). A PIN prompt guards takeovers and admin actions. The Users tab handles users and stations.

## 19. Alerting layers (decided 2026-12-02)

1. **PLC last-resort limits:** a local beacon/siren and a site PLC flag. They work without the server.
2. **Server alarm engine:**
   - The alarm model built in M4: states, priorities, shelving, flood suppression.
   - Audible alarms at HMI stations (M5.6). Browsers block autoplay after a reboot, so a station shows a clear "click to enable sound" state until it is armed, and that state is itself visible.
   - Notifications by SMS, email and webhook, with rosters and escalation (M5.6). A failed notification is itself an alarm.
   - A remote "acknowledged, responding" reply is fine. Clearing and shelving happen only at the HMI.
3. **Mine control room** via the site PLC interface: publish alarm states and priorities (§9 mine interface).
4. **Off-site "system silent" watchdog:** a production concern; document only.

### 19.1 As built (M5.6 step 3)

- **Layer 1, PLC last-resort limits:** built after M6, see §19.2.
- **Layer 2, audible alarms:** each HMI station sounds while an unacknowledged, unsuppressed, unshelved alarm is loud: two tones every 1.5 s for alarms, one every 5 s for warnings (WebAudio, no sound files).
  - When the browser blocks sound until someone interacts (after a reboot), the top bar shows a blinking **"Click to enable alarm sound"**, so a silent station is never mistaken for a quiet site.
  - **Silence** is local to the station and lasts until a new alarm or an escalation; acknowledging is what ends it.
  - Sound can be turned off per station (remembered in the browser).
- **Layer 2, notifications** (`internal/notify`):
  - **Rosters** are an operational setting (Site Admin, audited, stored as `notify/rosters`). Each has a minimum severity and **tiers**: tier 1 at once, later tiers when the alarm is still unacknowledged after their delay. An escalation to alarm counts as new, and so does a fresh raise. Contacts use SMS, email or webhook, with addresses validated.
  - **Senders:** webhooks are posted as JSON. Email goes through `-smtp` and SMS through an HTTP `-sms-gateway`; **without one, they land in the bench outbox (nothing leaves the server)**, shown on the Notifications tab.
  - **Delivery:** 3 tries with backoff. A contact whose last delivery failed raises an alarm (`sys:notify:…`) that clears when a later delivery succeeds. Every send and failure is an event.
  - **Remote "acknowledged, responding":** each message carries `<-public-url>/respond/<token>`. The token is random, single-use, lasts 24 h (wall time) and can do nothing but acknowledge that one alarm. The page acknowledges it as "remote: <contact>" with the note "responding (via sms)", and it is audited. Clearing and shelving remain HMI-only.
  - Tokens live in server memory: a restart voids outstanding links.
- **Layer 3, mine control room:** `GET /api/interface` publishes the data set: system health and every alarm with its priority (1 alarm, 2 warning) and state (active unacknowledged/acknowledged, cleared unacknowledged, shelved, suppressed), plus the highest active priority and the unacknowledged count. Mapping it to the site PLC comes later. *Since §19.2: priority 1 critical (last resort), 2 alarm, 3 warning; and a `last_resort` summary.*
- **Layer 4, off-site watchdog:** still documentation only.
- **HMI:** the sound control in the top bar; **Settings → Notifications** (Site Admin) for the roster editor, test send and bench outbox.


### 19.2 PLC last-resort limits (decided 2026-12-03; built)

**Decision:** build layer 1, parameter-driven. Every value is a VERIFY placeholder; real classes and levels come from the domain team and each mine's trigger-action response plan (§12).

- **Engineering config** (`site.last_resort`, `internal/config/lastresort.go`):
  - point **classes** (e.g. `working`, `return`, `seal_goaf`) with the limits each applies: CO high-high (ppm), CH4 high-high (%), O2 low-low (%);
  - every point names its class; a point may override a value its class applies, or turn its limits off;
  - site hysteresis per gas, minimum on-time, and the optional **beacon/siren** (`beacon: true`, absent by default).
  - Validation (config, so the Engineering Tool and the server both run it): every limit must sit **outside the point's normal alarm levels and their adjust range** (CO/CH4 above the highest level or adjust maximum, O2 below the lowest), so it trips only on genuine extremes. Values within the contract write guards.
  - Pushed as parameters like the rest (contract v3, §6.5). The beacon is topology (a site device), so fitting it restarts the banks like any topology change.
- **PLC** (`internal/sim/plc/lastresort.go`):
  - judged on each **completed valid reading** of the point, only while its bank is Sampling or Holding (never during a room trip, pump inhibit, restart purge or stabilise, a calibration, bag or GC route, or Manual), and only when every in-service analyser of the bank was healthy for the whole read window;
  - the reading judged is the highest CO and CH4 and the lowest O2 of the bank's analysers (an over-range low-range analyser reads low, so this is the conservative choice);
  - a limit **latches**; it clears only on a reading back past the limit by the hysteresis **and** after the minimum on-time, or by `ClearLastResort` from the HMI (through the handshake); limits turned off by parameters drop their latch;
  - each trip records its time, gases, the reading, and a count; `LRAnyActive` follows the latches, and so does the beacon output;
  - **`ServerAlarmingLost`** = the app heartbeat has stopped (the PLC's 15 s watchdog). It is in `TBS_System` and in **`TBS_SiteIF`**, the data set the site PLC reads, with every point's latch: the mine control room learns that full alarm processing is down and only last-resort limits are active.
- **Server** (`internal/app/lastresort.go`):
  - latches are condition alarms of their own class, **critical**: above alarm, never suppressed, **never shelvable**, their own (faster) sound, "LAST RESORT" in lists and a blinking top-bar pill;
  - each trip is an event with the PLC's trip time; **a trip the server didn't see happen** (it was down, or comms were) is recorded on its first look at the PLC: the alarm is raised at the PLC's trip time and the event and alarm log say it was recorded afterwards. One that tripped and cleared unseen is back-filled as cleared-unacknowledged so someone sees it. Only the trip is recorded, never the readings from the gap;
  - which trips are recorded is remembered from the events, so a restart doesn't record one twice;
  - the point drawer shows the point's class and the limits **as the PLC runs them** (its active parameters), read only, with the state and last trip; a Technician can clear a latch (PIN again, reason, audited);
  - the site overview has a last-resort tile and draws the beacon; `/api/interface` gives priority 1 to last-resort alarms;
  - notification rosters may use `min_severity: critical` (last-resort only).
- **Engineering Tool:** TBS-STD **rev 2** (program v3) carries the default classes; rev 1 is untouched and the tool refuses to build a package from a design for another program version. Specs carry each point's class and override and the beacon option; the configurator has a class column and a beacon checkbox. The IO list has the beacon output and `TBS_SiteIF`; the commissioning checklist has trip, beacon and server-lost tests.
- **Scenario `server-lost`:** a heating at P31; the server is lost at 50 min (the link drops, which the PLC can't tell from a killed server); `ServerAlarmingLost` sets; the CO passes the last-resort limit and the PLC latches it; the server returns at 2 h 15 and records the trip. Run it at `SPEED` ≤ 300: the PLC's heartbeat watchdog is 15 s of wall time, so faster runs end the outage before it notices. `TestScenarioServerLost` kills and restarts the app for real.

## 20. Bench page in the HMI (PoC only, decided 2026-12-03)

For demos, the HMI can drive the bench sim: see what it's running, start another scenario, pause, resume, change speed, and clear the recorded history before a run. It **doesn't belong in a site HMI** and exists only for the PoC.

- **tbs-sim** (`internal/sim/bench`): a controller owns the running sim and serves `/bench` beside the tag server (`GET` status and scenarios; `POST run`, `pause`, `resume`, `speed`). A new run builds a fresh plant and PLC at the current time; the PLC **keeps the active parameter block** (what the app pushed, topology included). The tag server and the GC endpoint follow the new sim; clients stay connected. With a tag server, a run pauses at its end instead of exiting. The endpoint has no authentication, like `/tags` (bench network).
- **Server:** `-bench URL`. The API (`internal/api/bench.go`) passes requests through to tbs-sim. **No sign-on is needed** (changed 2026-12-03: it's the bench, and the controls got in the way of demos); runs, pauses, speed changes and clears are still audited, as the signed-on user or "bench page". **This is the one deliberate exception to "nothing above plcclient knows it talks to a sim" (CLAUDE.md rule 6):** it lives only in the API layer as a pass-through; the app core never uses it.
- **Clear history** (`app.ClearHistory`, `historian.ClearHistory`): readings, point values, tube samples, events, alarm log and current alarms, commands, calibrations, samples and lab results, plus the app's in-memory latest values, trends, alarms and last-resort bookkeeping. Kept: users, sessions, stations, config packages, operational settings, the audit log. It goes through the historian write queue, after the sim has switched, so nothing from the old run lands after it. Audited, with an event.
- **HMI:** a **Bench** tab (only when the bench answers) and a striped "BENCH SIMULATION" strip on every page.
- Before anything goes near a site: remove the page, the API, the flag and `ClearHistory`, or build them out.
