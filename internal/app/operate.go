package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/watch"
)

// OperatorCommand is a request from an operator, by config IDs. It becomes
// one TBS_Cmd through the handshake; the PLC decides whether to act.
type OperatorCommand struct {
	Code     string  `json:"code"`               // contract command name, e.g. SetDevice
	Bank     string  `json:"bank,omitempty"`     // bank ID
	Point    string  `json:"point,omitempty"`    // point ID
	Device   string  `json:"device,omitempty"`   // device ID
	Analyser string  `json:"analyser,omitempty"` // analyser ID
	Mode     string  `json:"mode,omitempty"`     // SetMode: auto, manual, maintenance, stopped
	Gas      string  `json:"gas,omitempty"`      // StartCalRoute: config cal gas name
	Arg      float32 `json:"arg,omitempty"`      // SetDevice / SetInhibit: 1 on, 0 off
	Reason   string  `json:"reason,omitempty"`   // why (required to take a bank over)
}

// CommandResult is what the PLC made of a request.
type CommandResult struct {
	Seq        int32  `json:"seq"`
	Accepted   bool   `json:"accepted"`
	Result     string `json:"result"` // CmdResult name
	ReasonCode int32  `json:"reason_code"`
	Message    string `json:"message"` // plain words for the operator
	// Blocking lists the devices behind an interlock refusal (e.g. the
	// gas source already open), so the HMI can point at them.
	Blocking []string `json:"blocking,omitempty"`
}

// operatorCodes are the commands operators may send. WriteParams goes
// through the configuration push instead.
var operatorCodes = map[contract.CmdCode]bool{
	contract.CmdSetMode: true, contract.CmdSampleNow: true, contract.CmdHoldPoint: true, contract.CmdResume: true,
	contract.CmdSetDevice: true, contract.CmdSetInhibit: true, contract.CmdSetAnalyserInhibit: true,
	contract.CmdRouteBagIn: true, contract.CmdRouteBagOut: true, contract.CmdRouteToGC: true,
	contract.CmdStartCalRoute: true, contract.CmdEndRoute: true, contract.CmdResetTubeFault: true,
	contract.CmdClearLastResort: true,
}

var modeNames = map[string]contract.BankMode{
	"auto": contract.ModeAuto, "manual": contract.ModeManual, "maintenance": contract.ModeMaintenance, "stopped": contract.ModeStopped,
}

// ErrBadCommand is a request that never reached the PLC.
var ErrBadCommand = errors.New("bad command")

// ReasonText explains a PLC result in plain words.
func ReasonText(res contract.CmdResult, reason int32) string {
	switch reason {
	case contract.ReasonInterlockSources:
		return "Interlock: another gas source is already open into the sample line. Close it first."
	case contract.ReasonNoRoute:
		return "Interlock: the sample pump can't run against a closed route. Open the sample inlet and a source first."
	case contract.ReasonInhibited:
		return "The device is inhibited (out of service)."
	case contract.ReasonRouteActive:
		return "A route is holding this bank. End it first."
	case contract.ReasonNotFitted:
		return "This bank doesn't have that equipment."
	case contract.ReasonHazPowerOff:
		return "The bank is tripped: hazardous-area power is off."
	case contract.ReasonNoAppHeartbeat:
		return "The PLC isn't receiving the app heartbeat, so it won't hand over control."
	case contract.ReasonPointDisabled:
		return "That point is disabled."
	case contract.ReasonNoPoint:
		return "The bank has no current point."
	case contract.ReasonNotRunning:
		return "The PLC wasn't running when the request arrived; it was not carried out."
	case contract.ReasonNotImplemented:
		return "The PLC doesn't support that yet."
	}
	switch res {
	case contract.ResultOK:
		return "Done."
	case contract.ResultRejectedMode:
		return "Not allowed in the bank's current mode or state."
	case contract.ResultRejectedRange:
		return "A value is out of range."
	case contract.ResultRejectedTarget:
		return "No such bank, point or device."
	case contract.ResultRejectedPermissive:
		return "A permissive isn't met."
	case contract.ResultRejectedCode:
		return "The PLC doesn't recognise that command."
	}
	return res.String()
}

// sourceKinds are the devices the PLC counts as gas sources into a bank's
// sample line (one at a time).
var sourceKinds = map[string]bool{
	config.DevPointValve: true, config.DevCalZero: true, config.DevCalSpan: true,
	config.DevRefAir: true, config.DevBagIn: true, config.DevCrossover: true,
}

// openSourcesText explains a sources interlock, naming the gas sources the
// PLC reports open in the requested device's bank.
func (s *Service) openSourcesText(deviceID string) (string, []string) {
	d := s.conf().Device(deviceID)
	s.mu.Lock()
	tags := s.tags
	s.mu.Unlock()
	var open []string
	for _, o := range s.conf().PlantDevices() {
		if d != nil && o.Bank == d.Bank && o.ID != d.ID && sourceKinds[o.Kind] && tags.Device[o.Number-1].Cmd {
			open = append(open, o.ID)
		}
	}
	if len(open) == 0 {
		return ReasonText(contract.ResultRejectedPermissive, contract.ReasonInterlockSources), nil
	}
	return fmt.Sprintf("Interlock: another gas source is already open into the sample line (%s). Close it first.", strings.Join(open, ", ")), open
}

func onOffText(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// Operate sends an operator's request to the PLC through the handshake,
// as that user, and audits the outcome. A nil error with Accepted false
// means the PLC refused (see Message); an error means it never got an
// answer (or the request was malformed).
func (s *Service) Operate(ctx context.Context, user *historian.User, oc OperatorCommand) (CommandResult, error) {
	code, ok := contract.ParseCmdCode(oc.Code)
	if !ok || !operatorCodes[code] {
		return CommandResult{}, fmt.Errorf("%w: %q is not an operator command", ErrBadCommand, oc.Code)
	}
	cmd := contract.Cmd{Code: int32(code), User: user.ID, Arg: oc.Arg}
	target, from, to := "", "", ""

	s.mu.Lock()
	tags := s.tags
	s.mu.Unlock()

	if oc.Bank != "" {
		b := s.conf().Bank(oc.Bank)
		if b == nil {
			return CommandResult{}, fmt.Errorf("%w: unknown bank %q", ErrBadCommand, oc.Bank)
		}
		cmd.Bank, target = int32(b.Number), "bank "+b.ID
		tb := &tags.Bank[b.Number-1]
		from = contract.BankMode(tb.Mode).String() + "/" + contract.BankState(tb.State).String()
	}
	if oc.Point != "" {
		p := s.conf().Point(oc.Point)
		if p == nil {
			return CommandResult{}, fmt.Errorf("%w: unknown point %q", ErrBadCommand, oc.Point)
		}
		cmd.Point, target = int32(p.Number), p.ID
	}
	if oc.Device != "" {
		d := s.conf().Device(oc.Device)
		if d == nil {
			return CommandResult{}, fmt.Errorf("%w: unknown device %q", ErrBadCommand, oc.Device)
		}
		cmd.Device, target = int32(d.Number), d.ID
		td := &tags.Device[d.Number-1]
		from = onOffText(td.Cmd)
		if d.HasFb {
			from += ", reports " + onOffText(td.Fb)
		}
		if td.Inhibited {
			from += ", inhibited"
		}
	}
	if oc.Analyser != "" {
		found := false
		for _, b := range s.conf().Site.Banks {
			for _, a := range b.Analysers {
				if a.ID == oc.Analyser {
					cmd.Device, target, found = int32(a.Number), a.ID, true
					from = "in service"
					if tags.Analyser[a.Number-1].Inhibited {
						from = "inhibited"
					}
				}
			}
		}
		if !found {
			return CommandResult{}, fmt.Errorf("%w: unknown analyser %q", ErrBadCommand, oc.Analyser)
		}
	}

	switch code {
	case contract.CmdSetMode:
		m, ok := modeNames[strings.ToLower(oc.Mode)]
		if !ok {
			return CommandResult{}, fmt.Errorf("%w: mode must be auto, manual, maintenance or stopped", ErrBadCommand)
		}
		if (m == contract.ModeManual || m == contract.ModeMaintenance) && strings.TrimSpace(oc.Reason) == "" {
			return CommandResult{}, fmt.Errorf("%w: taking a bank over needs a reason", ErrBadCommand)
		}
		cmd.Arg, to = float32(m), m.String()
	case contract.CmdStartCalRoute:
		g, ok := calGasCodes[oc.Gas]
		if !ok {
			return CommandResult{}, fmt.Errorf("%w: gas must be one of %v", ErrBadCommand, config.CalGasNames)
		}
		cmd.Arg, to = float32(g), "cal "+oc.Gas
	case contract.CmdSetDevice:
		to = onOffText(oc.Arg == 1)
	case contract.CmdClearLastResort:
		if cmd.Point == 0 {
			return CommandResult{}, fmt.Errorf("%w: clear the last-resort limits of which point?", ErrBadCommand)
		}
		if strings.TrimSpace(oc.Reason) == "" {
			return CommandResult{}, fmt.Errorf("%w: clearing a last-resort limit needs a reason", ErrBadCommand)
		}
		from, to = "latched: "+watch.LRGasNames(tags.Point[cmd.Point-1].LRActive), "cleared"
	case contract.CmdSetInhibit, contract.CmdSetAnalyserInhibit:
		to = "in service"
		if oc.Arg == 1 {
			to = "inhibited"
		}
	default:
		to = code.String()
	}
	if cmd.Bank == 0 && cmd.Device == 0 && cmd.Point == 0 {
		return CommandResult{}, fmt.Errorf("%w: no target", ErrBadCommand)
	}

	ack, err := s.cmd.send(ctx, cmd, "operator:"+user.Username)
	entry := &historian.AuditEntry{
		Time: s.o.Now().UTC(), UserID: user.ID, Username: user.Username, Action: code.String(), Target: target,
		FromState: from, ToState: to, Reason: oc.Reason, Detail: map[string]any{"arg": oc.Arg},
	}
	var out CommandResult
	switch {
	case errors.Is(err, ErrNoAck):
		entry.Result = "timed out: no acknowledgement from the PLC"
	case err != nil:
		entry.Result = "error: " + err.Error()
	default:
		res := contract.CmdResult(ack.Result)
		out = CommandResult{Seq: ack.Seq, Accepted: res == contract.ResultOK, Result: res.String(), ReasonCode: ack.Reason, Message: ReasonText(res, ack.Reason)}
		if ack.Reason == contract.ReasonInterlockSources && oc.Device != "" {
			out.Message, out.Blocking = s.openSourcesText(oc.Device)
		}
		entry.Detail["seq"] = ack.Seq
		entry.Result = "accepted"
		if !out.Accepted {
			entry.Result = "refused: " + out.Message
		}
	}
	s.audit(entry)
	if err == nil && (code == contract.CmdSetMode) {
		s.rememberUser(user)
	}
	return out, err
}

// audit records an entry (asynchronously, through the historian queue).
func (s *Service) audit(e *historian.AuditEntry) {
	s.writer.enqueue("audit", func(ctx context.Context) error { return s.store.InsertAudit(ctx, e) })
}

// AuditAction records a non-command action (e.g. a config push).
func (s *Service) AuditAction(user *historian.User, action, target, result, reason string) {
	e := &historian.AuditEntry{Time: s.o.Now().UTC(), Action: action, Target: target, Result: result, Reason: reason, Username: "system"}
	if user != nil {
		e.UserID, e.Username = user.ID, user.Username
	}
	s.audit(e)
}

// RecordCalibration stores a manual calibration check: what each of the
// bank's analysers read on a cal gas, against the cylinder.
func (s *Service) RecordCalibration(ctx context.Context, user *historian.User, bankID, gas, result, note string, measured map[string]map[string]float64) (*historian.Calibration, error) {
	b := s.conf().Bank(bankID)
	if b == nil {
		return nil, fmt.Errorf("%w: unknown bank %q", ErrBadCommand, bankID)
	}
	comp, ok := s.conf().CalGas(b, gas)
	if !ok {
		return nil, fmt.Errorf("%w: unknown cal gas %q", ErrBadCommand, gas)
	}
	if result != "accepted" && result != "aborted" {
		return nil, fmt.Errorf("%w: result must be accepted or aborted", ErrBadCommand)
	}
	exp := map[string]float64{}
	for _, gk := range gasKeys {
		exp[gk.key] = comp[gk.gas]
	}
	c := &historian.Calibration{Time: s.o.Now().UTC(), BankID: b.ID, Gas: gas, Expected: exp, Measured: measured, Result: result, UserName: user.Username, Note: note}
	if err := s.store.InsertCalibration(ctx, c); err != nil {
		return nil, err
	}
	s.AuditAction(user, "calibration "+result, b.ID+" "+gas, "recorded", note)
	return c, nil
}

// CalGasInfo is one of a bank's cal gases and its expected composition
// (by reading key: co_ppm, co2_pct, ch4_pct, o2_pct).
type CalGasInfo struct {
	Name     string             `json:"name"`
	Expected map[string]float64 `json:"expected"`
}

// CalGases lists a bank's cal gases in display order, with the cylinder
// compositions the calibration check compares against.
func (s *Service) CalGases(bankID string) ([]CalGasInfo, error) {
	b := s.conf().Bank(bankID)
	if b == nil {
		return nil, fmt.Errorf("%w: unknown bank %q", ErrBadCommand, bankID)
	}
	var out []CalGasInfo
	for _, name := range config.CalGasNames {
		comp, _ := s.conf().CalGas(b, name)
		exp := map[string]float64{}
		for _, gk := range gasKeys {
			exp[gk.key] = comp[gk.gas]
		}
		out = append(out, CalGasInfo{Name: name, Expected: exp})
	}
	return out, nil
}

// rememberUser caches a user's display name for maintenance banners.
func (s *Service) rememberUser(u *historian.User) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userNames[u.ID] = u.DisplayName
	s.changed()
}

// userName returns a cached display name, loading it in the background if
// needed. Called with s.mu held.
func (s *Service) userName(id int32) string {
	if n, ok := s.userNames[id]; ok {
		return n
	}
	if id == 0 {
		return "unknown"
	}
	s.userNames[id] = fmt.Sprintf("user #%d", id)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if u, err := s.store.UserByID(ctx, id); err == nil {
			s.rememberUser(u)
		}
	}()
	return s.userNames[id]
}
