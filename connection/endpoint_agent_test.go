package connection

import (
	"bufio"
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"stratumproxy/config"
	wire "stratumproxy/protocol"
)

// Capture logins at the chosen address, after frame encoding and any subscribe replay.
func agentPool(t *testing.T, ua string) (config.Upstream, func() *bufio.Scanner) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { l.Close() })
	return config.Upstream{Address: l.Addr().String(), UserAgent: ua}, func() *bufio.Scanner {
		must(t, l.(*net.TCPListener).SetDeadline(time.Now().Add(3*time.Second)))
		c, err := l.Accept()
		must(t, err)
		t.Cleanup(func() { c.Close() })
		must(t, c.SetReadDeadline(time.Now().Add(3*time.Second)))
		return scanner(c)
	}
}

func expectLoginAgent(t *testing.T, sc *bufio.Scanner, want, login string, positional bool) {
	t.Helper()
	f, ok := scanFrame(sc)
	if positional {
		if !ok || f.Fields.Method() != "mining.subscribe" || wire.Text(wire.Field(f.Fields["params"], "", 0)) != want {
			t.Fatalf("subscribe wants %q, got %s", want, f.Bytes)
		}
		f, ok = scanFrame(sc)
	} else if ok && sourceAgent(f.Fields) != want {
		t.Fatalf("login wants agent %q, got %s", want, f.Bytes)
	}
	if !ok || wire.Login(f.Fields) != login {
		t.Fatalf("expected login %q, got %s", login, f.Bytes)
	}
}

func TestPerAddressAgentOnWire(t *testing.T) {
	for _, tc := range []struct {
		route, request string
		separateFee    bool
	}{
		{"xmr", `{"id":8,"method":"login","params":{"login":"acct","agent":"miner"}}`, false},
		{"prl", `{"id":8,"method":"mining.authorize","params":{"wallet":"acct","agent":"miner","type":"v2"}}`, false},
		{"positional", `{"id":8,"method":"mining.authorize","params":["acct","x"]}`, true},
		{"xtmrx", `{"id":8,"method":"login","params":{"login":"xtmrx:acct","agent":"miner"}}`, false},
		{"xtmrx-only", `{"id":8,"method":"login","params":{"login":"acct","pass":"x","agent":"XMRig/6","algo":["rx/0"]}}`, false},
		{"mo", `{"id":8,"method":"login","params":{"login":"mo:acct","agent":"miner"}}`, false},
	} {
		t.Run(tc.route, func(t *testing.T) {
			s, _ := fixture("")
			s.user = nil
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			s.ctx, s.events = ctx, make(chan event)
			cfg := s.Connection.PoolServer.Config
			cfg.Coin, cfg.UserAgent, cfg.FeeConfig.Wallet = "auto", "legacy/1", "fee"
			primary, mainWire := agentPool(t, "main/1")
			cfg.Upstream = primary
			userWire, feeWire, userUA, feeUA := mainWire, mainWire, "main/1", "main/1"
			switch tc.route {
			case "prl", "positional":
				cfg.PRLUpstream, userWire = agentPool(t, "pearl/1")
				feeWire, userUA, feeUA = userWire, "pearl/1", "pearl/1"
			case "xtmrx", "xtmrx-only":
				cfg.XTMRXUpstream, userWire = agentPool(t, "")
				feeWire, userUA, feeUA = userWire, "legacy/1", "legacy/1"
				if tc.route == "xtmrx-only" {
					cfg.AutoRoutes = &config.AutoRoutes{XTMRX: true} // Saved XMR address, disabled in the UI.
				}
			}
			if tc.separateFee {
				cfg.Coin, cfg.Upstream = "prl", cfg.PRLUpstream
				cfg.FeeConfig.Upstream, feeWire = agentPool(t, "fees/1")
				feeUA = "fees/1"
			}
			m := frame(tc.request)
			must(t, s.fromMinerFrame(m, wire.Frame{Fields: m, Bytes: []byte(tc.request)}))
			defer s.user.conn.Close()
			expectLoginAgent(t, userWire(), userUA, "acct", tc.route == "positional")
			u := s.feeTarget
			s.fee = newPeer("fee", u)
			s.beginCharge(s.fee, u)
			select {
			case e := <-s.events:
				must(t, e.err)
				defer e.opened.Close()
				must(t, s.feeOpened(s.fee, e.opened))
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			expectLoginAgent(t, feeWire(), feeUA, "fee", tc.route == "positional")
		})
	}
}

func TestWarmProfileEndpointAgent(t *testing.T) {
	user, userWire := agentPool(t, "site/1")
	fee, feeWire := agentPool(t, "fees/2")
	ctx, cancel := context.WithCancel(context.Background())
	srv := &PoolServer{Context: ctx, Wg: &sync.WaitGroup{}, Config: &config.Pool{Coin: "xmr", Upstream: user,
		WarmProfiles: []config.WarmProfile{{Coin: "xmr", Params: map[string]interface{}{"login": "acct", "agent": "old"}}},
		FeeConfig:    config.FeeState{Pct: 5, Wallet: "fee", Upstream: fee}}}
	defer func() { cancel(); srv.Wg.Wait() }()
	srv.startWarmProfiles()
	expectLoginAgent(t, userWire(), "site/1", "acct", false)
	expectLoginAgent(t, feeWire(), "fees/2", "fee", false)
}

func TestInheritMinerAgent(t *testing.T) {
	// An address that inherits forwards the miner's own announcement, for its
	// login and for the fee login cloned from it, even if an override was saved.
	s, _ := fixture("")
	s.user = nil
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.ctx, s.events = ctx, make(chan event)
	cfg := s.Connection.PoolServer.Config
	cfg.Coin, cfg.UserAgent, cfg.FeeConfig.Wallet = "auto", "legacy/1", "fee"
	primary, poolWire := agentPool(t, "main/1")
	primary.InheritAgent = true
	cfg.Upstream = primary
	request := `{"id":8,"method":"login","params":{"login":"acct","agent":"miner"}}`
	m := frame(request)
	must(t, s.fromMinerFrame(m, wire.Frame{Fields: m, Bytes: []byte(request)}))
	defer s.user.conn.Close()
	expectLoginAgent(t, poolWire(), "miner", "acct", false)
	s.fee = newPeer("fee", s.feeTarget)
	s.beginCharge(s.fee, s.feeTarget)
	select {
	case e := <-s.events:
		must(t, e.err)
		defer e.opened.Close()
		must(t, s.feeOpened(s.fee, e.opened))
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	expectLoginAgent(t, poolWire(), "miner", "fee", false)
}

func TestInheritPositionalAuthorize(t *testing.T) {
	// A positional Pearl authorize carries no agent: nothing is announced for it.
	s, _ := fixture("")
	s.user = nil
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.ctx, s.events = ctx, make(chan event)
	pearl, poolWire := agentPool(t, "pearl/1")
	pearl.InheritAgent = true
	cfg := s.Connection.PoolServer.Config
	cfg.Coin, cfg.PRLUpstream = "auto", pearl
	const request = `{"id":8,"method":"mining.authorize","params":["acct","x"]}`
	m := frame(request)
	must(t, s.fromMinerFrame(m, wire.Frame{Fields: m, Bytes: []byte(request)}))
	defer s.user.conn.Close()
	f, ok := scanFrame(poolWire())
	if !ok || f.Fields.Method() != "mining.authorize" || wire.Login(f.Fields) != "acct" || sourceAgent(f.Fields) != "" {
		t.Fatalf("positional authorize should pass through alone, got %s", f.Bytes)
	}
}

func TestWarmProfileInheritsAgent(t *testing.T) {
	// Resident logins have no miner: the profile's own agent is what gets forwarded.
	user, userWire := agentPool(t, "site/1")
	user.InheritAgent = true
	ctx, cancel := context.WithCancel(context.Background())
	srv := &PoolServer{Context: ctx, Wg: &sync.WaitGroup{}, Config: &config.Pool{Coin: "xmr", Upstream: user,
		WarmProfiles: []config.WarmProfile{{Coin: "xmr", Params: map[string]interface{}{"login": "acct", "agent": "profile/9"}}}}}
	defer func() { cancel(); srv.Wg.Wait() }()
	srv.startWarmProfiles()
	expectLoginAgent(t, userWire(), "profile/9", "acct", false)
}

func expectSubscribeAgent(t *testing.T, sc *bufio.Scanner, want string) {
	t.Helper()
	f, ok := scanFrame(sc)
	if !ok || f.Fields.Method() != "mining.subscribe" || wire.Text(wire.Field(f.Fields["params"], "", 0)) != want {
		t.Fatalf("subscribe wants agent %q, got %s", want, f.Bytes)
	}
}

func TestInheritAgentRoutes(t *testing.T) {
	// Every main route forwards the miner's announcement when its address
	// inherits, including a subscribe sent before the login. A separate fee
	// address always announces its own agent, even if a file sets the flag.
	login := `{"id":8,"method":"login","params":{"login":"acct","agent":"miner"}}`
	subscribe := `{"id":7,"method":"mining.subscribe","params":["miner"]}`
	for _, tc := range []struct {
		name, request, subscribe string
		assign                   func(cfg *config.Pool, user, fee config.Upstream)
	}{
		{"xmr", login, "", func(c *config.Pool, u, f config.Upstream) { c.Upstream, c.FeeConfig.Upstream = u, f }},
		{"prl", `{"id":8,"method":"mining.authorize","params":{"wallet":"acct","agent":"miner","type":"v2"}}`, subscribe, func(c *config.Pool, u, f config.Upstream) {
			c.PRLUpstream, c.FeeConfig.PRLUpstream = u, f
		}},
		{"xtmrx", `{"id":8,"method":"login","params":{"login":"xtmrx:acct","agent":"miner"}}`, "", func(c *config.Pool, u, f config.Upstream) {
			c.XTMRXUpstream, c.FeeConfig.XTMRXUpstream = u, f
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := fixture("")
			s.user = nil
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			s.ctx, s.events = ctx, make(chan event)
			cfg := s.Connection.PoolServer.Config
			cfg.Coin, cfg.UserAgent, cfg.FeeConfig.Wallet = "auto", "legacy/1", "fee"
			user, userWire := agentPool(t, "main/1")
			user.InheritAgent = true
			fee, feeWire := agentPool(t, "fees/1")
			fee.InheritAgent = true // A fee address ignores this flag.
			tc.assign(cfg, user, fee)
			send := func(raw string) {
				m := frame(raw)
				must(t, s.fromMinerFrame(m, wire.Frame{Fields: m, Bytes: []byte(raw)}))
			}
			if tc.subscribe != "" {
				send(tc.subscribe)
			}
			send(tc.request)
			defer s.user.conn.Close()
			// A prelude subscribe and the login travel on one connection; read both.
			userSC := userWire()
			if tc.subscribe != "" {
				expectSubscribeAgent(t, userSC, "miner")
			}
			expectLoginAgent(t, userSC, "miner", "acct", false)
			s.fee = newPeer("fee", s.feeTarget)
			s.beginCharge(s.fee, s.feeTarget)
			select {
			case e := <-s.events:
				must(t, e.err)
				defer e.opened.Close()
				must(t, s.feeOpened(s.fee, e.opened))
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			feeSC := feeWire()
			if tc.subscribe != "" {
				expectSubscribeAgent(t, feeSC, "fees/1")
			}
			expectLoginAgent(t, feeSC, "fees/1", "fee", false)
		})
	}
}

func TestFeeAddressNeverInheritsMinerAgent(t *testing.T) {
	// The mixed case is closed at the source: a main address that inherits next
	// to a fee address with no agent at all still announces the listener agent.
	s, _ := fixture("")
	s.user = nil
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.ctx, s.events = ctx, make(chan event)
	cfg := s.Connection.PoolServer.Config
	cfg.Coin, cfg.UserAgent, cfg.FeeConfig.Wallet = "xmr", "legacy/1", "fee"
	user, userWire := agentPool(t, "")
	user.InheritAgent = true
	fee, feeWire := agentPool(t, "")
	fee.InheritAgent = true
	cfg.Upstream, cfg.FeeConfig.Upstream = user, fee
	request := `{"id":8,"method":"login","params":{"login":"acct","agent":"miner"}}`
	m := frame(request)
	must(t, s.fromMinerFrame(m, wire.Frame{Fields: m, Bytes: []byte(request)}))
	defer s.user.conn.Close()
	expectLoginAgent(t, userWire(), "miner", "acct", false)
	s.fee = newPeer("fee", s.feeTarget)
	s.beginCharge(s.fee, s.feeTarget)
	select {
	case e := <-s.events:
		must(t, e.err)
		defer e.opened.Close()
		must(t, s.feeOpened(s.fee, e.opened))
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	expectLoginAgent(t, feeWire(), "legacy/1", "fee", false)
}
