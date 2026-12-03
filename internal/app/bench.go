package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/timallfrey/tbs-sim/internal/calc"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
)

// ClearHistory wipes the recorded history: readings, values, events,
// alarms (current and log), commands, calibrations and samples, and the
// app's own picture of them (latest values, trends, current alarms).
// Users, stations, config packages, operational settings and the audit log
// are kept, and the clear itself is audited.
//
// Bench only (PLAN.md §20): it exists so a demo can start a new sim run
// from a clean slate. A real site never deletes its history.
func (s *Service) ClearHistory(ctx context.Context, user *historian.User, reason string) error {
	reason = strings.TrimSpace(reason)
	done := make(chan error, 1)
	s.mu.Lock()
	s.alarms.Clear()
	s.latest = map[string]historian.PointValue{}
	s.trend = map[string][]calc.TrendSample{}
	s.traj = map[string]calc.TrajectoryResult{}
	s.ranges = rangeState{}
	s.samplingSince, s.bankSampling = map[string]time.Time{}, map[string]bool{}
	s.lrSeen, s.lrBackfilled = map[string]int64{}, map[string]bool{}
	s.watch.Reset() // the next PLC snapshot is a fresh baseline: no events for the jump
	// Through the write queue: whatever was queued before is written (and
	// then cleared) first; what comes after survives.
	s.writer.enqueue("clear history", func(ctx context.Context) error {
		err := s.store.ClearHistory(ctx)
		done <- err
		return err
	})
	s.hub.Publish(live.Message{Type: live.TypeAlarms, Data: s.alarms.List()})
	s.changed()
	s.mu.Unlock()

	select {
	case err := <-done:
		if err != nil {
			s.AuditAction(user, "clear-history", "historian", "failed: "+err.Error(), reason)
			return err
		}
	case <-ctx.Done():
		return fmt.Errorf("clear history: %w", ctx.Err())
	case <-time.After(30 * time.Second):
		return errors.New("clear history: the historian didn't answer in 30 s")
	}
	s.AuditAction(user, "clear-history", "historian", "cleared: "+strings.Join(historian.HistoryTables, ", "), reason)
	msg := "History cleared by " + user.Username
	if reason != "" {
		msg += ": " + reason
	}
	s.appEvent(ctx, "history", historian.SeverityWarning, msg, nil)
	return nil
}
