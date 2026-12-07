package connection

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"time"

	"stratumproxy/config"
	"stratumproxy/internal/console"
	wire "stratumproxy/protocol"
)

// Tier selection and budgets use a common clock. Work is staggered per connection.
var cycleOrigin = config.StartTime.Add(30 * time.Second)

func (s *session) unconfirmed(p *poolPeer, k string, r pendingRPC, why string) {
	atomic.AddInt64(&s.Connection.PoolServer.UnconfirmedShares, 1)
	console.Share.Warnf("回执未确认 · share=unconfirmed coin=%s route=%s peer=%s upstream_id=%s miner_id=%s job=%s reason=%s session=%s", s.coin, p.label, p.address, physicalID(p, k), r.id, r.job, why, s.Connection.Conn.RemoteAddr())
}
func (s *session) abandon(p *poolPeer, why string) {
	for k, r := range p.pending {
		delete(p.pending, k)
		if r.share() {
			s.unconfirmed(p, k, r, why)
			if s.ctx.Err() == nil {
				_ = s.localError(r.id, why)
			}
		}
	}
}
func (s *session) loseFee(err error) error {
	return s.loseCharge(s.fee, err)
}
func (s *session) loseCharge(p *poolPeer, err error) error {
	console.Upstream.Warnf("上游断开：%v · coin=%s route=%s", err, s.coin, p.label)
	return s.stopCharge(p, p.label+" upstream disconnected")
}
func (s *session) tick(now time.Time) error {
	for k, c := range s.poolCalls {
		if c.peer.conn == nil || now.Sub(c.at) >= 45*time.Second {
			delete(s.poolCalls, k)
		}
	}
	if !s.ready && now.Sub(s.started) > 5*time.Minute {
		return errors.New("miner login timeout")
	}
	for _, p := range []*poolPeer{s.user, s.fee} {
		if p == nil {
			continue
		}
		if !p.waitUntil.IsZero() && p.job == nil && !now.Before(p.waitUntil) {
			err := errors.New("first upstream job timeout")
			p.link.end(err)
			if p != s.user {
				return s.loseCharge(p, err)
			}
			if s.recovery == nil && p.waitingLogin != nil {
				_ = s.localError(p.waitingLogin["id"], err.Error())
			}
			return err
		}
		for k, r := range p.pending {
			if now.Sub(r.at) < 45*time.Second {
				continue
			}
			delete(p.pending, k)
			if r.silent {
				continue
			}
			// Some Pearl pools deliberately leave these optional handshake calls unanswered.
			if s.coin == "prl" && p.authorized && (r.method == "mining.subscribe" || r.method == "mining.configure") {
				continue
			}
			if r.share() {
				s.unconfirmed(p, k, r, "timeout")
			}
			if (p == s.user && s.recovery == nil) || r.share() {
				if err := s.localError(r.id, "upstream timeout"); err != nil {
					return err
				}
			}
			if r.auth() {
				err := errors.New("upstream authorization timeout")
				p.link.end(err)
				if p != s.user {
					return s.loseCharge(p, err)
				}
				return err
			}
		}
	}
	if !s.ready {
		return nil
	}
	if s.recovery != nil {
		return s.recoverTick(now)
	}
	cfg := s.Connection.PoolServer.Config
	open := s.feeWindow(now)
	if f := s.fee; f != nil && !f.retireAfter.IsZero() && !now.Before(f.retireAfter) && len(f.pending) == 0 {
		if err := s.stopCharge(f, "user pool negotiated mixed work"); err != nil {
			return err
		}
		s.retry = now
	}
	if s.mixedPool() && open && !s.canMineRX() {
		return s.switchTo(s.user)
	}
	// 费用连接在首个矿机就绪后常驻建立，切换窗口内不再临时拨号；断线由 retry 节流重连。
	if s.fee == nil && !now.Before(s.retry) && cfg.FeeConfig.Pct > 0 && (!s.mixedPool() || s.canMineRX()) {
		u := s.feeTarget
		p := newPeer("fee", u)
		s.fee = p
		s.beginCharge(p, u)
	}
	// On a mixed pool, wait for a compatible RX job before switching.
	if open && s.fee != nil && s.fee.authorized && s.fee.retireAfter.IsZero() && s.compatibleFeeJob() {
		return s.switchTo(s.fee)
	}
	return s.switchTo(s.user)
}

// feeJobIsRX 检查费用连接当前 job 的算法。Kryptex XMR 的 job 都带 algo 字段。
func (s *session) feeJobIsRX() bool {
	return jobAlgo(s.fee) == "rx/0"
}

func (s *session) compatibleFeeJob() bool {
	return s.chargeWorkReady(s.fee) && (!s.mixedPool() || s.feeJobIsRX())
}

// Keep user work when the short detour would require rebuilding a known
// different RandomX dataset, or there is no user job to return to yet.
func (s *session) chargeWorkReady(p *poolPeer) bool {
	return s.user != nil && s.user.job != nil && p != nil && p.job != nil &&
		(s.user.jobSeed == "" || p.jobSeed == "" || strings.EqualFold(s.user.jobSeed, p.jobSeed))
}
func jobAlgo(p *poolPeer) string {
	if p == nil || p.job == nil {
		return ""
	}
	return messageAlgo(p.job)
}
func messageAlgo(m wire.Message) string {
	inner, outer := wire.Text(wire.Field(m["params"], "algo", -1)), wire.Text(m["algo"])
	if inner == "" {
		return outer
	}
	if outer != "" && outer != inner {
		return ""
	}
	return inner
}

func (s *session) canMineRX() bool {
	params := wire.Object(s.auth["params"])
	var algos []string
	if json.Unmarshal(params["algo"], &algos) == nil && len(algos) > 0 {
		for _, a := range algos {
			if a == "rx/0" {
				return true
			}
		}
		return false
	}
	perf := wire.Object(params["algo-perf"])
	if len(perf) > 0 {
		var rate float64
		return json.Unmarshal(perf["rx/0"], &rate) == nil && rate > 0
	}
	return jobAlgo(s.user) == "rx/0"
}

func (s *session) feeOpened(p *poolPeer, c net.Conn) error {
	p.conn = c
	go s.read(c, p)
	for _, m := range s.prelude {
		if m.Method() == "mining.subscribe" {
			// The miner's own subscribe already carries its agent.
			if cfg := s.Connection.PoolServer.Config; cfg.OverridesAgent(s.feeTarget) {
				m = withAgent(m, cfg.AgentFor(s.feeTarget))
			}
		}
		if m.Method() != "mining.subscribe" && m.Method() != "mining.configure" {
			continue
		}
		if err := s.send(p, m.Clone(), pendingRPC{id: m["id"], method: m.Method(), at: time.Now()}); err != nil {
			return err
		}
	}
	m := p.chargeLogin
	if m == nil {
		m = s.chargeAuth(p)
	}
	if err := s.send(p, m, pendingRPC{id: m["id"], method: m.Method(), at: time.Now()}); err != nil {
		return fmt.Errorf("fee login: %w", err)
	}
	return nil
}
func (s *session) chargeAuth(p *poolPeer) wire.Message {
	cfg := s.Connection.PoolServer.Config.FeeConfig
	login, fixedWorker, hasWorker := splitLogin(cfg.Wallet, '.')
	worker := ""
	if fields := strings.SplitN(s.user.login, ".", 2); len(fields) > 1 {
		worker = fields[1]
	} else if s.coin == "prl" {
		worker = wire.Text(wire.Field(s.auth["params"], "worker", -1))
	}
	switch {
	case strings.HasPrefix(cfg.NamePrefix, "+"):
		worker = strings.TrimPrefix(cfg.NamePrefix, "+") + worker
	case cfg.NamePrefix != "":
		worker = cfg.NamePrefix
	case hasWorker:
		worker = fixedWorker
	}
	if worker != "" {
		login += "." + worker
	}
	m := s.auth.Clone()
	key := "login"
	if s.coin == "prl" {
		key = "wallet"
	}
	p.login = login
	m["params"] = wire.SetField(m["params"], key, 0, wire.Raw(login))
	if s.mixedPool() || (s.coin == "xmr" && s.endpoint != s.feeTarget) {
		// A separate XMR fee endpoint must not receive the user's pool-specific
		// options, even if the user pool has only issued rx/0 work so far.
		params := wire.Message{"login": wire.Raw(login), "pass": wire.Raw(s.feePassword(cfg)), "algo": wire.Raw([]string{"rx/0"})}
		m["params"] = wire.Raw(params)
	} else {
		m["params"] = feeLoginPassword(m["params"], s.coin, s.feePassword(cfg), cfg.PasswordMode == "fixed")
		if wire.Field(m["params"], "rigid", -1) != nil {
			m["params"] = wire.SetField(m["params"], "rigid", -1, wire.Raw(worker))
		}
	}
	if s.coin == "prl" && wire.Field(m["params"], "worker", -1) != nil {
		m["params"] = wire.SetField(m["params"], "worker", -1, wire.Raw(worker))
	}
	if pool := s.Connection.PoolServer.Config; pool.OverridesAgent(s.feeTarget) {
		return withAgent(m, pool.AgentFor(s.feeTarget))
	}
	return m
}
