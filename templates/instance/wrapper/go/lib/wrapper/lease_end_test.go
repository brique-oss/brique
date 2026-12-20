// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package wrapper

import (
	"testing"
	"time"
)

// A goroutine that outlives the work that started it owns no execution slot: when the call it waits for is answered, the slot
// stays free (vector V1, case g; the Python runtime's lease.ended). With one slot, a slot kept for ever would stop the wrapper.
func TestAGoroutineThatOutlivesItsWorkKeepsNoSlot(t *testing.T) {
	for _, yieldAfterEnd := range []bool{false, true} {
		s, err := NewWorkScheduler(1, 4)
		if err != nil {
			t.Fatal(err)
		}
		owner := new(int)
		yielded, answered, resumed := make(chan struct{}), make(chan struct{}), make(chan struct{})
		ended := make(chan struct{})
		if !s.SubmitFor(owner, "a", false, func() {
			lease := s.LeaseOf(owner)
			go func() {
				if yieldAfterEnd {
					<-ended
				}
				resume := lease.Yield() // the call it waits for
				close(yielded)
				<-answered
				resume()
				close(resumed)
			}()
			if !yieldAfterEnd {
				<-yielded
			}
		}) {
			t.Fatal("refused")
		}
		waitFor(t, func() bool { return s.Stats().Pending == 0 })
		close(ended)
		<-yielded
		close(answered)
		<-resumed
		ran := make(chan struct{})
		if !s.Submit("b", func() { close(ran) }) {
			t.Fatal("refused")
		}
		select {
		case <-ran:
		case <-time.After(2 * time.Second):
			t.Fatalf("yield after end %v: the slot was kept by a goroutine whose work had ended", yieldAfterEnd)
		}
		s.Close()
		if stats := s.Stats(); stats.Active != 0 || stats.FreeSlots != 1 {
			t.Fatalf("yield after end %v: %+v", yieldAfterEnd, stats)
		}
	}
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}
