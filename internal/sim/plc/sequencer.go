package plc

import (
	"slices"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// seqState is a bank's position in its sampling sequence.
//
// Normal points (Priority 1) are sampled in SeqOrder, the base order. A
// priority point (Priority N ≥ 2) is sampled every N slots instead: it is
// due once N-1 other slots have passed since it was last sampled, and it is
// not also visited by the base order. Due priority points go first, most
// overdue first; a priority point never sampled yet is due at once. A point
// is never sampled twice in a row unless it is the only enabled point.
type seqState struct {
	lastBase   int32                     // SeqOrder of the last base-order pick; 0 = start of cycle
	slotsSince [contract.MaxPoints]int32 // slots since each point was last sampled
	sampled    [contract.MaxPoints]bool  // sampled at least once
	cycles     int32                     // completed passes through the base order
}

// enabledInOrder returns the bank's enabled points sorted by SeqOrder.
func enabledInOrder(prm *contract.Params, pts []int32) []int32 {
	var order []int32
	for _, n := range pts {
		if prm.Point[n-1].Enabled {
			order = append(order, n)
		}
	}
	slices.SortFunc(order, func(a, b int32) int {
		return int(prm.Point[a-1].SeqOrder - prm.Point[b-1].SeqOrder)
	})
	return order
}

// pick chooses the next point after current and advances s. It returns 0
// when the bank has no enabled points.
func (s *seqState) pick(prm *contract.Params, pts []int32, current int32) int32 {
	order := enabledInOrder(prm, pts)
	if len(order) == 0 {
		return 0
	}
	avoid := func(n int32) bool { return n == current && len(order) > 1 }

	priority := func(n int32) bool { return prm.Point[n-1].Priority >= 2 }
	overdue := func(n int32) int32 {
		if !s.sampled[n-1] {
			return 1 << 30
		}
		return s.slotsSince[n-1] - (prm.Point[n-1].Priority - 1)
	}

	// Most overdue due priority point, ties to the earlier SeqOrder.
	var chosen, fallback int32
	bestOver, fallbackOver := int32(-1), int32(-1<<31)
	for _, n := range order {
		if !priority(n) || avoid(n) {
			continue
		}
		over := overdue(n)
		if over > bestOver {
			chosen, bestOver = n, over
		}
		if over > fallbackOver {
			fallback, fallbackOver = n, over
		}
	}
	if bestOver < 0 {
		chosen = 0
	}

	// Otherwise the next normal point in the base order.
	base := slices.DeleteFunc(slices.Clone(order), priority)
	for tries := 0; chosen == 0 && len(base) > 0 && tries < 2; tries++ {
		i := slices.IndexFunc(base, func(n int32) bool { return prm.Point[n-1].SeqOrder > s.lastBase })
		if i < 0 {
			i = 0
			if s.lastBase != 0 {
				s.cycles++
			}
		}
		n := base[i]
		s.lastBase = prm.Point[n-1].SeqOrder
		if !avoid(n) || len(base) == 1 && fallback == 0 {
			chosen = n
		}
	}
	// Only priority points enabled and none due: take the most overdue.
	if chosen == 0 {
		chosen = fallback
	}
	if chosen == 0 { // the only enabled point is current
		chosen = order[0]
	}

	s.mark(chosen, pts)
	return chosen
}

// mark records a slot spent on point n.
func (s *seqState) mark(n int32, pts []int32) {
	for _, p := range pts {
		s.slotsSince[p-1]++
	}
	s.slotsSince[n-1] = 0
	s.sampled[n-1] = true
}

// preview returns the next k picks without changing s.
func (s seqState) preview(prm *contract.Params, pts []int32, current int32, k int) []int32 {
	out := make([]int32, 0, k)
	for range k {
		n := s.pick(prm, pts, current)
		if n == 0 {
			break
		}
		out = append(out, n)
		current = n
	}
	return out
}
