// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package wrapper

import (
	"reflect"
	"sync"
	"testing"
)

// The waits for a key are served in arrival order (FIFO, Wrapper.md section 14.1.4, vector V10): a section that waits for a held
// key gets it before the holder, which lets it go and asks for it again at once. A section signals that it waits through the yield
// hook, called just before it blocks; the race is run many times, since a lock without order loses it only now and then.
func TestAWaitingSectionGetsTheKeyBeforeTheHolderAsksAgain(t *testing.T) {
	var locks KeyedLocks
	for round := 0; round < 200; round++ {
		var mu sync.Mutex
		var order []string
		record := func(name string) { mu.Lock(); order = append(order, name); mu.Unlock() }
		held := locks.Critical(nil, "k")
		waiting, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			release := locks.Critical(func() func() { close(waiting); return func() {} }, "k")
			record("waiter")
			release()
		}()
		<-waiting
		held()
		again := locks.Critical(nil, "k")
		record("holder again")
		again()
		<-done
		if !reflect.DeepEqual(order, []string{"waiter", "holder again"}) {
			t.Fatalf("round %d: %v", round, order)
		}
	}
	if locks.len() != 0 {
		t.Fatalf("%d locks left once every section is over", locks.len())
	}
}

func TestThreeWaitsAreServedInArrivalOrder(t *testing.T) {
	var locks KeyedLocks
	var mu sync.Mutex
	var order []string
	held := locks.Critical(nil, "k")
	var wg sync.WaitGroup
	for _, name := range []string{"w1", "w2", "w3"} {
		waiting := make(chan struct{})
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			release := locks.Critical(func() func() { close(waiting); return func() {} }, "k")
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
			release()
		}(name)
		<-waiting // each one waits before the next arrives
	}
	held()
	wg.Wait()
	if !reflect.DeepEqual(order, []string{"w1", "w2", "w3"}) {
		t.Fatalf("%v", order)
	}
}
