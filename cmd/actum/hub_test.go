package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestHubCommandLines(t *testing.T) {
	t.Setenv("ACTUM_HUB_DIR", t.TempDir())
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"connect"}, 2, "--as"},
		{[]string{"connect", "http://127.0.0.1:1/connect#x"}, 2, "--as"},
		{[]string{"connect", "http://127.0.0.1:1/connect#x", "--as", "dana"}, 1, "hub_not_running"},
		{[]string{"hub", "nothing.act", "--no-browser"}, 1, "not_found"},
		{[]string{"hub", "--port", "65535", "--no-browser"}, 1, "--port"},
	} {
		var out, err bytes.Buffer
		if code := realMain(c.args, &out, &err); code != c.code || !strings.Contains(err.String(), c.want) {
			t.Error(c.args, code, err.String())
		}
	}
}
