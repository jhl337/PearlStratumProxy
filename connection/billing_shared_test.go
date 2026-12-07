package connection

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"stratumproxy/config"
	wire "stratumproxy/protocol"
)

func TestSharedPoolTwoMiners(t *testing.T) {
	for _, coin := range []string{"xmr", "prl"} {
		t.Run(coin, func(t *testing.T) {
			lis, err := net.Listen("tcp4", "127.0.0.1:0")
			must(t, err)
			defer lis.Close()
			s, _ := fixture(coin)
			srv := s.Connection.PoolServer
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			srv.Context = ctx
			srv.Wg = &sync.WaitGroup{}
			defer func() { cancel(); srv.Wg.Wait() }()
			ep := config.Upstream{Address: lis.Addr().String()}
			srv.Config.Coin, srv.Config.Upstream = coin, ep
			poolRequests := make(chan wire.Message, 3)
			secondAck := make(chan struct{})
			go func() {
				c, e := lis.Accept()
				if e != nil {
					return
				}
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				sc := scanner(c)
				f, ok := scanFrame(sc)
				if !ok {
					return
				}
				poolRequests <- f.Fields
				job := wire.Message{"job_id": wire.Raw("work"), "algo": wire.Raw("rx/0"), "blob": wire.Raw(strings.Repeat("00", 84)), "target": wire.Raw("ffff0000")}
				if coin == "prl" {
					_ = writeFrame(c, frame(`{"id":1,"result":true,"error":null,"encoding":"zstd"}`), wire.Frame{})
					_ = writeFrame(c, frame(`{"method":"mining.notify","params":{"job_id":"work","header":"ab","cert_version":3}}`), wire.Frame{})
				} else {
					_ = writeFrame(c, wire.Message{"id": wire.Raw(1), "result": wire.Raw(wire.Message{"id": wire.Raw("S"), "job": wire.Raw(job)})}, wire.Frame{})
				}
				var ids []json.RawMessage
				for i := 0; i < 2; i++ {
					f, ok = scanFrame(sc)
					if !ok {
						return
					}
					ids = append(ids, f.Fields["id"])
					poolRequests <- f.Fields
				}
				<-secondAck
				for i := 1; i >= 0; i-- {
					m := wire.Message{"id": ids[i], "result": wire.Raw(map[string]string{"status": "OK"}), "error": wire.Raw(nil)}
					if coin == "prl" {
						m["result"] = wire.Raw(true)
					}
					if i == 0 {
						m["error"] = wire.Raw([]interface{}{21, "stale", nil})
						m["result"] = wire.Raw(false)
					}
					_ = writeFrame(c, m, wire.Frame{})
				}
				for {
					f, ok = scanFrame(sc)
					if !ok {
						return
					}
					if f.Fields.Method() == "keepalived" {
						_ = writeFrame(c, wire.Message{"id": f.Fields["id"], "result": wire.Raw("still connected")}, wire.Frame{})
					}
				}
			}()
			method := "login"
			if coin == "prl" {
				method = "mining.authorize"
			}
			var clients []net.Conn
			var scans []func() wire.Message
			var nonces []string
			for i := 0; i < 2; i++ {
				params := map[string]interface{}{"login": fmt.Sprintf("acct.rig%d", i), "agent": "UA", "pass": "x", "algo": []string{"rx/0"}}
				if coin == "prl" {
					params = map[string]interface{}{"wallet": fmt.Sprintf("acct.rig%d", i), "agent": "UA", "type": "v2", "encoding": []string{"zstd"}}
				}
				login := wire.Message{"id": wire.Raw(9), "method": wire.Raw(method), "params": wire.Raw(params)}
				c, e := s.openUp(ctx, "user", coin, ep, login, true)
				must(t, e)
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(4 * time.Second))
				clients = append(clients, c)
				sc := scanner(c)
				next := func() wire.Message {
					f, ok := scanFrame(sc)
					if !ok {
						t.Fatal("missing lease reply", sc.Err())
					}
					return f.Fields
				}
				scans = append(scans, next)
				must(t, writeFrame(c, login, wire.Frame{}))
				ack := next()
				if string(ack["id"]) != "9" {
					t.Fatal(ack)
				}
				if coin == "prl" {
					if wire.Text(ack["encoding"]) != "zstd" || next().Method() != "mining.notify" {
						t.Fatal("lost negotiation or job")
					}
				} else {
					blob := wire.Text(wire.Field(wire.Object(ack["result"])["job"], "blob", -1))
					nonces = append(nonces, "000000"+blob[84:86])
				}
			}
			if coin == "xmr" && nonces[0] == nonces[1] {
				t.Fatal("overlapping work")
			}
			<-poolRequests
			var actual []string
			for i, c := range clients {
				m := frame(`{"id":17,"method":"mining.submit","params":{"job_id":"work","worker":"acct.other"}}`)
				if coin == "xmr" {
					m = wire.Message{"id": wire.Raw(17), "method": wire.Raw("submit"), "params": wire.Raw(map[string]string{"job_id": "work", "nonce": nonces[i]})}
				}
				must(t, writeFrame(c, m, wire.Frame{}))
				select {
				case req := <-poolRequests:
					actual = append(actual, string(req["id"]))
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			if actual[0] == actual[1] {
				t.Fatal("shared upstream reused RPC ID")
			}
			close(secondAck)
			for i, next := range scans {
				ack := next()
				if string(ack["id"]) != "17" || ack.Failed() != (i == 0) {
					t.Fatal("response went to wrong miner", i, ack)
				}
				p := newPeer("user", ep)
				p.conn = clients[i]
				if physicalID(p, "17") != actual[i] {
					t.Fatal("lost physical submit ID")
				}
			}
			clients[0].Close()
			must(t, writeFrame(clients[1], frame(`{"id":18,"method":"keepalived"}`), wire.Frame{}))
			if ack := scans[1](); string(ack["id"]) != "18" || wire.Text(ack["result"]) != "still connected" {
				t.Fatal("surviving miner lost its physical upstream", ack)
			}
			srv.hubs.Lock()
			resident := len(srv.hubs.resident)
			srv.hubs.Unlock()
			if resident != 1 {
				t.Fatal("expected one resident login", resident)
			}
			clients[1].Close()
			if st := srv.UpstreamStatuses()[0]; st.State != "已连接" || len(*srv.GetOnlineWorker()) != 0 {
				t.Fatal("resident physical connection without local miners", st)
			}
		})
	}
}

func TestOperatorFeeLedger(t *testing.T) {
	// A share accepted for the operator's fee wallet counts in the pool total
	// and in the fee ledger; a user share counts in the total only.
	s, down := fixture("xmr")
	s.auth = frame(`{"id":1,"method":"login","params":{"login":"user.rig","agent":"miner","pass":"user-only"}}`)
	s.user.login = "user.rig"
	s.ready = true
	s.register()
	srv := s.Connection.PoolServer
	srv.Config.UserAgent = "proxy/1"
	srv.Config.FeeConfig = config.FeeState{Wallet: "fee.rig", PasswordMode: "fixed", Password: "fee-secret"}
	f := newPeer("fee", s.feeTarget)
	f.conn = &recorded{}
	s.fee = f
	auth := s.chargeAuth(f)
	if wire.Login(auth) != "fee.rig" || sourceAgent(auth) != "proxy/1" || strings.Contains(string(auth["params"]), "user-only") {
		t.Fatal("fee login must use the fee wallet, the fee password and the configured agent:", auth)
	}
	f.pending["4"] = pendingRPC{id: wire.Raw("client"), method: "submit", job: "f"}
	must(t, s.fromPool(f, frame(`{"id":4,"result":{"status":"OK"},"error":null}`)))
	if wire.Text(down.pop(t)["id"]) != "client" || srv.Accepted() != 1 || srv.FeeAccepted() != 1 {
		t.Fatal("fee share was not counted in both ledgers")
	}
	s.user.pending["5"] = pendingRPC{id: wire.Raw("client"), method: "submit", job: "u"}
	must(t, s.fromPool(s.user, frame(`{"id":5,"result":{"status":"OK"},"error":null}`)))
	down.pop(t)
	if srv.Accepted() != 2 || srv.FeeAccepted() != 1 {
		t.Fatal("a user share changed the fee ledger")
	}
}

func TestRecoveredSessionKeepsMinerToken(t *testing.T) {
	s, down := fixture("xmr")
	old := s.user
	must(t, s.fromMiner(frame(`{"id":1,"method":"login","params":{"login":"user"}}`)))
	must(t, s.fromPool(old, frame(`{"id":1,"result":{"id":"OLD","job":{"id":"OLD","job_id":"j"}}}`)))
	down.pop(t)
	must(t, s.fromMiner(frame(`{"id":2,"method":"submit","params":{"id":"OLD","job_id":"j"}}`)))
	a, b := net.Pipe()
	old.conn = a
	defer b.Close()
	if !s.resetUser(net.ErrClosed) {
		t.Fatal("did not start recovery")
	}
	if unconfirmed := down.pop(t); !unconfirmed.Failed() || string(unconfirmed["id"]) != "2" || s.Connection.PoolServer.Unconfirmed() != 1 {
		t.Fatal("lost pending share")
	}
	s.user.conn = &recorded{}
	s.user.pending["1"] = pendingRPC{id: wire.Raw(1), method: "login"}
	must(t, s.fromPool(s.user, frame(`{"id":1,"result":{"id":"NEW","job":{"id":"NEW","job_id":"j"}}}`)))
	job := down.pop(t)
	alias := wire.JobID(job["params"], 0)
	if s.recovery != nil || job.Method() != "job" || wire.Text(wire.Field(job["params"], "id", -1)) != "OLD" || alias == "j" {
		t.Fatal("changed downstream login or reused stale job", job)
	}
	must(t, s.fromMiner(frame(`{"id":3,"method":"submit","params":{"id":"OLD","job_id":"j"}}`)))
	if !down.pop(t).Failed() {
		t.Fatal("accepted old job on new connection")
	}
	must(t, s.fromMiner(wire.Message{"id": wire.Raw(4), "method": wire.Raw("submit"), "params": wire.Raw(map[string]string{"id": "OLD", "job_id": alias})}))
	req := s.user.conn.(*recorded).pop(t)
	if wire.Text(wire.Field(req["params"], "id", -1)) != "NEW" || wire.JobID(req["params"], 0) != "j" {
		t.Fatal("submit did not use recovered credentials", req)
	}
}

func TestFeePasswordFormsAndUA(t *testing.T) {
	s, _ := fixture("prl")
	s.endpoint = config.Upstream{Address: "p:1", Tls: true}
	s.Connection.PoolServer.Config.Upstream = s.endpoint
	s.user.login = "user.rig"
	s.Connection.PoolServer.Config.FeeConfig = config.FeeState{Wallet: "fee.rig", PasswordMode: "inherit"}
	p := newPeer("fee", s.endpoint)
	for _, params := range []string{`["user.rig","orig"]`, `{"wallet":"user.rig","password":"orig","type":"v2"}`, `{"wallet":"user.rig","pass":"orig","password":"orig"}`} {
		s.auth = frame(`{"id":9,"method":"mining.authorize","params":` + params + `}`)
		cfg := &s.Connection.PoolServer.Config.FeeConfig
		cfg.PasswordMode = "inherit"
		cfg.Upstream = config.Upstream{}
		s.feeTarget = s.Connection.PoolServer.Config.ResolveRoute("prl").Fee
		if !strings.Contains(string(s.chargeAuth(p)["params"]), `"orig"`) {
			t.Fatal("same endpoint did not preserve credential")
		}
		cfg.Upstream = config.Upstream{Address: "q:2", Tls: true}
		s.feeTarget = s.Connection.PoolServer.Config.ResolveRoute("prl").Fee
		if strings.Contains(string(s.chargeAuth(p)["params"]), "orig") {
			t.Fatal("credential crossed endpoints")
		}
		cfg.PasswordMode = "fixed"
		cfg.Password = "private-fee"
		out := string(s.chargeAuth(p)["params"])
		if strings.Contains(out, "orig") || !strings.Contains(out, "private-fee") {
			t.Fatal("wrong independent credential")
		}
	}
	q := withAgent(frame(`{"method":"mining.subscribe","params":["original","token"]}`), "proxy")
	if string(q["params"]) != `["proxy","token"]` || sourceAgent(withAgent(frame(`{"method":"login","params":{"agent":"original"}}`), "proxy")) != "proxy" {
		t.Fatal("agent override")
	}
}

func TestSlowPrefaceDoesNotHoldAccept(t *testing.T) {
	srv := &PoolServer{Config: &config.Pool{}, WalletMinerDB: &sync.Map{}}
	srv.Config.Connection.Camouflage.Enable = true
	ctx, cancel := context.WithCancel(context.Background())
	srv.Context = ctx
	srv.ResetDB()
	defer func() { cancel(); srv.Wg.Wait() }()
	slots := make(chan struct{}, 2)
	slow, a := net.Pipe()
	defer slow.Close()
	fast, b := net.Pipe()
	defer fast.Close()
	srv.acceptClient(a, slots)
	srv.acceptClient(b, slots)
	_ = fast.SetDeadline(time.Now().Add(time.Second))
	_, err := fast.Write([]byte("GET / HTTP/1.1\r\nHost: localhost\r\n\r\n"))
	must(t, err)
	buf := make([]byte, 128)
	n, e := fast.Read(buf)
	must(t, e)
	if !strings.HasPrefix(string(buf[:n]), "HTTP/1.1 200") {
		t.Fatal("unrelated client did not get served")
	}
}
