// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package gateway

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Between two restarts the journal stays bounded: it is compacted while it runs, terminal attempts
// past the bound are forgotten, and an attempt in progress keeps its call_id (K-07).
func TestJournalStaysBoundedWhileItRuns(t *testing.T) {
	previous := maxTerminalAttempts
	maxTerminalAttempts = 200
	defer func() { maxTerminalAttempts = previous }()
	store := t.TempDir()
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	j, err := openJournal(store, defaultJournalRetention, now)
	if err != nil {
		t.Fatal(err)
	}
	defer j.file.Close()
	pending := Attempt{CallID: "in-progress", AttemptID: "a", Origin: "o", Server: "s", Tool: "t", ReservedAt: clock, At: clock}
	if _, reserved, err := j.reserve(pending); err != nil || !reserved {
		t.Fatalf("reserve: %v", err)
	}
	result := []byte(`{"text":"` + fmt.Sprintf("%020000d", 0) + `"}`)
	for index := 0; index < 3*maxTerminalAttempts; index++ {
		clock = clock.Add(time.Second)
		a := Attempt{CallID: fmt.Sprintf("call-%d", index), AttemptID: "a", State: stateCompleted, Origin: "o", Server: "s",
			Tool: "t", Result: result, ReservedAt: clock, At: clock}
		if err := j.record(a); err != nil {
			t.Fatal(err)
		}
	}
	if bound := maxTerminalAttempts + maxTerminalAttempts/10 + 1; len(j.attempts) > bound {
		t.Fatalf("%d attempts in memory, want at most %d", len(j.attempts), bound)
	}
	if _, ok := j.get("in-progress"); !ok {
		t.Fatal("an attempt in progress was forgotten")
	}
	if _, ok := j.get(fmt.Sprintf("call-%d", 3*maxTerminalAttempts-1)); !ok {
		t.Fatal("the latest attempt was forgotten")
	}
	info, err := os.Stat(filepath.Join(store, journalDir, journalFile))
	if err != nil {
		t.Fatal(err)
	}
	if limit := 2*j.compactedSize + compactSlackBytes + maxJournalLineBytes; info.Size() > limit {
		t.Fatalf("journal file is %d bytes, over %d", info.Size(), limit)
	}
	// A reopened journal holds the same bounded state.
	j.file.Close()
	reopened, err := openJournal(store, defaultJournalRetention, now)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.file.Close()
	if _, ok := reopened.get("in-progress"); !ok || len(reopened.attempts) > maxTerminalAttempts+maxTerminalAttempts/10+1 {
		t.Fatalf("reopened journal: %d attempts", len(reopened.attempts))
	}
}
