package hub

import "time"

// retrySeconds is d in whole seconds, rounded up, as Retry-After has it.
func retrySeconds(d time.Duration) int { return int((d + time.Second - 1) / time.Second) }
