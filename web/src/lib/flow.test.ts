import { describe, expect, it } from "vitest";
import type { Layout } from "../api/types";
import { computeFlow } from "./flow";
import fixture from "./layout-2x20-A.fixture.json";

// The real standard layout, resolved by the server for 2x20 bank A
// (written by internal/layout's tests).
const layout = fixture as unknown as Layout;

const running = ["A-PURGE-1", "A-PURGE-2", "A-COOLER", "A-CONDENSATE"];
const flow = (on: string[]) => {
  const set = new Set([...running, ...on]);
  return computeFlow(layout, (id) => set.has(id));
};
const pipe = (from: string, to: string) => {
  const p = layout.pipes.find((p) => p.from.node === from && p.to.node === to);
  if (!p) throw new Error(`no pipe ${from} → ${to}`);
  return p.id;
};

describe("flow path", () => {
  it("sampling a tube: that tube to the analysers, the rest to purge", () => {
    const f = flow(["PV-P05", "A-SAMPLE-PUMP", "A-SAMPLE-INLET"]);
    expect(f.sinks.get("rack")).toBe("sample");
    expect([...f.sampling]).toEqual(["P05"]);
    expect(f.pipes.get(pipe("mf-tube-P05", "mf-pv-P05"))).toBe("sample");
    expect(f.pipes.get(pipe("pump", "v-inlet"))).toBe("sample");
    expect(f.pipes.get(pipe("mf-tube-P06", "mf-pv-P06"))).toBe("purge");
    expect(f.pipes.get(pipe("cyl-zero", "v-zero"))).toBeUndefined();
    expect(f.sinks.get("bag-out")).toBeUndefined();
  });

  it("dead ends aren't live: the header lights only between the open point and the outlet", () => {
    const f = flow(["PV-P05", "A-SAMPLE-PUMP", "A-SAMPLE-INLET"]);
    expect(f.pipes.get(pipe("mf-js-P04", "mf-js-P05"))).toBe("sample");
    expect(f.pipes.get(pipe("mf-sample-out", "mf-js-P01"))).toBe("sample");
    expect(f.pipes.get(pipe("mf-js-P05", "mf-js-P06"))).toBeUndefined();
    expect(f.pipes.get(pipe("mf-js-P19", "mf-js-P20"))).toBeUndefined();
    // Closed reference-air branches off the sample line stay dark.
    expect(f.pipes.get(pipe("v-air-ar", "j-air1"))).toBeUndefined();
  });

  it("a cal cylinder flows without the pump; tubes keep purging", () => {
    const f = flow(["A-SPAN-CH4"]);
    expect(f.sinks.get("rack")).toBe("cal");
    expect(f.pipes.get(pipe("cyl-ch4", "v-ch4"))).toBe("cal");
    expect(f.pipes.get(pipe("v-bagout", "cooler"))).toBe("cal");
    expect(f.pipes.get(pipe("pump", "v-inlet"))).toBeUndefined();
    expect(f.sampling.size).toBe(0);
    expect(f.pipes.get(pipe("mf-tube-P01", "mf-pv-P01"))).toBe("purge");
  });

  it("bag in replaces the header at the pump suction", () => {
    const f = flow(["A-BAG-IN", "A-SAMPLE-PUMP", "A-SAMPLE-INLET"]);
    expect(f.sinks.get("rack")).toBe("bag");
    expect(f.pipes.get(pipe("v-bagin", "bag-in"))).toBe("bag");
    expect(f.sampling.size).toBe(0);
  });

  it("reference air is drawn by the pump", () => {
    const f = flow(["A-AIR-PR", "A-SAMPLE-PUMP", "A-SAMPLE-INLET"]);
    expect(f.sinks.get("rack")).toBe("air");
    expect(f.pipes.get(pipe("air-pr", "v-air-pr"))).toBe("air");
    expect(f.pipes.get(pipe("air-ar", "v-air-ar"))).toBeUndefined();
  });

  it("bag out diverts the tube away from the analysers", () => {
    const f = flow(["PV-P03", "A-SAMPLE-PUMP", "A-SAMPLE-INLET", "A-BAG-OUT"]);
    expect(f.sinks.get("bag-out")).toBe("sample");
    expect(f.sinks.has("rack")).toBe(false);
  });

  it("the analyser bypass vents the sample", () => {
    const f = flow(["PV-P03", "A-SAMPLE-PUMP", "A-SAMPLE-INLET", "A-BYPASS"]);
    expect(f.sinks.get("vent-bypass")).toBe("sample");
    expect(f.sinks.has("rack")).toBe(false);
  });

  it("a stopped pump moves nothing through the sample line", () => {
    const f = flow(["PV-P05", "A-SAMPLE-INLET"]);
    expect(f.sinks.has("rack")).toBe(false);
    expect(f.pipes.get(pipe("mf-tube-P05", "mf-pv-P05"))).toBeUndefined();
  });

  it("stale data shows no flow at all", () => {
    const f = computeFlow(layout, () => true, true);
    expect(f.pipes.size).toBe(0);
    expect(f.sinks.size).toBe(0);
  });
});
