package connection

// A hub owns one authenticated pool socket. Each local lease has a separate
// request namespace and outbound queue. Only authorization is replayable;
// every submit waits for its own response from the real pool.
import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"stratumproxy/config"
	wire "stratumproxy/protocol"
)

type sharedBook struct {
	sync.Mutex
	groups   map[[32]byte]*poolHub
	resident map[[32]byte]bool
}
type sharedView struct {
	net.Conn
	transport string
	partition byte
	submitIDs sync.Map
}

func physicalID(p *poolPeer, k string) string {
	if v, ok := p.conn.(*sharedView); ok {
		if id, ok := v.submitIDs.LoadAndDelete(k); ok {
			return id.(string)
		}
		return "unassigned"
	}
	return k
}

type hubMember struct {
	c      net.Conn
	queue  chan wire.Frame
	slot   int
	logged bool
	view   *sharedView
}
type hubWait struct {
	member *hubMember
	id     json.RawMessage
	at     time.Time
}
type hubJoin struct{ answer chan net.Conn }
type hubEvent struct {
	member *hubMember
	f      wire.Frame
	lost   bool
}
type poolHub struct {
	ctx         context.Context
	book        *sharedBook
	key         [32]byte
	endpoint    config.Upstream
	auth        wire.Message
	coin        string
	done, ready chan struct{}
	err         error
	join        chan hubJoin
	events      chan hubEvent
	conn        net.Conn
	link        *upstreamLink
	transport   string
	ack, job    wire.Frame
	controls    []wire.Frame
	split       bool
	restricted  bool
	pinned      uint32
	members     map[*hubMember]bool
	slots       [256]bool
	retired     [256]string
	next        int64
	wait        map[string]hubWait
	reverse     map[string]hubWait
}

var errDirect = errors.New("pool job needs a dedicated connection")

func sourceAgent(m wire.Message) string { return wire.Text(wire.Field(m["params"], "agent", -1)) }
func (s *session) feeGroup() string {
	owner, _, _ := splitLogin(wire.Login(s.auth), '.')
	return "fee/" + s.coin + "/" + owner
}
func shareKey(role, coin string, ep config.Upstream, auth wire.Message) [32]byte {
	p := wire.Object(auth["params"])
	if role == "user" || strings.HasPrefix(role, "fee/") {
		key := "login"
		if coin == "prl" {
			key = "wallet"
		}
		wallet, _, _ := splitLogin(wire.Text(p[key]), '.')
		p[key] = wire.Raw(wallet)
		delete(p, "rigid")
		delete(p, "worker")
	}
	if perf := wire.Object(p["algo-perf"]); perf != nil {
		names := make([]string, 0, len(perf))
		for k := range perf {
			names = append(names, k)
		}
		sort.Strings(names)
		p["algo-perf"] = wire.Raw(names)
	}
	return sha256.Sum256(wire.Raw([]interface{}{role, coin, ep, auth.Method(), p}))
}
func (s *session) openUp(ctx context.Context, role string, coin string, ep config.Upstream, auth wire.Message, eligible bool) (net.Conn, error) {
	srv := s.Connection.PoolServer
	if eligible && srv.Context != nil && srv.Wg != nil && wire.Object(auth["params"]) != nil && wire.Login(auth) != "" && !(coin == "xmr" && role == "user" && !fixedRXLogin(auth)) {
		g := srv.lookupHub(role, coin, ep, auth)
		c, err := g.lease(ctx)
		if err != errDirect {
			if err == nil && (role == "user" || strings.HasPrefix(role, "fee/")) {
				srv.pinHub(role, coin, ep, auth)
			}
			return c, err
		}
	}
	c, err := dialPool(ctx, ep)
	if err != nil {
		srv.upstreams.link(ctx, role, coin).end(err)
	}
	return c, err
}
func (srv *PoolServer) lookupHub(role, coin string, ep config.Upstream, auth wire.Message) *poolHub {
	key := shareKey(role, coin, ep, auth)
	b := &srv.hubs
	b.Lock()
	if b.groups == nil {
		b.groups = make(map[[32]byte]*poolHub)
	}
	g := b.groups[key]
	if g == nil && len(b.groups) < 128 {
		g = &poolHub{ctx: srv.Context, book: b, key: key, endpoint: ep, auth: auth.Clone(), coin: coin, done: make(chan struct{}), ready: make(chan struct{}), join: make(chan hubJoin), events: make(chan hubEvent, 32), members: make(map[*hubMember]bool), wait: make(map[string]hubWait), reverse: make(map[string]hubWait)}
		b.groups[key] = g
		g.link = srv.upstreams.link(srv.Context, role, coin)
		srv.Wg.Add(1)
		go func() { defer srv.Wg.Done(); g.run() }()
	}
	b.Unlock()
	return g
}
func (g *poolHub) lease(ctx context.Context) (net.Conn, error) {
	if g == nil {
		return nil, errDirect
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-g.ready:
	}
	if g.err != nil {
		return nil, g.err
	}
	j := hubJoin{make(chan net.Conn, 1)}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-g.done:
		return nil, net.ErrClosed
	case g.join <- j:
	}
	// Once admitted, the actor always deposits exactly one answer before exit.
	c := <-j.answer
	if c == nil {
		return nil, errDirect
	}
	if ctx.Err() != nil {
		c.Close()
		return nil, ctx.Err()
	}
	return c, nil
}
func framed(m wire.Message) wire.Frame { return wire.Frame{Fields: m} }
func frameFor(f wire.Frame, m wire.Message) wire.Frame {
	b, err := f.Encode(m)
	if err != nil {
		return framed(m)
	}
	return wire.Frame{Bytes: b, Fields: m}
}
func scanFrame(sc *bufio.Scanner) (wire.Frame, bool) {
	if !sc.Scan() {
		return wire.Frame{}, false
	}
	b := append([]byte(nil), sc.Bytes()...)
	var m wire.Message
	if json.Unmarshal(b, &m) != nil || m == nil {
		return wire.Frame{}, false
	}
	return wire.Frame{Bytes: b, Fields: m}, true
}
func scanner(c net.Conn) *bufio.Scanner {
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 8192), 16<<20)
	return sc
}
func (g *poolHub) post(e hubEvent) bool {
	select {
	case g.events <- e:
		return true
	case <-g.done:
		return false
	}
}
func (g *poolHub) run() {
	defer func() {
		g.link.end(nil)
		g.book.Lock()
		if g.book.groups[g.key] == g {
			delete(g.book.groups, g.key)
		}
		g.book.Unlock()
		close(g.done)
		for m := range g.members {
			// Pool EOF follows all frames read from that socket. Let each lease
			// writer deliver its FIFO before exposing EOF to the session.
			if g.ctx.Err() != nil {
				m.c.Close()
			}
			close(m.queue)
		}
		if g.conn != nil {
			g.conn.Close()
		}
	}()
	c, err := dialPool(g.ctx, g.endpoint)
	if err != nil {
		g.err = err
		g.link.end(err)
		close(g.ready)
		return
	}
	g.conn = c
	g.transport = tlsName(c)
	go func() {
		select {
		case <-g.ctx.Done():
			c.Close()
		case <-g.done:
		}
	}()
	sc := scanner(c)
	g.err = g.handshake(sc)
	if g.err == nil {
		g.link.connected()
	} else if g.err != errDirect {
		g.link.end(g.err)
	}
	close(g.ready)
	if g.err != nil {
		return
	}
	go func() {
		for {
			f, ok := scanFrame(sc)
			if !g.post(hubEvent{f: f, lost: !ok}) || !ok {
				return
			}
		}
	}()
	timer := time.NewTicker(15 * time.Second)
	defer timer.Stop()
	last := time.Now()
	for {
		select {
		case <-g.ctx.Done():
			return
		case j := <-g.join:
			g.attach(j)
		case e := <-g.events:
			if e.member == nil {
				if e.lost {
					g.link.end(errors.New("共享上游连接中断"))
					return
				}
				if !g.receive(e.f) {
					g.link.end(errors.New("共享上游需要重新协商"))
					return
				}
			} else if g.members[e.member] {
				if e.lost {
					g.remove(e.member)
				} else if !g.request(e.member, e.f) {
					g.link.end(errors.New("共享上游写入失败"))
					return
				}
			}
		case now := <-timer.C:
			for k, w := range g.wait {
				if now.Sub(w.at) > 50*time.Second {
					delete(g.wait, k)
				}
			}
			for k, w := range g.reverse {
				if now.Sub(w.at) > 50*time.Second {
					delete(g.reverse, k)
				}
			}
			if len(g.members) > 0 {
				last = now
			} else if atomic.LoadUint32(&g.pinned) == 0 && now.Sub(last) > 15*time.Minute {
				return
			}
			if g.coin != "prl" && len(g.members) == 0 {
				g.next++
				id := wire.Object(g.ack.Fields["result"])["id"]
				m := wire.Message{"method": wire.Raw("keepalived"), "id": wire.Raw(g.next), "params": wire.Raw(wire.Message{"id": id})}
				if err := writeFrame(c, m, wire.Frame{}); err != nil {
					g.link.end(err)
					return
				}
			}
		}
	}
}
func (g *poolHub) handshake(sc *bufio.Scanner) error {
	m := g.auth.Clone()
	m["id"] = wire.Raw(1)
	g.next = 1
	_ = g.conn.SetReadDeadline(time.Now().Add(45 * time.Second))
	defer g.conn.SetReadDeadline(time.Time{})
	if err := writeFrame(g.conn, m, wire.Frame{}); err != nil {
		return err
	}
	for {
		f, ok := scanFrame(sc)
		if !ok {
			return errors.New("shared upstream login ended before its first job")
		}
		r := f.Fields
		switch r.Method() {
		case "job", "mining.notify":
			if g.coin == "xmr" && mixedJob(r) {
				return errDirect
			}
			g.job = f
		case "mining.set_difficulty", "mining.set_target", "mining.set_extranonce":
			g.saveControl(f)
		case "":
			if string(r["id"]) != "1" {
				continue
			}
			if r.Failed() || (g.coin == "prl" && !r.Accepted("prl")) {
				return errors.New("shared upstream authorization refused")
			}
			g.ack = f
			if g.coin != "prl" {
				res := wire.Object(r["result"])
				if wire.Text(res["id"]) == "" {
					return errors.New("missing upstream session")
				}
				if status := wire.Text(res["status"]); status != "" && !strings.EqualFold(status, "OK") {
					return errors.New("upstream login not OK")
				}
				if g.coin == "xmr" && (nativeHello(res) || advertisesMixed(res)) {
					return errDirect
				}
				var ext []string
				_ = json.Unmarshal(res["extensions"], &ext)
				for _, v := range ext {
					if v == "nicehash" {
						g.restricted = true
					}
				}
				if job := res["job"]; wire.JobID(job, 0) != "" {
					g.job = framed(wire.Message{"jsonrpc": wire.Raw("2.0"), "method": wire.Raw("job"), "params": job})
					if g.coin == "xmr" && mixedJob(g.job.Fields) {
						return errDirect
					}
				}
			}
		default:
			if len(r["id"]) > 0 && string(r["id"]) != "null" {
				return errDirect
			}
		}
		if g.ack.Fields != nil && g.job.Fields != nil {
			g.split = g.canSplit(g.job)
			return nil
		}
	}
}
func (g *poolHub) canSplit(f wire.Frame) bool {
	p := wire.Object(f.Fields["params"])
	if p == nil {
		return false
	}
	if g.coin == "prl" {
		return f.Fields.Method() == "mining.notify" && wire.Text(p["header"]) != "" && wire.Text(p["job_id"]) != "" && p["cert_version"] != nil
	}
	blob := wire.Text(p["blob"])
	if g.restricted || wire.Text(p["algo"]) != "rx/0" || len(blob) < 86 || blob[84:86] != "00" || p["sig_key"] != nil || p["extra_nonce"] != nil {
		return false
	}
	_, err := hex.DecodeString(blob)
	return err == nil
}
func (g *poolHub) jobFor(m *hubMember) wire.Frame {
	if g.coin == "prl" || !g.split {
		return g.job
	}
	out := g.job.Fields.Clone()
	params := out["params"]
	blob := wire.Text(wire.Field(params, "blob", -1))
	out["params"] = wire.SetField(params, "blob", -1, wire.Raw(blob[:84]+fmt.Sprintf("%02x", m.slot)+blob[86:]))
	return frameFor(g.job, out)
}
func (g *poolHub) attach(j hubJoin) {
	if !g.split && len(g.members) > 0 {
		j.answer <- nil
		return
	}
	slot := 0
	id := wire.JobID(g.job.Fields["params"], 0)
	limit := len(g.slots)
	for i := 1; i < limit; i++ {
		if !g.slots[i] && g.retired[i] != id {
			slot = i
			break
		}
	}
	if slot == 0 {
		j.answer <- nil
		return
	}
	a, b := net.Pipe()
	m := &hubMember{c: b, queue: make(chan wire.Frame, 16), slot: slot}
	g.members[m] = true
	g.slots[slot] = true
	go func() {
		defer b.Close()
		for f := range m.queue {
			if writeFrame(b, f.Fields, f) != nil {
				return
			}
		}
	}()
	go func() {
		sc := scanner(b)
		for {
			f, ok := scanFrame(sc)
			if !g.post(hubEvent{member: m, f: f, lost: !ok}) || !ok {
				return
			}
		}
	}()
	v := &sharedView{Conn: a, transport: g.transport}
	if g.split && g.coin != "prl" {
		v.partition = byte(slot)
	}
	m.view = v
	j.answer <- v
}
func (g *poolHub) remove(m *hubMember) {
	if !g.members[m] {
		return
	}
	delete(g.members, m)
	g.slots[m.slot] = false
	g.retired[m.slot] = wire.JobID(g.job.Fields["params"], 0)
	m.c.Close()
	close(m.queue)
	for k, w := range g.wait {
		if w.member == m {
			delete(g.wait, k)
		}
	}
	for k, w := range g.reverse {
		if w.member == m {
			delete(g.reverse, k)
		}
	}
}
func (g *poolHub) deliver(m *hubMember, f wire.Frame) {
	if !g.members[m] {
		return
	}
	select {
	case m.queue <- f:
	default:
		g.remove(m)
	}
}
func (g *poolHub) saveControl(f wire.Frame) {
	for i, p := range g.controls {
		if p.Fields.Method() == f.Fields.Method() {
			g.controls = append(g.controls[:i], g.controls[i+1:]...)
			break
		}
	}
	g.controls = append(g.controls, f)
}
func (g *poolHub) request(m *hubMember, f wire.Frame) bool {
	r := f.Fields.Clone()
	method := r.Method()
	id := r["id"]
	if !m.logged {
		if method != g.auth.Method() {
			g.remove(m)
			return true
		}
		m.logged = true
		ack := g.ack.Fields.Clone()
		ack["id"] = id
		if g.coin != "prl" {
			res := wire.Object(ack["result"])
			res["job"] = g.jobFor(m).Fields["params"]
			if g.split {
				var ext []string
				_ = json.Unmarshal(res["extensions"], &ext)
				res["extensions"] = wire.Raw(append(ext, "nicehash"))
			}
			ack["result"] = wire.Raw(res)
		}
		g.deliver(m, frameFor(g.ack, ack))
		if g.coin == "prl" {
			for _, p := range g.controls {
				g.deliver(m, p)
			}
			g.deliver(m, g.jobFor(m))
		}
		return true
	}
	if method == "" {
		w, ok := g.reverse[string(id)]
		if !ok || w.member != m {
			return true
		}
		delete(g.reverse, string(id))
		r["id"] = w.id
	} else {
		if g.coin == "prl" && method == "mining.submit" && wire.Field(r["params"], "worker", 0) != nil {
			r["params"] = wire.SetField(r["params"], "worker", 0, wire.Raw(wire.Login(g.auth)))
		}
		if len(id) > 0 && string(id) != "null" {
			if len(g.wait) >= 4096 {
				g.remove(m)
				return true
			}
			g.next++
			k := strconv.FormatInt(g.next, 10)
			g.wait[k] = hubWait{m, id, time.Now()}
			r["id"] = json.RawMessage(k)
		}
	}
	if method == "submit" || method == "mining.submit" {
		m.view.submitIDs.Store(string(id), string(r["id"]))
	}
	return writeFrame(g.conn, r, f) == nil
}
func (g *poolHub) receive(f wire.Frame) bool {
	r := f.Fields
	method := r.Method()
	id := r["id"]
	if method == "" {
		w, ok := g.wait[string(id)]
		if ok {
			delete(g.wait, string(id))
			out := r.Clone()
			out["id"] = w.id
			g.deliver(w.member, frameFor(f, out))
		}
		return true
	}
	if method == "client.reconnect" {
		return false
	}
	if method == "job" || method == "mining.notify" {
		if g.split && !g.canSplit(f) {
			return false
		}
		g.job = f
		for m := range g.members {
			if m.logged {
				g.deliver(m, g.jobFor(m))
			}
		}
		return true
	}
	if method == "mining.set_difficulty" || method == "mining.set_target" || method == "mining.set_extranonce" {
		g.saveControl(f)
	}
	if len(id) > 0 && string(id) != "null" {
		if len(g.reverse) >= 128 {
			return false
		}
		for m := range g.members {
			if !m.logged {
				continue
			}
			g.next++
			k := strconv.FormatInt(g.next, 10)
			g.reverse[k] = hubWait{m, id, time.Now()}
			out := r.Clone()
			out["id"] = json.RawMessage(k)
			g.deliver(m, frameFor(f, out))
			break
		}
		return true
	}
	for m := range g.members {
		if m.logged {
			g.deliver(m, f)
		}
	}
	return true
}
