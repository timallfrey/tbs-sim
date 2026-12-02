// Package contract is the tag contract: the tags shared between the PLC
// (the bench sim now, the standard Logix program later) and the app. See
// PLAN.md §6.
//
// contract.yaml is the single source of truth. zz_generated.go (types,
// enums, tag names, the parameter word encoding) is generated from it; edit
// the YAML and run `go generate ./internal/contract`. Hand-written files hold
// behaviour only: parameter limits, validation and checksum (params.go), and
// the fixed numbering of the IO layout rule (numbering.go).
//
// The types port directly to Logix UDTs:
//
//   - int32 = DINT, int64 = LINT, float32 = REAL, bool = BOOL. No other kinds.
//   - Arrays are fixed size, sized to the maximum topology (4 banks, 8 analysers,
//     40 points), with Enabled/assignment fields saying what is fitted.
//   - Each Go type maps to a UDT named "TBS_<Type>". Field names are member names.
//   - Arrays are 0-based. Bank, point, analyser and device *numbers* held in DINT
//     fields (CurrentPoint, Analyser.Bank, Cmd.Point, ...) are 1-based; 0 means none.
//     Point number n lives at TBS_Point[n-1].
//   - Units are part of member names (Lpm, KPa, Ppm, Pct, S, Ms, Us).
//   - Vacuum is kPa below atmospheric, as a positive number.
//   - Times (…Us) are PLC wall-clock microseconds since the Unix epoch, UTC.
//
// One standard program serves every install (PLAN.md §4.2): the topology is
// part of the parameter block, and numbering never depends on it.
//
// Every app→PLC action goes through Cmd/CmdAck. The only other tags the app
// writes are AppHeartbeat and the staged parameter block (ParamStage), which has
// no effect until a WriteParams command commits it.
package contract

//go:generate go run ./def/gen -in contract.yaml -out zz_generated.go
