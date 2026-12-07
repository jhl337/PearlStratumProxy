package connection

import (
	"stratumproxy/config"
	wire "stratumproxy/protocol"
	"sync/atomic"
	"time"
)

func (srv *PoolServer) startWarmProfiles() {
	for _, profile := range srv.Config.WarmProfiles {
		route := srv.Config.ResolveRoute(profile.Coin)
		coin, u := route.Coin, route.User
		if u.Address == "" {
			continue
		}
		method := "login"
		if coin == "prl" {
			method = "mining.authorize"
		}
		m := wire.Message{"id": wire.Raw(1), "method": wire.Raw(method), "params": wire.Raw(profile.Params)}
		if method == "login" {
			m["jsonrpc"] = wire.Raw("2.0")
		}
		if srv.Config.OverridesAgent(u) {
			m = withAgent(m, srv.Config.AgentFor(u))
		}
		srv.pinHub("user", coin, u, m)
		if srv.Config.FeeConfig.Pct > 0 {
			s := &session{DownstreamClient: &DownstreamClient{Connection: &PoolConn{PoolServer: srv}}, coin: coin, endpoint: u, feeTarget: route.Fee, auth: m, user: newPeer("user", u)}
			s.user.login = wire.Login(m)
			fu := route.Fee
			p := newPeer("fee", fu)
			fa := s.chargeAuth(p)
			srv.pinHub(s.feeGroup(), coin, fu, fa)
		}
	}
}
func (srv *PoolServer) pinHub(role, coin string, u config.Upstream, m wire.Message) {
	ctx, wg := srv.Context, srv.Wg
	key := shareKey(role, coin, u, m)
	b := &srv.hubs
	b.Lock()
	if b.resident[key] || len(b.resident) >= 128 {
		b.Unlock()
		return
	}
	if b.resident == nil {
		b.resident = make(map[[32]byte]bool)
	}
	b.resident[key] = true
	b.Unlock()
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() { b.Lock(); delete(b.resident, key); b.Unlock() }()
		for ctx.Err() == nil {
			g := srv.lookupHub(role, coin, u, m)
			if g != nil {
				atomic.StoreUint32(&g.pinned, 1)
				select {
				case <-ctx.Done():
					return
				case <-g.done:
					if g.err == errDirect {
						return
					}
				}
			}
			t := time.NewTimer(15 * time.Second)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
		}
	}()
}
