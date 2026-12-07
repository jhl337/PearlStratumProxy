package connection

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"
)

type routeHealth struct {
	active    int
	seen      bool
	failed    bool
	lastError string
	lastAt    time.Time
}

type upstreamMonitor struct {
	sync.Mutex
	byCoin map[string]*routeHealth
}

// A link belongs to exactly one real socket's actor. Shared leases are not
// sockets to the pool, and must not mark a resident connection down on exit.
type upstreamLink struct {
	monitor   *upstreamMonitor
	route     *routeHealth
	ctx       context.Context
	up, ended bool
}

func (m *upstreamMonitor) reset() {
	m.Lock()
	defer m.Unlock()
	m.byCoin = nil
}

func (m *upstreamMonitor) link(ctx context.Context, role, coin string) *upstreamLink {
	if role != "user" {
		return nil
	}
	m.Lock()
	defer m.Unlock()
	if m.byCoin == nil {
		m.byCoin = make(map[string]*routeHealth)
	}
	r := m.byCoin[coin]
	if r == nil {
		r = &routeHealth{}
		m.byCoin[coin] = r
	}
	return &upstreamLink{monitor: m, route: r, ctx: ctx}
}

func (l *upstreamLink) connected() {
	if l == nil || l.ended || l.up {
		return
	}
	l.monitor.Lock()
	defer l.monitor.Unlock()
	l.up = true
	l.route.active++
	l.route.seen, l.route.failed = true, false
}

func (l *upstreamLink) end(err error) {
	if l == nil || l.ended {
		return
	}
	l.monitor.Lock()
	defer l.monitor.Unlock()
	l.ended = true
	if l.up {
		l.route.active--
		l.route.failed = false
	}
	if err != nil && l.ctx.Err() == nil {
		l.route.failed = true
		l.route.lastError, l.route.lastAt = err.Error(), time.Now()
		if errors.Is(err, io.EOF) {
			l.route.lastError = "上游关闭了连接（EOF）"
		}
	}
}

func (s *session) monitorDirect(p *poolPeer) {
	if _, shared := p.conn.(*sharedView); !shared {
		p.link = s.Connection.PoolServer.upstreams.link(s.ctx, "user", s.coin)
	}
}

type UpstreamStatus struct {
	Coin, Address, State, LastError string
	TLS                             bool
	LastErrorAt                     time.Time
}

func (s *PoolServer) UpstreamStatuses() []UpstreamStatus {
	coins := []string{s.Config.Coin}
	if s.Config.Coin == "auto" {
		coins = []string{"xmr", "prl", "xtmrx"}
	}
	m := &s.upstreams
	m.Lock()
	defer m.Unlock()
	var out []UpstreamStatus
	for _, coin := range coins {
		r := s.Config.ResolveRoute(coin)
		if r.User.Address == "" {
			continue
		}
		v := UpstreamStatus{Coin: r.Coin, Address: r.User.Address, TLS: r.User.Tls, State: "尚未连接"}
		if h := m.byCoin[r.Coin]; h != nil {
			v.LastError, v.LastErrorAt = h.lastError, h.lastAt
			switch {
			case h.active > 0:
				v.State = "已连接"
			case h.failed:
				v.State = "连接失败"
			case h.seen:
				v.State = "已断开"
			}
		}
		out = append(out, v)
	}
	return out
}
