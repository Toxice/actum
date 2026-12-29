package host

import (
	"context"
	"strconv"
	"testing"

	"github.com/toxice/ostio-cli/internal/host/grpctest"
)

func TestGRPCConnectionThatNeverWorkedIsDropped(t *testing.T) {
	r := realGRPC(t)
	for i := 0; i < 3; i++ { // nothing listens there
		q := grpcReq("127.0.0.1:"+strconv.Itoa(1+i), "GetInvoice", `{"id":"i"}`)
		if _, err := r.GRPC(context.Background(), q); err == nil {
			t.Fatal("a call to a closed port worked")
		}
	}
	if n := len(r.grpcConns); n != 0 {
		t.Errorf("%d dead connections are kept", n)
	}
	s := grpctest.Start(t, grpctest.Options{})
	if _, err := r.GRPC(context.Background(), grpcReq(s.Addr, "GetInvoice", `{"id":"i"}`)); err != nil {
		t.Fatal(err)
	}
	if n := len(r.grpcConns); n != 1 {
		t.Errorf("%d connections kept after a call that worked, want 1", n)
	}
}

func TestGRPCConnectionsAreBounded(t *testing.T) {
	r := realGRPC(t)
	use := func(i int) (*grpcConn, func()) {
		t.Helper()
		c, done, err := r.conn("h"+strconv.Itoa(i)+".test:443", true)
		if err != nil {
			t.Fatal(err)
		}
		c.worked = true // as after a call that reached its server
		return c, done
	}
	has := func(i int) bool { return r.grpcConns["true h"+strconv.Itoa(i)+".test:443"] != nil }
	_, busy := use(0)
	for i := 1; i < maxGRPCConns; i++ {
		_, done := use(i)
		done()
	}
	_, done := use(1) // used again: now the newest
	done()
	_, done = use(maxGRPCConns)
	done()
	if n := len(r.grpcConns); n != maxGRPCConns {
		t.Errorf("%d connections, want %d", n, maxGRPCConns)
	}
	if !has(0) || !has(1) || has(2) {
		t.Errorf("busy %v, used again %v, oldest idle %v; want true true false", has(0), has(1), has(2))
	}
	busy()
}
