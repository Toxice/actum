package hub

import (
	"sync"
	"time"
)

// Hub is what the routes share.
type Hub struct {
	book     *Book
	tasks    *Tasks
	agents   *Agents
	activity *Activity
	now      func() time.Time

	dir     string      // the hub folder
	address string      // our door as others see it; "" while it is closed
	myName  string      // the name we give when we ask to connect; "" is the computer account's
	watched func() bool // is a page open

	links    sync.Mutex // pending.json and asking
	asking   map[string]bool
	wakeOnce sync.Once
	wakeUp   chan struct{}
}
