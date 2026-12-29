package interp

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/host"
)

// endHost ends the caller's context while the action is in its request, then fails as the network would.
type endHost struct {
	fakeHost
	end func(context.Context) error
}

func (h endHost) HTTP(ctx context.Context, _ host.HTTPRequest) (*host.HTTPResponse, error) {
	return nil, h.end(ctx)
}

// Nothing is caught once the call's own context is over, whatever error the step came back with.
func TestNothingIsCaughtAfterTheCallEnded(t *testing.T) {
	src := `action "f" { description = "d", output = str, timeout = 100ms, allow { net = ["a.test"] }, do { GET("https://a.test/x").catch("caught") } }
action "g" { description = "d", output = str, timeout = 100ms, allow { net = ["a.test"] }, do { then(GET("https://a.test/x")).catch("caught") } }`
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, c := range []struct {
		name, want string
		ctx        context.Context
		end        func(context.Context) error
	}{
		{"deadline", "!", context.Background(), func(ctx context.Context) error {
			<-ctx.Done()
			return errors.New("connection reset")
		}},
		{"cancel", "!", ctx, func(context.Context) error { cancel(); return context.Canceled }},
	} {
		rt := newRT(t, src, endHost{end: c.end})
		for _, action := range []string{"f", "g"} {
			done, stop := context.WithTimeout(c.ctx, 5*time.Second)
			v, err := rt.Call(done, action, nil)
			stop()
			if err == nil {
				t.Errorf("%s %s: caught, got %v", c.name, action, v)
			}
		}
	}
}
