package connection

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	wire "stratumproxy/protocol"
)

const rateMinutes = 15

// Per downstream socket: workers with the same label can have several live
// connections. A re-login must not inherit an old socket's last report.
type observedRates struct {
	sync.Mutex
	reportAt time.Time
	report   float64
	work     [rateMinutes]struct {
		minute int64
		sums   Hashrates
	}
}

func (r *pendingRPC) readPearlReport(m wire.Message) {
	params := wire.Object(m["params"])
	for _, raw := range []json.RawMessage{params["hashrate"], params["hs"], m["hs"]} {
		var n *float64
		if len(raw) == 0 || json.Unmarshal(raw, &n) != nil || n == nil {
			continue
		}
		// Billing historically selects the first nonzero field. The dashboard
		// accepts an explicit zero and never substitutes a second alias for it.
		if r.reported == 0 {
			r.reported = *n
		}
		if r.observedReport == nil && *n >= 0 {
			r.observedReport = n
		}
	}
}

func (h *observedRates) accepted(coin string, r pendingRPC, now time.Time) {
	h.Lock()
	defer h.Unlock()
	if coin == "prl" {
		// Replies may arrive out of order. Keep the newest submit's reading.
		if r.observedReport != nil && !r.at.Before(h.reportAt) {
			h.reportAt, h.report = r.at, *r.observedReport
		}
		return
	}
	if !r.targetWork || r.method != "submit" || r.difficulty == 0 || r.algo == "" || len(r.algo) > 64 {
		return
	}
	minute := now.Unix() / 60
	b := &h.work[minute%rateMinutes]
	if b.minute != minute || b.sums == nil {
		b.minute, b.sums = minute, make(Hashrates)
	}
	algo := strings.ToLower(r.algo)
	if _, ok := b.sums[algo]; ok || len(b.sums) < 32 {
		b.sums[algo] += float64(r.difficulty)
	}
}

func (h *observedRates) sumInto(out Hashrates, now time.Time) {
	h.Lock()
	defer h.Unlock()
	if !h.reportAt.IsZero() && now.Sub(h.reportAt) < rateMinutes*time.Minute {
		out["pearlhash"] += h.report
	}
	minute := now.Unix() / 60
	for _, b := range h.work {
		if minute-b.minute >= 0 && minute-b.minute < rateMinutes {
			for algo, work := range b.sums {
				out[algo] += work / (rateMinutes * 60)
			}
		}
	}
}
