// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package reflexive

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

// The newest events are read first (review E-01, E-05): a page in ts_ns DESC reads the segments from the newest and stops
// once offset+limit events match, so a bound cuts the oldest part, never the newest; an instance read shares its budget
// between the Contexts (E-02).

const orderTestPerSegment = 5

func writeOrderedSegments(t *testing.T, traceDir, prefix string, base time.Time, segments int) {
	t.Helper()
	for s := 0; s < segments; s++ {
		start := base.Add(time.Duration(s) * time.Hour)
		lines := make([]map[string]any, 0, orderTestPerSegment)
		for i := 0; i < orderTestPerSegment; i++ {
			lines = append(lines, map[string]any{
				circulation.KeyTS:          start.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano),
				circulation.KeyContextId:   "/root",
				circulation.KeyTraceKind:   circulation.ValueTraceCommIngress,
				circulation.KeyFamily:      "comm",
				circulation.KeyIntentionId: fmt.Sprintf("%s-%02d-%d", prefix, s, i),
				circulation.KeyMsgKind:     "intention",
			})
		}
		writeTraceSegment(t, traceDir, start, lines)
	}
}

func eventIDs(events []map[string]any) []string {
	out := make([]string, 0, len(events))
	for _, event := range events {
		out = append(out, fmt.Sprint(event[circulation.KeyIntentionId]))
	}
	return out
}

func TestADescendingPageReadsTheNewestSegmentsOnly(t *testing.T) {
	traceDir := filepath.Join(t.TempDir(), traceDirName)
	writeOrderedSegments(t, traceDir, "e", time.Now().UTC().Add(-30*time.Hour), 20)

	events, diags, err := traceReadEvents(traceDir, false, 0, 0, nil, "ts_ns DESC", 5, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := eventIDs(events); fmt.Sprint(got) != "[e-19-4 e-19-3 e-19-2 e-19-1 e-19-0]" {
		t.Fatalf("newest page = %v", got)
	}
	if files := diags["files_scanned"]; files != 1 {
		t.Fatalf("the newest page read %v segments, want 1", files)
	}

	events, diags, err = traceReadEvents(traceDir, false, 0, 0, nil, "ts_ns DESC", 4, 8, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := eventIDs(events); fmt.Sprint(got) != "[e-18-1 e-18-0 e-17-4 e-17-3]" {
		t.Fatalf("page at offset 8 = %v", got)
	}
	if files := diags["files_scanned"]; files != 3 {
		t.Fatalf("offset 8 + limit 4 read %v segments, want 3", files)
	}
}

func TestABoundCutsTheOldestEventsNotTheNewest(t *testing.T) {
	traceDir := filepath.Join(t.TempDir(), traceDirName)
	writeOrderedSegments(t, traceDir, "e", time.Now().UTC().Add(-30*time.Hour), 20)
	previous := traceBytesScannedLimit
	traceBytesScannedLimit = 3 * 1024 // about four segments
	defer func() { traceBytesScannedLimit = previous }()

	filters := map[string]any{circulation.KeyIntentionId: "e-19-2"}
	events, diags, err := traceReadEvents(traceDir, false, 0, 0, filters, "ts_ns DESC", 10, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := eventIDs(events); fmt.Sprint(got) != "[e-19-2]" {
		t.Fatalf("an event of the newest segment was not found under the bound: %v (%v)", got, diags)
	}
}

func TestAnInstanceSearchFindsTheNewestEventsOfEveryContext(t *testing.T) {
	root := t.TempDir()
	writeOrderedSegments(t, filepath.Join(root, traceDirName), "root", time.Now().UTC().Add(-30*time.Hour), 20)
	writeOrderedSegments(t, filepath.Join(root, "child", traceDirName), "child", time.Now().UTC().Add(-30*time.Hour), 20)
	previous := traceBytesScannedLimit
	traceBytesScannedLimit = 3 * 1024
	defer func() { traceBytesScannedLimit = previous }()

	sources := []traceFolderSource{
		{ContextID: shared.RootContextID, Path: filepath.Join(root, traceDirName)},
		{ContextID: "/root/child", Path: filepath.Join(root, "child", traceDirName)},
	}
	for _, id := range []string{"root-19-3", "child-19-3"} {
		filters := map[string]any{circulation.KeyIntentionId: id}
		events, diags, err := traceReadEventsFromFolders(sources, false, 0, 0, filters, "ts_ns DESC", 10, 0, false, time.Now().Add(maxTraceInstanceDuration))
		if err != nil {
			t.Fatal(err)
		}
		if got := eventIDs(events); fmt.Sprint(got) != "["+id+"]" {
			t.Fatalf("instance search for %s = %v (%v)", id, got, diags)
		}
	}
}

func TestEachContextGetsAShareOfTheInstanceBudget(t *testing.T) {
	now := time.Now()
	deadline := now.Add(3 * time.Second)
	if got := traceFolderDeadline(now, deadline, 3); got != now.Add(time.Second) {
		t.Fatalf("first of three = %v after now", got.Sub(now))
	}
	if got := traceFolderDeadline(now, deadline, 1); got != deadline {
		t.Fatalf("the last one gets what is left, got %v", got.Sub(now))
	}
	if got := traceFolderDeadline(deadline.Add(time.Second), deadline, 2); got != deadline {
		t.Fatalf("past the deadline: %v", got)
	}
}
