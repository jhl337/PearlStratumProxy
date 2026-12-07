package connection

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"stratumproxy/config"
	"stratumproxy/internal/console"
	"strings"
	"sync"
	"sync/atomic"
)

// PoolServers map[string]*PoolServer
var PoolServers = &sync.Map{}

func CreatePool(poolCfg config.Pool) (*PoolServer, error) {
	if err := config.AddPool(poolCfg); err != nil {
		return nil, err
	}

	return NewPoolServer(poolCfg)
}

func ReplacePool(poolCfg config.Pool) (*PoolServer, error) {
	if err := config.UpdatePool(poolCfg); err != nil {
		return nil, err
	}
	detachPool(poolCfg.Name)
	return NewPoolServer(poolCfg)
}

func DeletePoolByName(name string) error {
	if err := config.RemovePool(name); err != nil {
		return err
	}
	detachPool(name)
	return nil
}

func detachPool(name string) {
	if pool, ok := PoolServers.LoadAndDelete(name); ok {
		pool.(*PoolServer).Shutdown(nil)
	}
}

type PoolServer struct {
	Config *config.Pool

	Wg         *sync.WaitGroup
	Context    context.Context
	cancelFunc context.CancelFunc

	// 如果启动或者崩溃 错误存在这里
	lifecycle sync.Mutex
	state     sync.RWMutex
	err       error

	// 这个矿池的矿机
	WalletMinerDB *sync.Map

	// 明抽
	UserFeeShare      int64
	GlobalShareStats  int64
	RejectedShares    int64
	UnconfirmedShares int64
	hubs              sharedBook
	upstreams         upstreamMonitor
}

func (s *PoolServer) Err() error         { s.state.RLock(); defer s.state.RUnlock(); return s.err }
func (s *PoolServer) setErr(err error)   { s.state.Lock(); s.err = err; s.state.Unlock() }
func (s *PoolServer) Accepted() int64    { return atomic.LoadInt64(&s.GlobalShareStats) }
func (s *PoolServer) FeeAccepted() int64 { return atomic.LoadInt64(&s.UserFeeShare) }
func (s *PoolServer) Rejected() int64    { return atomic.LoadInt64(&s.RejectedShares) }
func (s *PoolServer) Unconfirmed() int64 { return atomic.LoadInt64(&s.UnconfirmedShares) }

func (s *PoolServer) GetWorkerList() *[]*WorkerMiner {
	result := make([]*WorkerMiner, 0)
	s.WalletMinerDB.Range(func(_, walletMiner interface{}) bool {
		result = append(result, *(walletMiner.(*WalletMiner).GetWorkerList())...)
		return true
	})
	return &result
}

func (s *PoolServer) GetOnlineWorker() *[]*WorkerMiner {
	result := make([]*WorkerMiner, 0, 20)
	s.WalletMinerDB.Range(func(_, walletMiner interface{}) bool {
		result = append(result, *walletMiner.(*WalletMiner).GetOnlineWorkerList()...)
		return true
	})
	return &result
}

var PoolStoppedErr = errors.New("矿池未运行")
var PoolStartingErr = errors.New("矿池启动中")
var PoolStoppingErr = errors.New("矿池关闭中")

func NewPoolServer(config config.Pool) (*PoolServer, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	// 这里可以不用设置 Context 因为启动的时候就设置了
	server := &PoolServer{
		Config:        &config,
		err:           PoolStoppedErr,
		WalletMinerDB: &sync.Map{},
	}

	server.ResetDB()
	PoolServers.Store(config.Name, server)

	return server, nil
}

func (s *PoolServer) Shutdown(err error) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.shutdown(err)
}
func (s *PoolServer) shutdown(err error) {
	s.setErr(PoolStoppingErr)

	if s.cancelFunc != nil {
		s.cancelFunc()
	}

	s.Wg.Wait()
	s.ResetDB()

	if err == nil {
		err = PoolStoppedErr
		console.Listener.Infof("%s · 已停止监听", s.Config.Name)
	} else {
		console.Listener.Errorf("%s · 未监听 %s：%v", s.Config.Name, s.Config.Connection.Bind, err)
	}
	s.setErr(err)
}

func (s *PoolServer) ResetDB() {
	s.Wg = &sync.WaitGroup{}
	s.WalletMinerDB.Range(func(k, v interface{}) bool { s.WalletMinerDB.Delete(k); return true })
	atomic.StoreInt64(&s.GlobalShareStats, 0)
	atomic.StoreInt64(&s.UserFeeShare, 0)
	atomic.StoreInt64(&s.RejectedShares, 0)
	atomic.StoreInt64(&s.UnconfirmedShares, 0)
}

func (s *PoolServer) Start() error {
	var listener net.Listener
	var err error

	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.Err() == nil {
		return nil
	}
	s.Context, s.cancelFunc = context.WithCancel(context.Background())
	s.upstreams.reset()
	s.ResetDB()
	s.setErr(PoolStartingErr)
	network := "tcp4"
	if host, _, _ := net.SplitHostPort(s.Config.Connection.Bind); strings.Contains(host, ":") {
		network = "tcp6"
	}

	if s.Config.Connection.Tls.Enable {
		var cert tls.Certificate
		cert, err = s.Config.Connection.Tls.LoadCertificate()
		if err != nil {
			err = fmt.Errorf("监听证书：%w", err)
			s.shutdown(err)
			return err
		}

		configTls := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		// 伪装启用时声明 http/1.1，使握手特征与普通网站一致；Stratum 客户端不带 ALPN 也能正常握手。
		if s.Config.Connection.Camouflage.Enable {
			configTls.NextProtos = []string{"http/1.1"}
		}
		listener, err = tls.Listen(network, s.Config.Connection.Bind, configTls)
		if err != nil {
			s.shutdown(err)
			return err
		}
	} else {
		listener, err = net.Listen(network, s.Config.Connection.Bind)
		if err != nil {
			s.shutdown(err)
			return err
		}
	}

	transport := "TCP"
	if s.Config.Connection.Tls.Enable {
		transport = "TLS"
	}
	wallet := ""
	if s.Config.FeeConfig.Wallet != "" {
		wallet = " · 钱包 " + s.Config.FeeConfig.Wallet
	}
	console.Listener.Infof("%s 已开始监听 · %s %s · %s · 费用时间比例 %g%%%s", s.Config.Name, transport, listener.Addr(), strings.ToUpper(s.Config.Coin), s.Config.FeeConfig.Pct, wallet)
	s.setErr(nil)
	s.startWarmProfiles()

	s.Wg.Add(2)
	ctx, wg := s.Context, s.Wg
	go func() {
		select {
		case <-ctx.Done():
			_ = listener.Close()
			wg.Done()
		}
	}()

	go func() {
		defer wg.Done()
		prefaces := make(chan struct{}, 64)
		for {
			conn, acceptErr := listener.Accept()

			if acceptErr != nil {
				if ctx.Err() == nil {
					// shutdown waits for this accept loop; run it after we return.
					go func() {
						s.lifecycle.Lock()
						defer s.lifecycle.Unlock()
						if s.Context == ctx && ctx.Err() == nil {
							s.shutdown(acceptErr)
						}
					}()
				}
				return
			}

			s.acceptClient(conn, prefaces)
		}

	}()

	return err
}

type PoolConn struct {
	Conn       net.Conn
	PoolServer *PoolServer
}

func (s *PoolServer) acceptClient(c net.Conn, slots chan struct{}) {
	if !s.Config.Connection.Camouflage.Enable {
		NewDownstreamClient(&PoolConn{c, s})
		return
	}
	select {
	case slots <- struct{}{}:
	default:
		_ = c.Close()
		return
	}
	ctx, wg := s.Context, s.Wg
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() { <-slots }()
		done := make(chan struct{})
		defer close(done)
		go func() {
			select {
			case <-ctx.Done():
				_ = c.Close()
			case <-done:
			}
		}()
		NewDownstreamClient(&PoolConn{c, s})
	}()
}
