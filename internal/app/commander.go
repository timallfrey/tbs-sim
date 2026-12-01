package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/plcclient"
)

// ErrNoAck means the PLC never acknowledged a command.
var ErrNoAck = errors.New("no acknowledgement from PLC")

// commander is the app side of the command handshake (PLAN.md §6.2): one
// command at a time, a new Seq per command, wait for the PLC to echo it.
// It is the only code that writes TBS_Cmd.
type commander struct {
	plc     plcclient.Client
	store   historian.Store
	log     *slog.Logger
	timeout time.Duration
	now     func() time.Time

	sendMu sync.Mutex // one command in flight

	mu     sync.Mutex
	seq    int32 // last Seq used
	ack    contract.CmdAck
	notify chan struct{} // closed and replaced on every ack change
}

func newCommander(plc plcclient.Client, store historian.Store, log *slog.Logger, timeout time.Duration, now func() time.Time) *commander {
	return &commander{plc: plc, store: store, log: log, timeout: timeout, now: now, notify: make(chan struct{})}
}

// sync picks up the PLC's command state on (re)connect so a new Seq is
// never one the PLC has already seen.
func (c *commander) sync(t *contract.Tags) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq = max(c.seq, t.Cmd.Seq, t.CmdAck.Seq)
	c.setAck(t.CmdAck)
}

// observe records the PLC's latest CmdAck.
func (c *commander) observe(a contract.CmdAck) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setAck(a)
}

func (c *commander) setAck(a contract.CmdAck) {
	if a != c.ack {
		c.ack = a
		close(c.notify)
		c.notify = make(chan struct{})
	}
}

// send runs one command through the handshake and records it. If no ack
// arrives in time the same Seq is written once more: the PLC acts at most
// once per Seq, so a repeat can't actuate twice.
func (c *commander) send(ctx context.Context, cmd contract.Cmd, purpose string) (contract.CmdAck, error) {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()

	c.mu.Lock()
	c.seq++
	cmd.Seq = c.seq
	c.mu.Unlock()

	rec := &historian.Command{
		SentAt: c.now(), Seq: cmd.Seq, Code: contract.CmdCode(cmd.Code).String(),
		Bank: cmd.Bank, Point: cmd.Point, Device: cmd.Device, Arg: cmd.Arg, UserID: cmd.User, Purpose: purpose,
	}
	if err := c.store.InsertCommand(ctx, rec); err != nil {
		c.log.Error("recording command", "err", err)
	}
	finish := func(ack contract.CmdAck, err error) (contract.CmdAck, error) {
		if err != nil {
			rec.Error = err.Error()
		} else {
			t := c.now()
			rec.AckedAt, rec.Result, rec.Reason = &t, contract.CmdResult(ack.Result).String(), ack.Reason
		}
		if uerr := c.store.UpdateCommand(context.WithoutCancel(ctx), rec); uerr != nil {
			c.log.Error("recording command result", "err", uerr)
		}
		return ack, err
	}

	for attempt := 0; attempt < 2; attempt++ {
		if err := c.plc.WriteCmd(ctx, cmd); err != nil {
			return finish(contract.CmdAck{}, fmt.Errorf("%v seq %d: %w", contract.CmdCode(cmd.Code), cmd.Seq, err))
		}
		if ack, ok := c.wait(ctx, cmd.Seq); ok {
			return finish(ack, nil)
		}
		if ctx.Err() != nil {
			return finish(contract.CmdAck{}, ctx.Err())
		}
		c.log.Warn("no ack, rewriting same seq", "code", contract.CmdCode(cmd.Code), "seq", cmd.Seq)
	}
	return finish(contract.CmdAck{}, fmt.Errorf("%v seq %d: %w", contract.CmdCode(cmd.Code), cmd.Seq, ErrNoAck))
}

func (c *commander) wait(ctx context.Context, seq int32) (contract.CmdAck, bool) {
	timer := time.NewTimer(c.timeout)
	defer timer.Stop()
	for {
		c.mu.Lock()
		ack, ch := c.ack, c.notify
		c.mu.Unlock()
		if ack.Seq == seq {
			return ack, true
		}
		select {
		case <-ch:
		case <-timer.C:
			return contract.CmdAck{}, false
		case <-ctx.Done():
			return contract.CmdAck{}, false
		}
	}
}
