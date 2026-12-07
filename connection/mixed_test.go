package connection

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"stratumproxy/config"
	wire "stratumproxy/protocol"
)

func TestRelaySameAlgorithmDifferentUpstreams(t *testing.T) {
	cfg := &config.Pool{Coin: "auto", Upstream: config.Upstream{Address: "xmr:1"}, XTMRXUpstream: config.Upstream{Address: "tari:1"}}
	for _, tc := range []struct{ login, coin, address, fee, user string }{
		{"a.rig", "xmr", "xmr:1", "xmr:1", "a.rig"}, {"xtmrx:a.rig", "xtmrx", "tari:1", "tari:1", "a.rig"}, {"mixed:a", "xmr", "xmr:1", "xmr:1", "a"}, {"mo:a", "xmr", "xmr:1", "xmr:1", "a"},
	} {
		m := frame(`{"id":1,"method":"login","params":{"login":"","algo":["rx/0","ghostrider"],"algo-perf":{"ghostrider":3000},"pass":"worker~ghostrider"}}`)
		m["params"] = wire.SetField(m["params"], "login", -1, wire.Raw(tc.login))
		r, out, err := selectRoute(cfg, m)
		must(t, err)
		if r.Coin != tc.coin || r.User.Address != tc.address || r.Fee.Address != tc.fee || wire.Login(out) != tc.user || string(wire.Field(out["params"], "algo-perf", -1)) != `{"ghostrider":3000}` || wire.Text(wire.Field(out["params"], "pass", -1)) != "worker~ghostrider" {
			t.Fatal(tc, r, out)
		}
	}
	cfg.XTMRXUpstream = config.Upstream{}
	_, _, err := selectRoute(cfg, frame(`{"method":"login","params":{"login":"xtmrx:a"}}`))
	if err == nil {
		t.Fatal("disabled Tari route silently routed to XMR")
	}
}

func TestAutoRXLoginAlongsidePearl(t *testing.T) {
	cfg := &config.Pool{Coin: "auto", PRLUpstream: config.Upstream{Address: "pearl:1"}, XTMRXUpstream: config.Upstream{Address: "tari:1"}}
	plain := frame(`{"method":"login","params":{"login":"acct"}}`)
	if r, _, err := selectRoute(cfg, plain); err != nil || r.Coin != "xtmrx" || r.User != cfg.XTMRXUpstream {
		t.Fatalf("unprefixed RX login with Pearl also enabled: %+v, %v", r, err)
	}
	if _, _, err := selectRoute(cfg, frame(`{"method":"login","params":{"login":"mo:acct"}}`)); err == nil {
		t.Fatal("explicit XMR selector must not be redirected to Tari")
	}
	cfg.AutoRoutes = &config.AutoRoutes{PRL: true}
	if _, _, err := selectRoute(cfg, plain); err == nil {
		t.Fatal("RX login must not be sent to a Pearl-only listener")
	}
}

func TestAutoFeesByInlet(t *testing.T) {
	user := config.Upstream{Address: "primary.example:1234"}
	cfg := &config.Pool{Coin: "auto", Upstream: user, PRLUpstream: config.Upstream{Address: "pearl:1"}, XTMRXUpstream: config.Upstream{Address: "tari:1"},
		FeeConfig: config.FeeState{Upstream: config.Upstream{Address: "main:2", UserAgent: "main"}, PRLUpstream: config.Upstream{Address: "prl:2", Proxy: "proxy:3"}, XTMRXUpstream: config.Upstream{Address: "xtm:2"}}}
	for _, tc := range []struct {
		request, profile string
		user, fee        config.Upstream
	}{
		{`{"method":"login","params":{"login":"acct"}}`, "xmr", user, cfg.FeeConfig.Upstream},
		{`{"method":"login","params":{"login":"mo:acct"}}`, "moneroocean", user, cfg.FeeConfig.Upstream},
		{`{"method":"login","params":{"login":"xtmrx:acct"}}`, "xtmrx", cfg.XTMRXUpstream, cfg.FeeConfig.XTMRXUpstream},
		{`{"method":"mining.authorize","params":{"wallet":"acct"}}`, "prl", cfg.PRLUpstream, cfg.FeeConfig.PRLUpstream},
	} {
		r, _, err := selectRoute(cfg, frame(tc.request))
		if err != nil || r.User != tc.user || r.Fee != tc.fee || r != cfg.ResolveRoute(tc.profile) {
			t.Fatalf("%s: got %+v, %v", tc.profile, r, err)
		}
	}
	cfg.FeeConfig.Upstream = config.Upstream{}
	if got := cfg.ResolveRoute("moneroocean").Fee; got != user {
		t.Fatalf("legacy profile did not use the primary XMR fallback: %+v", got)
	}
}

func TestXMRLegacySelectorOnPrimary(t *testing.T) {
	primary := config.Upstream{Address: "127.0.0.1:20004", Tls: true, Fingerprint: strings.Repeat("ab", 32)}
	for _, mode := range []string{"xmr", "auto"} {
		cfg := &config.Pool{Coin: mode, Upstream: primary}
		for _, login := range []string{"wallet", "mo:wallet", "moneroocean:wallet"} {
			m := frame(`{"method":"login","params":{"algo":["rx/0"],"algo-perf":{"rx/0":123}}}`)
			m["params"] = wire.SetField(m["params"], "login", -1, wire.Raw(login))
			r, out, err := selectRoute(cfg, m)
			if err != nil || r.Coin != "xmr" || r.User != primary || wire.Login(out) != "wallet" {
				t.Fatal(mode, login, r, err)
			}
		}
	}
}

func TestRelayNativeDuringFeeWindow(t *testing.T) {
	s, down := fixture("xmr")
	u := s.user
	must(t, s.fromMiner(frame(`{"id":1,"method":"login","params":{"login":"wallet","algo":["rx/0","ghostrider"]}}`)))
	u.conn.(*recorded).pop(t)
	// MO can acknowledge immediately, with extranonce and no embedded job.
	must(t, s.fromPool(u, frame(`{"id":1,"result":{"id":"U","algo":"ghostrider","extra_nonce":"a1","extra_nonce2_size":4,"extensions":["submit-result"]},"error":null}`)))
	if !s.ready || !s.mixedPool() || wire.Object(down.pop(t)["result"])["job"] != nil {
		t.Fatal("native login replaced by synthetic job")
	}
	must(t, s.fromPool(u, frame(`{"algo":"ghostrider","method":"mining.notify","params":["shared","prev"]}`)))
	down.pop(t)
	f := newPeer("fee", config.Upstream{})
	f.conn = &recorded{}
	f.sid = wire.Raw("F")
	f.login = "other.worker"
	s.fee = f
	f.job = frame(`{"method":"job","params":{"job_id":"shared","algo":"rx/0","id":"F","seed_hash":"seed","target":"diff"}}`)
	must(t, s.switchTo(f))
	feeJob := down.pop(t)
	alias := wire.JobID(feeJob["params"], 0)
	if alias == "shared" || wire.Text(wire.Field(feeJob["params"], "id", -1)) != "U" {
		t.Fatal(feeJob)
	}
	// Different family, controls and job arrive from user while the fee miner is hashing.
	must(t, s.fromPool(u, frame(`{"algo":"flex","method":"mining.set_extranonce","params":["b2"]}`)))
	must(t, s.fromPool(u, frame(`{"algo":"flex","method":"mining.set_difficulty","params":[2]}`)))
	must(t, s.fromPool(u, frame(`{"algo":"flex","method":"mining.notify","params":["next","prev2"]}`)))
	if down.data.Len() != 0 {
		t.Fatal("inactive jobs interrupted fee route")
	}
	must(t, s.switchTo(u))
	for _, want := range []string{"mining.set_extranonce", "mining.set_difficulty", "mining.notify"} {
		got := down.pop(t)
		if got.Method() != want || wire.Text(got["algo"]) != "flex" {
			t.Fatal(got)
		}
	}
	must(t, s.fromMiner(frame(`{"id":21,"method":"mining.submit","params":["mo:wallet","shared","proof"],"result":"full-hash"}`)))
	must(t, s.fromMiner(frame(fmt.Sprintf(`{"id":22,"method":"submit","params":{"id":"U","job_id":%q,"nonce":"00","result":"rx-proof"}}`, alias))))
	userReq := u.conn.(*recorded).pop(t)
	feeReq := f.conn.(*recorded).pop(t)
	if wire.Text(wire.Field(userReq["params"], "worker", 0)) != "wallet" || wire.Text(userReq["result"]) != "full-hash" || wire.Text(wire.Field(feeReq["params"], "id", -1)) != "F" || wire.JobID(feeReq["params"], 1) != "shared" {
		t.Fatal(userReq, feeReq)
	}
	must(t, s.fromPool(f, frame(`{"id":1,"result":{"status":"OK"},"error":null}`)))
	must(t, s.fromPool(u, frame(`{"id":2,"result":true,"error":null}`)))
	if string(down.pop(t)["id"]) != "22" || string(down.pop(t)["id"]) != "21" || s.Connection.PoolServer.Accepted() != 2 || s.Connection.PoolServer.UserFeeShare != 1 {
		t.Fatal("lost mixed-family share ownership")
	}
}

func TestMixedAdaptationAfterFirstJob(t *testing.T) {
	for _, selector := range []string{"wallet", "mixed:wallet", "mo:wallet"} {
		t.Run(selector, func(t *testing.T) {
			primary := config.Upstream{Address: "pool.example:1"}
			cfg := &config.Pool{Coin: "auto", Upstream: primary, FeeConfig: config.FeeState{Upstream: config.Upstream{Address: "main-fee:1"}}}
			login := frame(`{"id":10,"method":"login","params":{"algo":["rx/0","ghostrider"],"algo-perf":{"rx/0":110,"ghostrider":250},"pass":"miner-only"}}`)
			login["params"] = wire.SetField(login["params"], "login", -1, wire.Raw(selector))
			r, login, err := selectRoute(cfg, login)
			must(t, err)
			s, down := fixture(r.Coin)
			s.endpoint, s.feeTarget = r.User, r.Fee
			s.Connection.PoolServer.Config = cfg
			must(t, s.fromMiner(login))
			s.user.conn.(*recorded).pop(t)
			must(t, s.fromPool(s.user, frame(`{"id":1,"result":{"id":"S","job":{"job_id":"j1","algo":"rx/0"},"extensions":["algo"]}}`)))
			down.pop(t)
			f := newPeer("fee", r.Fee)
			f.conn = &recorded{}
			s.fee = f
			must(t, s.fromPool(f, frame(`{"method":"job","params":{"job_id":"f","algo":"rx/graft"}}`)))
			if s.mixedPool() {
				t.Fatal("miner capabilities, rx/0 or fee job changed the user dialect")
			}
			if initial := s.chargeAuth(f); !fixedRXLogin(initial) || wire.Field(initial["params"], "algo-perf", -1) != nil {
				t.Fatal("cross-pool login copied private options before detection")
			}
			// An already open, unrestricted login (e.g. on the same endpoint).
			f.chargeLogin = s.auth.Clone()
			s.active = f
			must(t, s.fromPool(s.user, frame(`{"method":"job","params":{"job_id":"j2","algo":"ghostrider"}}`)))
			if !s.mixedPool() || s.active != s.user || wire.JobID(down.pop(t)["params"], 0) != "j2" || f.retireAfter.IsZero() {
				t.Fatal("did not transition on the user job")
			}
			want := cfg.FeeConfig.Upstream
			if s.endpoint != primary || s.feeTarget != want || !fixedRXLogin(s.chargeAuth(f)) || wire.Text(wire.Field(s.chargeAuth(f)["params"], "pass", -1)) == "miner-only" {
				t.Fatal("mixed transition changed endpoint or leaked user login")
			}
			must(t, s.fromPool(s.user, frame(`{"method":"job","params":{"job_id":"j3","algo":"rx/0"}}`)))
			if !s.mixedPool() || wire.JobID(down.pop(t)["params"], 0) != "j3" {
				t.Fatal("lost negotiated mode on return to RandomX")
			}
		})
	}
}

func TestNativeHandshakeWithoutBrand(t *testing.T) {
	for _, order := range []string{"ack-first", "notify-first"} {
		t.Run(order, func(t *testing.T) {
			s, down := fixture("xmr")
			u := s.user
			must(t, s.fromMiner(frame(`{"id":8,"method":"login","params":{"login":"wallet"}}`)))
			ack := frame(`{"id":1,"result":{"id":"S","status":"OK"}}`)
			job := frame(`{"method":"mining.notify","params":["j","prev"]}`)
			must(t, s.fromPool(u, frame(`{"method":"mining.set_extranonce","params":["a1",4]}`)))
			if order == "ack-first" {
				must(t, s.fromPool(u, ack))
				must(t, s.fromPool(u, job))
			} else {
				must(t, s.fromPool(u, job))
				must(t, s.fromPool(u, ack))
			}
			if !s.ready || !s.mixedPool() || wire.Object(down.pop(t)["result"])["job"] != nil || down.pop(t).Method() != "mining.set_extranonce" || down.pop(t).Method() != "mining.notify" || down.data.Len() != 0 {
				t.Fatal("lost original native reply or control sequence")
			}
		})
	}
}

func TestPoolTLSPin(t *testing.T) {
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	pin := fmt.Sprintf("%x", sha256.Sum256(srv.Certificate().Raw))
	for _, p := range []string{pin, fmt.Sprintf("%064x", 1), "not-a-pin"} {
		c, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), time.Second)
		must(t, err)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		tlsConn, err := verifyPoolTLS(ctx, c, "pinned.example", nil, p)
		cancel()
		if (err == nil) != (p == pin) {
			t.Fatalf("pin=%s: %v", p, err)
		}
		if tlsConn != nil {
			tlsConn.Close()
		}
	}
}

func TestRelayFeeLoginIsolation(t *testing.T) {
	for _, coin := range []string{"xmr", "xtmrx", "prl"} {
		t.Run(coin, func(t *testing.T) {
			s, _ := fixture(coin)
			s.observeMixed(s.user)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s.ctx = ctx
			s.Connection.PoolServer.Config.FeeConfig.Wallet = "fee.fixed"
			s.user.login = "other.userSuffix"
			s.auth = frame(`{"id":9,"method":"login","params":{"login":"other.userSuffix","rigid":"rig","pass":"private-pool-password","algo":["rx/0","ghostrider"]}}`)
			if coin == "prl" {
				s.auth = frame(`{"id":9,"method":"mining.authorize","params":{"wallet":"other.userSuffix","worker":"userSuffix","type":"v2","encoding":["zstd"]}}`)
			}
			client, peer := net.Pipe()
			defer client.Close()
			defer peer.Close()
			must(t, peer.SetDeadline(time.Now().Add(3*time.Second)))
			f := newPeer("fee", config.Upstream{})
			done := make(chan error, 1)
			go func() { done <- s.feeOpened(f, client) }()
			line, err := bufio.NewReader(peer).ReadString('\n')
			must(t, err)
			must(t, <-done)
			login := frame(line)
			params := wire.Object(login["params"])
			if wire.Login(login) != "fee.fixed" || f.login != "fee.fixed" {
				t.Fatal(login)
			}
			switch coin {
			case "xmr":
				if wire.Text(params["pass"]) != "x" || params["rigid"] != nil || string(params["algo"]) != `["rx/0"]` || wire.Text(wire.Field(s.auth["params"], "pass", -1)) != "private-pool-password" {
					t.Fatal(login)
				}
			case "xtmrx":
				if wire.Text(params["rigid"]) != "fixed" {
					t.Fatal(login)
				}
			case "prl":
				if wire.Text(params["worker"]) != "fixed" || string(params["encoding"]) != `["zstd"]` {
					t.Fatal(login)
				}
			}
		})
	}
}

func TestRelayMOUnadvertisedRXDoesNotTrapFee(t *testing.T) {
	s, down := fixture("xmr")
	s.observeMixed(s.user)
	s.ready = true
	s.Connection.PoolServer.Config.FeeConfig.Pct = 5
	s.user.job = frame(`{"method":"job","params":{"job_id":"j","algo":"ghostrider"}}`)
	s.active = newPeer("fee", config.Upstream{})
	for _, elapsed := range []time.Duration{10 * time.Second, 5 * time.Minute} {
		s.active = newPeer("fee", config.Upstream{})
		must(t, s.tick(cycleOrigin.Add(elapsed)))
		if s.active != s.user || down.pop(t).Method() != "job" {
			t.Fatal("no usable RX capability: should be on user route")
		}
	}
}

func TestFeeConnectionIsResident(t *testing.T) {
	for _, coin := range []string{"xmr", "prl", "xtmrx"} {
		s, _ := fixture(coin)
		s.ready = true
		s.Connection.PoolServer.Config.FeeConfig.Pct = 5
		// 窗口远未开始（周期起点后 90% 处），费用连接仍应建立。
		must(t, s.tick(cycleOrigin.Add(54*time.Minute)))
		if s.fee == nil {
			t.Fatal(coin, "fee connection not resident before window")
		}
	}
}

func TestFeeJobMustBeRXForMoneroOcean(t *testing.T) {
	s, down := fixture("xmr")
	s.observeMixed(s.user)
	s.ready = true
	s.user.job = frame(`{"method":"job","params":{"job_id":"user-gr","algo":"ghostrider"}}`)
	s.auth = frame(`{"id":1,"method":"login","params":{"login":"w","algo":["rx/0","ghostrider"]}}`)
	s.Connection.PoolServer.Config.FeeConfig.Pct = 5
	f := newPeer("fee", config.Upstream{})
	f.conn = &recorded{}
	f.authorized = true
	f.login = "fee.r"
	s.fee = f
	f.job = frame(`{"method":"job","params":{"job_id":"gr","algo":"rx/graft","id":"F"}}`)
	// 窗口打开但费用 job 不是 rx/0：继续用户路由。
	must(t, s.tick(cycleOrigin.Add(10*time.Second)))
	if s.active != s.user || down.data.Len() != 0 {
		t.Fatal("non-rx fee job must not be served")
	}
	f.job = frame(`{"method":"job","params":{"job_id":"rx","algo":"rx/0","id":"F"}}`)
	must(t, s.tick(cycleOrigin.Add(10*time.Second)))
	if s.active != f || down.pop(t).Method() != "job" {
		t.Fatal("rx/0 fee job should take over during window")
	}
	must(t, s.fromPool(f, frame(`{"method":"job","params":{"job_id":"invalid-update","algo":"rx/graft"}}`)))
	if s.active != s.user || wire.JobID(down.pop(t)["params"], 0) != "user-gr" || down.data.Len() != 0 {
		t.Fatal("active non-RX update did not restore the user's job immediately")
	}
}

func TestTargetToDifficultyMatchesXMRig(t *testing.T) {
	// XMRig: 4 字节 target 取小端 32 位，diff = 0xFFFFFFFF / t；8 字节同理用 64 位。
	for _, tc := range []struct {
		target string
		want   uint64
	}{{"f1290000", 0xFFFFFFFF / 0x29f1}, {"00000000", 0}, {"0f000000", 0xFFFFFFFF / 0xf}, {"0000000000000064", 0xFFFFFFFFFFFFFFFF / 0x6400000000000000}} {
		if got := targetToDifficulty(tc.target); got != tc.want {
			t.Fatalf("target %s: got %d want %d", tc.target, got, tc.want)
		}
	}
	if targetToDifficulty("zz") != 0 {
		t.Fatal("invalid target must yield 0")
	}
}

func TestFeePasswordMatchDifficulty(t *testing.T) {
	s, _ := fixture("xmr")
	s.user.job = frame(`{"method":"job","params":{"job_id":"j","target":"f1290000"}}`)
	cfg := config.FeeState{MatchDifficulty: true}
	if pass := s.feePassword(cfg); pass != fmt.Sprintf("d=%d", 0xFFFFFFFF/0x29f1) {
		t.Fatal("matched difficulty not requested:", pass)
	}
	// A saved difficulty preference is dormant while the password is in use.
	s.endpoint = config.Upstream{Address: "example.test:1"}
	s.feeTarget = s.endpoint
	s.auth = frame(`{"method":"login","params":{"login":"u","pass":"miner-password"}}`)
	for _, tc := range []struct{ mode, fixed, want string }{
		{"fixed", "pool-password", "pool-password"}, {"fixed", "", ""}, {"inherit", "", "miner-password"},
	} {
		if got := s.feePassword(config.FeeState{MatchDifficulty: true, PasswordMode: tc.mode, Password: tc.fixed}); got != tc.want {
			t.Errorf("%s (difficulty preference enabled): password changed", tc.mode)
		}
	}
	cfg.MatchDifficulty = false
	if pass := s.feePassword(cfg); pass != "x" {
		t.Fatal("default fee password:", pass)
	}
	s.user.job = nil
	if pass := s.feePassword(config.FeeState{MatchDifficulty: true}); pass != "x" {
		t.Fatal("no user difficulty should fall back:", pass)
	}
}

func TestDownstreamCamouflageAnswersHTTPProbes(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	srv := &PoolServer{Config: &config.Pool{}, WalletMinerDB: &sync.Map{}}
	srv.Config.Connection.Camouflage = config.CamouflageSettings{Enable: true, Redirect: "https://example.com"}
	go NewDownstreamClient(&PoolConn{Conn: server, PoolServer: srv})
	_, _ = client.Write([]byte("GET / HTTP/1.1\r\nHost: probe.example\r\nUser-Agent: curl/8\r\n\r\n"))
	reply, err := io.ReadAll(io.LimitReader(client, 4096))
	if err != nil && err != io.EOF {
		t.Fatal(err)
	}
	head := string(reply)
	if !strings.Contains(head, "HTTP/1.1 302 Found") || !strings.Contains(head, "Location: https://example.com") {
		t.Fatal(head)
	}
}

func TestDownstreamCamouflagePassesStratumThrough(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	srv := &PoolServer{Config: &config.Pool{}, WalletMinerDB: &sync.Map{}}
	srv.Config.Connection.Camouflage = config.CamouflageSettings{Enable: true}
	srv.Context = context.Background()
	srv.ResetDB()
	go NewDownstreamClient(&PoolConn{Conn: server, PoolServer: srv})
	// 首帧是 Stratum 登录，不是 HTTP：伪装层必须原样放行并保留字节。
	login := `{"id":1,"method":"login","params":{"login":"w.r","algo":["rx/0"]}}` + "\n"
	_, _ = client.Write([]byte(login))
	// Stratum 侧等待上游连接（不存在）从而超时关闭；此处只需验证前端没有回 HTTP。
	_ = client.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	reply, err := io.ReadAll(io.LimitReader(client, 4096))
	if err == nil && strings.HasPrefix(string(reply), "HTTP/") {
		t.Fatal("stratum login got an HTTP reply")
	}
}

func TestPoolTLSProfileHandshake(t *testing.T) {
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// 伪装 + 固定证书指纹（MoneroOcean 场景）：握手用 chrome ClientHello，身份按指纹校验。
	u := config.Upstream{Tls: true, TlsProfile: "chrome", Address: srv.Listener.Addr().String(), Fingerprint: fmt.Sprintf("%x", sha256.Sum256(srv.Certificate().Raw))}
	conn, err := dialPool(ctx, u)
	if err != nil {
		t.Fatal("utls chrome profile handshake failed:", err)
	}
	defer conn.Close()
	if v := tlsName(conn); v != "TLS1.3" && v != "TLS1.2" {
		t.Fatal(v)
	}
	// 伪装无固定指纹时仍走系统根校验：自签证书必须被拒。
	c, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), 2*time.Second)
	must(t, err)
	_, err = disguisePoolTLS(ctx, c, "example.com", config.Upstream{TlsProfile: "firefox"})
	var authErr x509.UnknownAuthorityError
	if !errors.As(err, &authErr) {
		t.Fatal("disguised handshake must still verify the chain:", err)
	}
	// 未知 profile 直接报配置错误。
	c, err = net.DialTimeout("tcp", srv.Listener.Addr().String(), 2*time.Second)
	must(t, err)
	if _, err = disguisePoolTLS(ctx, c, "example.com", config.Upstream{TlsProfile: "no-such-profile"}); err == nil || !strings.Contains(err.Error(), "unknown TLS profile") {
		t.Fatal(err)
	}
}

func TestPoolTLSVersionFloor(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS11, MaxVersion: tls.VersionTLS11}
	srv.StartTLS()
	defer srv.Close()
	u := config.Upstream{Tls: true, Address: srv.Listener.Addr().String(), Fingerprint: fmt.Sprintf("%x", sha256.Sum256(srv.Certificate().Raw))}
	for _, profile := range []string{"", "ios", "qq", "randomized"} {
		u.TlsProfile = profile
		if conn, err := dialPool(context.Background(), u); err == nil {
			conn.Close()
			t.Errorf("profile %q accepted TLS 1.1", profile)
		}
	}
}
