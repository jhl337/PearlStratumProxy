package connection

import (
	"math"
	"time"
)

// The operator fee is a budget of work time, not a quota of successful shares.
// A cycle is divided into roughly ten-minute slices and the budget is rotated
// inside them, so no connection leaves the user pool for long at a stretch.
type feePlan struct {
	seconds, operator int64
	slices            int64
	operatorSlices    int64
}

const (
	targetSliceSeconds = 600
	minWorkSeconds     = 15
)

// Carry fractional seconds across cycles rather than rounding up each slice.
// This is a function of the clock only: downtime never creates a fee debt.
func dueSeconds(cycleIndex int64, seconds float64) int64 {
	whole, fraction := math.Modf(seconds)
	return int64(whole) + int64(math.Floor(float64(cycleIndex+1)*fraction)) - int64(math.Floor(float64(cycleIndex)*fraction))
}

func newFeePlan(cycle time.Duration, cycleIndex int64, operator float64) feePlan {
	c := int64(cycle / time.Second)
	a := dueSeconds(cycleIndex, float64(c)*operator/100)
	n := (c + targetSliceSeconds - 1) / targetSliceSeconds
	// Leave user time on both sides of every fee interval, with headroom for
	// whole-second apportionment in uneven slices.
	if user := c - a; user/6 < n {
		n = user / 6
	}
	if n < 1 {
		n = 1
	}
	// A small budget is spread over fewer slices, at least minWorkSeconds each.
	m := a / minWorkSeconds
	if m < 1 {
		m = 1
	} else if m > n {
		m = n
	}
	return feePlan{seconds: c, operator: a, slices: n, operatorSlices: m}
}

// sec is a tick within the cycle; position is the connection's fraction of one
// slice (fixed point, 0..2^32-1). Prefix differences distribute integer
// remainders without dropping or duplicating seconds in uneven slices.
func (p feePlan) open(sec int64, position uint32) bool {
	n, m := p.slices, p.operatorSlices
	i := ((sec+1)*n - 1) / p.seconds
	start := i * p.seconds / n
	length := (i+1)*p.seconds/n - start
	first, next := (i*m+n-1)/n, ((i+1)*m+n-1)/n
	a := next*p.operator/m - first*p.operator/m
	if a <= 0 {
		return false
	}
	offset := (length * int64(position)) >> 32
	local := (sec - start + length - offset) % length
	return local < a
}

func (srv *PoolServer) cycle() time.Duration {
	if srv.Config.CycleSeconds > 0 {
		return time.Duration(srv.Config.CycleSeconds) * time.Second
	}
	return time.Hour
}

func (s *session) feeWindow(now time.Time) bool {
	elapsed := now.Sub(cycleOrigin)
	if elapsed < 0 { // Let the initial user jobs arrive before charging.
		return false
	}
	srv := s.Connection.PoolServer
	cycle := srv.cycle()
	phase := elapsed % cycle
	if !now.Before(s.planUntil) {
		s.plan = newFeePlan(cycle, int64(elapsed/cycle), srv.Config.FeeConfig.Pct)
		s.planUntil = now.Add(cycle - phase)
	}
	return s.plan.open(int64(phase/time.Second), s.feePosition)
}
