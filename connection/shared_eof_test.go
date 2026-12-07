package connection

import (
	"context"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"stratumproxy/config"
	wire "stratumproxy/protocol"
)

// Hold the lease reader until the physical pool has replied to two submits
// out of order and closed. Both original replies must precede EOF on the lease.
func TestSharedFinalReceiptsBeforeEOF(t *testing.T) {
	lis, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	defer lis.Close()
	go func() {
		c, err := lis.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		sc := scanner(c)
		if !sc.Scan() {
			return
		}
		fmt.Fprintln(c, `{"id":1,"result":true,"encoding":"zstd"}`)
		fmt.Fprintln(c, `{"method":"mining.notify","params":{"job_id":"j","header":"ab","cert_version":3}}`)
		first, ok := scanFrame(sc)
		if !ok {
			return
		}
		second, ok := scanFrame(sc)
		if !ok {
			return
		}
		fmt.Fprintf(c, "{\"id\":%s,\"result\":false,\"error\":[21,\"stale\",null]}\n{\"id\":%s,\"result\":true,\"error\":null}\n", second.Fields["id"], first.Fields["id"])
	}()
	s, _ := fixture("prl")
	srv := s.Connection.PoolServer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	srv.Context, srv.Wg = ctx, &sync.WaitGroup{}
	defer func() { cancel(); srv.Wg.Wait() }()
	auth := frame(`{"id":4,"method":"mining.authorize","params":{"wallet":"acct.rig","type":"v2"}}`)
	hub := srv.lookupHub("user", "prl", config.Upstream{Address: lis.Addr().String()}, auth)
	c, err := hub.lease(ctx)
	must(t, err)
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))
	sc := scanner(c)
	must(t, writeFrame(c, auth, wire.Frame{}))
	if !sc.Scan() || !sc.Scan() {
		t.Fatal("missing login or job", sc.Err())
	}
	_, err = fmt.Fprintln(c, `{"id":"A","method":"mining.submit","params":{"job_id":"j"}}`)
	must(t, err)
	_, err = fmt.Fprintln(c, `{"id":19,"method":"mining.submit","params":{"job_id":"j"}}`)
	must(t, err)
	select {
	case <-hub.done:
	case <-ctx.Done():
		t.Fatal("physical pool did not close")
	}
	for _, want := range []struct{ id, result, poolError string }{{"19", "false", `[21,"stale",null]`}, {`"A"`, "true", "null"}} {
		f, ok := scanFrame(sc)
		if !ok || string(f.Fields["id"]) != want.id || string(f.Fields["result"]) != want.result || string(f.Fields["error"]) != want.poolError {
			t.Fatalf("wanted final reply %+v; got %s, err=%v", want, f.Bytes, sc.Err())
		}
	}
	if sc.Scan() || sc.Err() != nil {
		t.Fatal("expected EOF after the final reply", sc.Err())
	}
}
