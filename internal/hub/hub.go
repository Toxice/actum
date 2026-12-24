package hub

import "time"

// Hub is what the routes share.
type Hub struct {
	book     *Book
	tasks    *Tasks
	agents   *Agents
	activity *Activity
	now      func() time.Time
}
