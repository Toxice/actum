package interp

import (
	"context"
	"testing"

	"github.com/toxice/ostio-cli/internal/host"
)

// lateHost cancels the call while the value to write is still being read.
type lateHost struct {
	fakeHost
	cancel context.CancelFunc
	wrote  *int
}

func (h lateHost) Store() host.Store { return h }
func (h lateHost) Get(string) (any, bool, error) {
	h.cancel()
	return "v", true, nil
}
func (h lateHost) Set(string, any) error                        { *h.wrote++; return nil }
func (h lateHost) Lock(context.Context, string) (func(), error) { return func() {}, nil }
func (h lateHost) WriteFile(string, []byte) error               { *h.wrote++; return nil }

func TestNothingIsWrittenAfterTheCallEnded(t *testing.T) {
	t.Parallel()
	src := `action "save" { description = "d", output = any, do { SAVE(KV("k")) } }
action "write" { description = "d", output = str, allow { write = ["./out.txt"] }, do { WRITE("./out.txt", KV("k")) } }`
	for _, action := range []string{"save", "write"} {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		wrote := 0
		_, err := newRT(t, src, lateHost{cancel: cancel, wrote: &wrote}).Call(ctx, action, nil)
		if err == nil || wrote != 0 {
			t.Errorf("%s: wrote %d times, err %v", action, wrote, err)
		}
	}
}
