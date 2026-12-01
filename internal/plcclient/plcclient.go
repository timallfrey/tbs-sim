// Package plcclient is the app's connection to the PLC (PLAN.md §6.4).
// Nothing above this package may know which implementation is in use:
// the bench sim's tag protocol now, OPC UA or Logix tag access later.
package plcclient

import (
	"context"
	"errors"
	"time"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// Client is a connection to one PLC.
type Client interface {
	// Run connects and keeps the connection up, reconnecting as needed,
	// until ctx ends.
	Run(ctx context.Context) error

	// Updates delivers a full tag snapshot whenever new data arrives, and
	// one with Connected = false when the connection drops. Newest wins: a
	// slow reader skips intermediate snapshots but never gets a stale one.
	Updates() <-chan Update

	// The only tags the app may write (contract.AppWritable). Each returns
	// once the PLC side has accepted the write, not when it has acted.
	WriteCmd(ctx context.Context, c contract.Cmd) error
	WriteAppHeartbeat(ctx context.Context, v int32) error
	WriteParamStage(ctx context.Context, p contract.Params) error
}

// Update is one snapshot from the PLC.
type Update struct {
	Tags      contract.Tags
	Connected bool      // false: connection lost; Tags holds the last values seen
	Received  time.Time // app wall clock
}

// ErrNotConnected is returned by writes while there is no connection.
var ErrNotConnected = errors.New("plc not connected")

// publish puts u on a size-1 channel, replacing anything unread.
func publish(ch chan Update, u Update) {
	for {
		select {
		case ch <- u:
			return
		default:
		}
		select {
		case <-ch:
		default:
		}
	}
}
