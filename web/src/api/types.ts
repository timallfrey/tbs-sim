// Types mirroring the tbs-server JSON (internal/app/state.go, internal/historian).
// Everything is keyed by config IDs; PLC numbers never reach the UI.

export type GasKey = "co_ppm" | "co2_pct" | "ch4_pct" | "o2_pct";

export type CowardZone = "explosive" | "fuel-rich" | "fuel-lean" | "not-explosive" | "unknown";

export interface GasValue {
  value: number;
  analyser: string;
  source: "low" | "high" | "single";
  degraded?: boolean;
  over_range?: boolean; // clamped at range top: true value ≥ value
  cross_check_fail?: boolean;
}

export interface PointValue {
  time: string; // PLC clock, analysis time
  point_id: string;
  bank_id: string;
  valid: boolean;
  gases: Partial<Record<GasKey, GasValue>>;
  coward_zone: CowardZone;
  gas_age_s: number | null;
  result_seq: number;
  indicators?: Partial<Record<IndicatorKey, Indicator>>;
}

export type IndicatorKey = "o2_deficiency" | "graham" | "young" | "co_co2";

export interface Indicator {
  value: number;
  valid: boolean;
  note?: string;
}

export interface Trajectory {
  valid: boolean;
  enters_explosive: boolean;
  eta_ns?: number;
  ch4_per_hour: number;
  o2_per_hour: number;
  from: CowardPt;
  to: CowardPt;
}

/** critical = the PLC's last-resort limits (PLAN.md §19): the highest priority, never shelved. */
export type Severity = "warning" | "alarm" | "critical";

export interface AlarmRecord {
  id: string;
  kind: string;
  severity: Severity;
  point?: string;
  bank?: string;
  metric?: string;
  message: string;
  value?: number;
  limit?: number;
  condition: boolean;
  active: boolean;
  acked: boolean;
  suppressed?: string;
  shelved_until?: string;
  shelved_by?: string;
  shelve_reason?: string;
  raised_at: string;
  cleared_at?: string;
  acked_at?: string;
  acked_by?: string;
}

export interface AlarmLogEntry {
  time: string;
  alarm_id: string;
  transition: string;
  kind: string;
  severity: Severity;
  point_id?: string;
  bank_id?: string;
  message: string;
  user?: string;
  note?: string;
}

export interface PLCState {
  connected: boolean;
  comms_ok: boolean;
  heartbeat: number;
  clock: string;
  app_heartbeat_ok: boolean;
  last_update: string;
  comms_lost_since?: string;
}

/** Notification rosters (PLAN.md §19). */
export interface Contact {
  name: string;
  channel: "sms" | "email" | "webhook";
  address: string;
}
export interface Roster {
  name: string;
  min_severity: "warning" | "alarm" | "critical";
  tiers: { after_min: number; contacts: Contact[] }[];
}
export interface OutboxEntry {
  time: string;
  channel: string;
  to: string;
  text: string;
}

/** Operational settings (PLAN.md §15.1). */
export interface PointSetting {
  id: string;
  name: string;
  bank: string;
  enabled: boolean;
  priority: number;
  base_enabled: boolean;
  base_priority: number;
}

export interface AlarmSetting {
  profile: string;
  metric: string;
  level: "warning" | "alarm";
  direction: "above" | "below";
  value: number;
  base: number;
  adjust?: [number, number];
  safety: boolean;
}

export interface OpRequest {
  id: number;
  key: string;
  old: unknown;
  new: unknown;
  reason: string;
  requested_by: string;
  requested_at: string;
  state: "pending" | "applied" | "rejected" | "cancelled" | "expired";
  decided_by?: string;
  decided_at?: string;
  note?: string;
}

export interface SettingsView {
  points: PointSetting[];
  alarms: AlarmSetting[];
  requests: OpRequest[];
}

export interface PackageInfo {
  id: number;
  version: number;
  design: string;
  key_id: string;
  activated_by: string;
  activated_at?: string;
}

/** A stored config package (PLAN.md §15). */
export interface ConfigPackage {
  id: number;
  hash: string;
  site_id: string;
  config_version: number;
  design: string;
  program_version: number;
  params_checksum: string;
  key_id: string;
  note?: string;
  state: "imported" | "approved" | "active" | "superseded";
  imported_by: string;
  imported_at: string;
  approved_by?: string;
  approved_at?: string;
  activated_by?: string;
  activated_at?: string;
}

export interface PackageManifest {
  site_id: string;
  site_name: string;
  config_version: number;
  design: { name: string; revision: number };
  program_version: number;
  params_checksum: string;
  tool: string;
  created_by: string;
  created_at: string;
  note?: string;
  files: Record<string, string>;
}

export interface ConfigChange {
  section: string;
  item: string;
  from?: string;
  to?: string;
}

export interface PackageDetail {
  package: ConfigPackage;
  manifest: PackageManifest;
  changes: ConfigChange[];
  warnings: string[];
  problem?: string;
  blocked?: string;
}

export interface ConfigState {
  app_version: number;
  app_checksum: string;
  plc_version: number;
  plc_checksum: string;
  running_defaults: boolean;
  unconfigured: boolean;
  program_version: number;
  app_program: number;
  in_sync: boolean;
  package?: PackageInfo; // the active config package
  activating?: string; // a package activation in progress
  pending_settings: number; // operational setting requests awaiting a second person
  mismatch?: string;
  auto_push: boolean;
  last_push?: string;
  last_push_result?: string;
}

export interface RoomState {
  haz_power_ok: boolean;
  haz_voltage_present: boolean;
  sample_pump_permit: boolean;
  fan_ok: boolean;
  alarms: string[];
}

export interface UPSState {
  on_battery: boolean;
  low_battery: boolean;
  bypass: boolean;
  runtime_min: number;
}

export interface BankState {
  id: string;
  name: string;
  state: string;
  mode: string;
  step: string;
  current_point?: string;
  next_points: string[];
  step_timer_ms: number;
  sample_pump_run: boolean;
  sample_pump_fb: boolean;
  sample_flow_lpm: number;
  sample_vacuum_kpa: number;
  reading_valid: boolean;
  faults: string[];
  cycle_count: number;
  manual_remaining_s: number;
  route: { kind: string; point?: string; gas?: string; text: string } | null;
  maint: { user_id: number; user: string; since: string } | null;
}

export interface PointState {
  id: string;
  name: string;
  bank: string;
  enabled: boolean;
  selected: boolean;
  purge_flow_lpm: number;
  purge_vacuum_kpa: number;
  tube_fault: boolean;
  tube_fault_code?: string;
  last_sampled: string | null;
  gas_age_s: number | null;
  revisit_s: number | null;
  latest: PointValue | null;
  alarm?: Severity;
  trajectory?: Trajectory;
  last_resort: PointLRState;
}

/** A point's last-resort limits as the PLC runs them (read only: they change only with a config package). */
export interface PointLRState {
  class?: string;
  enabled: boolean;
  co_ppm?: number;
  ch4_pct?: number;
  o2_pct?: number;
  active: ("CO" | "CH4" | "O2")[];
  tripped_at?: string;
  trip_gases?: string[];
  trip_values: { COPpm: number; CO2Pct: number; CH4Pct: number; O2Pct: number };
  cleared_at?: string;
}

/** The PLC's last-resort layer. */
export interface LastResortState {
  any_active: boolean;
  server_alarming_lost: boolean;
  points: number;
  beacon?: boolean;
}

export interface AnalyserState {
  id: string;
  bank: string;
  slot: number;
  range: string;
  comms_ok: boolean;
  status: string[];
  in_cal: boolean;
  live: Partial<Record<GasKey, number>>;
  inhibited: boolean;
}

export interface DeviceState {
  id: string;
  number: number;
  kind: string;
  bank: string;
  point?: string;
  gas?: string;
  group?: number;
  label: string;
  has_fb: boolean;
  cmd: boolean;
  fb: boolean;
  fault: boolean;
  inhibited: boolean;
  manual_override: boolean;
}

export interface InstrumentState {
  id: string;
  kind: string;
  bank?: string;
  group?: number;
  role: string;
  label: string;
  unit: string;
  value: number;
  quality: "good" | "bad" | "inactive";
  alarm: "Normal" | "LowWarning" | "HighWarning" | "LowAlarm" | "HighAlarm";
}

export interface State {
  site: string;
  plc: PLCState;
  config: ConfigState;
  room: RoomState;
  ups: UPSState;
  last_resort: LastResortState;
  banks: BankState[];
  points: PointState[];
  analysers: AnalyserState[];
  devices: DeviceState[];
  instruments: InstrumentState[];
}

export interface User {
  id: number;
  username: string;
  display_name: string;
  roles: string[];
  disabled: boolean;
  must_change_pin?: boolean;
}

export type Role = "operator" | "technician" | "site_admin" | "engineer";

/** The browser this HMI runs in, as the server sees it (PLAN.md §18). */
export interface StationInfo {
  approved: boolean; // control actions allowed from here
  name?: string;
  local?: boolean; // the server's own machine (bench)
}

export interface Me {
  user: User | null;
  station: StationInfo;
  idle_timeout_s: number;
}

export interface Station {
  id: number;
  name: string;
  approved_by: string;
  approved_at: string;
  revoked_at?: string;
}

export interface CommandResult {
  seq: number;
  accepted: boolean;
  result: string;
  reason_code: number;
  message: string;
  blocking?: string[]; // devices behind an interlock refusal
}

// Resolved mimic layout (internal/layout).
export interface LPt {
  x: number;
  y: number;
}

export interface LRule {
  when: "always" | "on" | "off";
  connect?: [string, string][];
  directed?: boolean;
}

export interface LSymbol {
  name: string;
  size: [number, number];
  ports: Record<string, LPt>;
  rules?: LRule[];
  source?: string;
  sink?: string;
  medium?: string;
}

export interface LNode {
  id: string;
  symbol: string;
  x: number;
  y: number;
  rotation: number;
  label?: string;
  bind?: LBind;
  ports: Record<string, LPt>;
  plain?: boolean;
  connect?: [string, string][];
  link?: string; // sheet to open on click (overview bank blocks)
}

export interface LBind {
  kind: "device" | "instrument" | "point" | "bank" | "calgas" | "system";
  id: string;
}

export interface LPipe {
  id: string;
  from: { node: string; port: string };
  to: { node: string; port: string };
  points: LPt[];
  kind: "gas" | "signal" | "liquid";
}

/** A P&ID sheet generated from the config (PLAN.md §17): "overview" or "bank-<ID>". */
export interface Layout {
  id: string;
  name: string;
  bank?: string;
  width: number;
  height: number;
  nodes: LNode[];
  pipes: LPipe[];
  symbols: Record<string, LSymbol>;
  ancillary?: LBind[]; // bound items the module doesn't draw: the ancillary devices panel
  dropped_overrides?: string[];
}
export type Sheet = Layout;

export interface PidIndex {
  sheets: { id: string; name: string; bank?: string }[];
  problems: { sheet: string; msg: string; warning?: boolean }[];
}

export interface ReadingMsg {
  time: string;
  point: string;
  bank: string;
  valid: boolean;
  missed?: number;
  gas_age_s: number | null;
  value: PointValue | null;
}

export interface AppEvent {
  time: string;
  source: "plc" | "app";
  kind: string;
  severity: "info" | "warning";
  bank_id?: string;
  point_id?: string;
  message: string;
}

export interface MapPos {
  x: number;
  y: number;
}

export interface SiteConfig {
  version: number;
  site: {
    name: string;
    banks: { id: string; name: string; analysers: { id: string; range: string }[] }[];
    points: { id: string; name: string; bank: string; description?: string; map: MapPos | null; route: MapPos[] | null; tube: { length_m: number; bore_mm: number } }[];
    map: {
      width: number;
      height: number;
      surface: MapPos | null;
      roadways: { name: string; line: MapPos[] }[];
    } | null;
  };
}

export interface CowardPt {
  ch4_pct: number;
  o2_pct: number;
}

export interface CowardInfo {
  triangle: CowardPt[];
  regions: Partial<Record<CowardZone, CowardPt[]>>;
  fresh_air: CowardPt;
  pure_methane: CowardPt;
  zones: { id: CowardZone; label: string; description?: string }[];
  note: string;
}

/** Bag and GC samples, lab results (PLAN.md §9, M6). */
export interface Sample {
  id: string;
  kind: "bag" | "gc";
  point_id: string;
  bank_id: string;
  state: "routing" | "filled" | "analysing" | "resulted" | "cancelled";
  requested_by: string;
  requested_at: string;
  filled_by?: string;
  filled_at?: string;
  at_fill?: PointValue;
  note?: string;
  cancel_reason?: string;
}

export interface Indicator {
  value: number;
  valid: boolean;
  note?: string;
}

export interface Explosibility {
  zone: CowardZone;
  total_pct: number;
  o2_pct: number;
  triangle: CowardPt[];
  regions?: Partial<Record<CowardZone, CowardPt[]>>;
  h2_measured: boolean;
  label: string;
}

export interface LabResultView {
  id: number;
  sample_id: string;
  source: "lab" | "gc_direct";
  lab_id?: string;
  analysed_at: string;
  gases: Record<string, number>;
  entered_by: string;
  entered_at: string;
  import_file?: string;
  note?: string;
  point_id: string;
  filled_at?: string;
  indicators: {
    graham: Indicator;
    young: Indicator;
    co_co2: Indicator;
    c2h4_present: Indicator;
    c2h4_c2h6: Indicator;
    h2_co: Indicator;
    explosibility: Explosibility;
    notes?: string[];
  };
  sum_pct: number;
  sum_ok: boolean;
  sum_note?: string;
  cross_check: { gas: string; lab: number; analyser: number; diff: number; limit: number; flagged: boolean }[];
  cross_check_flagged: boolean;
}

export interface SampleDetail extends Sample {
  point_name: string;
  route_holds: boolean;
  results: LabResultView[];
}

export interface ImportRow {
  row: number;
  sample_id: string;
  ok: boolean;
  error?: string;
  warning?: string;
}

/** The bench sim (PoC only, PLAN.md §20): what tbs-sim is running. */
export interface BenchStatus {
  run: number;
  scenario: string; // "" = fresh air
  description?: string;
  site: string;
  config: string;
  speed: number;
  state: "running" | "paused" | "ended";
  begin: string;
  now: string;
  elapsed_s: number;
  duration_s: number; // 0 = runs until stopped
  keep_running: boolean;
  started_at: string;
}
export interface BenchScenario {
  name: string;
  description: string;
  duration_s: number;
}
export interface BenchInfo {
  available: boolean;
  error?: string;
  bench?: { status: BenchStatus; scenarios: BenchScenario[] };
}
export interface BenchRun {
  scenario: string;
  speed: number;
  duration: string;
  keep_running: boolean;
  clear_history: boolean;
  pin: string;
}
