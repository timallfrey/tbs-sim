import type { CowardZone, GasKey } from "../api/types";

export const GAS_KEYS: GasKey[] = ["co_ppm", "co2_pct", "ch4_pct", "o2_pct"];

export const GAS_LABEL: Record<GasKey, string> = {
  co_ppm: "CO",
  co2_pct: "CO₂",
  ch4_pct: "CH₄",
  o2_pct: "O₂",
};

export const GAS_UNIT: Record<GasKey, string> = {
  co_ppm: "ppm",
  co2_pct: "%",
  ch4_pct: "%",
  o2_pct: "%",
};

/** Format a gas value at a sensible resolution for its unit. */
export function fmtGas(key: GasKey, v: number | null | undefined): string {
  if (v == null || Number.isNaN(v)) return "—";
  const digits = key === "co_ppm" ? (Math.abs(v) < 10 ? 1 : 0) : Math.abs(v) < 10 ? 2 : 1;
  const s = v.toFixed(digits);
  // Noise just below zero shouldn't read as "-0.00".
  return Number(s) === 0 ? s.replace("-", "") : s;
}

/** Format a duration in seconds compactly: "45 s", "12 min", "3 h 05 min", "2 d 4 h". */
export function fmtAge(s: number | null | undefined): string {
  if (s == null || Number.isNaN(s)) return "—";
  if (s < 0) s = 0;
  if (s < 90) return `${Math.round(s)} s`;
  const m = Math.round(s / 60);
  if (m < 90) return `${m} min`;
  const h = Math.floor(m / 60);
  if (h < 48) return `${h} h ${String(m % 60).padStart(2, "0")} min`;
  return `${Math.floor(h / 24)} d ${h % 24} h`;
}

const timeFmt = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false });
const dateTimeFmt = new Intl.DateTimeFormat(undefined, {
  day: "2-digit",
  month: "short",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hour12: false,
});

/** Local time of day (sites are in Australia; times are UTC internally). */
export const fmtTime = (iso: string | number | Date) => timeFmt.format(new Date(iso));
export const fmtDateTime = (iso: string | number | Date) => dateTimeFmt.format(new Date(iso));

export type Freshness = "fresh" | "due" | "stale" | "never";

/**
 * How current a reading is, judged against how often the point is sampled:
 * due once it's noticeably later than expected, stale at twice the expected
 * interval. Without an estimate, 1 h / 2 h.
 */
export function freshness(ageS: number | null, revisitS: number | null): Freshness {
  if (ageS == null) return "never";
  const expected = revisitS && revisitS > 0 ? revisitS : 3600;
  if (ageS > 2 * expected + 60) return "stale";
  if (ageS > 1.25 * expected + 60) return "due";
  return "fresh";
}

export const ZONE_LABEL: Record<CowardZone, string> = {
  explosive: "Explosive",
  "fuel-rich": "Fuel-rich",
  "fuel-lean": "Fuel-lean",
  "not-explosive": "Not explosive",
  unknown: "Unknown",
};

/** Zone colours, chosen so normal mine air (fuel-lean) reads calm. */
export const ZONE_COLOR: Record<CowardZone, string> = {
  explosive: "#ef4444",
  "fuel-rich": "#f59e0b",
  "fuel-lean": "#38bdf8",
  "not-explosive": "#34d399",
  unknown: "#6b7280",
};

export const ZONE_HELP: Record<CowardZone, string> = {
  explosive: "Inside the methane explosive range.",
  "fuel-rich": "Not explosive, but becomes explosive if air is added (e.g. air ingress to a seal).",
  "fuel-lean": "Not explosive, but becomes explosive if enough methane is added. Normal for ventilated air.",
  "not-explosive": "Cannot become explosive by adding air or methane (too little oxygen).",
  unknown: "CH₄ or O₂ not available, or the reading was invalid.",
};
