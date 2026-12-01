package plc

import (
	"slices"

	"github.com/timallfrey/tbs-sim/internal/contract"
)

// seqState is a bank's position in its sampling sequence.
//
// Points are sampled in SeqOrder (the base order). A point with Priority
// N ≥ 2 is additionally due once N-1 other slots have passed since it was
// last sampled; due priority points go first, most overdue first. A point is
// never sampled twice in a row unless it is the only enabled point.
type seqState struct {
	lastBase   int32                     // SeqOrder of the last base-order pick; 0 = start of cycle
	slotsSince [contract.MaxPoints]int32 // slots since each point was last sampled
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

	// Most overdue priority point, ties to the earlier SeqOrder.
	var chosen int32
	bestOver := int32(-1)
	for _, n := range order {
		pp := &prm.Point[n-1]
		if pp.Priority < 2 || avoid(n) {
			continue
		}
		if over := s.slotsSince[n-1] - (pp.Priority - 1); over > bestOver {
			chosen, bestOver = n, over
		}
	}
	if bestOver < 0 {
		chosen = 0
	}

	// Otherwise the next point in the base order.
	for tries := 0; chosen == 0 && tries < 2; tries++ {
		i := slices.IndexFunc(order, func(n int32) bool { return prm.Point[n-1].SeqOrder > s.lastBase })
		if i < 0 {
			i = 0
			if s.lastBase != 0 {
				s.cycles++
			}
		}
		n := order[i]
		s.lastBase = prm.Point[n-1].SeqOrder
		if !avoid(n) {
			chosen = n
		}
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
