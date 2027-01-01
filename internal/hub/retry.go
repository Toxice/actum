package hub

import (
	"net/http"
	"strconv"
	"time"
)

// retrySeconds is d in whole seconds, rounded up, as Retry-After has it.
func retrySeconds(d time.Duration) int { return int((d + time.Second - 1) / time.Second) }

// setRetryAfter tells the client to come back after d.
func setRetryAfter(w http.ResponseWriter, d time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(retrySeconds(d)))
}
