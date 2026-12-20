/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package reflexive

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"brique_engine/engine/circulation"
)

//brique:covers meaning.query | Text and presence filters resolve index paths through arrays.
//brique:covers meaning.query | EXISTS checks indexed presence
//brique:covers meaning.query | Numeric filters and ordering apply to supported numeric scalars
//brique:covers meaning.query | Negation inverts the entire filter.
//brique:covers meaning.query | External read rights are checked per element before counting the offset or page limit.
//brique:covers meaning.query | code invalid, reason invalid_filters
func TestMeaningQueryTypedSelection(t *testing.T) {
	f := newScopeFixture(t)
	const (
		catalog = "/root/catalog"
		public  = catalog + "/public"
		bpm     = "functional.music.bpm"
		styles  = "functional.music.styles"
		tag     = "functional.music.track"
	)
	putTrack := func(ctx, name, music string) {
		t.Helper()
		path := filepath.Join(f.root, ctx[len("/root/"):], "matter", name+MatterDescriptorExt)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		desc := fmt.Sprintf(`{"brique":{"name":%q},"objective":{"name":%q},"functional":{"music":{"track":"yes",%s}},"subjective":{}}`, name, name, music)
		if err := os.WriteFile(path, []byte(desc), 0644); err != nil {
			t.Fatal(err)
		}
	}
	putTrack(catalog, "mat_catalog_private", `"bpm":100,"styles":["Secret"]`)
	putTrack(catalog, "shared", `"bpm":120,"styles":["Garage","Jazzy"],"energy":3`)
	putTrack(public, "shared", `"bpm":120,"styles":["Garage"],"energy":"3"`)
	putTrack(public, "fraction", `"bpm":119.5,"styles":["Ambient"],"energy":3.5`)
	putTrack(public, "upper", `"bpm":135,"styles":["Jazzy"]`)
	putTrack(public, "fast", `"bpm":135.5,"styles":["Garage"]`)
	putTrack(public, "missing", `"styles":["Ambient"]`)
	putTrack(public, "null", `"bpm":null,"styles":[]`)
	putTrack(public, "text", `"bpm":"128","styles":["Jazzy"]`)
	putTrack(public, "array", `"bpm":[128,133],"styles":["Garage","Jazzy"]`)
	putTrack(public, "unsafe", `"bpm":9007199254740992`)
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
	filter := func(path, op string, value any) map[string]any {
		return map[string]any{"path": path, "op": op, "value": value}
	}
	base := func(filters ...any) map[string]any {
		return map[string]any{
			"element_kind": "matter", "ctx_id": catalog, "ctx_mode": "subtree",
			"filters": append([]any{filter(tag, "EQ", "yes")}, filters...),
		}
	}
	local := func(params map[string]any) circulation.Response {
		return f.local("meaning.query", params, f.loop.capSQLiteMeaningQuery)
	}
	checkRows := func(t *testing.T, response circulation.Response, want ...string) {
		t.Helper()
		if response.Status != "ok" {
			t.Fatalf("unexpected error: %#v", response.Error)
		}
		got := []string{}
		for _, row := range rowsOf(t, response) {
			got = append(got, row.ctx+"/"+row.name)
		}
		if len(want) == 0 {
			want = []string{}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	t.Run("numbers and logical array paths", func(t *testing.T) {
		energy := "functional.music.energy"
		checkRows(t, local(base(filter(energy, "eq", json.Number("3")))), catalog+"/shared")
		checkRows(t, local(base(filter(energy, "EQ", "3"))), public+"/shared")
		checkRows(t, local(base(filter(energy, "EQ", 3.5))), public+"/fraction")
		checkRows(t, local(base(filter(bpm, "GT", 135))), public+"/fast")
		checkRows(t, local(base(filter(bpm, "LT", 120))), public+"/fraction", catalog+"/mat_catalog_private")
		checkRows(t, local(base(filter(bpm, "GTE", 120), filter(bpm, "LTE", 135))), catalog+"/shared", public+"/shared", public+"/upper")
		checkRows(t, local(base(filter(bpm, "EQ", 128))))
		checkRows(t, local(base(filter(styles, "LIKE", []string{"Gar%", "Jaz%"}))), public+"/array", public+"/fast",
			catalog+"/shared", public+"/shared", public+"/text", public+"/upper")
	})
	t.Run("negation applies to the whole predicate", func(t *testing.T) {
		exclude := map[string]any{"path": styles, "op": "EQ", "value": []any{"Garage", "Jazzy"}, "not": true}
		checkRows(t, local(base(exclude)), public+"/fraction", catalog+"/mat_catalog_private", public+"/missing", public+"/null", public+"/unsafe")
		exclude["match"] = "all"
		checkRows(t, local(base(exclude)), public+"/fast", public+"/fraction", catalog+"/mat_catalog_private",
			public+"/missing", public+"/null", public+"/shared", public+"/text", public+"/unsafe", public+"/upper")
		checkRows(t, local(base(map[string]any{"path": bpm, "op": "EXISTS", "not": true})), public+"/missing")
		checkRows(t, local(base(map[string]any{"path": bpm, "op": "LT", "value": 135, "not": true},
			filter(bpm, "EXISTS", nil))), public+"/array", public+"/fast", public+"/null", public+"/text", public+"/unsafe", public+"/upper")
	})
	t.Run("invalid filter cannot broaden a selection", func(t *testing.T) {
		for _, malformed := range []any{
			map[string]any{"path": bpm, "op": "LTT", "value": 120},
			map[string]any{"path": bpm, "op": "EQ"},
			map[string]any{"path": bpm, "op": "LT", "value": "120"},
			map[string]any{"path": bpm, "op": "LT", "value": json.Number("9007199254740992")},
			map[string]any{"path": bpm, "op": "LT", "value": json.Number("1e400")},
			map[string]any{"path": bpm + ".[]", "op": "GT", "value": 120},
			map[string]any{"path": styles, "op": "EQ", "value": []any{"Garage", 3}},
			map[string]any{"path": styles, "op": "EQ", "value": []any{}},
			map[string]any{"path": styles, "op": "EQ", "value": " "},
			map[string]any{"path": styles, "op": "EXISTS", "not": "true"},
			map[string]any{"path": styles, "op": "EQ", "value": "Garage", "match": "AND"},
		} {
			r := local(base(malformed))
			if r.Status != "error" || r.Error == nil || r.Error.Code != "invalid" ||
				r.Error.Details["filter_index"] != 1 || r.Payload != nil {
				t.Errorf("filter=%v response=%+v error=%+v", malformed, r, r.Error)
			}
		}
	})
	t.Run("numeric ordering includes only scalar numbers", func(t *testing.T) {
		p := base()
		p["order_by"], p["order_path"] = "number", bpm
		checkRows(t, local(p), catalog+"/mat_catalog_private", public+"/fraction", catalog+"/shared", public+"/shared", public+"/upper", public+"/fast")
		p["order_direction"] = "desc"
		checkRows(t, local(p), public+"/fast", public+"/upper", catalog+"/shared", public+"/shared", public+"/fraction", catalog+"/mat_catalog_private")
		p["order_direction"] = "sideways"
		if r := local(p); r.Error == nil || r.Error.Code != "invalid" || r.Error.Details["reason"] != "invalid_order" {
			t.Fatalf("invalid sort direction: %#v", r)
		}
		delete(p, "order_direction")
		delete(p, "order_path")
		if r := local(p); r.Error == nil || r.Error.Code != "invalid" {
			t.Fatalf("missing numeric path: %#v", r)
		}
	})
	t.Run("signed pagination counts only authorized matches", func(t *testing.T) {
		p := base(filter(bpm, "GTE", 100), map[string]any{"path": styles, "op": "EQ", "value": "Jazzy", "not": true})
		p["order_by"], p["order_path"], p["limit"] = "number", bpm, 2
		call := func(offset int, direction string) circulation.Response {
			page := maps.Clone(p)
			page["offset"], page["order_direction"] = offset, direction
			return f.call("private-cut", "meaning.query", page, f.loop.capSQLiteMeaningQuery)
		}
		checkRows(t, call(0, "asc"), public+"/fraction", public+"/shared")
		checkRows(t, call(2, "asc"), public+"/fast")
		checkRows(t, call(4, "asc"))
		checkRows(t, call(0, "desc"), public+"/fast", public+"/shared")
		checkRows(t, call(2, "desc"), public+"/fraction")

		// The denied track would be first in this numeric selection.
		p = base(filter(bpm, "LT", 110))
		p["order_by"], p["order_path"], p["limit"] = "number", bpm, 1
		checkRows(t, call(0, "asc"))
	})
}
