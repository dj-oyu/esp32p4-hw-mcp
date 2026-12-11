package main

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestIdleReclaimsOnceAfterAllRequestsFinish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		released := make(chan struct{}, 10)
		idle := newIdleReclaimer(30*time.Second, func() { released <- struct{}{} })
		defer idle.close()

		// Two concurrent requests, one of which runs well beyond the idle threshold.
		idle.begin()
		idle.begin()
		time.Sleep(time.Minute)
		idle.end()
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(released) != 0 {
			t.Fatal("reclaimed during an active request")
		}
		idle.end()
		time.Sleep(31 * time.Second)
		synctest.Wait()
		if len(released) != 1 {
			t.Fatalf("want one reclamation after requests, got %d", len(released))
		}

		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if len(released) != 1 {
			t.Fatal("reclaimed periodically while idle")
		}

		idle.begin()
		idle.end()
		time.Sleep(31 * time.Second)
		synctest.Wait()
		if len(released) != 2 {
			t.Fatal("next quiet period did not reclaim")
		}
	})
}

func TestIdleCanBeDisabled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		released := make(chan struct{}, 1)
		idle := newIdleReclaimer(0, func() { released <- struct{}{} })
		defer idle.close()
		idle.begin()
		idle.end()
		time.Sleep(time.Hour)
		synctest.Wait()
		if len(released) != 0 {
			t.Fatal("idle timer ran while disabled")
		}
	})
}
