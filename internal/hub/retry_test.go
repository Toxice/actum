package hub

import (
	"testing"
	"time"
)

func TestRetrySecondsRoundsUp(t *testing.T) {
	for d, want := range map[time.Duration]int{time.Millisecond: 1, time.Second: 1, 1001 * time.Millisecond: 2, time.Minute: 60} {
		if got := retrySeconds(d); got != want {
			t.Errorf("%s: %d, want %d", d, got, want)
		}
	}
}
