package connection

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"stratumproxy/config"
	wire "stratumproxy/protocol"
)

type recorded struct {
	net.Conn
	data bytes.Buffer
}

func (c *recorded) Write(b []byte) (int, error)      { return c.data.Write(b) }
func (c *recorded) SetWriteDeadline(time.Time) error { return nil }
func (c *recorded) RemoteAddr() net.Addr             { return &net.TCPAddr{Port: 1234} }
func (c *recorded) pop(t *testing.T) wire.Message {
	t.Helper()
	var m wire.Message
	if err := json.Unmarshal(c.data.Next(bytes.IndexByte(c.data.Bytes(), '\n')+1), &m); err != nil {
		t.Fatal(err)
	}
	return m
}
func frame(text string) wire.Message {
	var m wire.Message
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		panic(err)
	}
	return m
}
func (s *session) fromMiner(m wire.Message) error { return s.fromMinerFrame(m, wire.Frame{}) }
func (s *session) fromPool(p *poolPeer, m wire.Message) error {
	return s.fromPoolFrame(p, m, wire.Frame{})
}

func TestRelayPearlDuplex(t *testing.T) {
	s, down := fixture("prl")
	pool := s.user
	f := newPeer("fee", config.Upstream{})
	f.conn = &recorded{}
	s.fee = f
	q := `{"id":1,"method":"mining.hwinfo"}`
	request := frame(q)
	source := wire.Frame{Bytes: []byte(q), Fields: request}
	must(t, s.fromPoolFrame(pool, request, source))
	must(t, s.fromPoolFrame(f, request, source))
	userID := down.pop(t)["id"]
	feeID := down.pop(t)["id"]
	if string(userID) != "1" || string(feeID) == "1" {
		t.Fatal("peer calls share an id")
	}
	for _, id := range []json.RawMessage{feeID, userID} {
		must(t, s.fromMiner(wire.Message{"id": id, "result": wire.Raw(map[string]string{"system": "test"})}))
	}
	for _, p := range []*poolPeer{pool, f} {
		r := p.conn.(*recorded).pop(t)
		if string(r["id"]) != "1" || len(p.pending) != 0 {
			t.Fatal("reverse reply assigned new miner RPC id", r)
		}
	}
	const input = `{ "id" : 20, "result":true, "error":null, "encoding":"zstd" }`
	m := frame(input)
	pool.pending["20"] = pendingRPC{id: wire.Raw(1), method: "mining.authorize"}
	must(t, s.fromPoolFrame(pool, m, wire.Frame{Bytes: []byte(input), Fields: m}))
	want := strings.Replace(input, "20", "1", 1) + "\n"
	if down.data.String() != want || pool.encoding != "zstd" {
		t.Fatal("negotiation changed:", down.data.String())
	}
}
func fixture(coin string) (*session, *recorded) {
	down := &recorded{}
	srv := &PoolServer{Config: &config.Pool{}, WalletMinerDB: &sync.Map{}}
	u := newPeer("user", config.Upstream{})
	u.conn = &recorded{}
	return &session{DownstreamClient: &DownstreamClient{Connection: &PoolConn{down, srv}}, coin: coin, ctx: context.Background(), user: u, active: u, jobs: map[string]issuedJob{}, started: time.Now()}, down
}
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestRelayXMRLogin(t *testing.T) {
	for _, order := range []string{"inline", "notification-first", "notification-last", "refused"} {
		t.Run(order, func(t *testing.T) {
			s, down := fixture("xmr")
			u := s.user
			must(t, s.fromMiner(frame(`{"id":"miner-login","method":"login","params":{"login":"w.r","pass":"custom","algo-perf":{"rx/0":123.4}}}`)))
			sent := u.conn.(*recorded).pop(t)
			if string(wire.Field(sent["params"], "algo-perf", -1)) != `{"rx/0":123.4}` {
				t.Fatalf("lost negotiation: %s", sent["params"])
			}
			resp := frame(`{"id":1,"result":{"id":"pool-session","extensions":["keepalive"],"status":"OK"}}`)
			job := frame(`{"method":"job","params":{"job_id":"j","height":9007199254740993}}`)
			switch order {
			case "inline":
				v := wire.Object(resp["result"])
				v["job"] = job["params"]
				resp["result"] = wire.Raw(v)
				must(t, s.fromPool(u, resp))
			case "notification-first":
				must(t, s.fromPool(u, job))
				must(t, s.fromPool(u, resp))
			case "notification-last":
				must(t, s.fromPool(u, resp))
				if down.data.Len() != 0 {
					t.Fatal("empty job sent")
				}
				must(t, s.fromPool(u, job))
			case "refused":
				err := s.fromPool(u, frame(`{"id":1,"result":null,"error":{"code":-1,"message":"denied"}}`))
				m := down.pop(t)
				if err == nil || !m.Failed() || s.ready || string(m["id"]) != `"miner-login"` {
					t.Fatal(m, err)
				}
				return
			}
			got := down.pop(t)
			v := wire.Object(got["result"])
			if !s.ready || string(got["id"]) != `"miner-login"` || string(v["extensions"]) != `["keepalive"]` || string(wire.Object(v["job"])["height"]) != "9007199254740993" || s.jobs["j"].peer != u {
				t.Fatal(got)
			}
		})
	}
}

func TestRelayPRLReceipts(t *testing.T) {
	s, down := fixture("prl")
	u := s.user
	must(t, s.fromMiner(frame(`{"id":9,"method":"mining.authorize","params":{"wallet":"w.r","type":"v2"}}`)))
	notify := frame(`{"method":"mining.notify","params":{"job_id":"shared"}}`)
	must(t, s.fromPool(u, notify))
	if down.pop(t).Method() != "mining.notify" {
		t.Fatal("pre-auth notify lost")
	}
	must(t, s.fromPool(u, frame(`{"id":1,"result":true,"type":"v2"}`)))
	if string(down.pop(t)["type"]) != `"v2"` {
		t.Fatal("gzip negotiation lost")
	}
	f := newPeer("fee", config.Upstream{})
	f.conn = &recorded{}
	f.authorized = true
	f.job = notify
	f.login = "fee.r"
	s.fee = f
	must(t, s.switchTo(f))
	alias := wire.JobID(down.pop(t)["params"], 0)
	if alias == "shared" {
		t.Fatal("job id collision")
	}
	proof := strings.Repeat("ABCD", 20000)
	request := func(id, job string) wire.Message {
		return wire.Message{"id": wire.Raw(id), "method": wire.Raw("mining.submit"), "params": wire.Raw(map[string]string{"job_id": job, "worker": "w.r", "plain_proof": proof})}
	}
	// Both peers can use id 2. The older user job still belongs to the user after switching.
	f.next = 1
	must(t, s.fromMiner(request("late-user", "shared")))
	must(t, s.fromMiner(request("current-fee", alias)))
	if down.data.Len() != 0 || s.worker.TotalShare != 0 {
		t.Fatal("premature acknowledgement")
	}
	fmsg := f.conn.(*recorded).pop(t)
	params := wire.Object(fmsg["params"])
	if wire.Text(params["plain_proof"]) != proof || wire.Text(params["worker"]) != "fee.r" || wire.Text(params["job_id"]) != "shared" {
		t.Fatal("incorrect fee submit")
	}
	must(t, s.fromPool(f, frame(`{"id":2,"result":true,"error":null}`)))
	must(t, s.fromPool(u, frame(`{"id":2,"result":false,"error":[21,"stale",null]}`)))
	fee, user := down.pop(t), down.pop(t)
	srv := s.Connection.PoolServer
	if wire.Text(fee["id"]) != "current-fee" || wire.Text(user["id"]) != "late-user" || !user.Failed() || srv.GlobalShareStats != 1 || srv.UserFeeShare != 1 || srv.RejectedShares != 1 {
		t.Fatalf("receipt mismatch: %s / %s", fee, user)
	}
	must(t, s.fromMiner(request("timeout", "shared")))
	must(t, s.tick(time.Now().Add(time.Minute)))
	if !down.pop(t).Failed() || srv.UnconfirmedShares != 1 {
		t.Fatal("timeout")
	}
	must(t, s.fromPool(u, frame(`{"id":3,"result":true}`)))
	if srv.GlobalShareStats != 1 {
		t.Fatal("late result counted")
	}
}

func TestPoolTLSIdentity(t *testing.T) {
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	for _, tc := range []struct {
		host  string
		roots *x509.CertPool
		want  string
	}{{"example.com", roots, "ok"}, {"mismatch.invalid", roots, "name"}, {"example.com", x509.NewCertPool(), "chain"}} {
		t.Run(tc.want, func(t *testing.T) {
			c, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), 2*time.Second)
			must(t, err)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			v, err := verifyPoolTLS(ctx, c, tc.host, tc.roots, "")
			switch tc.want {
			case "ok":
				must(t, err)
				v.Close()
			case "name":
				var e x509.HostnameError
				if !errors.As(err, &e) {
					t.Fatal(err)
				}
			case "chain":
				var e x509.UnknownAuthorityError
				if !errors.As(err, &e) {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestFeeSliceBoundaries(t *testing.T) {
	p := newFeePlan(time.Hour, 0, 5)
	// Each ten-minute slice starts with thirty fee seconds for this connection.
	for _, tc := range []struct {
		sec  int64
		want bool
	}{{0, true}, {29, true}, {30, false}, {300, false}, {599, false}, {600, true}, {629, true}, {630, false}, {2999, false}, {3000, true}, {3029, true}, {3030, false}, {3599, false}} {
		if got := p.open(tc.sec, 0); got != tc.want {
			t.Fatalf("t=%d: open=%t", tc.sec, got)
		}
	}
	// A slot at the end of the slice holds the same thirty seconds across its boundary.
	for _, tc := range []struct {
		sec  int64
		want bool
	}{{569, false}, {599, true}, {628, true}, {629, false}} {
		if got := p.open(tc.sec, 0xffffffff); got != tc.want {
			t.Fatalf("t=%d at the last slot: open=%t", tc.sec, got)
		}
	}
}

func TestPoolTLSMissingCertificate(t *testing.T) {
	// Start must fail before attempting to listen, even when the requested bind is valid.
	cfg := &config.Pool{Name: "missing-cert"}
	cfg.Connection.Bind = "127.0.0.1:0"
	cfg.Connection.Tls.Enable = true
	cfg.Connection.Tls.Cert = filepath.Join("testdata", "intentionally-missing-cert.pem")
	cfg.Connection.Tls.Key = cfg.Connection.Tls.Cert
	srv := &PoolServer{Config: cfg, err: PoolStoppedErr, WalletMinerDB: &sync.Map{}}
	if err := srv.Start(); !errors.Is(err, os.ErrNotExist) || !errors.Is(srv.Err(), os.ErrNotExist) {
		t.Fatalf("missing keypair: Start=%v, state=%v", err, srv.Err())
	}
}

func TestRelayDisconnectAndSilentSubscribe(t *testing.T) {
	s, down := fixture("prl")
	p := s.user
	must(t, s.fromMiner(frame(`{"id":"sub","method":"mining.subscribe","params":[]}`)))
	must(t, s.fromMiner(frame(`{"id":"auth","method":"mining.authorize","params":{"wallet":"w.r"}}`)))
	must(t, s.fromPool(p, frame(`{"id":2,"result":true}`)))
	down.pop(t)
	must(t, s.tick(time.Now().Add(time.Minute)))
	if down.data.Len() != 0 {
		t.Fatal("unsolicited error for silent subscribe after authorization")
	}
	must(t, s.fromPool(p, frame(`{"method":"mining.notify","params":{"job_id":"j"}}`)))
	down.pop(t)
	must(t, s.fromMiner(frame(`{"id":"mine","method":"mining.submit","params":{"job_id":"j","plain_proof":"data"}}`)))
	s.abandon(p, "upstream disconnected")
	r := down.pop(t)
	if !r.Failed() || wire.Text(r["id"]) != "mine" || s.Connection.PoolServer.Unconfirmed() != 1 || s.Connection.PoolServer.Accepted() != 0 || s.Connection.PoolServer.Rejected() != 0 {
		t.Fatal(r)
	}
}
