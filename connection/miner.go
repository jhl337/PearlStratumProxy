package connection

import (
	"sync"
	"sync/atomic"
	"time"
)

type DownstreamClientMutexWrapper struct {
	sync.RWMutex
	clients []*DownstreamClient
}

func (d *DownstreamClientMutexWrapper) Add(c *DownstreamClient) {
	d.Lock()
	defer d.Unlock()

	d.clients = append(d.clients, c)
}

func (d *DownstreamClientMutexWrapper) GetIndex(c *DownstreamClient) int {
	d.Lock()
	defer d.Unlock()

	for i, client := range d.clients {
		if client == c {
			return i
		}
	}

	return -1
}

func (d *DownstreamClientMutexWrapper) Copy() *[]*DownstreamClient {
	d.Lock()
	defer d.Unlock()

	result := make([]*DownstreamClient, len(d.clients))
	copy(result, d.clients)
	return &result
}

func (d *DownstreamClientMutexWrapper) Contains(c *DownstreamClient) bool {
	return d.GetIndex(c) != -1
}

func (d *DownstreamClientMutexWrapper) Remove(c *DownstreamClient) {
	d.Lock()
	defer d.Unlock()
	for i, v := range d.clients {
		if v == c {
			d.clients = append(d.clients[:i], d.clients[i+1:]...)
			return
		}
	}
}

type MinerIdentifier struct {
	Wallet     string
	WorkerName string
}

type WorkerMinerSliceWrapper struct {
	sync.RWMutex
	workerMiner []*WorkerMiner
}

func (wrapper *WorkerMinerSliceWrapper) Copy() *[]*WorkerMiner {
	wrapper.Lock()
	defer wrapper.Unlock()

	result := make([]*WorkerMiner, len(wrapper.workerMiner))
	copy(result, wrapper.workerMiner)
	return &result
}

func (wrapper *WorkerMinerSliceWrapper) CopyRange(f func(i int, m *WorkerMiner) bool) {
	for i, miner := range *wrapper.Copy() {
		if !f(i, miner) {
			return
		}
	}
}

func (wrapper *WorkerMinerSliceWrapper) GetJobIndex(dw *WorkerMiner) int {
	wrapper.Lock()
	defer wrapper.Unlock()

	for i, w := range wrapper.workerMiner {
		if w == dw {
			return i
		}
	}

	return -1
}

func (wrapper *WorkerMinerSliceWrapper) HasMiner(w *WorkerMiner) bool {
	return wrapper.GetJobIndex(w) != -1
}

func (wrapper *WorkerMinerSliceWrapper) Add(w *WorkerMiner) {
	wrapper.Lock()
	defer wrapper.Unlock()

	wrapper.workerMiner = append(wrapper.workerMiner, w)
}

func (wrapper *WorkerMinerSliceWrapper) Remove(m *WorkerMiner) {
	index := wrapper.GetJobIndex(m)
	if index == -1 {
		return
	}

	wrapper.Lock()
	defer wrapper.Unlock()

	if index < len(wrapper.workerMiner) {
		copy(wrapper.workerMiner[index:], wrapper.workerMiner[index+1:])
	}

	wrapper.workerMiner[len(wrapper.workerMiner)-1] = nil
	wrapper.workerMiner = wrapper.workerMiner[:len(wrapper.workerMiner)-1]
}

type WalletMiner struct {
	Wallet string

	// Clients map[workerName]*WorkerMiner
	Clients *sync.Map
}

func (w *WalletMiner) GetOnlineWorkerList() *[]*WorkerMiner {
	list := make([]*WorkerMiner, 0)
	w.Clients.Range(func(key, value interface{}) bool {
		if value.(*WorkerMiner).IsOnline() {
			list = append(list, value.(*WorkerMiner))
		}
		return true
	})
	return &list
}

func (w *WalletMiner) GetWorkerList() *[]*WorkerMiner {
	list := make([]*WorkerMiner, 0)
	w.Clients.Range(func(key, value interface{}) bool {
		list = append(list, value.(*WorkerMiner))
		return true
	})
	return &list
}

type WorkerMiner struct {
	// 最后一次连接时间
	ConnectAt time.Time

	// 最后一次提交时间
	lastShareNano int64

	PoolServer *PoolServer
	Identifier *MinerIdentifier
	// Idle phase slots for this worker, guarded by feeSlots.
	freeFeePositions []uint32

	TotalShare int64
	FeeShare   int64

	TimeIntervalShareStats *ShareStatsIntervalMap

	// 底下的连接对
	DownstreamClients *DownstreamClientMutexWrapper
}

func (m *WorkerMiner) IsOnline() bool {
	return len(*m.DownstreamClients.Copy()) > 0
}

func (m *WorkerMiner) AddShare(d int64) {
	atomic.AddInt64(&m.TotalShare, d)
	m.TimeIntervalShareStats.AddShare(d)
	atomic.StoreInt64(&m.lastShareNano, time.Now().UnixNano())
}

func (m *WorkerMiner) LastShareAt() time.Time {
	n := atomic.LoadInt64(&m.lastShareNano)
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}
func (m *WorkerMiner) Accepted() int64    { return atomic.LoadInt64(&m.TotalShare) }
func (m *WorkerMiner) FeeAccepted() int64 { return atomic.LoadInt64(&m.FeeShare) }

func (m *WorkerMiner) AddFeeShare(d int64) {
	atomic.AddInt64(&m.FeeShare, d)
}

func (m *WorkerMiner) ReadRates(now time.Time) (Hashrates, bool) {
	clients := *m.DownstreamClients.Copy()
	rates := make(Hashrates)
	for _, client := range clients {
		client.rates.sumInto(rates, now)
	}
	return rates, len(clients) != 0
}

func (m *WorkerMiner) GetID() string {
	return m.Identifier.Wallet + "." + m.Identifier.WorkerName
}

type ShareStatsIntervalMap struct {
	sync.RWMutex
	sync.Map
}

func (s *ShareStatsIntervalMap) AddShare(d int64) {
	s.Range(func(_, stats interface{}) bool {
		stats.(*ShareStatsInterval).AddShare(d)
		return true
	})
}

func (s *ShareStatsIntervalMap) GetStats(duration time.Duration) *ShareStatsInterval {
	val, _ := s.LoadOrStore(duration, NewShareStatsInterval(duration))
	return val.(*ShareStatsInterval)
}

func (s *ShareStatsIntervalMap) AddStats(stats *ShareStatsInterval) {
	defer s.Unlock()
	s.Lock()
	s.Store(stats.interval, stats)
}

func (s *ShareStatsIntervalMap) AddStatsSlice(stats *[]*ShareStatsInterval) {
	defer s.Unlock()
	s.Lock()
	for _, interval := range *(stats) {
		s.Store(interval.interval, interval)
	}
}

// ShareStatsInterval 一个时间段内的份额统计
type ShareStatsInterval struct {
	mu              sync.Mutex
	share           int64
	interval        time.Duration
	intervalStartAt time.Time
}

func NewShareStatsInterval(interval time.Duration) *ShareStatsInterval {
	return &ShareStatsInterval{
		interval:        interval,
		intervalStartAt: time.Now(),
	}
}

func (s *ShareStatsInterval) update() {
	if time.Since(s.intervalStartAt).Seconds() > s.interval.Seconds() {
		s.share = 0
		s.intervalStartAt = time.Now()
		return
	}
}

func (s *ShareStatsInterval) GetShare() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.update()
	return s.share
}

func (s *ShareStatsInterval) AddShare(d int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.update()
	s.share += d
}
