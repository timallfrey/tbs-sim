package app

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/timallfrey/tbs-sim/internal/historian"
)

// writer queues historian writes so a slow or absent database never stalls
// the PLC loop. A write that still fails after retries is dropped, logged
// and counted; the data is not back-filled later.
type writer struct {
	store   historian.Store
	log     *slog.Logger
	q       chan func(context.Context) error
	dropped atomic.Int64
}

const (
	writeQueue   = 10_000
	writeRetries = 3
)

func newWriter(store historian.Store, log *slog.Logger) *writer {
	return &writer{store: store, log: log, q: make(chan func(context.Context) error, writeQueue)}
}

func (w *writer) enqueue(what string, f func(context.Context) error) {
	select {
	case w.q <- f:
	default:
		w.dropped.Add(1)
		w.log.Error("historian queue full, write dropped", "what", what)
	}
}

func (w *writer) readings(rs []historian.Reading) {
	w.enqueue("readings", func(ctx context.Context) error { return w.store.InsertReadings(ctx, rs) })
}

func (w *writer) events(es ...historian.Event) {
	w.enqueue("events", func(ctx context.Context) error { return w.store.InsertEvents(ctx, es) })
}

func (w *writer) pointValues(vs []historian.PointValue) {
	w.enqueue("point values", func(ctx context.Context) error { return w.store.InsertPointValues(ctx, vs) })
}

func (w *writer) tubes(ts []historian.TubeSample) {
	w.enqueue("tube samples", func(ctx context.Context) error { return w.store.InsertTubeSamples(ctx, ts) })
}

// run drains the queue until ctx ends, then flushes what's left.
func (w *writer) run(ctx context.Context) {
	do := func(ctx context.Context, f func(context.Context) error) {
		var err error
		for i := range writeRetries {
			if err = f(ctx); err == nil {
				return
			}
			if ctx.Err() != nil {
				break
			}
			time.Sleep(time.Duration(i+1) * 500 * time.Millisecond)
		}
		w.dropped.Add(1)
		w.log.Error("historian write failed, dropped", "err", err)
	}
	for {
		select {
		case f := <-w.q:
			do(ctx, f)
		case <-ctx.Done():
			flush, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			for {
				select {
				case f := <-w.q:
					do(flush, f)
				default:
					return
				}
			}
		}
	}
}
