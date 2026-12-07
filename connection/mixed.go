package connection

import (
	"encoding/json"
	"strings"
	"time"

	wire "stratumproxy/protocol"
)

// A pool can start with ordinary rx/0 work and negotiate another dialect later.
// Only frames from the selected user pool may change this session's handling.
func (s *session) mixedPool() bool { return s.mixedJobs }

func (s *session) observeMixed(p *poolPeer) {
	if p != s.user || s.coin != "xmr" || s.mixedJobs {
		return
	}
	s.mixedJobs = true
	// Re-negotiate an existing unrestricted fee login as rx/0, without closing
	// the socket on miners still submitting work issued before the transition.
	if f := s.fee; f != nil && f.chargeLogin != nil && !fixedRXLogin(f.chargeLogin) {
		f.retireAfter = time.Now().Add(45 * time.Second)
	}
}

func nativeHello(res wire.Message) bool {
	return wire.JobID(res["job"], 0) == "" && wire.Text(res["algo"]) != "" &&
		(wire.Text(res["extra_nonce"]) != "" || wire.Text(res["extranonce1"]) != "" || res["extra_nonce2_size"] != nil)
}

func advertisesMixed(res wire.Message) bool {
	var algos []string
	if a := wire.Text(res["algo"]); a != "" && !strings.EqualFold(a, "rx/0") {
		return true
	}
	for _, key := range []string{"algo", "algos", "algorithms"} {
		if json.Unmarshal(res[key], &algos) == nil {
			for _, a := range algos {
				if a != "" && !strings.EqualFold(a, "rx/0") {
					return true
				}
			}
		}
	}
	return false
}

func mixedJob(m wire.Message) bool {
	if wire.JobID(m["params"], 0) == "" {
		return false
	}
	if m.Method() == "mining.notify" {
		return true
	}
	a := messageAlgo(m)
	return a != "" && !strings.EqualFold(a, "rx/0")
}

// Native jobs and miners negotiating several algorithms need their own pool
// dialogue. A shareable rx/0 login must explicitly limit itself to RandomX.
func fixedRXLogin(auth wire.Message) bool {
	params := wire.Object(auth["params"])
	var a []string
	if json.Unmarshal(params["algo"], &a) == nil && len(a) > 0 {
		return len(a) == 1 && a[0] == "rx/0"
	}
	perf := wire.Object(params["algo-perf"])
	var rate float64
	return len(perf) == 1 && json.Unmarshal(perf["rx/0"], &rate) == nil && rate > 0
}
