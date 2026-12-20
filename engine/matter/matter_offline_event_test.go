/* Copyright 2026 Nicolas Cassan. Licensed under the Apache License, Version 2.0. */

package matter

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

// offlineJSONFixture lays out a JSON Matter at revision 1 as the engine
// writes it, with one durable subscription on it and one on another Matter.
func offlineJSONFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	matterDir := filepath.Join(root, matterDirName)
	eventDir := filepath.Join(matterDir, matterEventDirName)
	if err := os.MkdirAll(eventDir, 0o700); err != nil {
		t.Fatal(err)
	}
	descriptor := map[string]any{
		circulation.KeyBrique: map[string]any{circulation.KeyRevision: 1, circulation.KeySubstanceMode: circulation.ValueModeBrique,
			circulation.KeySubstanceType: "text"},
		circulation.KeyFunctional: map[string]any{"format": "json"},
	}
	writeEventFixture(t, filepath.Join(matterDir, "models"+matterDescriptorSuffix), descriptor)
	if err := os.WriteFile(filepath.Join(matterDir, "models.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	target := circulation.Address{Context: "/ctx/consumer", Type: circulation.ValueTypeUser, Cap: "consume"}
	writeEventFixture(t, filepath.Join(eventDir, "subscriptions.json"), matterSubscriptionsStore{
		Format: matterSubscriptionsStoreFormat,
		Subscriptions: []MatterSubscription{
			{ID: "sub-models", MatterID: "models", Target: target, CreatedAt: 1, Durable: true},
			{ID: "sub-other", MatterID: "other", Target: target, CreatedAt: 1, Durable: true},
		},
	})
	return root
}

func TestAnOfflineWriteReachesTheDurableSubscribersAtTheNextStart(t *testing.T) {
	root := offlineJSONFixture(t)
	_, revision, err := OfflineJSON(root, "models", []byte(`{"fast":"x"}`), 1)
	if err != nil || revision <= 1 {
		t.Fatalf("offline write revision=%d err=%v", revision, err)
	}
	markers, _ := filepath.Glob(filepath.Join(root, matterDirName, matterEventDirName, "event-*.json"))
	if len(markers) != 1 {
		t.Fatalf("an offline write must stage one durable event marker like matter.write, got %v", markers)
	}

	comm := make(chan circulation.Message, 16)
	reloaded := NewMatterLoop(&junction.ContextRegistry{CtxId: "/ctx/matter-a", ContextDir: root,
		FamIn: junction.FamiliesInChanRegistry{shared.FamilyComm: matterDeliveryBridge(comm, 16)}})
	if err := reloaded.loadMatterEventState(); err != nil {
		t.Fatal(err)
	}
	if _, err := reloaded.reconcileMatterEventMarkers(true); err != nil {
		t.Fatal(err)
	}
	event := recvMatterLoopMsg(t, comm, "offline write event")
	params := event.Intention.Params
	if params[circulation.KeyEvent] != circulation.ValueEventMatterWritten || params[circulation.KeyMatterID] != "models" ||
		shared.AnyToInt64(params[circulation.KeyRevision]) != revision || event.Intention.To.Context != "/ctx/consumer" {
		t.Fatalf("event after restart: %#v", event)
	}
	if len(reloaded.outbox) != 1 || reloaded.outbox[0].SubID != "sub-models" {
		t.Fatalf("only the subscriber of the written Matter is notified: %#v", reloaded.outbox)
	}
}

func TestAnOfflineWriteWithoutDurableSubscriberLeavesNoMarker(t *testing.T) {
	root := offlineJSONFixture(t)
	if err := os.Remove(filepath.Join(root, matterDirName, matterEventDirName, "subscriptions.json")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := OfflineJSON(root, "models", []byte(`{}`), 1); err != nil {
		t.Fatal(err)
	}
	if markers, _ := filepath.Glob(filepath.Join(root, matterDirName, matterEventDirName, "event-*.json")); len(markers) != 0 {
		t.Fatalf("unexpected markers %v", markers)
	}
}

func TestAnOfflineWriteHasTheInlineLimitOfMatterWrite(t *testing.T) {
	root := offlineJSONFixture(t)
	value := bytes.Repeat([]byte("a"), 100<<10)
	encoded, _ := json.Marshal(map[string]string{"v": string(value)})
	_, revision, err := OfflineJSON(root, "models", encoded, 1)
	if err != nil {
		t.Fatalf("a 100 KiB JSON substance is within the inline limit of matter.write: %v", err)
	}
	tooLarge, _ := json.Marshal(map[string]string{"v": string(bytes.Repeat([]byte("a"), int(defaultInlineMaxBytes)))})
	if _, _, err := OfflineJSON(root, "models", tooLarge, revision); err == nil {
		t.Fatal("a substance over the inline limit must be refused")
	}
}
