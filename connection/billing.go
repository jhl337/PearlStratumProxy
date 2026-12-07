package connection

import (
	"sync"
	"sync/atomic"
	"time"

	"stratumproxy/config"
)

// Golden-angle spacing spreads even the first few connections around a slice.
// Using the whole proxy also staggers single-worker listeners. Identically
// named concurrent workers get separate slots; a reconnect reuses a free one.
var (
	nextFeePosition uint32
	feeSlots        sync.Mutex
)

func takeFeePosition(w *WorkerMiner) uint32 {
	feeSlots.Lock()
	defer feeSlots.Unlock()
	if free := w.freeFeePositions; len(free) > 0 {
		pos := free[len(free)-1]
		w.freeFeePositions = free[:len(free)-1]
		return pos
	}
	const step uint32 = 0x61c88647
	return atomic.AddUint32(&nextFeePosition, step) - step
}

func releaseFeePosition(w *WorkerMiner, pos uint32) {
	feeSlots.Lock()
	defer feeSlots.Unlock()
	w.freeFeePositions = append(w.freeFeePositions, pos)
}

func (s *session) beginCharge(p *poolPeer, u config.Upstream) {
	m := s.chargeAuth(p)
	p.chargeLogin = m.Clone()
	share := s.canShare && len(s.prelude) == 0 && (s.coin == "prl" || s.nicehash)
	role := p.label
	if p == s.fee {
		role = s.feeGroup()
	}
	coin := s.coin
	wg := s.Connection.PoolServer.Wg
	if wg != nil {
		wg.Add(1)
	}
	go func() {
		if wg != nil {
			defer wg.Done()
		}
		c, err := s.openUp(s.ctx, role, coin, u, m, share)
		if !s.emit(event{from: p, opened: c, err: err}) && c != nil {
			c.Close()
		}
	}()
}

func (s *session) stopCharge(p *poolPeer, reason string) error {
	if p == nil {
		return nil
	}
	s.fee = nil
	s.retry = time.Now().Add(15 * time.Second)
	s.abandon(p, reason)
	if p.conn != nil {
		p.conn.Close()
		p.conn = nil
	}
	if s.active == p {
		return s.switchTo(s.user)
	}
	return nil
}
