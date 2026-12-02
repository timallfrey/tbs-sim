package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
)

// ErrPushInProgress is returned when a config push is already running.
var ErrPushInProgress = errors.New("config push already in progress")

// checkConfig compares the PLC's active parameter block with the master
// config (PLAN.md §4 "Config consistency") and pushes if allowed. Called
// with s.mu held, on connect and whenever the PLC's version, checksum or
// RunningDefaults change.
func (s *Service) checkConfig(ctx context.Context) {
	sys := &s.tags.System
	want := s.prm()
	cs := &s.cfgState
	cs.PLCVersion, cs.PLCChecksum, cs.RunningDefaults = sys.ConfigVersion, checksumHex(sys.ConfigChecksum), sys.RunningDefaults
	cs.Unconfigured, cs.ProgramVersion, cs.AppProgram = sys.Unconfigured, sys.ProgramVersion, contract.ProgramVersion
	if s.activating {
		// The PLC is moving to the package being activated: not a mismatch,
		// and never a reason to push the old config back.
		s.changed()
		return
	}

	mismatch := ""
	switch {
	case sys.ProgramVersion != contract.ProgramVersion:
		// Never push parameters to a program they weren't built for (PLAN.md §4.2).
		mismatch = fmt.Sprintf("PLC runs program v%d; this config is for program v%d", sys.ProgramVersion, contract.ProgramVersion)
	case sys.Unconfigured:
		mismatch = "PLC is unconfigured (no topology): sampling nothing"
	case sys.RunningDefaults:
		mismatch = "PLC is running on safe defaults"
	case sys.ConfigVersion != want.ConfigVersion:
		mismatch = fmt.Sprintf("PLC has config v%d, app has v%d", sys.ConfigVersion, want.ConfigVersion)
	case sys.ConfigChecksum != want.Checksum():
		mismatch = fmt.Sprintf("config v%d checksum differs (PLC %s, app %s)", want.ConfigVersion, cs.PLCChecksum, cs.AppChecksum)
	}
	wasInSync, prevMismatch := cs.InSync, cs.Mismatch
	cs.InSync, cs.Mismatch = mismatch == "", mismatch
	if cs.InSync {
		s.activationFailed = "" // the PLC is back on the active config
	}

	switch {
	case cs.InSync && !wasInSync:
		s.appEvent(ctx, "config", historian.SeverityInfo,
			fmt.Sprintf("PLC config in sync: v%d checksum %s", want.ConfigVersion, cs.AppChecksum), nil)
	case !cs.InSync && mismatch != prevMismatch:
		s.appEvent(ctx, "config", historian.SeverityWarning, "PLC config mismatch: "+mismatch, nil)
	}
	s.changed()

	key := cs.AppChecksum + fmt.Sprint(want.ConfigVersion)
	if !cs.InSync && s.o.AutoPush && !s.pushing && s.pushedKey != key && programOK(sys) {
		s.pushedKey = key // one automatic attempt per config per connection
		s.pushing = true
		go s.push(context.WithoutCancel(ctx), "automatic: "+mismatch)
	}
}

// ErrProgramVersion is returned when the PLC runs a different standard
// program from the one the config was built for.
var ErrProgramVersion = errors.New("PLC program version differs from the config's: not pushed")

func programOK(sys *contract.System) bool { return sys.ProgramVersion == contract.ProgramVersion }

// PushConfig pushes the master config's parameters now.
func (s *Service) PushConfig(ctx context.Context, reason string) (contract.CmdAck, error) {
	s.mu.Lock()
	if s.pushing {
		s.mu.Unlock()
		return contract.CmdAck{}, ErrPushInProgress
	}
	if !programOK(&s.tags.System) {
		s.mu.Unlock()
		return contract.CmdAck{}, ErrProgramVersion
	}
	if s.activating {
		s.mu.Unlock()
		return contract.CmdAck{}, ErrActivating
	}
	s.pushing = true
	s.mu.Unlock()
	return s.push(ctx, reason)
}

// push writes the staged block and commits it with WriteParams. Called
// with s.pushing set; clears it.
func (s *Service) push(ctx context.Context, reason string) (contract.CmdAck, error) {
	defer func() {
		s.mu.Lock()
		s.pushing = false
		// The desired block changed while this push ran (an operational
		// setting): push again, so the PLC ends up with the latest.
		again := s.repush && !s.activating
		s.repush = false
		if again {
			s.pushing = true
		}
		s.mu.Unlock()
		if again {
			go s.push(ctx, "changed during the previous push")
		}
	}()
	v := s.prm().ConfigVersion
	s.log.Info("pushing config", "version", v, "reason", reason)

	ack, err := func() (contract.CmdAck, error) {
		if err := s.plc.WriteParamStage(ctx, *s.prm()); err != nil {
			return contract.CmdAck{}, err
		}
		return s.cmd.send(ctx, contract.Cmd{Code: int32(contract.CmdWriteParams)}, "config-push")
	}()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfgState.LastPush = s.o.Now().UTC()
	switch {
	case err != nil:
		s.cfgState.LastPushResult = "failed: " + err.Error()
		s.appEvent(ctx, "config", historian.SeverityWarning, fmt.Sprintf("config v%d push failed: %v", v, err), map[string]any{"reason": reason})
	case contract.CmdResult(ack.Result) != contract.ResultOK:
		s.cfgState.LastPushResult = fmt.Sprintf("%v (reason %d)", contract.CmdResult(ack.Result), ack.Reason)
		s.appEvent(ctx, "config", historian.SeverityWarning,
			fmt.Sprintf("config v%d rejected by PLC: %s", v, s.cfgState.LastPushResult), map[string]any{"reason": reason})
		err = fmt.Errorf("rejected by PLC: %s", s.cfgState.LastPushResult)
	default:
		s.cfgState.LastPushResult = "OK"
		s.appEvent(ctx, "config", historian.SeverityInfo, fmt.Sprintf("config v%d pushed (%s)", v, reason), nil)
	}
	s.changed()
	return ack, err
}
