package connection

import (
	"encoding/json"
	"errors"
	"net"
	"time"

	"stratumproxy/internal/console"
	wire "stratumproxy/protocol"
)

// Keep the downstream session token stable across a short user-pool outage. An
// old job always keeps its old (now closed) peer: never retry a submit on a new login.
type userRecovery struct {
	until, next        time.Time
	opening            bool
	authType, encoding string
}

func (s *session) resetUser(reason error) bool {
	p := s.user
	if p != nil {
		p.link.end(reason)
	}
	if !s.ready || p == nil || s.ctx.Err() != nil || len(s.prelude) != 0 || (s.mixedPool() && (p.job == nil || p.job.Method() != "job")) {
		return false
	}
	now := time.Now()
	if s.recovery == nil {
		s.recovery = &userRecovery{until: now.Add(time.Minute), authType: p.authType, encoding: p.encoding}
	} else if now.After(s.recovery.until) {
		return false
	}
	s.abandon(p, "user upstream disconnected")
	if p.conn != nil {
		_ = p.conn.Close()
		p.conn = nil
	}
	for k, call := range s.poolCalls {
		if call.peer == p {
			delete(s.poolCalls, k)
		}
	}
	s.user = newPeer("user", s.endpoint)
	s.user.login = wire.Login(s.auth)
	s.active = s.user
	s.recovery.opening = false
	s.recovery.next = now.Add(2 * time.Second)
	console.Upstream.Warnf("用户上游断开，准备重连：%v · session=%s coin=%s", reason, s.Connection.Conn.RemoteAddr(), s.coin)
	return true
}

func (s *session) recoverTick(now time.Time) error {
	r := s.recovery
	if !now.Before(r.until) {
		return errors.New("user upstream recovery timed out")
	}
	if r.opening || now.Before(r.next) {
		return nil
	}
	r.opening = true
	p, coin, endpoint, auth := s.user, s.coin, s.endpoint, s.auth.Clone()
	eligible := s.canShare && (coin == "prl" || s.nicehash)
	wg := s.Connection.PoolServer.Wg
	if wg != nil {
		wg.Add(1)
	}
	go func() {
		if wg != nil {
			defer wg.Done()
		}
		c, err := s.openUp(s.ctx, "user", coin, endpoint, auth, eligible)
		if !s.emit(event{from: p, opened: c, err: err}) && c != nil {
			c.Close()
		}
	}()
	return nil
}

func (s *session) reopenUser(c net.Conn) error {
	p := s.user
	p.conn = c
	s.monitorDirect(p)
	go s.read(c, p)
	m := s.auth.Clone()
	return s.send(p, m, pendingRPC{id: m["id"], method: m.Method(), at: time.Now()})
}

func (s *session) resumedUser(p *poolPeer) error {
	if s.coin == "prl" && (p.encoding != s.recovery.encoding || p.authType != s.recovery.authType) {
		p.link.end(errors.New("上游编码变更，需要矿机重新登录"))
		return errors.New("user pool changed negotiated Pearl encoding; new miner login required")
	}
	s.recovery = nil
	p.link.connected()
	console.Upstream.Infof("用户上游已重连 · session=%s coin=%s route=user recovered transport=%s", s.Connection.Conn.RemoteAddr(), s.coin, tlsName(p.conn))
	return s.restoreJob(p)
}

func (s *session) stableSID() json.RawMessage {
	if len(s.minerSID) > 0 {
		return s.minerSID
	}
	return s.user.sid
}
