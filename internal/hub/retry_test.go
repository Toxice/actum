package hub

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestRetryAfterRoundsUp(t *testing.T) {
	for d, want := range map[time.Duration]string{time.Millisecond: "1", time.Second: "1", 1001 * time.Millisecond: "2", time.Minute: "60"} {
		w := httptest.NewRecorder()
		if setRetryAfter(w, d); w.Header().Get("Retry-After") != want {
			t.Errorf("%s: %q, want %s", d, w.Header().Get("Retry-After"), want)
		}
	}
}
