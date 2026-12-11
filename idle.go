package main

import (
	"fmt"
	"os"
	"sync"
	"time"
)

const defaultIdleAfter = 30 * time.Second

func idleAfter() (time.Duration, error) {
	value := os.Getenv("ESP32P4_IDLE_AFTER")
	if value == "" {
		return defaultIdleAfter, nil
	}
	after, err := time.ParseDuration(value)
	if err != nil || after < 0 {
		return 0, fmt.Errorf("ESP32P4_IDLE_AFTER must be a nonnegative duration, for example 30s or 0")
	}
	return after, nil
}

// idleReclaimer schedules one reclamation per quiet period. The lock makes
// reclaim and the first request of the next active period mutually exclusive.
type idleReclaimer struct {
	mu      sync.Mutex
	delay   time.Duration
	release func()
	timer   *time.Timer
	epoch   uint64
	active  int
	closed  bool
}

func newIdleReclaimer(delay time.Duration, release func()) *idleReclaimer {
	idle := &idleReclaimer{delay: delay, release: release}
	idle.mu.Lock()
	idle.schedule()
	idle.mu.Unlock()
	return idle
}

func (idle *idleReclaimer) schedule() {
	if idle.delay == 0 || idle.closed {
		return
	}
	epoch := idle.epoch
	idle.timer = time.AfterFunc(idle.delay, func() {
		idle.mu.Lock()
		defer idle.mu.Unlock()
		if idle.closed || epoch != idle.epoch || idle.active != 0 {
			return
		}
		idle.timer = nil
		idle.release()
	})
}

func (idle *idleReclaimer) begin() {
	idle.mu.Lock()
	defer idle.mu.Unlock()
	idle.active++
	idle.epoch++
	if idle.timer != nil {
		idle.timer.Stop()
		idle.timer = nil
	}
}

func (idle *idleReclaimer) end() {
	idle.mu.Lock()
	defer idle.mu.Unlock()
	idle.active--
	if idle.active == 0 {
		idle.schedule()
	}
}

func (idle *idleReclaimer) close() {
	idle.mu.Lock()
	defer idle.mu.Unlock()
	idle.closed = true
	if idle.timer != nil {
		idle.timer.Stop()
		idle.timer = nil
	}
}
