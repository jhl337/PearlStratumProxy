package connection

import (
	"math"
	"testing"
	"time"

	"stratumproxy/config"
	wire "stratumproxy/protocol"
)

// Drive only the clock and the slot allocator. No listeners, miners or pool sockets.
func TestFeePlanPoolContinuity(t *testing.T) {
	srv := &PoolServer{Config: &config.Pool{FeeConfig: config.FeeState{Pct: 5}}}
	worker := &WorkerMiner{PoolServer: srv} // all ten downstreams even have the same name
	connect := func() *session {
		s := &session{worker: worker, coin: "xmr", DownstreamClient: &DownstreamClient{Connection: &PoolConn{PoolServer: srv}}}
		s.feePosition = takeFeePosition(worker)
		return s
	}
	var sessions [10]*session
	for i := range sessions {
		sessions[i] = connect()
	}
	old := sessions[4].feePosition
	releaseFeePosition(worker, old)
	sessions[4] = connect()
	if sessions[4].feePosition != old {
		t.Fatal("reconnect moved the worker's fee windows")
	}
	if sessions[0].feeWindow(cycleOrigin.Add(-time.Second)) {
		t.Fatal("charged during startup grace period")
	}
	var counts [10]int
	var streak [10]int
	minUser, longest := len(sessions), 0
	for sec := 0; sec < 3600; sec++ {
		user := len(sessions)
		for i, s := range sessions {
			if s.feeWindow(cycleOrigin.Add(time.Duration(sec) * time.Second)) {
				counts[i]++
				user--
				streak[i]++
				if streak[i] > longest {
					longest = streak[i]
				}
			} else {
				streak[i] = 0
			}
			if sec%600 == 599 {
				if counts[i] != 30 {
					t.Fatalf("connection %d: %d fee seconds in a ten-minute slice, want 30", i, counts[i])
				}
				counts[i] = 0
			}
		}
		if user < minUser {
			minUser = user
		}
	}
	if minUser < 8 || longest != 30 {
		t.Fatalf("min on user work=%d/10, longest individual fee interval=%ds", minUser, longest)
	}
	t.Logf("5%%, 1 hour: 570/600 user seconds per connection in every slice; minimum %d/10 connections on user work; longest individual fee interval %ds", minUser, longest)
}

func TestFeePlanExactBudget(t *testing.T) {
	for _, tc := range []struct {
		seconds, cycles int64
		operator        float64
	}{{3601, 16, 1.5}, {3611, 20, 0.15}, {101, 50, 90}, {100, 80, 0.125}, {3600, 3, 0}, {86400, 2, 20}} {
		for _, pos := range []uint32{0, 0x9e3779b9, 0xffffffff} {
			var open int64
			for cycle := int64(0); cycle < tc.cycles; cycle++ {
				p := newFeePlan(time.Duration(tc.seconds)*time.Second, cycle, tc.operator)
				var inCycle int64
				for sec := int64(0); sec < tc.seconds; sec++ {
					if p.open(sec, pos) {
						open++
						inCycle++
					}
				}
				if tc.operator < 100 && inCycle >= tc.seconds {
					t.Fatalf("%+v: no user time left in cycle %d", tc, cycle)
				}
			}
			base := float64(tc.seconds*tc.cycles) / 100 * tc.operator
			if math.Abs(float64(open)-base) >= 1.000001 {
				t.Fatalf("budget drift: %+v, pos=%x, got %d want %.3f", tc, pos, open, base)
			}
		}
	}
}

func TestFeeJobContinuity(t *testing.T) {
	s := &session{coin: "xmr", user: &poolPeer{}, fee: &poolPeer{}}
	job := func(p *poolPeer, seed string) {
		p.rememberJob(wire.Message{"method": wire.Raw("job"), "params": wire.Raw(map[string]string{"job_id": "task", "algo": "rx/0", "seed_hash": seed})}, wire.Frame{})
	}
	job(s.fee, "ab")
	for _, tc := range []struct {
		seed string
		want bool
	}{{"no-user-job", false}, {"cd", false}, {"AB", true}, {"", true}} {
		if tc.seed != "no-user-job" {
			job(s.user, tc.seed)
		}
		if s.compatibleFeeJob() != tc.want {
			t.Fatal("wrong fee fallback for", tc.seed)
		}
	}
}
