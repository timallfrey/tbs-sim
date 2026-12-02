package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/timallfrey/tbs-sim/internal/alarms"
	"github.com/timallfrey/tbs-sim/internal/config"
	"github.com/timallfrey/tbs-sim/internal/contract"
	"github.com/timallfrey/tbs-sim/internal/historian"
	"github.com/timallfrey/tbs-sim/internal/live"
	"github.com/timallfrey/tbs-sim/internal/watch"
)

// The PLC's last-resort limits (PLAN.md §19 layer 1), mirrored into the
// alarm engine as their own class: critical, the highest priority, never
// shelved or suppressed. The PLC owns them: it latches a trip and keeps it
// until the reading clears (or an HMI clear command), with or without the
// server. The app shows what the PLC reports.
//
// A trip the app didn't see happen (it was down, or comms were) is
// recorded when the app next reads the PLC: the event and the alarm carry
// the PLC's trip time and say they were recorded afterwards. Only the trip
// is recorded; the readings in the gap are never back-filled.

// EventLastResort is the event kind of a recorded trip. Its data carries
// the point and the PLC's trip time, so a restarted app knows which trips
// it has already recorded.
const EventLastResort = "last-resort"

// lrMessage describes a point's latched limits for its alarm.
func lrMessage(p *config.Point, prm *contract.PointParams, active int32) string {
	var parts []string
	if active&contract.LRCO != 0 {
		parts = append(parts, fmt.Sprintf("CO high-high (limit %g ppm)", prm.LRCOHiHiPpm))
	}
	if active&contract.LRCH4 != 0 {
		parts = append(parts, fmt.Sprintf("CH4 high-high (limit %g %%)", prm.LRCH4HiHiPct))
	}
	if active&contract.LRO2 != 0 {
		parts = append(parts, fmt.Sprintf("O2 low-low (limit %g %%)", prm.LRO2LoLoPct))
	}
	return fmt.Sprintf("LAST RESORT %s %s: %s", p.ID, p.Name, strings.Join(parts, ", "))
}

// lastResortConditions are the latched limits as condition alarms, raised
// at the PLC's trip time. Called with s.mu held, comms up.
func (s *Service) lastResortConditions(add func(alarms.Record)) {
	for i := range s.conf().Site.Points {
		p := &s.conf().Site.Points[i]
		tp := &s.tags.Point[p.Number-1]
		if tp.LRActive == 0 {
			continue
		}
		r := alarms.Record{ID: alarms.PointID(p.ID, "last-resort"), Kind: alarms.KindLastResort, Severity: alarms.Critical,
			Bank: p.Bank, Point: p.ID, Message: lrMessage(p, &s.tags.ParamActive.Point[p.Number-1], tp.LRActive)}
		if tp.LRTripUs != 0 {
			r.RaisedAt = plcTime(tp.LRTripUs)
			if s.lrBackfilled[p.ID] {
				r.Note = "tripped while the server wasn't watching; recorded from the PLC's state"
			}
		}
		add(r)
	}
}

// lastResortTrips records each trip the PLC reports that the app hasn't
// recorded yet: live, or (first look after a restart or comms loss) one
// that happened while the app wasn't watching. A trip that has already
// cleared is back-filled as a cleared, unacknowledged alarm, so it is
// seen. Called with s.mu held, comms up.
func (s *Service) lastResortTrips(firstLook bool) {
	for i := range s.conf().Site.Points {
		p := &s.conf().Site.Points[i]
		tp := &s.tags.Point[p.Number-1]
		if tp.LRTripUs == 0 || tp.LRTripUs <= s.lrSeen[p.ID] {
			continue
		}
		s.lrSeen[p.ID] = tp.LRTripUs
		trip := plcTime(tp.LRTripUs)
		prm := &s.tags.ParamActive.Point[p.Number-1]
		v := tp.LRTripValue
		msg := fmt.Sprintf("Last-resort limit tripped at %s (%s): %s; reading CO %.0f ppm, CH4 %.2f %%, O2 %.2f %%",
			p.ID, p.Name, watch.LRGasNames(tp.LRTripBits), v.COPpm, v.CH4Pct, v.O2Pct)
		s.lrBackfilled[p.ID] = firstLook
		if firstLook {
			msg += fmt.Sprintf(". Recorded from the PLC's state at %s: the server wasn't watching when it happened", s.clock().Format(time.RFC3339))
		}
		ev := historian.Event{Time: trip, Source: historian.SourcePLC, Kind: EventLastResort, Severity: historian.SeverityWarning,
			BankID: p.Bank, PointID: p.ID, Message: msg, Data: map[string]any{
				"point": p.ID, "trip_us": tp.LRTripUs, "gases": watch.LRGasNames(tp.LRTripBits), "trip_count": tp.LRTripCount,
				"co_ppm": v.COPpm, "ch4_pct": v.CH4Pct, "o2_pct": v.O2Pct, "backfilled": firstLook,
			}}
		s.writer.events(ev)
		s.hub.Publish(live.Message{Type: live.TypeEvent, Data: ev})
		if tp.LRActive == 0 { // tripped and cleared while unseen
			var cleared *time.Time
			if tp.LRClearUs >= tp.LRTripUs {
				c := plcTime(tp.LRClearUs)
				cleared = &c
			} else {
				c := s.clock()
				cleared = &c
			}
			r := alarms.Record{ID: alarms.PointID(p.ID, "last-resort"), Kind: alarms.KindLastResort, Severity: alarms.Critical,
				Bank: p.Bank, Point: p.ID, Condition: true, Message: lrMessage(p, prm, tp.LRTripBits) + " (cleared before the server saw it)",
				Note: "tripped and cleared while the server wasn't watching; recorded from the PLC's state"}
			s.applyTransitions(s.alarms.Backfill(r, trip, cleared))
		}
	}
}

// loadLRSeen recalls which trips have been recorded, from the events.
func (s *Service) loadLRSeen(ctx context.Context) {
	evs, err := s.store.Events(ctx, historian.EventQuery{Kind: EventLastResort, Limit: 1000})
	if err != nil {
		s.log.Error("loading last-resort events", "err", err)
		return
	}
	for _, e := range evs {
		pt, _ := e.Data["point"].(string)
		var us int64
		switch x := e.Data["trip_us"].(type) {
		case int64:
			us = x
		case float64:
			us = int64(x)
		case int:
			us = int64(x)
		}
		if pt != "" && us > s.lrSeen[pt] {
			s.lrSeen[pt] = us
		}
	}
}
