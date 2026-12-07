package connection

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"stratumproxy/config"
)

func TestObservedRates(t *testing.T) {
	now := time.Unix(18000, 0)
	h := &observedRates{}
	values := func(at time.Time) Hashrates { r := make(Hashrates); h.sumInto(r, at); return r }
	for _, raw := range []string{`{}`, `{"hashrate":null}`, `{"hs":-1}`, `{"hs":"1000"}`, `{"hashrate":1e999}`} {
		r := pendingRPC{at: now}
		r.readPearlReport(frame(`{"params":` + raw + `}`))
		h.accepted("prl", r, now)
	}
	if got := values(now).String(); got != "暂无数据" {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		raw string
		at  time.Time
	}{{`{"hs":1000}`, now}, {`{"hashrate":0,"hs":123}`, now.Add(time.Second)}, {`{"hs":5000}`, now}} {
		r := pendingRPC{at: tc.at}
		r.readPearlReport(frame(`{"params":` + tc.raw + `}`))
		h.accepted("prl", r, now.Add(time.Second))
	}
	if got := values(now.Add(time.Second)).String(); got != "pearlhash · 0 H/s" {
		t.Fatal(got)
	}
	// Difficulty belongs to the submitted job, including when replies follow an algorithm switch.
	for _, tc := range []struct {
		algo string
		work uint64
	}{{"rx/0", 900000}, {"cn-heavy/xhv", 900}} {
		h.accepted("xmr", pendingRPC{targetWork: true, method: "submit", algo: tc.algo, difficulty: tc.work}, now)
	}
	r := values(now.Add(time.Second))
	if len(r) != 3 || r["rx/0"] != 1000 || r["cn-heavy/xhv"] != 1 {
		t.Fatal(r)
	}
	if got := values(now.Add(15*time.Minute + time.Second)); len(got) != 0 {
		t.Fatal("expired samples", got)
	}
	if got := HashrateFormat(1.0 / 900); got == "0 H/s" {
		t.Fatal("lost sub-H/s work")
	}
}

func TestObservedJobReceipts(t *testing.T) {
	s, down := fixture("xmr")
	u := s.user
	must(t, s.fromMiner(frame(`{"id":1,"method":"login","params":{"login":"w.r"}}`)))
	must(t, s.fromPool(u, frame(`{"id":1,"result":{"id":"U","job":{"job_id":"one","algo":"rx/0","target":"ffff0000"}}}`)))
	down.pop(t)
	must(t, s.fromMiner(frame(`{"id":2,"method":"submit","params":{"job_id":"one"}}`)))
	must(t, s.fromPool(u, frame(`{"id":2,"result":false,"error":[21,"stale",null]}`)))
	if r, _ := s.worker.ReadRates(time.Now()); len(r) != 0 {
		t.Fatal("rejected share made a sample")
	}
	must(t, s.fromMiner(frame(`{"id":3,"method":"submit","params":{"job_id":"one"}}`)))
	must(t, s.fromPool(u, frame(`{"method":"job","params":{"job_id":"two","algo":"other","target":"ffffffff"}}`)))
	must(t, s.fromPool(u, frame(`{"id":3,"result":{"status":"OK"}}`)))
	if r, online := s.worker.ReadRates(time.Now()); !online || len(r) != 1 || r["rx/0"] != 65537.0/900 {
		t.Fatal(r, online)
	}
	s.worker.DownstreamClients.Remove(s.DownstreamClient)
	if r, online := s.worker.ReadRates(time.Now()); online || len(r) != 0 {
		t.Fatal("disconnected miner", r)
	}
}

func TestObservedUpstreamRoutes(t *testing.T) {
	ep := config.Upstream{Address: "127.0.0.1:1"}
	srv := &PoolServer{Config: &config.Pool{Coin: "auto", Upstream: ep, PRLUpstream: ep}}
	ctx := context.Background()
	first, other := srv.upstreams.link(ctx, "user", "xmr"), srv.upstreams.link(ctx, "user", "xmr")
	first.connected()
	other.connected()
	first.end(net.ErrClosed)
	srv.upstreams.link(ctx, "fee/owner", "prl").end(net.ErrClosed)
	v := srv.UpstreamStatuses()
	if len(v) != 2 || v[0].State != "已连接" || v[0].LastError == "" || v[1].State != "尚未连接" {
		t.Fatal(v)
	}
	other.end(nil)
	if srv.UpstreamStatuses()[0].State != "已断开" {
		t.Fatal("clean close")
	}
	b, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Reserve an ephemeral port then close it so a real dial fails locally.
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	ep.Address = l.Addr().String()
	l.Close()
	s, _ := fixture("prl")
	s.Connection.PoolServer = srv
	srv.Config.PRLUpstream = ep
	_, err = s.openUp(b, "user", "prl", ep, nil, false)
	v = srv.UpstreamStatuses()
	if err == nil || v[1].State != "连接失败" || !strings.Contains(v[1].LastError, ep.Address) {
		t.Fatal(err, v)
	}
}
