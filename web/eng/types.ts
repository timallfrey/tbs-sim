import type { Layout } from "../src/api/types";

// Mirrors internal/eng (Spec) and internal/design (Design); keep in step.

export interface DesignRef {
  name: string;
  revision: number;
}

export interface GasRange {
  min: number;
  max: number;
  unit: string;
}

export interface Design extends DesignRef {
  description: string;
  program_version: number;
  max_banks: number;
  max_points: number;
  points_per_io_module: number;
  points_per_purge_pump: number;
  analyser_model: string;
  envelope: Record<string, [number, number]>;
  last_resort?: LastResort;
}

/** PLC last-resort limits by point class (PLAN.md §19); VERIFY placeholders. */
export interface LastResort {
  beacon: boolean;
  hysteresis: { co_ppm: number; ch4_pct: number; o2_pct: number };
  min_on_s: number;
  classes: Record<string, { co_ppm?: number; ch4_pct?: number; o2_pct?: number }>;
}

export interface SpecBank {
  id: string;
  name?: string;
  cabinet: string;
  points: number;
  analysers: number;
  bag_port?: boolean;
  gc_tap?: boolean;
  crossover?: string;
  cal?: string[];
  purge_pumps?: number;
  sequence?: string[];
  [k: string]: unknown; // design overrides the tool passes through untouched
}

export interface SpecPoint {
  n: number;
  id?: string;
  name: string;
  description?: string;
  tube: { length_m: number; bore_mm: number; purge_flow_lpm: number };
  map?: { x: number; y: number };
  enabled?: boolean;
  priority?: number;
  alarm_profile?: string;
  class?: string; // last-resort point class
  [k: string]: unknown;
}

export interface Overrides {
  nudge?: Record<string, { dx: number; dy: number }>;
  annotations?: { sheet: string; x: number; y: number; text: string }[];
  point_order?: Record<string, string[]>;
}

export interface Spec {
  design: DesignRef;
  version: number;
  site: { id: string; name: string; cabinets: { id: string; name: string }[]; interface_consumers?: unknown[] };
  banks: SpecBank[];
  points: SpecPoint[];
  alarm_profiles?: Record<string, unknown>;
  last_resort?: LastResort; // replaces the design's classes; omit to use them
  lr_beacon?: boolean;
  map?: unknown;
  pid?: Overrides;
}

export interface IORow {
  module: string;
  channel: number;
  signal: string;
  tag: string;
  device: string;
  desc: string;
  status: string;
}

export interface Preview {
  arrangement: string;
  total_points: number;
  problems: string[];
  warnings: string[];
  config?: string;
  sheets?: Layout[];
  outputs?: {
    manifest: { params_checksum: string; config_version: number; program_version: number; design: DesignRef; site_id: string };
    io_list: IORow[];
    checklist: string;
    params: string;
  };
}

export interface SimReport {
  scenario: string;
  sim_time: string;
  pass: boolean;
  verdict: string;
  banks: { id: string; state: string; readings: number; valid_readings: number; points_sampled: number; points: number }[];
  faults: string[] | null;
  notable: string[] | null;
  peaks: Record<string, { co_ppm: number; ch4_pct: number }>;
}

export interface ScenarioInfo {
  name: string;
  description: string;
  duration: string;
}
