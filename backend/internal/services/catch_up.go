package services

import "time"

// maxConcurrentCatchUps is how many tailnets may run an extra catch-up poll
// at the same time. Every tailnet writes through one SQLite writer, so more
// would only queue behind each other and delay the scheduled polls of
// tailnets that are up to date. Scheduled polls never wait for a slot.
const maxConcurrentCatchUps = 1

// catchUpState is what the last object-store poll left for the next one. Only
// the poll goroutine touches it.
type catchUpState struct {
	// wanted is true when the last poll deferred objects and made progress.
	wanted bool
	// running is true while an extra catch-up poll is in progress.
	running bool
	// listedThrough is the time of the newest object an earlier poll listed.
	// Pending objects after it arrived since then.
	listedThrough time.Time
}

// catchUpSlot returns the channel a catch-up poll must send to before it
// runs, or nil when no catch-up poll is wanted.
func (p *Poller) catchUpSlot() chan<- struct{} {
	if !p.catchUp.wanted {
		return nil
	}
	if p.catchUpSlots == nil {
		p.catchUpSlots = make(chan struct{}, maxConcurrentCatchUps)
	}
	return p.catchUpSlots
}

// pollCatchUp runs one extra poll while holding a slot taken through
// catchUpSlot, then gives the slot back.
func (p *Poller) pollCatchUp(poll func()) {
	defer func() {
		p.catchUp.running = false
		<-p.catchUpSlots
	}()
	p.catchUp.running = true
	poll()
}

// arrivalsSince counts the pending objects newer than anything an earlier
// poll listed, and remembers the newest object listed now. The first poll of
// a process has nothing to compare with and reports none.
func (c *catchUpState) arrivalsSince(listed, pending []flowObject, emptyThrough time.Time) int {
	arrivals := 0
	if !c.listedThrough.IsZero() {
		for i := len(pending) - 1; i >= 0 && pending[i].logTime.After(c.listedThrough); i-- {
			arrivals++
		}
	}
	switch {
	case len(listed) > 0:
		if newest := listed[len(listed)-1].logTime; newest.After(c.listedThrough) {
			c.listedThrough = newest
		}
	case c.listedThrough.IsZero():
		c.listedThrough = emptyThrough
	}
	return arrivals
}
