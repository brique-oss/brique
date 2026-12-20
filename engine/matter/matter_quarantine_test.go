/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package matter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

func matterQuarantineCall(id, matterID string) circulation.Message {
	return circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
		IntentionID: id, From: circulation.Address{Context: "/ctx/caller"}, To: circulation.Address{Cap: "matter.read"},
		Params: map[string]any{circulation.KeyMatterID: matterID}, Correlation: &circulation.Correlation{},
	}}
}

func matterQuarantineReason(t *testing.T, commCh chan circulation.Message, id string) (string, string) {
	t.Helper()
	m := recvMatterLoopMsg(t, commCh, id)
	if m.Kind != circulation.ValueKindResponse || m.Response.IntentionID != id {
		t.Fatalf("unexpected message for %s: %#v", id, m)
	}
	if m.Response.Error == nil {
		return "", ""
	}
	reason, _ := m.Response.Error.Details[circulation.KeyReason].(string)
	return m.Response.Error.Code, reason
}

// A transaction journal that cannot be recovered quarantines its Matter only: the family runs, the other Matters
// answer, the quarantined one answers unavailable, and the journal stays as evidence (D-02).
//
//brique:covers MG-1
//brique:covers matter.read | The quarantine guard of engine/README.md applies.
func TestAnUnrecoverableJournalQuarantinesItsMatterOnly(t *testing.T) {
	l, commCh, ctxDir := newMatterLoopHarness(t)
	root := filepath.Join(ctxDir, matterDirName)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(matterTransaction{Version: 1, MatterID: "m1", Op: "write",
		Steps: []matterTransactionStep{{Temporary: ".m1.tmp", Final: "m1.json"}}})
	journal := matterTransactionPath(root, "m1")
	if err := os.WriteFile(journal, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	l.Start()
	defer l.Stop()
	if l.State() != shared.FamilyRunning {
		t.Fatalf("one unrecoverable journal stopped the family: %v", l.State())
	}
	l.deliveryIn <- localTestDelivery(matterQuarantineCall("quarantined", "m1"))
	if code, reason := matterQuarantineReason(t, commCh, "quarantined"); code != circulation.ValueCodeUnavailable || reason != circulation.ValueReasonMatterQuarantined {
		t.Fatalf("a call to the quarantined Matter = %s/%s", code, reason)
	}
	l.deliveryIn <- localTestDelivery(matterQuarantineCall("other", "m2"))
	if _, reason := matterQuarantineReason(t, commCh, "other"); reason == circulation.ValueReasonMatterQuarantined {
		t.Fatal("another Matter was quarantined too")
	}
	if _, err := os.Stat(journal); err != nil {
		t.Fatalf("the journal was not kept as evidence: %v", err)
	}
}

// A family that cannot recover its state answers every call unavailable instead of leaving a channel nobody reads.
func TestAFamilyThatCannotRecoverAnswersUnavailable(t *testing.T) {
	l, commCh, ctxDir := newMatterLoopHarness(t)
	if err := os.WriteFile(filepath.Join(ctxDir, matterDirName), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	l.Start()
	defer l.Stop()
	if l.State() != shared.FamilyStopped {
		t.Fatalf("state = %v, want stopped", l.State())
	}
	for _, id := range []string{"a", "b", "c"} {
		l.deliveryIn <- localTestDelivery(matterQuarantineCall(id, "m1"))
		if code, reason := matterQuarantineReason(t, commCh, id); code != circulation.ValueCodeUnavailable || reason != circulation.ValueReasonMatterFamilyStopped {
			t.Fatalf("a call to a stopped family = %s/%s", code, reason)
		}
	}
}

// The temporaries an interrupted engine left are removed at start; the Matter files, a substance whose format is
// "tmp" included, and the files of a quarantined Matter stay (X1-06).
func TestStartRemovesTheTemporariesOfAnInterruptedEngine(t *testing.T) {
	l, _, ctxDir := newMatterLoopHarness(t)
	root := filepath.Join(ctxDir, matterDirName)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	temporaries := []string{"m1.json.Rk3x9.tmp", "m1.matter.json.tmp", "m1.json.truncate.tmp", ".m1.append.block", ".m1-123456", ".m2.matter-txn.json.tmp", "x.tmp.tmp"}
	kept := []string{"m1.matter.json", "m1.json", "x.matter.json", "x.tmp", "y.append.block", "q.json.tmp"}
	for _, name := range temporaries {
		write(name, "partial")
	}
	write("m1.matter.json", `{"functional":{"format":"json"}}`)
	write("m1.json", "{}")
	write("x.matter.json", `{"functional":{"format":"tmp"}}`)
	write("x.tmp", "a substance whose format is tmp")
	write("y.append.block", "a substance named so")
	write("q.json.tmp", "named by the journal of a quarantined Matter")
	raw, _ := json.Marshal(matterTransaction{Version: 1, MatterID: "q", Op: "write",
		Steps: []matterTransactionStep{{Temporary: "q.lost.tmp", Final: "q.json"}}})
	write(".q"+matterTransactionSuffix, string(raw))
	l.Start()
	defer l.Stop()
	for _, name := range temporaries {
		if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatalf("the temporary %s is still there: %v", name, err)
		}
	}
	for _, name := range kept {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatalf("%s was removed: %v", name, err)
		}
	}
}
