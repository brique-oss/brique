package matter

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

func TestMatterMaintenanceKeepsConcurrentRegistration(t *testing.T) {
	scheduler := NewMatterMaintenance()
	scheduler.interval = time.Hour
	t.Cleanup(scheduler.Stop)
	loop := &MatterLoop{done: make(chan struct{})}
	scheduler.request(loop, false)
	entry, generation, markers := scheduler.claim(loop)
	if entry == nil || markers {
		t.Fatal("first registration was not scheduled")
	}
	if second, _, _ := scheduler.claim(loop); second != nil {
		t.Fatal("a second worker claimed the same Loop")
	}
	scheduler.request(loop, true)
	scheduler.complete(loop, entry, generation, false, false)
	entry, generation, markers = scheduler.claim(loop)
	if entry == nil || !markers {
		t.Fatal("concurrent marker registration was lost")
	}
	close(loop.done)
	wait := scheduler.unregister(loop)
	if wait == nil {
		t.Fatal("unregister did not report active maintenance")
	}
	scheduler.request(loop, true)
	scheduler.complete(loop, entry, generation, false, false)
	<-wait
	if len(scheduler.ready()) != 0 {
		t.Fatal("a stopped Loop registered again")
	}
}

func TestMatterMaintenanceOneBlockedLoopDoesNotDelayAnother(t *testing.T) {
	scheduler := NewMatterMaintenance()
	scheduler.interval = time.Millisecond
	t.Cleanup(scheduler.Stop)
	slow := &MatterLoop{done: make(chan struct{})}
	fast := &MatterLoop{done: make(chan struct{})}
	slow.outboxMu.Lock()
	defer slow.outboxMu.Unlock()
	scheduler.request(slow, false)
	deadline := time.Now().Add(time.Second)
	for {
		scheduler.mu.Lock()
		running := scheduler.entries[slow].running != nil
		scheduler.mu.Unlock()
		if running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("slow Loop did not start")
		}
		time.Sleep(time.Millisecond)
	}
	scheduler.request(fast, false)
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		scheduler.mu.Lock()
		pending := scheduler.entries[fast] != nil
		scheduler.mu.Unlock()
		if !pending {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("slow Loop blocked unrelated maintenance")
}

func TestMatterMaintenanceRestoresAndUnregistersOutbox(t *testing.T) {
	writer, events, dir := outboxStoreWithSubscription(t)
	subscription := outboxTestSubscription()
	if err := writer.persistOutboxAddLocked(&MatterPendingEvent{
		EventID: "saved", SubID: subscription.ID, MatterID: subscription.MatterID,
		Target: subscription.Target, Params: map[string]any{circulation.KeyEventId: "saved"},
		CreatedAt: time.Now().UnixNano(),
	}); err != nil {
		t.Fatal(err)
	}
	scheduler := NewMatterMaintenance()
	scheduler.interval = 10 * time.Millisecond
	t.Cleanup(scheduler.Stop)
	// A corrupt marker added later must not be read by outbox-only maintenance.
	comm := make(chan circulation.Message, 16)
	reader := NewMatterLoopWithSharedServices(&junction.ContextRegistry{
		CtxId: "/root/matter", ContextDir: dir,
		FamIn: junction.FamiliesInChanRegistry{shared.FamilyComm: matterDeliveryBridge(comm, 16)},
	}, nil, nil, scheduler)
	reader.Start()
	t.Cleanup(reader.Stop)
	writeEventFixture(t, filepath.Join(events, "event-unrelated.json"), map[string]any{"invalid": true})
	event := recvMatterLoopMsg(t, comm, "restored outbox event")
	if event.Intention.Params[circulation.KeyEventId] != "saved" {
		t.Fatalf("unexpected restored event: %#v", event)
	}
	if removed, err := reader.ackPendingMatterEvent(subscription.ID, "saved"); !removed || err != nil {
		t.Fatalf("acknowledging restored event: %t, %v", removed, err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		scheduler.mu.Lock()
		pending := len(scheduler.entries)
		scheduler.mu.Unlock()
		if pending == 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("empty outbox stayed enrolled")
}

func TestMatterMaintenanceRetriesACommittedMarkerAfterOutboxFailure(t *testing.T) {
	loop, comm, _, _ := createAppendFixture(t, circulation.ValueFramingBytes, "base")
	loop.maintenance.interval = 10 * time.Millisecond
	loop.Start()
	t.Cleanup(loop.Stop)
	loop.capMatterSubscribe(circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
		IntentionID: "subscribe", From: circulation.Address{Context: "/root/client", Type: circulation.ValueTypeUser, Cap: "consume"},
		Params: map[string]any{circulation.KeyMatterID: "log", circulation.KeySubID: "subscriber", circulation.KeyDurable: true},
	}})
	if resp := recvMatterLoopMsg(t, comm, "subscribe").Response; resp.Status != circulation.ValueStatusOK {
		t.Fatalf("durable subscription failed: %+v", resp.Error)
	}
	obstacle := loop.outboxDirectory()
	if err := os.WriteFile(obstacle, []byte("temporarily blocks outbox creation"), 0o600); err != nil {
		t.Fatal(err)
	}
	loop.capMatterAppend(circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
		IntentionID: "append", Params: map[string]any{circulation.KeyMatterID: "log", circulation.KeyData: "!"},
	}})
	if resp := recvMatterLoopMsg(t, comm, "append").Response; resp.Status != circulation.ValueStatusOK {
		t.Fatalf("append did not commit: %+v", resp.Error)
	}
	markers, err := filepath.Glob(filepath.Join(loop.matterEventDir(), "event-*.json"))
	if err != nil || len(markers) != 1 {
		t.Fatalf("expected one durable retry marker, got %v: %v", markers, err)
	}
	if err := os.Remove(obstacle); err != nil {
		t.Fatal(err)
	}
	event := recvMatterLoopMsg(t, comm, "reconciled event")
	if event.Intention.Params[circulation.KeyEvent] != circulation.ValueEventMatterAppended {
		t.Fatalf("unexpected reconciled event: %#v", event)
	}
}
