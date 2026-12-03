# TBS proof of concept

A supervisory app and a simulated PLC for tube bundle gas monitoring in underground mines.

- **`tbs-sim`** is a simulated PLC and plant: it sequences sample points, runs the pumps and valves, and simulates the analysers, tubes, room safety system and UPS. It is a bench tool only, never a production controller.
- **`tbs-server`** is the supervisory app: it reads the PLC, records readings to the historian, runs the calculations and alarms, and serves the HMI.
- **The HMI** (`web/`) runs in a browser, served by `tbs-server`. It has the overview, points, mine map, Coward explosibility diagram, alarms, samples, settings, users, config packages and the maintenance mimic.
- **`tbs-eng`, the Norditech Engineering Tool** (`web/eng/`), is internal: it specs a system, generates its engineering config, P&ID, IO list and commissioning checklist, test-runs it on the sim, and exports a **signed config package** for the server. It never ships to sites.

[PLAN.md](PLAN.md) is the design: scope, architecture, the PLC tag contract, decisions made so far, and open questions for the domain team (§12).

## Setup (once)

You need:

- **Go** 1.26 or later.
- **Node.js** 20.19 or later, for the HMI.
- **PostgreSQL with TimescaleDB**, optional. Without it, run the server with `DB=memory` (nothing is kept).

```
make web-install      # web dependencies (HMI and Engineering Tool)
make web-build        # build the HMI; tbs-server serves it
make dev-key          # your dev signing key (~/.config/tbs-eng/), public half into keys/
make db-setup         # optional: creates the tbs and tbs_test databases (asks for sudo)
```

`make server` and `make eng` run `make dev-key` themselves if you haven't. Rebuild the HMI (`make web-build`) after pulling changes to `web/`; `make eng` rebuilds the Engineering Tool's UI every time.

**Upgrading an existing bench.** The PLC program version is now **3** (last-resort limits). A config package installed by an earlier version is for program 2, and with Postgres the server then refuses to start ("active config package … no longer passes: package is for PLC program v2"). Stop the server and run `make db-reset` (users are kept), and the next `make server` installs the current config. `DB=memory` is never affected.

## A bench session

Run each in its own terminal, from the repo root:

```
make sim             # 1. the simulated PLC and plant (:8091)
make server          # 2. the site server and HMI (:8090); DB=memory to run without Postgres
make eng             # 3. optional: the Engineering Tool (:8092)
```

Then open **http://localhost:8090** (the HMI) and, if you started it, **http://127.0.0.1:8092** (the Engineering Tool).

- Anyone can look at the HMI. To do anything, **Sign on** (top right) as **`admin`**, PIN **`640281`**. `make server` sets that up on every start, with Postgres or `DB=memory`, whatever users the database already has. Use another PIN with `make server TBS_ADMIN_PIN=…`. See [Signing on](#signing-on).
- Without `DB=memory` the history is kept in Postgres (after `make db-setup`).
- Instead of `make sim`, run a scenario to make something happen: `make scenario S=explosive-demo SPEED=20`. See [Scenarios](#scenarios).
- Or switch scenarios from the HMI's **Bench** tab, without restarting anything. See [The Bench page](#the-bench-page-demos).

| What                                            | Where                                                                        |
| ----------------------------------------------- | ---------------------------------------------------------------------------- |
| HMI and API                                     | http://localhost:8090 (`/api/...`, live feed at `/ws/live`)                |
| Mine interface data set                         | http://localhost:8090/api/interface                                        |
| Sim tag server (the "PLC")                      | `ws://localhost:8091/tags`                                                   |
| Sim bench GC                                    | http://localhost:8091/gc                                                     |
| Sim bench control (the HMI's Bench page uses it)| http://localhost:8091/bench                                                  |
| Engineering Tool                                | http://127.0.0.1:8092 (local only: it has no login)                        |
| HMI dev server (only when working on the HMI)   | `make web`, then http://localhost:5173 (needs `make server` running)       |
| Engineering Tool dev server (only for its UI)   | `make eng-web`, then http://localhost:5174 (needs `make eng` running)      |

Stopping and restarting any of them is fine: the server reconnects to the sim (and catches up with what the PLC did meanwhile), and the HMI reconnects to the server. The Engineering Tool talks to neither: it hands over a package file.

### Options

`make sim` and `make server` take these variables:

| Variable     | Default                                       | Meaning                                                                                                               |
| ------------ | --------------------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| `SPEED`    | `60`                                        | Sim speed × real time (1–600; `0` = as fast as possible). See [Sim speed](#sim-speed-compresses-everything) below. |
| `CONFIG`   | `configs/2x20.yaml`                         | Site config. The sim builds its bench from it; `make server` signs it into a package and installs that if no package is active yet. `make scenario` uses the scenario's own config unless you give `CONFIG`. **Give the sim and the server the same one.** |
| `DB`       | local Postgres                                | `DB=memory` runs the server without a database.                                                                     |
| `DURATION` | the scenario's length (`make sim`: forever) | Sim time to run, e.g. `DURATION=24h`.                                                                               |

Example configs (all have the same 40 named points and mine plan, so any scenario runs on any of them):

- `configs/2x20.yaml`: 2 banks of 20 points (the default);
- `configs/1x40.yaml`: 1 bank of 40;
- `configs/4x10.yaml`: 4 banks of 10; banks C and D have one analyser, bank A has the GC pod, and the last-resort beacon is fitted;
- `configs/1x10.yaml`: 1 bank of 10 with one analyser and no pump-room air inlet.

They're generated by `scripts/gen-example-configs.py configs`: edit the script, not the YAML. Every value in them is a placeholder (alarm levels, last-resort classes, timings, ranges).

Every arrangement runs on the same simulated PLC program: the topology is part of the parameter block the server pushes (PLAN.md §4.2).

All the flags are listed by `go run ./cmd/tbs-sim -h` and `go run ./cmd/tbs-server -h`.

## The Engineering Tool

`make eng` builds its UI and serves it on **http://127.0.0.1:8092**. It's for Norditech engineers: it has no login, listens only on this machine, and signs with your dev key. Nothing in it talks to a site server; its output is a package file.

It works on a **spec**: the standard design revision, the banks as counts and options, and the site details by point number. Specs live in `specs/` (`bench-mine` is the 2×20 bench). Pick one top right; **Save spec** writes it back to `specs/<name>.yaml` (give a new name to save a copy). The pill next to it says whether the spec is valid; hover for the problems.

| Tab              | What you do there                                                                                                                                                                                                                                                       |
| ---------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Configurator** | Site ID and name, the **config version** (bump it for every package), the **design revision** (TBS-STD rev 2; rev 1 is for the old PLC program and won't export). The banks: points, cabinet, 1 or 2 analysers, bag port, GC tap, crossover, cal inlets, purge pumps. Presets 1×10, 1×40, 2×20, 4×10. The **last-resort beacon/siren** option. |
| **Site details** | Per point number: ID, name, tube length, bore and purge flow, map position, enabled, priority, alarm profile, and its **last-resort class** (every point needs one; hover a class to see its limits). Details stay with the point number when the banks change. |
| **P&ID**         | The generated overview and bank sheets, exactly as the HMI will draw them, with the binding check.                                                                                                                                                                  |
| **Outputs**      | IO list (by the IO layout rule; spare and not-fitted channels), commissioning checklist, PLC parameters, and the engineering config YAML, with the parameter checksum.                                                                                               |
| **Sim test**     | Runs the generated config on the bench sim (fresh air from a cold start, or a scenario) and passes when every bank sampled every point with no faults other than those the scenario scripts. Run it before exporting.                                            |

**Sign and export package** (top right, with an optional note) downloads `<site>-v<version>.tbspkg`. Install it on the server from the HMI (next section). Problems block the export: a point with no class, values outside the design envelope, last-resort limits inside the point's normal alarm levels, and so on.

From the command line: `go run ./cmd/tbs-eng -h` lists `export` (spec → package), `simtest`, `spec-from-config` (describe an existing config as a spec), `pack` (config → package), `verify` and `keygen`.

## Configuration packages

Engineering config reaches the server only as a **signed config package** (PLAN.md §15). For the bench:

- `make dev-key` (once) makes your dev signing key in `~/.config/tbs-eng/` and puts its public half in `keys/`, the server's trust directory.
- `make server` signs `CONFIG` into `bin/bench.tbspkg` and starts the server with `-bootstrap`: if no package is active yet, that one is installed. **After that, `CONFIG` no longer changes what the server runs** (with Postgres). Install new packages from the HMI instead, or `make db-reset` to start over.
- `make pack CONFIG=configs/4x10.yaml OUT=4x10.tbspkg` signs another package. Bump `version:` in the config first: the version identifies it.
- In the HMI, **Configuration** (needs the Engineer role; `admin` has it) lists the packages. **Install a package…** checks its signature and contents. Open it to see what it changes, **Approve** it, then **Activate** it (asks for your PIN again). Activation pushes the parameters, waits for the PLC to confirm them, then switches the HMI over. If the bank arrangement changes, every bank must be in Auto first, and the PLC restarts all banks with a full purge.
- Rolling back is approving and activating an earlier package again.
- Packages are refused if they're signed by a key not in `keys/`, changed after signing, made for another site, or made for another PLC program version.

## Demo: one PLC program, any arrangement (M5.5)

The same simulated PLC program runs a 2×20 bench, then the site is re-specced as 4×10 in the Engineering Tool and installed as a signed package. No code changes, no restarts.

1. Once: `make dev-key` (and `make web-install`).
2. Terminal 1, the bench: `make scenario S=goaf-heating SPEED=120 DURATION=48h` (2×20; the heating builds over 12 h of plant time, 6 min at 120×).
3. Terminal 2, the site server: `make web-build && make server DB=memory`. It installs `configs/2x20.yaml` as package v1. Open http://localhost:8090 and sign on as `admin`, PIN `640281`.
4. Terminal 3, the Engineering Tool: `make eng`, then open http://127.0.0.1:8092. The `bench-mine` spec is the same 2×20 site.
   - **Configurator:** click **4×10**; set banks C and D to 1 analyser; set the config version to 2 and the site name to taste. Optionally tick the GC tap on bank A and the last-resort beacon. Every point keeps its name, tube, map position and class, and only its bank changes.
   - Look at **P&ID** and **Outputs** (IO list, checklist), and run a **Sim test**.
   - **Sign and export package**: it downloads `bench-mine-v2.tbspkg`.
5. HMI, **Configuration** → **Install a package…** → pick the file. Review what it changes ("Arrangement 2×20 → 4×10", P31 bank B → bank D, …). **Approve**, then **Activate** with your PIN.
6. Watch it follow: the PLC confirms the new parameters, the bench re-plumbs (logged in terminal 1), every bank runs its restart purge (about a minute at 120×), and the HMI shows four banks: Maintenance → Overview, the points list, the map. P31's heating is now read by analyser D-1.

Activation is refused while any bank is in Maintenance or running a route (a topology change needs every bank in Auto). Rolling back is approving and activating package v1 again.

## Operational settings

The **Settings** tab (anyone can look) is where a site changes what it may without a config package:

- **Points:** a Technician enables or disables a point and sets its priority. **Disabling needs a second person.**
- **Alarm levels:** a Site Admin moves a warning or alarm level within the range the config package allows. Levels without a range are fixed. **CO, CO2, CH4 and O2 levels need a second person.**
- A request waiting for a second person shows on the tab's badge. Another Site Admin approves it in **Approvals** (asking for their PIN); the requester can withdraw it. Requests expire after 24 h.
- Every change is audited with the old value, the new value and the reason. Changes to points reach the PLC through the normal parameter push.

## Alarm sound and notifications

- **Sound:** each HMI screen sounds while an unacknowledged alarm is loud. After a browser restart it can't play until someone clicks: the top bar then blinks **Click to enable alarm sound**. **Silence** quiets this screen until a new alarm arrives; acknowledging the alarm is what ends it.
- **Notifications:** Settings → **Notifications** (Site Admin) holds the rosters: who gets which alarms, by SMS, email or webhook, escalating tier by tier while an alarm stays unacknowledged. Each message has a link to acknowledge it as "responding" (clearing and shelving stay at the HMI). A failed delivery raises an alarm.
- On the bench, SMS and email go to the **outbox** on that tab, not to real phones: set `-sms-gateway` / `-smtp` to send for real. Webhooks are posted for real. Links in messages use `-public-url` (default http://localhost:8090).
- The mine control room's view of alarm states and priorities is at `/api/interface`.

## Samples and lab results

The **Samples** tab (and **Bag sample…** in a point's drawer) takes bag and direct-GC samples:

- **Bag:** an Operator picks the point and **Route to the bag port**; the PLC holds the bank on that point. Fill the bag, then **Bag filled** in the sample: that records who, when and what the analysers read, and ends the route. **Print label** gives the sample ID with a QR code. If the route timed out first (the bank's manual timeout), cancel and request again.
- **Lab results:** a Technician enters them in the sample, or **Import lab CSV…** for many (columns `sample_id, lab_id, analysed_at, h2_pct, co_ppm, co2_pct, ch4_pct, o2_pct, n2_pct, c2h4_ppm, c2h6_ppm, ar_pct`; leave a gas empty if the lab didn't report it). Each result shows the lab-only indicators, combined combustibles with H2, and how it compares with the analysers at fill. Results also appear in the point drawer and as diamonds on its trends.
- **Direct GC:** only on banks with the GC pod (4×10 bank A in the examples). The server reads the bench GC at `/gc` on the sim (`-gc`, default http://localhost:8091/gc): about 4 min (plant time) after the route starts, the result arrives on its own. The GC samples once per route, so then press **End GC route** to put the bank back on its cycle (otherwise it waits for the route timeout).
- `goaf-heating` puts H2, ethylene and ethane at P09 that only a bag or the GC can see. To try the GC: `make scenario S=goaf-heating SPEED=120 CONFIG=configs/4x10.yaml` and `make server CONFIG=configs/4x10.yaml DB=memory`.

## Last-resort limits (PLC)

The PLC has its own simple limits per point (CO and CH4 high-high, O2 low-low), set by the point's **class** in the config package (`site.last_resort`; the levels are placeholders). They work with no server:

- A limit **latches** in the PLC on a valid reading beyond it. It clears once a reading is back past the hysteresis after the minimum on-time, or when a Technician clears it from the point's drawer (**Clear latch…**, PIN and reason). If the gas is still beyond the limit, it trips again at the next reading.
- The site PLC reads `TBS_SiteIF`: each point's latch, any latch, and **ServerAlarmingLost**, which the PLC sets when the server's heartbeat stops.
- The optional beacon/siren (4×10 example) sounds while any limit is latched (Maintenance → Overview).
- The HMI shows latches as **LAST RESORT** alarms (critical, can't be shelved) and a blinking top-bar pill. The point drawer shows the limits the PLC is running, read only.
- A trip that happened while the server was down is recorded when it comes back, at the PLC's trip time, and marked as recorded afterwards. Readings from the gap are not.

Try it: `make scenario S=server-lost SPEED=120` with `make server`. For the real thing, stop the server (Ctrl-C) once the CO alarm is up at P31, wait for the sim log's `LAST-RESORT P31 … tripped`, then start the server again.

## Signing on

**Viewing never needs a sign-on.** Every page is visible to anyone; signing off, or 15 minutes without activity, returns the station to viewing.

**Control** (alarm actions, commands, maintenance, configuration) needs three things:

- a named account, signed on with **username and PIN** (6–12 digits);
- the right role;
- an **approved station**. On the bench, the server's own machine counts as approved (`-local-station`, on by default; turn it off behind a reverse proxy). Any other browser, such as another PC on the LAN, is view only until a Site Admin opens **Users → Approve this station** on it.

A browser on the server's own PC counts as approved whether it uses `localhost` or the PC's network address (e.g. http://192.168.50.127:8090 under WSL's mirrored networking).

Some actions ask for your PIN again: taking a bank into maintenance, activating a config package, and changing users or stations. Five wrong PINs lock an account for 15 minutes.

| Role          | Can (and everything below it)                                                              |
| ------------- | ------------------------------------------------------------------------------------------ |
| Operator      | Acknowledge and shelve alarms, sample a point now, bag samples.                          |
| Technician    | Maintenance mode, devices, calibration, tube fault reset, other commands.                |
| Site Admin    | Users and stations (Users tab), config push, second approvals.                            |
| Engineer      | Config packages (Configuration tab). Norditech staff only; Site Admins can't manage them. |

**On the bench: `admin` / `640281`.** `make server` passes `TBS_ADMIN_PIN` (default `640281`; `make server TBS_ADMIN_PIN=…` for another). With it set, the server makes sure on every start that `admin` exists, is enabled, is an Engineer and has that PIN, whatever the database holds (this also fixes old M5 users, which had passwords). Other users are left alone. This is a PoC convenience; a site wouldn't set it.

Run `tbs-server` directly without `TBS_ADMIN_PIN` and it behaves as a site would: on first start with no users it creates `admin` with a **one-time PIN printed once** in a boxed message, which must be changed at first sign-on.

**Users** are added in the HMI (**Users → New user…**). The new user gets a one-time PIN and must choose their own at first sign-on. Users change their own PIN from the key icon next to their name. A Site Admin can reset a site user's PIN, again as a one-time PIN.

**Lost PIN / locked out** (the Norditech reset procedure, run on the server itself, audited):

```
go run ./cmd/tbs-server pin -db 'postgres:///tbs?host=/var/run/postgresql' -username admin
```

It prints a one-time PIN and ends the user's sessions. To add a user from the shell instead: `go run ./cmd/tbs-server useradd -db … -username jo -name "Jo Smith" -roles technician` (a PIN from `TBS_NEW_PIN`, or a printed one-time PIN).

## Scenarios

`make sim` runs with fresh air at every point, and nothing happens. Scenarios add gas and events:

```
make scenario S=explosive-demo SPEED=20
```

| Scenario           | What it shows                                                                                                                                 | Length (plant time) | Suggested `SPEED` |
| ------------------ | --------------------------------------------------------------------------------------------------------------------------------------------- | ------------------- | ------------------- |
| `explosive-demo` | A seal breach to explosive, a seal drifting into explosive, a methane build-up and a heating (CO, Graham's ratio). Alarms within ~40–90 min. | 3 h                 | 20                  |
| `normal`         | Normal operation: fresh air, returns, fuel-rich and inert goaf seals. Raises no alarms.                                                       | 2 h                 | 60                  |
| `goaf-heating`   | Slow heating behind 102 Goaf Seal (P09), then a faster one at the longwall TG corner (P31): CO, CO2 and Graham's ratio climb. The M5.5 demo. | 12 h                | 120                 |
| `sealed-area`    | Air ingress drives a seal toward explosive over hours: a trajectory warning with an ETA, then the explosive alarm.                            | 12 h                | 600                 |
| `tube-blockage`  | P07's tube blocks 25 min in.                                                                                                                  | 1 h 30 min          | 60                  |
| `analyser-fault` | Analyser A-LO loses comms from 20 to 60 min; the bank runs degraded.                                                                          | 1 h 30 min          | 60                  |
| `room-trip`      | Hazardous-area power trips for 20 min: one trip state, no flood of knock-on faults.                                                           | 4 h                 | 60                  |
| `pump-inhibit`   | The room system inhibits the sample pumps for 15 min.                                                                                         | 1 h 30 min          | 60                  |
| `mains-failure`  | Mains fails, the UPS runs flat, power returns 20 min later.                                                                                   | 4 h                 | 60                  |
| `ups-bypass`     | The UPS is left in bypass for an hour.                                                                                                        | 1 h 30 min          | 60                  |
| `server-lost`    | The server is lost mid-heating at P31: the PLC tells the site PLC, latches its last-resort CO limit on its own, and the server records the trip when it returns. Keep `SPEED` ≤ 300. | 3 h                 | 120                 |
| `comms-lost`     | The PLC link drops for 15 min: stale data, then recovery with a recorded gap.                                                                 | 1 h                 | 60                  |

Each file in `scenarios/` explains itself at the top. Scenarios use `configs/2x20.yaml`, the server's default; `CONFIG=configs/4x10.yaml` runs one on another config (every point a scenario names exists on every example config).

**A scenario stops at its length.** When it ends, the sim pauses (it stays up, so the Bench page can start another) and the server shows *PLC comms lost*. Carry on from the Bench page, or keep it going from the start (the gases hold their final values):

```
make scenario S=explosive-demo SPEED=20 DURATION=24h
```

## The Bench page (demos)

The HMI's **Bench** tab drives the bench sim, so a demo can switch scenarios without touching a terminal. It's a PoC convenience: a real site has no bench sim, and the tab only appears when the server can reach one (`tbs-server -bench`, default http://localhost:8091/bench). Every page also shows a striped **BENCH SIMULATION** strip under the top bar: the scenario, speed and plant time.

- **Now running:** the scenario, its state, plant time and progress, speed, and the site config the sim's plant is built from. **Pause** stops the sim's clock (the PLC stops scanning, so the HMI shows PLC comms lost) and **Resume** carries on. After a run's end, **Carry on past the end** keeps it going with the gases holding. The speed can be changed on the fly.
- **Start a run:** pick a scenario (or fresh air), a speed, and how long to run (plant time, e.g. `90m`; empty = the scenario's length). Tick **Keep running after the end** to carry on past it, otherwise it pauses there. Then **Start**.
- **Clear the history first** (ticked by default) wipes readings, values, events, alarms, commands, calibrations and samples, in Postgres or memory. Users, stations, config packages, operational settings and the audit log are kept, and the clear is itself audited. The HMI reloads afterwards. Leave it unticked to keep the old run's history, but see [Sped-up runs and the database](#sped-up-runs-and-the-database).
- **No sign-on needed**: anyone looking at the HMI can use it (it's the bench). Runs and history clears are still in the audit log.
- A new run starts at the current time with a fresh plant and gases, and a fresh PLC that **keeps the parameters the server pushed**, so the bank arrangement stays as installed. The scenarios offered are those in the sim's `scenarios/` directory that fit its site config.
- The sim's plant comes from the config `tbs-sim` was started with (`make sim CONFIG=…`). To change that, restart the sim.

## Things that catch people out

### Packages and the PLC program version

The server only runs packages built for the PLC program it drives (now **3**), and only packages whose contents it regenerates exactly (config, parameters, P&ID). After pulling changes:

- an old package in a Postgres bench database stops the server starting: `make db-reset` (see [Setup](#setup-once));
- an old `.tbspkg` file is refused at install: export it again from the Engineering Tool, or `make pack`;
- a spec on TBS-STD rev 1 won't export: switch it to rev 2 in the Configurator and give every point a class.

`make server` repacks `CONFIG` every time, so it's always current.

### Sim speed compresses everything

At `SPEED=60`, one real second is a minute of plant time, for everything: valve travel, fault delays, calibration settling, and the 30-minute maintenance timeout (about 30 real seconds). The HMI shows plant time ("times out in 29 min").

**For maintenance work, run the sim at real time: `make sim SPEED=1`.** Use high speeds to watch sequencing and scenarios.

One thing is never sped up: the PLC's **app-heartbeat watchdog** is 15 s of real time. A server outage shorter than that isn't noticed by the PLC, so `server-lost` needs `SPEED` ≤ 300 to show `ServerAlarmingLost`.

### Sped-up runs and the database

Readings are timestamped with the PLC's clock. A sped-up sim's clock runs ahead of real time: an hour at 60× puts it more than two days ahead. Every time you restart the sim, its clock goes back to *now*. With Postgres, the stored history then holds readings dated in the "future" from earlier runs. Those count as the newest readings and hide what the current run is doing (e.g. an explosive point that the Explosibility page treats as fresh air).

A real PLC's clock doesn't do this. The app copes as far as it can:

- when the PLC's clock is behind readings it already holds, the server records a warning event ("PLC clock is 5 d 7 h behind the newest stored reading…") and stops showing those future-dated values as each point's latest;
- the HMI's history views ignore readings dated after the PLC clock.

The readings stay in the database, so the history is still mixed. On the bench:

- for demos, use **`make server DB=memory`** and start clean each time; or
- stop the server, then clear the bench history with **`make db-reset`**. It asks first. This deletes all readings, alarms, events, commands, calibrations and the audit log; users are kept.

### Maintenance: one gas source at a time

The PLC allows only one gas source into a bank's sample line at a time. Sources are a point's select valve, a cal cylinder, reference air, bag in, and the crossover. Taking a bank into maintenance leaves every valve as it was, so the point being sampled still has its select valve open. To flow a cylinder by hand, close that valve first; the refusal message names it (e.g. `PV-P05`). Or use **Workflows → Calibration check**, which sets every valve for you.

On the mimic, the valve named in a refusal gets an amber outline, and clicking its ID in the message selects it. A tube, cylinder or air inlet whose valve is open while nothing flows from it shows a coloured ring. Hover over any symbol to see its device ID. Point select valves are in the manifold, under each numbered tube.

### A PLC with no parameters samples nothing

The PLC learns its topology (which points belong to which bank, what equipment is fitted) from the parameters the server pushes. `tbs-sim -blank` starts it as if it had just been swapped: *unconfigured*, every output off, nothing sampled. The server pushes the site's parameters as soon as it connects (unless `-auto-push=false`), and the banks then start their restart purge. `tbs-sim -defaults` instead keeps the topology but loses the timings, so it samples on safe defaults until the push.

A topology change (a different bank arrangement) is accepted only with every bank in Auto and no route running. The PLC then stops everything and restarts all banks with a full purge.

### Pending is normal

Device requests on the mimic stay *pending* until the PLC has accepted them **and** reported the new state. The HMI never shows a change before the PLC does. If the PLC refuses, the reason is shown; if it doesn't answer, you're told it may not have happened.

## Tests

```
make test       # Go and HMI tests: configs load, scenarios play, the app end to end
make test-db    # the same plus the Postgres historian (needs make db-setup)
make check      # formatting, go vet, then the tests: what CI should run
```

## Layout of the repo

| Path                                | What                                                                                             |
| ----------------------------------- | ------------------------------------------------------------------------------------------------ |
| `cmd/tbs-sim`, `cmd/tbs-server` | The simulated PLC and the site server.                                                           |
| `cmd/tbs-eng`                     | The Engineering Tool (internal; never shipped).                                                  |
| `configs/`                        | Example site configs (generated by `scripts/gen-example-configs.py`: edit that, not the YAML). |
| `specs/`                          | Engineering Tool specs.                                                                          |
| `keys/`                           | Public keys the bench server trusts (your dev key's public half).                               |
| `scenarios/`                      | Sim scenarios.                                                                                   |
| `internal/`                       | The Go code; [CLAUDE.md](CLAUDE.md) has a map.                                                    |
| `internal/contract/contract.yaml` | The PLC tag contract. Edit it, then `go generate ./internal/contract`.                           |
| `web/`                            | The HMI (`web/src`) and the Engineering Tool UI (`web/eng`): React, Vite, TypeScript. They share the P&ID renderer. |
