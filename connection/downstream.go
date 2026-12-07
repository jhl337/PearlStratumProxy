package connection

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	utls "github.com/refraction-networking/utls"
	"stratumproxy/config"
	"stratumproxy/internal/console"
	wire "stratumproxy/protocol"
)

type DownstreamClient struct {
	Connection *PoolConn
	cancel     context.CancelFunc
	rates      observedRates
}

func (d *DownstreamClient) Shutdown() { d.cancel(); d.Connection.Conn.Close() }

type pendingRPC struct {
	id                json.RawMessage
	method, job, algo string
	difficulty        uint64
	reported          float64
	observedReport    *float64
	targetWork        bool
	silent            bool
	at                time.Time
}

func (p pendingRPC) share() bool { return p.method == "submit" || p.method == "mining.submit" }
func (p pendingRPC) auth() bool  { return p.method == "login" || p.method == "mining.authorize" }

type poolPeer struct {
	label                  string
	conn                   net.Conn
	address                string
	next                   int64
	pending                map[string]pendingRPC
	sid                    json.RawMessage
	login                  string
	authorized             bool
	job, waitingLogin      wire.Message
	jobSeed                string
	chargeLogin            wire.Message
	authType               string
	encoding               string
	jobFrame, loginFrame   wire.Frame
	waitUntil, retireAfter time.Time
	controls               []wire.Frame
	link                   *upstreamLink
}
type event struct {
	from   *poolPeer
	msg    wire.Message
	frame  wire.Frame
	err    error
	opened net.Conn
}
type issuedJob struct {
	peer       *poolPeer
	original   string
	algo       string
	difficulty uint64
	targetWork bool
}
type poolCall struct {
	peer *poolPeer
	id   json.RawMessage
	at   time.Time
}
type session struct {
	*DownstreamClient
	ctx               context.Context
	events            chan event
	coin              string
	mixedJobs         bool
	endpoint          config.Upstream
	feeTarget         config.Upstream
	user, fee, active *poolPeer
	feePosition       uint32
	plan              feePlan
	planUntil         time.Time
	counted           bool
	nicehash          bool
	minerSID          json.RawMessage
	recovery          *userRecovery
	canShare          bool
	retry             time.Time
	ready             bool
	started           time.Time
	auth              wire.Message
	prelude           []wire.Message
	worker            *WorkerMiner
	jobs              map[string]issuedJob
	order             []string
	serial            uint64
	poolCalls         map[string]poolCall
}

func NewDownstreamClient(c *PoolConn) *DownstreamClient {
	if cfg := c.PoolServer.Config.Connection.Camouflage; cfg.Enable {
		conn, consumed := applyCamouflage(c.Conn, cfg)
		if consumed {
			// 已按网页应答并关闭；没有 Stratum 会话要开。
			return &DownstreamClient{Connection: &PoolConn{Conn: conn, PoolServer: c.PoolServer}, cancel: func() {}}
		}
		c.Conn = conn
	}
	ctx, cancel := context.WithCancel(c.PoolServer.Context)
	d := &DownstreamClient{Connection: c, cancel: cancel}
	s := &session{DownstreamClient: d, ctx: ctx, events: make(chan event), jobs: make(map[string]issuedJob), started: time.Now()}
	wg := c.PoolServer.Wg
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer PanicHandler()
		defer s.close()
		if err := s.run(); err != nil && ctx.Err() == nil && !errors.Is(err, io.EOF) {
			console.Session.Warnf("连接异常结束：%v · session=%s coin=%s", err, c.Conn.RemoteAddr(), s.coin)
		}
	}()
	return d
}

func (s *session) close() {
	s.Shutdown()
	if s.counted {
		releaseFeePosition(s.worker, s.feePosition)
		s.counted = false
	}
	for _, p := range []*poolPeer{s.user, s.fee} {
		if p != nil {
			p.link.end(nil)
			s.abandon(p, "session closed")
			if p.conn != nil {
				p.conn.Close()
			}
		}
	}
	if s.worker != nil {
		s.worker.DownstreamClients.Remove(s.DownstreamClient)
	}
}
func (s *session) emit(e event) bool {
	select {
	case s.events <- e:
		return true
	case <-s.ctx.Done():
		return false
	}
}
func (s *session) read(c net.Conn, p *poolPeer) {
	scan := bufio.NewScanner(c)
	scan.Buffer(make([]byte, 8192), 16*1024*1024)
	for scan.Scan() {
		var m wire.Message
		if err := json.Unmarshal(scan.Bytes(), &m); err != nil || m == nil {
			s.emit(event{from: p, err: errors.New("invalid Stratum frame")})
			return
		}
		if !s.emit(event{from: p, msg: m, frame: wire.Frame{Bytes: append([]byte(nil), scan.Bytes()...), Fields: m}}) {
			return
		}
	}
	err := scan.Err()
	if err == nil {
		err = io.EOF
	}
	s.emit(event{from: p, err: err})
}
func writeFrame(c net.Conn, m wire.Message, frame wire.Frame) error {
	if err := c.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	b, err := frame.Encode(m)
	if err != nil {
		return err
	}
	_, err = c.Write(append(b[:len(b):len(b)], '\n'))
	return err
}
func (s *session) down(m wire.Message) error { return writeFrame(s.Connection.Conn, m, wire.Frame{}) }
func (s *session) localError(id json.RawMessage, reason string) error {
	if len(id) == 0 {
		return nil
	}
	m := wire.Message{"id": id, "result": wire.Raw(false), "error": wire.Raw([]interface{}{20, reason, nil})}
	if s.coin != "prl" {
		m["jsonrpc"] = wire.Raw("2.0")
		m["result"] = wire.Raw(nil)
		m["error"] = wire.Raw(map[string]interface{}{"code": -1, "message": reason})
	}
	return s.down(m)
}

func (s *session) run() error {
	go s.read(s.Connection.Conn, nil)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return nil
		case now := <-ticker.C:
			if err := s.tick(now); err != nil {
				return err
			}
		case e := <-s.events:
			if e.from != nil && e.from != s.user && e.from != s.fee {
				if e.opened != nil {
					e.opened.Close()
				}
				continue
			}
			var err error
			switch {
			case e.err != nil:
				if e.from != nil && e.from == s.user {
					if s.resetUser(e.err) {
						continue
					}
					s.abandon(e.from, "upstream disconnected")
				}
				err = e.err
			case e.opened != nil:
				if e.from == s.user {
					err = s.reopenUser(e.opened)
				} else {
					err = s.feeOpened(e.from, e.opened)
				}
			case e.from == nil:
				err = s.fromMinerFrame(e.msg, e.frame)
			default:
				err = s.fromPoolFrame(e.from, e.msg, e.frame)
			}
			if err != nil {
				if e.from != nil && e.from != s.user {
					if fail := s.loseCharge(e.from, err); fail != nil {
						return fail
					}
					continue
				}
				return err
			}
		}
	}
}
func newPeer(label string, u config.Upstream) *poolPeer {
	return &poolPeer{label: label, address: u.Address, pending: make(map[string]pendingRPC)}
}

func (p *poolPeer) rememberJob(m wire.Message, frame wire.Frame) {
	p.job, p.jobFrame, p.jobSeed = m.Clone(), frame, ""
	if m.Method() == "job" {
		var job struct {
			Seed string `json:"seed_hash"`
		}
		if json.Unmarshal(m["params"], &job) == nil {
			p.jobSeed = job.Seed
		}
	}
}
func tlsName(c net.Conn) string {
	var version uint16
	switch t := c.(type) {
	case *sharedView:
		return t.transport
	case *tls.Conn:
		version = t.ConnectionState().Version
	case *utls.UConn:
		version = t.ConnectionState().Version
	case *peekedConn:
		// 伪装探测留下的包装；底层连接才是真实的下游传输。
		return tlsName(t.Conn)
	default:
		return "TCP"
	}
	switch version {
	case tls.VersionTLS13:
		return "TLS1.3"
	case tls.VersionTLS12:
		return "TLS1.2"
	}
	return "TCP"
}
func (s *session) fromMinerFrame(m wire.Message, frame wire.Frame) error {
	method := m.Method()
	if s.user == nil && method == "login" {
		s.canShare = strings.Contains(strings.ToLower(sourceAgent(m)), "xmrig")
	}
	if s.user == nil && method == "mining.authorize" {
		s.canShare = wire.Text(wire.Field(m["params"], "type", -1)) == "v2"
	}
	if method == "" {
		key := string(m["id"])
		call, ok := s.poolCalls[key]
		if !ok {
			return nil
		}
		delete(s.poolCalls, key)
		if call.peer.conn == nil {
			return nil
		}
		out := m.Clone()
		out["id"] = call.id
		return writeFrame(call.peer.conn, out, frame)
	}
	cfg := s.Connection.PoolServer.Config
	if s.user == nil {
		route, login, err := selectRoute(cfg, m)
		if err != nil {
			_ = s.localError(m["id"], err.Error())
			return err
		}
		s.coin, s.endpoint, s.feeTarget, m = route.Coin, route.User, route.Fee, login
	}
	if (method == "login" || method == "mining.authorize" || method == "mining.subscribe") && cfg.OverridesAgent(s.endpoint) {
		m = withAgent(m, cfg.AgentFor(s.endpoint))
	}
	if s.user == nil {
		p := newPeer("user", s.endpoint)
		c, err := s.openUp(s.ctx, "user", s.coin, s.endpoint, m, s.canShare)
		if err != nil {
			_ = s.localError(m["id"], "upstream connection failed")
			return err
		}
		p.conn = c
		s.monitorDirect(p)
		// Position two is the password, not an agent. Announce the UA in subscribe
		// for addresses that impose one; an inheriting address has nothing to add.
		if method == "mining.authorize" && wire.Object(m["params"]) == nil && cfg.OverridesAgent(s.endpoint) {
			sub := wire.Message{"method": wire.Raw("mining.subscribe"), "params": wire.Raw([]string{cfg.AgentFor(s.endpoint)}), "id": wire.Raw(0)}
			s.prelude = append(s.prelude, sub.Clone())
			if err = s.send(p, sub, pendingRPC{id: sub["id"], method: sub.Method(), silent: true, at: time.Now()}); err != nil {
				c.Close()
				return err
			}
		}
		s.user = p
		s.active = p
		go s.read(c, p)
	}
	p := s.user
	req := pendingRPC{id: m["id"], method: method, at: time.Now()}
	if s.recovery != nil && !req.share() {
		return s.localError(req.id, "user pool reconnecting")
	}
	out := m.Clone()
	switch {
	case req.auth():
		if len(req.id) == 0 || string(req.id) == "null" {
			return errors.New("missing login request id")
		}
		if s.auth != nil {
			return s.localError(req.id, "already logged in")
		}
		s.auth = m.Clone()
		p.login = wire.Login(m)
	case req.share():
		if len(req.id) == 0 || string(req.id) == "null" {
			return errors.New("missing submit request id")
		}
		if !s.ready {
			return s.localError(req.id, "not authorized")
		}
		key := wire.JobID(m["params"], 1)
		j, ok := s.jobs[key]
		if !ok || j.peer.conn == nil {
			return s.localError(req.id, "unknown or expired job")
		}
		p = j.peer
		if v, ok := p.conn.(*sharedView); ok && v.partition != 0 && method == "submit" {
			nonce := wire.Text(wire.Field(m["params"], "nonce", -1))
			if len(nonce) != 8 || !strings.EqualFold(nonce[6:], fmt.Sprintf("%02x", v.partition)) {
				return s.localError(req.id, "nonce outside assigned worker range")
			}
		}
		req.job, req.algo = j.original, j.algo
		req.difficulty = j.difficulty
		req.targetWork = j.targetWork
		if s.coin == "prl" {
			req.readPearlReport(m)
		}
		params := m["params"]
		if key != j.original {
			params = wire.SetField(params, "job_id", 1, wire.Raw(j.original))
		}
		if method == "submit" {
			params = wire.SetField(params, "id", -1, p.sid)
		} else if s.mixedPool() {
			// Native submits may carry the downstream route prefix.
			params = wire.SetField(params, "worker", 0, wire.Raw(p.login))
		} else if p != s.user && wire.Field(params, "worker", 0) != nil {
			params = wire.SetField(params, "worker", 0, wire.Raw(p.login))
		}
		out["params"] = params
	case s.auth == nil:
		if len(s.prelude) >= 8 {
			return errors.New("too many pre-auth requests")
		}
		s.prelude = append(s.prelude, m.Clone())
	default:
		if method == "keepalived" && p.sid != nil && wire.Field(out["params"], "id", -1) != nil {
			out["params"] = wire.SetField(out["params"], "id", -1, p.sid)
		}
		if _, shared := p.conn.(*sharedView); shared && method != "keepalived" && method != "mining.ping" {
			return s.localError(req.id, "method is not available on a shared pool session")
		}
	}
	err := s.sendFrame(p, out, req, frame)
	if err != nil && p != s.user {
		return s.loseCharge(p, err)
	}
	if err != nil && p == s.user && s.resetUser(err) {
		return nil
	}
	return err
}
func (s *session) send(p *poolPeer, m wire.Message, r pendingRPC) error {
	return s.sendFrame(p, m, r, wire.Frame{})
}
func (s *session) sendFrame(p *poolPeer, m wire.Message, r pendingRPC, frame wire.Frame) error {
	if len(r.id) != 0 && string(r.id) != "null" {
		if len(p.pending) >= 256 {
			return errors.New("too many pending requests")
		}
		p.next++
		k := strconv.FormatInt(p.next, 10)
		p.pending[k] = r
		m["id"] = json.RawMessage(k)
	}
	err := writeFrame(p.conn, m, frame)
	if err != nil {
		p.link.end(err)
	}
	return err
}

func (s *session) register() {
	if s.worker != nil {
		return
	}
	login := strings.SplitN(s.user.login, ".", 2)
	name := ""
	if len(login) > 1 {
		name = login[1]
	} else if v := wire.Text(wire.Field(s.auth["params"], "worker", -1)); v != "" {
		name = v
	}
	srv := s.Connection.PoolServer
	w, _ := srv.WalletMinerDB.LoadOrStore(login[0], &WalletMiner{Wallet: login[0], Clients: &sync.Map{}})
	stats := &ShareStatsIntervalMap{}
	for _, n := range []time.Duration{15, 30, 60} {
		stats.GetStats(n * time.Minute)
	}
	wm, _ := w.(*WalletMiner).Clients.LoadOrStore(name, &WorkerMiner{PoolServer: srv, Identifier: &MinerIdentifier{login[0], name}, ConnectAt: time.Now(), DownstreamClients: &DownstreamClientMutexWrapper{}, TimeIntervalShareStats: stats})
	s.worker = wm.(*WorkerMiner)
	s.worker.DownstreamClients.Add(s.DownstreamClient)
	s.counted = true
	s.feePosition = takeFeePosition(s.worker)
}
func (s *session) fromPoolFrame(p *poolPeer, m wire.Message, frame wire.Frame) error {
	method := m.Method()
	if method != "" {
		switch method {
		case "job", "mining.notify":
			p.rememberJob(m, frame)
			if p == s.user && s.coin == "xmr" && !s.mixedJobs && mixedJob(m) {
				s.observeMixed(p)
				if s.ready && s.active != p && (!s.canMineRX() || (s.active == s.fee && (!s.fee.retireAfter.IsZero() || !s.feeJobIsRX()))) {
					return s.switchTo(p)
				}
			}
			if p.waitingLogin != nil {
				return s.finishLogin(p)
			}
			if s.ready && p == s.user && s.active != p && s.active != nil && !s.chargeWorkReady(s.active) {
				return s.switchTo(p)
			}
			if p == s.active && s.recovery == nil && (s.ready || s.coin == "prl") {
				return s.pushJob(p)
			}
		case "mining.set_difficulty", "mining.set_target", "mining.set_extranonce":
			// Controls can arrive before the first job reveals the dialect.
			for i, saved := range p.controls {
				if saved.Fields.Method() == method {
					p.controls = append(p.controls[:i], p.controls[i+1:]...)
					break
				}
			}
			frame.Fields = m
			p.controls = append(p.controls, frame)
			if p == s.active && s.recovery == nil && (s.ready || s.coin == "prl") {
				return writeFrame(s.Connection.Conn, m, frame)
			}
		case "client.reconnect":
			if p == s.user && s.resetUser(errors.New("pool requested reconnect")) {
				return nil
			}
			return errors.New("upstream requested reconnect")
		default:
			if p == s.active || method == "mining.hwinfo" {
				out := m.Clone()
				id := m["id"]
				if len(id) != 0 && string(id) != "null" {
					if s.poolCalls == nil {
						s.poolCalls = make(map[string]poolCall)
					}
					if len(s.poolCalls) >= 128 {
						return errors.New("too many pending pool calls")
					}
					key := string(id)
					for {
						if _, occupied := s.poolCalls[key]; !occupied {
							break
						}
						s.serial++
						key = strconv.FormatUint(1000000+s.serial, 10)
					}
					out["id"] = json.RawMessage(key)
					s.poolCalls[key] = poolCall{p, id, time.Now()}
				}
				return writeFrame(s.Connection.Conn, out, frame)
			}
		}
		return nil
	}
	k := string(m["id"])
	r, ok := p.pending[k]
	if !ok {
		return nil
	}
	delete(p.pending, k)
	if r.silent {
		return nil
	}
	m = m.Clone()
	m["id"] = r.id
	if r.auth() {
		status := wire.Text(wire.Object(m["result"])["status"])
		if m.Failed() || (s.coin == "prl" && !m.Accepted("prl")) || (s.coin != "prl" && status != "" && !strings.EqualFold(status, "OK")) {
			p.link.end(errors.New("上游拒绝登录"))
			if p == s.user && s.recovery == nil {
				_ = writeFrame(s.Connection.Conn, m, frame)
			}
			return fmt.Errorf("%s authorization refused: %.240s", p.label, m["error"])
		}
		p.authType = wire.Text(m["type"])
		p.encoding = wire.Text(m["encoding"])
		if s.coin != "prl" {
			res := wire.Object(m["result"])
			p.sid = res["id"]
			if p == s.user && s.recovery == nil {
				s.minerSID = p.sid
			}
			if wire.Text(p.sid) == "" {
				p.link.end(errors.New("上游登录应答缺少会话 ID"))
				if p == s.user && s.recovery == nil {
					_ = writeFrame(s.Connection.Conn, m, frame)
				}
				return errors.New("missing upstream login session id")
			}
			if job := res["job"]; wire.JobID(job, 0) != "" {
				p.rememberJob(wire.Message{"method": wire.Raw("job"), "jsonrpc": wire.Raw("2.0"), "params": job}, wire.Frame{})
				if p == s.user && s.coin == "xmr" && mixedJob(p.job) {
					s.observeMixed(p)
				}
			}
			native := p == s.user && (s.coin == "xmr" || s.mixedPool()) && nativeHello(res)
			if native || (p == s.user && s.coin == "xmr" && advertisesMixed(res)) {
				s.observeMixed(p)
			}
			p.waitingLogin = m
			p.loginFrame = frame
			if !native && p.job == nil {
				// Some pools send the login reply and the first job separately; wait rather than answer empty-handed.
				p.waitUntil = time.Now().Add(45 * time.Second)
				return nil
			}
			return s.finishLogin(p)
		}
		p.authorized = true
		if p == s.user {
			if s.recovery != nil {
				return s.resumedUser(p)
			}
			p.link.connected()
			s.ready = true
			s.register()
			return writeFrame(s.Connection.Conn, m, frame)
		}
		if p.authType != s.user.authType || p.encoding != s.user.encoding {
			return errors.New("incompatible Pearl proof encoding")
		}
		return nil
	}
	if r.share() {
		srv := s.Connection.PoolServer
		if m.Accepted(s.coin) || (s.mixedPool() && r.method == "mining.submit" && !m.Failed() && string(m["result"]) == "true") {
			now := time.Now()
			s.rates.accepted(s.coin, r, now)
			atomic.AddInt64(&srv.GlobalShareStats, 1)
			s.worker.AddShare(1)
			if p == s.fee {
				atomic.AddInt64(&srv.UserFeeShare, 1)
				s.worker.AddFeeShare(1)
			}
		} else {
			atomic.AddInt64(&srv.RejectedShares, 1)
		}
		return writeFrame(s.Connection.Conn, m, frame)
	}
	if p == s.user {
		return writeFrame(s.Connection.Conn, m, frame)
	}
	return nil
}

func (s *session) finishLogin(p *poolPeer) error {
	m := p.waitingLogin
	p.waitingLogin = nil
	p.waitUntil = time.Time{}
	p.authorized = true
	if p != s.user {
		return nil
	}
	res := wire.Object(m["result"])
	native := s.mixedPool() && (nativeHello(res) || p.job.Method() == "mining.notify")
	if s.recovery != nil {
		if native {
			p.link.end(errors.New("上游协议变更，需要矿机重新登录"))
			return errors.New("native pool handshake requires a new miner login")
		}
		return s.resumedUser(p)
	}
	p.link.connected()
	s.ready = true
	s.register()
	var ext []string
	_ = json.Unmarshal(res["extensions"], &ext)
	for _, e := range ext {
		if e == "nicehash" {
			s.nicehash = true
		}
	}
	if native {
		if err := writeFrame(s.Connection.Conn, m, p.loginFrame); err != nil {
			return err
		}
		return s.restoreJob(p)
	}
	if p.job != nil {
		if body := s.publicJob(p); !bytes.Equal(body, res["job"]) {
			res["job"] = body
			m["result"] = wire.Raw(res)
		}
	}
	if err := writeFrame(s.Connection.Conn, m, p.loginFrame); err != nil {
		return err
	}
	return s.replayControls(p)
}
func (s *session) publicJob(p *poolPeer) json.RawMessage {
	params := p.job["params"]
	if s.coin != "prl" && wire.Field(params, "id", -1) != nil && len(s.stableSID()) != 0 {
		params = wire.SetField(params, "id", -1, s.stableSID())
	}
	id := wire.JobID(params, 0)
	if id == "" {
		return params
	}
	key := id
	for {
		prev, ok := s.jobs[key]
		if !ok {
			break
		}
		if prev.peer == p && prev.original == id {
			if key == id {
				return params
			}
			return wire.SetField(params, "job_id", 0, wire.Raw(key))
		}
		s.serial++
		key = fmt.Sprintf("%x-%s", s.serial, id)
	}
	if len(s.order) == 64 {
		delete(s.jobs, s.order[0])
		s.order = s.order[1:]
	}
	algo := wire.Text(wire.Field(params, "algo", -1))
	if algo == "" {
		algo = wire.Text(p.job["algo"])
	}
	j := issuedJob{peer: p, original: id, algo: algo}
	j.difficulty = targetToDifficulty(wire.Text(wire.Field(params, "target", -1)))
	j.targetWork = p.job.Method() == "job" && messageAlgo(p.job) != ""
	s.jobs[key] = j
	s.order = append(s.order, key)
	if key != id {
		params = wire.SetField(params, "job_id", 0, wire.Raw(key))
	}
	return params
}
func (s *session) pushJob(p *poolPeer) error {
	if p.job == nil {
		return nil
	}
	if p == s.fee && (!s.compatibleFeeJob() || !p.retireAfter.IsZero()) {
		return s.switchTo(s.user)
	}
	m := p.job.Clone()
	m["params"] = s.publicJob(p)
	return writeFrame(s.Connection.Conn, m, p.jobFrame)
}
func (s *session) switchTo(p *poolPeer) error {
	if s.active == p {
		return nil
	}
	s.active = p
	return s.restoreJob(p)
}
func (s *session) replayControls(p *poolPeer) error {
	for _, f := range p.controls {
		if p.job == nil || p.job.Method() == "mining.notify" || (!s.mixedPool() && f.Fields.Method() == "mining.set_difficulty") {
			if err := writeFrame(s.Connection.Conn, f.Fields, f); err != nil {
				return err
			}
		}
	}
	return nil
}
func (s *session) restoreJob(p *poolPeer) error {
	if err := s.replayControls(p); err != nil {
		return err
	}
	return s.pushJob(p)
}
