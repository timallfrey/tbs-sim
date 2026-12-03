# CLAUDE.md: TBS proof of concept

Norditech tube bundle system (TBS) PoC: a supervisory app plus a simulated PLC for underground mine gas monitoring. **Read PLAN.md first**; it is the source of truth for scope, architecture, the tag contract and milestones.

## Non-negotiables

1. **Clean-room.** Never reproduce the existing third-party supervisory software (SafeGas): no code, PLC logic, tag names, register maps, screen layouts or documentation. Design from process knowledge and PLAN.md only.
2. **Bench only.** `tbs-sim` is a simulator and bench tool, never a production controller. Don't add features whose only purpose is running real plant unattended.
3. **The room safety system is out of scope.** Never model control of the Flexi Soft, RLY3.x, K1/K2, fire suppression or the external alarm panel. We only *read* their status.
4. **PLC/app split** (PLAN.md §4):
   - The PLC (sim) owns sequencing, IO, faults, trips/restart and heartbeats.
   - The app owns config, calcs, alarms, records and UI.
   - The app never changes PLC logic, only validated parameters.
5. **Single command path.** Every app→PLC action goes through `TBS_Cmd` / `TBS_CmdAck` (sequence number + ack). No direct tag writes for actuation, anywhere.
6. **`plcclient` abstraction.** Nothing above `internal/plcclient` may know whether it talks to the sim, OPC UA or Logix.
7. **Everything topological is config.** 1–4 banks, 1–2 analysers per bank, ≤40 points, N cabinets, N interface consumers. Never hard-code 2×20.
8. **Safety-relevant calcs** (explosibility, ratios, range selection, gas age, trajectory):
   - Constants live only in `internal/calc/constants.go`, each with a source comment and a `// VERIFY` marker until the domain team signs it off.
   - Table-driven tests are required.
   - Never silently present a CH4+CO-only combined result as complete: always flag "H2 not measured".
9. **States, not fault floods.** Room trip, pump inhibited, UPS on battery/bypass and PLC comms lost are first-class states that suppress their knock-on faults and alarms.
10. **Honest data.**
    - Timestamp readings at analysis time, and carry gas age and reading age as metadata.
    - Never back-fill gaps.
    - Always record which analyser a value came from.
11. **One PLC program, parameters only** (PLAN.md §4.2). Production is Allen-Bradley Logix, and the same program runs every install (1×10 … 4×10).
    - Topology (point-to-bank assignment, analysers fitted, options present) is parameters, never code.
    - Arrays are sized to the max.
    - Absent hardware is disabled, never faulted.
    - The PLC reports its program version, and the server refuses a package built for another one.
    - The tag contract has one source of truth, its definition file. Generate code from it; don't hand-edit generated types.
12. **IO layout rule** (PLAN.md §4.2, §6.6).
    - Point IO is fixed by point number: point N's valve and purge flow/vacuum are the same IO whichever bank it is in.
    - Bank IO is fixed by bank slot 1–4: sample pump, sample flow/vacuum, analyser comms, cal gas solenoids, bag port, GC tap, purge pumps.
    - Contract device, analog and analyser numbers follow the same rule, so they never shift when the topology changes.
13. **Engineering config only from signed packages** (PLAN.md §15).
    - Topology, device/IO mapping, tubes, map, analyser ranges, alarm philosophy and limits, and interface mappings come only from a signed config package. An Engineer installs it: import → verify → validate → diff → approve → activate at a safe point → push → verify.
    - **Device mapping is never operator-editable**, and no HMI screen edits engineering config.
    - Operators change only operational settings, by role and within the engineered limits, each audited with old value, new value and reason.
    - The Engineering Tool and its signing keys never ship to sites.
14. **P&ID is always generated from config** (PLAN.md §17).
    - Use a layout function per module type. Never hand-draw a P&ID, and never use a general auto-layout engine.
    - Symbols are bound to devices by construction. A check proves every device is on screen and every symbol is bound.
    - Engineer tweaks are overrides on top, never bindings.
    - The same renderer serves the Engineering Tool and the site HMI.
15. **Viewing never requires a login** (PLAN.md §18).
    - Logout or timeout returns to view-only, never to a login screen.
    - Named accounts only, no shared logins.
    - Control actions only from approved stations.

## Stack and conventions

- **Go** backend (`cmd/tbs-sim`, `cmd/tbs-server`, `internal/...`).
  - Standard library first; small, well-known dependencies only.
  - `context` everywhere; structured logging with `log/slog`.
  - Errors wrapped with `%w`.
- **React + Vite** frontend in `web/`. TypeScript.
  - Drawer-based UI pattern: a full-width list, and clicking a row opens a drawer for that item.
  - Live data over WebSocket.
- **TimescaleDB** for the historian (readings, events, commands, audit).
- **No Docker.** Native processes; `make` targets for dev.
- Config and scenarios are YAML, validated on load with clear errors.
- Units are explicit in names or types: ppm vs %, L/min, kPa, seconds.
- Times are UTC internally; local time only in the UI (sites are in Australia).

## Testing

- Unit tests for the sequencer state machine, command handshake, parameter validation, range selection and all calcs.
- Scenario tests: run a scenario at accelerated time and assert on states, events and alarms (e.g. a room trip produces one event and no tube faults).
- Before a milestone counts as done, all example configs load: `configs/1x40.yaml`, `configs/2x20.yaml`, `configs/4x10.yaml`. From M5.5 they also validate, render (P&ID binding check) and run in the sim, and `configs/1x10.yaml` (single analyser) joins them.

## Commands (fill in as they exist)

[README.md](README.md) is the human guide to running the bench (logins, scenarios, gotchas). Keep it in step when commands, flags or scenarios change.

```
make sim                         # tbs-sim on configs/2x20.yaml, tag server :8091 (CONFIG=…, SPEED=…)
make scenario S=tube-blockage SPEED=600   # SPEED=0 = flat out
make scenario S=explosive-demo SPEED=20   # gas alarms (explosive, CH4, CO, Graham's) within minutes
make scenario S=goaf-heating SPEED=120    # the M5.5 demo heating (README "Demo"); CONFIG=configs/4x10.yaml for the GC pod
make scenario S=server-lost SPEED=120     # server lost mid-heating: PLC last-resort trip, recorded on return (SPEED ≤ 300)
make server                      # packs CONFIG with the dev key, tbs-server -bootstrap on :8090 (DB=memory: no Postgres)
make db-setup                    # one-time local Postgres/TimescaleDB setup (sudo)
make test                        # go test ./... (configs load, scenarios play, app end-to-end)
make test-db                     # same plus the Postgres historian
make check                       # gofmt check + go vet + tests
go run ./cmd/tbs-sim -h          # all sim flags (-cold, -defaults, -blank, -listen, -fake-app, …)
go generate ./internal/contract  # after editing internal/contract/contract.yaml
make dev-key                     # once: dev signing key in ~/.config/tbs-eng, public key in keys/
make pack CONFIG=configs/4x10.yaml   # signed config package (tbs-eng pack)
go run ./cmd/tbs-server -h       # all server flags (-bootstrap, -trust, -idle-timeout, -local-station, -public-url, -smtp, -sms-gateway, -gc, -bench, …)
go run ./cmd/tbs-server useradd -username U -name "Name" -roles technician   # PIN from TBS_NEW_PIN, else a printed one-time PIN
go run ./cmd/tbs-server pin -username admin   # Norditech reset: one-time PIN, ends their sessions
make db-reset                    # clear bench history, keep users (asks first)
```

`make server` signs on as `admin` / `640281`: with `TBS_ADMIN_PIN` set (the Makefile's default), every start makes sure `admin` exists, is an Engineer and has that PIN (bench convenience). Without it, the first start with no users creates `admin` with a one-time PIN, logged once. Roles: `operator` ⊂ `technician` ⊂ `site_admin` ⊂ `engineer`; viewing needs none. Control needs the role, an approved station (on the bench the server's own PC counts, by loopback or its own addresses: `-local-station`) and the user's own PIN. The server takes its engineering config only from the active signed package (`-bootstrap` installs one if none is active).

```
```

HMI (`web/`, React + Vite + TypeScript):

```
make eng                         # Engineering Tool (internal) on http://127.0.0.1:8092 (make eng-web: dev server :5174)
make web-install                 # npm ci (once)
make web                         # Vite dev server :5173, proxies /api and /ws to tbs-server :8090
make web-build                   # web/dist; tbs-server serves it at / (-web flag)
```

`make test`/`check` include the web type-check and vitest when `web/node_modules` exists.

## Where things are

- `internal/contract`: the tag contract. `contract.yaml` is the source of truth; `zz_generated.go` (types, enums, tag names, parameter word encoding) is generated from it by `internal/contract/def` (`go generate ./internal/contract`; a test fails if it is stale). Hand-written: `params.go` (topology view, limits, validation, checksum) and `numbering.go` (fixed device/analog/analyser numbering, the standard bank device block). Changing it means changing the PLC side too: bump `program_version` and keep PLAN.md §6 in step.
- `internal/config`: site config schema, strict loading, validation, contract numbering, parameter block build, `Diff` (what a package changes, in words). `plant.go` derives each bank's devices and instruments (by role) and its cal gases.
- `internal/calc`: safety-relevant calcs; constants only in `constants.go`.
- `internal/sim/plc`: the sim PLC program, one standard program for every topology. It derives `Hardware` from the active parameter block (`HardwareFromParams`), never from the site config, and sees only that, the IO image and its tags.
- `internal/sim/process`: the simulated plant. Its model constants (`model.go`) shape the sim only and are not domain values.
- `internal/sim/simio`: the IO image between PLC and plant. Real-device drivers will be `simio.Source`s that run after the plant.
- `internal/sim/scenario`, `scenarios/`: YAML scenarios. Event times are plant time from the start.
- `internal/sim`: the runner (clock, pacing, scenario events). Scenario tests live here.
- `internal/sim/tagserver`: the PoC tag protocol (JSON over WebSocket); the wire format is documented in its package comment.
- `internal/watch`: turns tag snapshots into named events (state, readings, faults, acks). Used by both the sim log view and the app.
- `internal/plcclient`: the app's only view of the PLC. It must never import `internal/sim/...`; only its tests may.
- `internal/app`: the app core:
  - comms state, heartbeats and the command handshake (`commander`, the only writer of `TBS_Cmd`);
  - config sync;
  - recording to the historian;
  - the live `State` model, sent as `state` then `state_patch` (`patch.go`);
  - operator commands and the audit (`operate.go`);
  - the config package lifecycle (`packages.go`): import, detail with diff, approve, activate (safe point, push, verify, then swap the active config, which is an atomic pointer), and `LoadActive` at start.
- `internal/cfgpkg`: the signed config package (PLAN.md §15.3): `Build`/`Read`/`Verify` (Ed25519, file hashes), `Contents` (a package's derived files from a config) and `Validate` (config, params and P&ID agree; program version). Keys and trust directories in `keys.go`; `keys/` is the bench trust directory.
- `internal/design`: standard design revisions (embedded YAML, never edited once published): limits, options, defaults, envelope, last-resort classes (rev 2). A revision names its PLC program version; bump the contract's `program_version` → publish a new revision.
- `internal/eng`: the Engineering Tool's engine: the spec (banks as counts and options, site details by point number), `Generate` (spec → config), `SpecFromConfig`, IO list, commissioning checklist, `Build`/`Export` (signed package), `SimTest`. `specs/` holds example specs.
- `cmd/tbs-eng`: the Engineering Tool (internal, never shipped): `keygen`, `export`, `simtest`, `spec-from-config`, `pack`, `verify`.
- `internal/historian`: the store interface, Postgres/TimescaleDB (embedded migrations in `migrations/`, `NNNN_name.sql`, applied on start) and an in-memory store.
- `internal/live`: the WebSocket broadcast hub. `internal/api`: REST under `/api` (role-gated; `auth.go` has login, commands, audit, calibrations), the live feed at `/ws/live`.
- `internal/auth`: PINs (rules, hashing), session tokens, the role hierarchy (`Has`, `Level`). Users, sessions and stations live in the historian (`users.go`). `internal/api/auth.go` has sign-on with lockout, the sliding inactivity timeout, `need`/`control` wrappers (role, station, own PIN), PIN re-entry (`reauth`) and the per-command role; `internal/api/users.go` has users, PINs and stations.
- `internal/pid`: P&IDs generated from the config (PLAN.md §17). `symbols.go` is the symbol catalogue (ports and on/off connections); `bank.go` and `overview.go` are the hand-written layout functions per module type; `sheet.go` the builder, overrides and pipe routing; `check.go` the binding check (every device on screen, every symbol bound). `pid_test.go` writes `web/src/pid/bank-2x20-A.fixture.json` for the web tests. Served at `/api/pid` and `/api/pid/{sheet}`.
- `internal/alarms`: the alarm engine (pure, deterministic, time passed in). `internal/app/alarms.go` wires it in: per-reading evaluation, condition sync, the suppression policy, outage/gap recording, UPS shutdown.
- `internal/calc/fire.go` and `trajectory.go`: fire indicators and the Coward trajectory projection.
- Scenario end-to-end tests: `internal/app/scenario_test.go` (sim → tag server → client → app), about 25 s; skipped with `go test -short`.
- `internal/app/settings.go`: operational settings: overrides on the package config (the effective config is what the app runs and pushes), engineered limits (`adjust` ranges), the two-person rule, approvals, re-application after activation. `internal/historian/settings.go` stores them; `internal/api/settings.go` and `web/src/pages/Settings.tsx` expose them.
- `internal/notify`: alarm notifications: rosters and validation, the escalation engine (tiers, respond tokens, failures), senders (webhook, SMTP, SMS gateway, bench outbox). `internal/app/notify.go` wires it in (rosters as an operational setting, failed deliveries as alarms, remote "responding" acks); `internal/api/notify.go` has the roster API, the `/respond/{token}` page and the mine interface data set (`/api/interface`). `web/src/components/AlarmSound.tsx` + `lib/sound.ts` are the station's audible alarm.
- `internal/app/samples.go`: bag and GC samples (request through `Operate`, fill, cancel, end GC route), lab results (entry, CSV import, `ResultView` with indicators and the cross-check). `internal/app/gc.go` collects the direct GC's analyses (`-gc`) and records them as `gc_direct` against the GS- sample. `internal/gcclient` is the GC's PoC protocol and client; the bench GC is `internal/sim/process/gc.go`, served by tbs-sim at `/gc` (`internal/sim/gcserver`). `calc/explosibility.go` (combined combustibles, Le Chatelier) and `calc/lab.go` (lab indicators, cross-check). `web/src/pages/Samples.tsx`, `components/LabResults.tsx`.
- PLC last-resort limits (PLAN.md §19.2): `internal/config/lastresort.go` (classes, overrides, validation against the alarm levels), `internal/sim/plc/lastresort.go` (latching, `ServerAlarmingLost`, `TBS_SiteIF`, beacon), `internal/app/lastresort.go` (critical alarms, trips recorded from PLC state after a restart), `web/src/components/LastResort.tsx` (drawer section). Scenario `server-lost`; `TestScenarioServerLost`.
- Bench page (PoC only, PLAN.md §20): `internal/sim/bench` (tbs-sim's run controller and `/bench` API: start, pause, resume, speed; a new run keeps the PLC's active parameters), `internal/api/bench.go` (pass-through, no sign-on needed but audited; the one deliberate exception to rule 6, kept out of the app core), `app.ClearHistory` + `historian.ClearHistory` (bench history wipe, audited), `web/src/pages/Bench.tsx` (page and strip), `live/useBench.ts`.
- `internal/app/values.go`: per-reading reported values (range selection with per-point hysteresis, Coward zone) and revisit estimates.
- `web/src`:
  - `api/types.ts` mirrors the server JSON; keep it in step with `internal/app/state.go` and `internal/historian`.
  - `live/` holds the WebSocket store (a pure reducer) and the `useValues` history/live merge.
  - `components/` has the charts, map and drawer; `pages/` has one file per tab.
  - The point drawer opens from any page via `?point=ID`.
  - The UI never hard-codes calc constants: Coward geometry comes from `/api/coward`.
  - `pid/` is the P&ID renderer shared with the Engineering Tool: `PidSvg.tsx` (drawing, pan/zoom), `Symbols.tsx` (glyphs), `flow.ts` (live gas-path trace). It knows nothing about the PLC; callers supply each node's look. `lib/mimic.ts` has the pending-command logic (pending until acked **and** reported). `components/mimic/` holds the live layers (`MimicCanvas`, `OverviewCanvas`) and panels; `live/useCommands.ts` sends operator commands.
  - `live/AuthContext.tsx`: the signed-on user, this station, `can(role)`, `canControl(role)`/`controlBlock(role)` (role + approved station + own PIN), `askPin` for privileged actions, and the inactivity check. Hide controls a user can't use; the server enforces everything regardless.
  - `pages/Users.tsx`: users (one-time PINs, roles, disable, reset) and stations (approve this one, revoke).
  - `pages/Configuration.tsx`: config packages (engineer): list, review drawer with the diff, approve, activate.
- `web/eng/`: the Engineering Tool UI, a second Vite entry (`vite.eng.config.ts`, built to `web/dist-eng`), sharing `web/src/pid` and the stylesheet. `eng/types.ts` mirrors `internal/eng` and `internal/design`. Never imported by the site HMI.
- `scripts/gen-example-configs.py` regenerates `configs/*.yaml` (1x10, 1x40, 2x20, 4x10, including the map). Edit it rather than the YAML.
- Env: `DATABASE_URL` (server); `TBS_TEST_DATABASE_URL` (enables the Postgres tests).

## When unsure

- Domain constants, timings, ranges, alarm levels: add a `// VERIFY` placeholder and list it in PLAN.md §12. Don't invent authoritative values.
- Anything touching the safety boundary, the command path, or package signing and activation: stop and ask.
