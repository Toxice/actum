package main

import (
	"bytes"
	"math/rand/v2"
	"net"
	"strconv"
	"strings"
	"testing"
)

func TestHubCommandLines(t *testing.T) {
	t.Setenv("OSTIO_HUB_DIR", t.TempDir())
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"connect"}, 2, "--as"},
		{[]string{"connect", "http://127.0.0.1:1/connect#x"}, 2, "--as"},
		{[]string{"connect", "http://127.0.0.1:1/connect#x", "--as", "dana"}, 1, "hub_not_running"},
		{[]string{"hub", "planner.act"}, 2, "actum serve planner.act"},
		{[]string{"hub", "--port", "65535"}, 1, "--port"},
	} {
		var out, err bytes.Buffer
		if code := realMain(c.args, &out, &err); code != c.code || !strings.Contains(err.String(), c.want) {
			t.Error(c.args, code, err.String())
		}
	}
}

// freePorts is a port with a free one after it.
func freePorts(t *testing.T) int {
	t.Helper()
	for range 200 {
		p := 10000 + 2*rand.IntN(4000)
		a, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p))
		if err != nil {
			continue
		}
		b, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p+1))
		a.Close()
		if err == nil {
			b.Close()
			return p
		}
	}
	t.Fatal("no free ports")
	return 0
}
