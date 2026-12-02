"""Generate the example site configs: configs/1x10.yaml, 1x40.yaml, 2x20.yaml, 4x10.yaml.

Usage: python3 scripts/gen-example-configs.py configs
All three share the same 40 points (P01–P40) and mine plan, so scenarios run
against any of them.
"""
import sys

OUT = sys.argv[1] if len(sys.argv) > 1 else "configs"

# Mine plan (plan units ~ metres; y grows downwards). Points sit on five
# panel roadways off a main drift from the surface.
MAP_W, MAP_H = 3500, 1900
SURFACE = (1675, 40)
ROW_NAMES = ["North Mains", "101 Panel", "102 Panel", "Longwall Block", "South Mains"]


def pos(i):
    return 100 + (i % 8) * 450, 200 + (i // 8) * 380

NAMES = [
    "Main Intake", "Main Return", "MG 101 Return", "TG 101 Intake", "101 Goaf Seal 1",
    "101 Goaf Seal 2", "MG 102 Return", "TG 102 Intake", "102 Goaf Seal", "Panel 1 Bleeder",
    "Belt Road Drive", "Belt Road Tail", "Workshop", "Fuel Bay", "Crib Room",
    "Upcast Shaft", "Downcast Shaft", "Fan Drift", "North Mains Return", "South Mains Return",
    "West Mains Intake", "East Mains Intake", "Seal 4A", "Seal 4B", "Seal 5",
    "Old Workings Seal", "Dev Heading 1", "Dev Heading 2", "Dev Heading 3", "Longwall Face Return",
    "Longwall TG Corner", "Longwall MG Corner", "Pump Station", "Substation 3", "Substation 4",
    "Drift Bottom", "Panel 2 Bleeder", "Panel 3 Return", "Sump Area", "Spare Seal Monitor",
]
HIGH_PRIORITY = {"101 Goaf Seal 1", "Longwall TG Corner"}  # sampled every 4 slots
DISABLED = {"Spare Seal Monitor"}

HEADER = """\
# Example site config: {layout}.
#
# Bench/demo data. Analyser ranges, range switch points, timings and fault
# thresholds are placeholders, not recommended values.
# VERIFY: real values from the domain team (PLAN.md §12).
"""

DUAL = """\
      analysers:
        - id: {b}-LO
          model: S715
          range: low
          gases:
            CO:  {{min: 0, max: 1000, unit: ppm}}
            CO2: {{min: 0, max: 2,    unit: "%"}}
            CH4: {{min: 0, max: 5,    unit: "%"}}
            O2:  {{min: 0, max: 25,   unit: "%"}}
        - id: {b}-HI
          model: S715
          range: high
          gases:
            CO:  {{min: 0, max: 10000, unit: ppm}}
            CO2: {{min: 0, max: 20,    unit: "%"}}
            CH4: {{min: 0, max: 100,   unit: "%"}}
            O2:  {{min: 0, max: 25,    unit: "%"}}
      range_switch:
        CO:  {{to_high: 900, to_low: 800}}
        CO2: {{to_high: 1.8, to_low: 1.6}}
        CH4: {{to_high: 4.5, to_low: 4.0}}
        O2:  {{use: low}}               # identical ranges; no switching
"""

SINGLE = """\
      analysers:
        - id: {b}-1
          model: S715
          range: single
          gases:
            CO:  {{min: 0, max: 5000, unit: ppm}}
            CO2: {{min: 0, max: 20,   unit: "%"}}
            CH4: {{min: 0, max: 100,  unit: "%"}}
            O2:  {{min: 0, max: 25,   unit: "%"}}
"""

COMMON = """\
      timing:
        flush_s: 60
        stabilise_s: 20
        read_window_s: 10
        restart_stabilise_s: 300
        manual_timeout_s: 1800        # PLAN.md §7.1 default: 30 min
      faults:
        sample_flow_min_lpm: 1.0
        sample_flow_delay_s: 15
        tube:
          purge_flow_min_lpm: 0.5
          purge_flow_max_lpm: 5.0
          purge_vacuum_min_kpa: 5
          purge_vacuum_max_kpa: 80
          delay_s: 120
"""


ALARM_PROFILES = """\
  alarm_profiles:               # VERIFY: placeholder levels and adjust ranges (PLAN.md §12)
    default:                    # ventilated roadways
      levels:                   # adjust: the range operators may move a level within
        co_ppm:  {warning: {above: 30, deadband: 2},     alarm: {above: 50, deadband: 2},     adjust: [10, 100]}
        co2_pct: {warning: {above: 0.5, deadband: 0.05}, alarm: {above: 1.25, deadband: 0.05}, adjust: [0.25, 2.0]}
        ch4_pct: {warning: {above: 1.25, deadband: 0.05}, alarm: {above: 2.0, deadband: 0.05}, adjust: [0.5, 2.5]}
        o2_pct:  {warning: {below: 19.5, deadband: 0.1}, alarm: {below: 19.0, deadband: 0.1}, adjust: [18.0, 20.0]}
        graham:  {warning: {above: 0.5},                 alarm: {above: 1.0},                 adjust: [0.2, 2.0]}
      coward: {warning: [fuel-rich], alarm: [explosive]}
      trajectory: {horizon_h: 12}
    seal:                       # seals and goaf: high CH4 and low O2 are normal
      levels:
        co_ppm:  {warning: {above: 50, deadband: 5},     alarm: {above: 100, deadband: 5},    adjust: [20, 200]}
        graham:  {warning: {above: 0.5},                 alarm: {above: 1.0}}
      coward: {alarm: [explosive]}
      trajectory: {horizon_h: 24}
"""


LAST_RESORT = """\
  last_resort:                  # PLC last-resort limits by point class (PLAN.md §19)
    # VERIFY: placeholders. Real classes and levels come from the domain team
    # and the mine's trigger-action response plan (PLAN.md §12). Each limit
    # sits outside its profile's normal alarm levels and their adjust range.
    beacon: {beacon}
    hysteresis: {{co_ppm: 20, ch4_pct: 0.2, o2_pct: 0.5}}
    min_on_s: 300
    classes:
      working:   {{co_ppm: 200, ch4_pct: 3.0, o2_pct: 17.0}}   # roadways, faces, workshops
      return:    {{co_ppm: 200, ch4_pct: 3.0}}                 # returns, bleeders, shafts
      seal_goaf: {{co_ppm: 500}}                               # high CH4 and low O2 are normal
"""


def point_class(name):
    if "Seal" in name or "Goaf" in name:
        return "seal_goaf"
    if any(w in name for w in ("Return", "Bleeder", "Upcast", "Fan Drift")):
        return "return"
    return "working"


def tube_length(i):
    return 300 + (i * 397) % 5500


def point(i, bank, port):
    name = NAMES[i]
    lines = [
        f"    - id: P{i + 1:02d}",
        f'      name: "{name}"',
        f"      bank: {bank}",
        f"      manifold_port: {port}",
        f"      tube: {{length_m: {tube_length(i)}, bore_mm: 6.35, purge_flow_lpm: 2.0}}",
        f"      map: {{x: {pos(i)[0]}, y: {pos(i)[1]}}}",
        f"      route: [{{x: {SURFACE[0]}, y: {SURFACE[1]}}}, {{x: {SURFACE[0]}, y: {pos(i)[1]}}}, {{x: {pos(i)[0]}, y: {pos(i)[1]}}}]",
    ]
    if name in HIGH_PRIORITY:
        lines.append("      priority: 4")
    if name in DISABLED:
        lines.append("      enabled: false")
    if "Seal" in name or "Goaf" in name:
        lines.append("      alarm_profile: seal")
    lines.append(f"      class: {point_class(name)}")
    if name == "Old Workings Seal":
        # Long tube into old workings: wider vacuum band.
        lines.append("      tube_faults: {purge_vacuum_max_kpa: 90}")
    return "\n".join(lines)


def build(layout, site, cabinets, banks, consumers, gc_pod, beacon=False):
    out = [HEADER.format(layout=layout), "version: 1", "site:", "  id: bench-mine", f'  name: "{site}"', "  cabinets:"]
    for cid, cname in cabinets:
        out += [f"    - id: {cid}", f'      name: "{cname}"']
    out.append("  banks:")
    points, n = [], 0
    for b in banks:
        out += [
            f"    - id: {b['id']}",
            f'      name: "Bank {b["id"]}"',
            f"      cabinet: {b['cabinet']}",
            f"      manifold_ports: {b['ports']}",
        ]
        out.append((DUAL if b["dual"] else SINGLE).format(b=b["id"]).rstrip("\n"))
        if b.get("sequence"):
            out.append("      sequence: [" + ", ".join(b["sequence"]) + "]")
        if b.get("options"):
            out.append("      options: " + b["options"])
        out.append(COMMON.rstrip("\n"))
        for port in range(1, b["ports"] + 1):
            points.append(point(n, b["id"], port))
            n += 1
    out.append("  points:")
    out += points
    out.append("  interface_consumers:")
    for cid, cname in consumers:
        out += [f"    - id: {cid}", f'      name: "{cname}"', "      kind: stub"]
    out.append(f"  gc_pod: {gc_pod}")
    out.append(ALARM_PROFILES.rstrip("\n"))
    out.append(LAST_RESORT.format(beacon="true" if beacon else "false").rstrip("\n"))
    out += [
        "  map:",
        f"    width: {MAP_W}",
        f"    height: {MAP_H}",
        f"    surface: {{x: {SURFACE[0]}, y: {SURFACE[1]}}}",
        "    roadways:",
        "      - name: Main Drift",
        f"        line: [{{x: {SURFACE[0]}, y: {SURFACE[1]}}}, {{x: {SURFACE[0]}, y: {pos(39)[1]}}}]",
    ]
    for r, name in enumerate(ROW_NAMES):
        y = pos(r * 8)[1]
        out += [f"      - name: {name}", f"        line: [{{x: {pos(0)[0]}, y: {y}}}, {{x: {pos(7)[0]}, y: {y}}}]"]
    return "\n".join(out) + "\n"


def write(name, text):
    with open(f"{OUT}/{name}", "w") as f:
        f.write(text)


# The smallest system: one bank, one analyser, and a reduced option set (no
# pump-room air inlet) to show options leaving equipment out.
write("1x10.yaml", build(
    "one bank of 10 points with a single analyser", "Bench Mine (1x10)",
    [("CAB1", "Control Cabinet 1")],
    [{"id": "A", "cabinet": "CAB1", "ports": 10, "dual": False,
      "options": "{bag_port: true, cal: [zero, span_co, span_co2, span_ch4, air_analyser_room]}"}],
    [("SITE1", "Site PLC 1")],
    "null",
))

write("1x40.yaml", build(
    "one bank of 40 points", "Bench Mine (1x40)",
    [("CAB1", "Control Cabinet 1")],
    [{"id": "A", "cabinet": "CAB1", "ports": 40, "dual": True}],
    [("SITE1", "Site PLC 1")],
    "null",
))

# Bank B samples its points interleaved rather than in port order.
seq_b = [f"P{i:02d}" for i in list(range(21, 41, 2)) + list(range(22, 41, 2))]
write("2x20.yaml", build(
    "two banks of 20 points", "Bench Mine (2x20)",
    [("CAB1", "Control Cabinet 1"), ("CAB2", "Control Cabinet 2")],
    [
        {"id": "A", "cabinet": "CAB1", "ports": 20, "dual": True},
        {"id": "B", "cabinet": "CAB2", "ports": 20, "dual": True, "sequence": seq_b},
    ],
    [("SITE1", "Site PLC 1"), ("SITE2", "Site PLC 2")],
    "null",
))

write("4x10.yaml", build(
    "four banks of 10 points; banks C and D have one analyser", "Bench Mine (4x10)",
    [("CAB1", "Control Cabinet 1")],
    [
        {"id": "A", "cabinet": "CAB1", "ports": 10, "dual": True},
        {"id": "B", "cabinet": "CAB1", "ports": 10, "dual": True},
        {"id": "C", "cabinet": "CAB1", "ports": 10, "dual": False},
        {"id": "D", "cabinet": "CAB1", "ports": 10, "dual": False},
    ],
    [("SITE1", "Site PLC 1")],
    "{banks: [A]}",
    beacon=True,  # the optional last-resort beacon/siren
))
