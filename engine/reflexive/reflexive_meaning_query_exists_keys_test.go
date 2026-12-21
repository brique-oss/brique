/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package reflexive

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"brique_engine/engine/circulation"
)

// EXISTS with keys selects elements by the keys found under a path of their meaning: the Semantic projection
// of the editor browses with it when the values chosen in a window are keys, not leaf values.

//brique:covers meaning.query | EXISTS with keys checks indexed presence of path.key for the requested keys
func TestMeaningQueryExistsWithKeysSelectsByTheKeysUnderAPath(t *testing.T) {
	f := newScopeFixture(t)
	const catalog = "/root/catalog"
	put := func(name, cognition string) {
		t.Helper()
		path := filepath.Join(f.root, "catalog", "matter", name+MatterDescriptorExt)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		desc := fmt.Sprintf(`{"brique":{"name":%q},"objective":{"name":%q,"cognition":%s},"functional":{},"subjective":{}}`, name, name, cognition)
		if err := os.WriteFile(path, []byte(desc), 0644); err != nil {
			t.Fatal(err)
		}
	}
	put("evaluates", `{"evaluation":{"depth":"high"}}`)
	put("reasons", `{"reasoning":["deduction"]}`)
	put("both", `{"evaluation":"yes","reasoning":{"kind":"deduction"}}`)
	put("neither", `{"formalization":true}`)
	put("listed", `[{"evaluation":null}]`)
	old := time.Now().Add(-time.Minute)
	if err := filepath.WalkDir(f.root, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(path, old, old)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.loop.syncProjection(false); err != nil {
		t.Fatal(err)
	}
	query := func(filter map[string]any) circulation.Response {
		return f.local("meaning.query", map[string]any{
			"element_kind": "matter", "ctx_id": catalog, "filters": []any{filter},
		}, f.loop.capSQLiteMeaningQuery)
	}
	names := func(t *testing.T, response circulation.Response) []string {
		t.Helper()
		if response.Status != "ok" {
			t.Fatalf("unexpected error: %#v", response.Error)
		}
		got := []string{}
		for _, row := range rowsOf(t, response) {
			got = append(got, row.name)
		}
		return got
	}
	keys := []any{"evaluation", "reasoning"}

	t.Run("ANY: one of the keys, whatever lies under it, through arrays", func(t *testing.T) {
		got := names(t, query(map[string]any{"path": "objective.cognition", "op": "exists", "value": keys}))
		if want := []string{"both", "evaluates", "listed", "reasons"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
	t.Run("ALL: every key", func(t *testing.T) {
		got := names(t, query(map[string]any{"path": "objective.cognition", "op": "EXISTS", "value": keys, "match": "ALL"}))
		if want := []string{"both"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
	t.Run("a single key, and its negation", func(t *testing.T) {
		if got := names(t, query(map[string]any{"path": "objective.cognition", "op": "EXISTS", "value": "reasoning"})); !reflect.DeepEqual(got, []string{"both", "reasons"}) {
			t.Fatalf("got %v", got)
		}
		got := names(t, query(map[string]any{"path": "objective.cognition", "op": "EXISTS", "value": keys, "not": true}))
		if want := []string{"neither"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
	t.Run("without keys, EXISTS still tests the path itself", func(t *testing.T) {
		got := names(t, query(map[string]any{"path": "objective.cognition.reasoning", "op": "EXISTS"}))
		if want := []string{"both", "reasons"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})
	t.Run("a key is one path segment", func(t *testing.T) {
		for _, value := range []any{"", []any{}, []any{" "}, "evaluation.depth", "[]", []any{"evaluation", 3}, 3} {
			response := query(map[string]any{"path": "objective.cognition", "op": "EXISTS", "value": value})
			if response.Status == "ok" || response.Error == nil || response.Error.Code != circulation.ValueCodeInvalid {
				t.Fatalf("value %#v: %#v", value, response)
			}
		}
	})
}
