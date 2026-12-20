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

// Contract tests of ui.list and ui.open (engine/reflexive/capacity/ui.*.json).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

// uiWorld is a root Context whose registry knows which Contexts run and which
// UIs the web publication carries.
type uiWorld struct {
	*reflexiveContract
	registry *junction.ContextCommRegistry
}

func newUIWorld(t *testing.T, ctxID string) *uiWorld {
	c := newReflexiveContractAt(t, ctxID)
	w := &uiWorld{reflexiveContract: c, registry: junction.NewContextCommRegistry()}
	c.loop.frame.CtxCommReg = w.registry
	return w
}

func (w *uiWorld) context(rel, rootView, adapter, name string) {
	w.t.Helper()
	descriptor := filepath.ToSlash(filepath.Join(rel, ContextDescriptorFilename))
	w.put(descriptor, `{"brique":{"ctx_name":"x","children_list":[],"ui_config":{"root_view":"`+rootView+`","adapter":"`+adapter+`","host":"web","name":"`+name+`"}}}`)
}

func (w *uiWorld) run(ids ...string) {
	channel := make(chan junction.Delivery)
	for _, id := range ids {
		w.registry.Register(shared.ContextAddr(id), channel, id)
	}
}

func (w *uiWorld) publish(uis ...junction.PublishedUI) {
	w.t.Helper()
	if err := w.registry.InstallPublishedUIInventory("spub1_contract", uis); err != nil {
		w.t.Fatal(err)
	}
}

func published(contextPath, uiName string) junction.PublishedUI {
	return junction.PublishedUI{ContextPath: shared.ContextAddr(contextPath), UIName: uiName, URL: webUIURL(contextPath, uiName)}
}

func (w *uiWorld) listed() []string {
	w.t.Helper()
	out := w.ok(w.call("ui.list", map[string]any{}))
	entries, ok := out[circulation.KeyResult].([]any)
	if !ok {
		w.t.Fatalf("ui.list result: %v", out)
	}
	names := []string{}
	for _, raw := range entries {
		entry := raw.(map[string]any)
		if len(entry) != 3 || entry["url"] != webUIURL(entry["contextPath"].(string), entry["uiName"].(string)) {
			w.t.Fatalf("ui.list entry: %v", entry)
		}
		names = append(names, entry["contextPath"].(string)+"#"+entry["uiName"].(string))
	}
	return names
}

//brique:covers ui.list | The catalog is served from /root only.
//brique:covers ui.open | The catalog is served from /root only.
//brique:covers ui.list | code unavailable, reason ui_catalog_unavailable
//brique:covers ui.open | code unavailable, reason ui_catalog_unavailable
func TestUICatalogContractIsUnavailableOutsideAPublishedRoot(t *testing.T) {
	open := map[string]any{"contextPath": "/root", "uiName": "home"}

	// Not addressed to /root.
	kid := newUIWorld(t, "/root/kid")
	kid.context("", "RootView", "react", "home")
	kid.run("/root", "/root/kid")
	kid.publish(published("/root", "home"))
	kid.fails(kid.call("ui.list", map[string]any{}), circulation.ValueCodeUnavailable, "ui_catalog_unavailable")
	kid.fails(kid.call("ui.open", open), circulation.ValueCodeUnavailable, "ui_catalog_unavailable")

	// No web publication associated with the instance.
	w := newUIWorld(t, "/root")
	w.context("", "RootView", "react", "home")
	w.run("/root")
	w.fails(w.call("ui.list", map[string]any{}), circulation.ValueCodeUnavailable, "ui_catalog_unavailable")
	w.fails(w.call("ui.open", open), circulation.ValueCodeUnavailable, "ui_catalog_unavailable")

	// An active published Context whose descriptor cannot be read.
	w.publish(published("/root", "home"), published("/root/gone", "gone"))
	w.run("/root/gone")
	w.fails(w.call("ui.list", map[string]any{}), circulation.ValueCodeUnavailable, "ui_catalog_unavailable")
	w.put("gone/context.json", `{"brique":{"ui_config":{"root_view":"V","adapter":"react","name":"gone"}}} {}`)
	w.fails(w.call("ui.open", open), circulation.ValueCodeUnavailable, "ui_catalog_unavailable")
	w.put("gone/context.json", `{"brique":{"ui_config":{"root_view":"V","adapter":"react","name":"gone"}}}`)
	if got := w.listed(); !reflect.DeepEqual(got, []string{"/root#home", "/root/gone#gone"}) {
		t.Fatalf("listed: %v", got)
	}
}

//brique:covers ui.list | A UI is listed only when its Context is active
//brique:covers ui.list | A web UI is a Context whose ui_config
//brique:covers ui.open | A web UI is a Context whose ui_config
//brique:covers ui.open | A UI is listed only when its Context is active
//brique:covers ui.list | Internal editor UIs and inactive Contexts are absent.
//brique:covers ui.list | No filesystem path is returned. The result is sorted by contextPath, then uiName.
//brique:covers ui.list | The response payload carries result, possibly empty.
func TestUIListContractListsOnlyActivePublishedMatchingUIs(t *testing.T) {
	empty := newUIWorld(t, "/root")
	empty.context("", "RootView", "react", "home")
	empty.context("asleep", "SleepView", "react", "asleep")
	empty.publish(published("/root/asleep", "asleep"))
	empty.run("/root")
	if got := empty.listed(); len(got) != 0 {
		t.Fatalf("nothing active is published: %v", got)
	}

	w := newUIWorld(t, "/root")
	w.context("", "RootView", "react", "home")
	w.context("asleep", "SleepView", "react", "asleep")
	w.run("/root")

	w.context("b", "BView", "react", "")
	w.context("a", "AView", "react", "zeta")
	w.context("a/inner", "InnerView", "react", "inner")
	w.context("editor", "BriqueEditorRoot", "react", "editor")
	w.context("vue", "VueView", "vue", "vue")
	w.context("blank", "", "react", "blank")
	w.context("renamed", "RenamedView", "react", "new-name")
	w.context("moved", "MovedView", "react", "moved")
	w.run("/root/b", "/root/a", "/root/a/inner", "/root/editor", "/root/vue", "/root/blank", "/root/renamed", "/root/moved")
	moved := published("/root/moved", "moved")
	moved.URL = "/ui/ui1_stale/"
	w.publish(published("/root/b", "main"), published("/root/a", "zeta"), published("/root/a/inner", "inner"), published("/root", "home"),
		published("/root/editor", "editor"), published("/root/vue", "vue"), published("/root/blank", "blank"),
		published("/root/asleep", "asleep"), published("/root/renamed", "old-name"), moved)

	got := w.listed()
	want := []string{"/root#home", "/root/a#zeta", "/root/a/inner#inner", "/root/b#main"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("listed %v, want %v", got, want)
	}
	raw, _ := json.Marshal(w.ok(w.call("ui.list", map[string]any{})))
	if strings.Contains(string(raw), w.root) || strings.Contains(string(raw), "context.json") {
		t.Fatalf("a filesystem path in the catalog: %s", raw)
	}
	for _, absent := range [][2]string{{"/root/editor", "editor"}, {"/root/asleep", "asleep"}, {"/root/renamed", "old-name"}, {"/root/moved", "moved"}} {
		w.fails(w.call("ui.open", map[string]any{"contextPath": absent[0], "uiName": absent[1]}), circulation.ValueCodeNotFound, "ui_not_found")
	}
}

//brique:covers ui.open | contextPath and uiName are trimmed. The URL is relative to the current instance origin.
//brique:covers ui.open | No session or build is created.
//brique:covers ui.open | The response payload carries contextPath, uiName and url of the active UI.
//brique:covers ui.open | code invalid, reason invalid_ui_coordinate
//brique:covers ui.open | code not_found, reason ui_not_found
func TestUIOpenContract(t *testing.T) {
	w := newUIWorld(t, "/root")
	w.context("", "RootView", "react", "home")
	w.context("app", "AppView", "react", "app")
	w.run("/root", "/root/app")
	w.publish(published("/root", "home"), published("/root/app", "app"))
	before := w.snapshot()

	out := w.ok(w.call("ui.open", map[string]any{"contextPath": " /root/app ", "uiName": "\tapp "}))
	want := map[string]any{"contextPath": "/root/app", "uiName": "app", "url": webUIURL("/root/app", "app")}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("ui.open = %v, want %v", out, want)
	}
	if url := out["url"].(string); !strings.HasPrefix(url, "/ui/") || strings.Contains(url, "://") {
		t.Fatalf("the URL must be relative to the instance origin: %s", url)
	}
	if home := w.ok(w.call("ui.open", map[string]any{"contextPath": "/root", "uiName": "home"})); home["url"] != "/" {
		t.Fatalf("the root UI: %v", home)
	}
	for _, params := range []map[string]any{
		{}, {"contextPath": "/root/app"}, {"uiName": "app"},
		{"contextPath": "root/app", "uiName": "app"}, {"contextPath": "/root/../secret", "uiName": "app"},
		{"contextPath": "/root//app", "uiName": "app"}, {"contextPath": "/root/app/", "uiName": "app"},
		{"contextPath": "/other", "uiName": "app"}, {"contextPath": "/root/a\\b", "uiName": "app"},
		{"contextPath": "/root/app", "uiName": " "}, {"contextPath": "/root/app", "uiName": "a\nb"}, {"contextPath": "/root/app", "uiName": "a\x00b"},
		{"contextPath": 3, "uiName": "app"},
	} {
		w.fails(w.call("ui.open", params), circulation.ValueCodeInvalid, "invalid_ui_coordinate")
	}
	w.fails(w.call("ui.open", map[string]any{"contextPath": "/root/app", "uiName": "App"}), circulation.ValueCodeNotFound, "ui_not_found")
	w.fails(w.call("ui.open", map[string]any{"contextPath": "/root/none", "uiName": "app"}), circulation.ValueCodeNotFound, "ui_not_found")
	w.unchanged(before, "ui.open")
	if _, err := os.Stat(filepath.Join(w.root, "app", "ui")); !os.IsNotExist(err) {
		t.Fatal("ui.open built something")
	}
}

//brique:covers ui.list | The static Spark catalog grants no access
//brique:covers ui.open | The admission door requires context read on the target contextPath
func TestUICatalogContractAnExternalCallerSeesOnlyWhatItMayRead(t *testing.T) {
	f := newScopeFixture(t)
	for _, rel := range []string{"catalog/public", "hidden", "other"} {
		descriptor := filepath.Join(f.root, filepath.FromSlash(rel), ContextDescriptorFilename)
		if err := os.WriteFile(descriptor, []byte(`{"brique":{"ctx_name":"`+filepath.Base(rel)+`","children_list":[],"ui_config":{"root_view":"V","adapter":"react","name":"main"}}}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	channel := make(chan junction.Delivery)
	for _, id := range []string{"/root", "/root/catalog/public", "/root/hidden", "/root/other"} {
		f.registry.Register(shared.ContextAddr(id), channel, id)
	}
	if err := f.registry.InstallPublishedUIInventory("spub1_contract", []junction.PublishedUI{
		published("/root/catalog/public", "main"), published("/root/hidden", "main"), published("/root/other", "main"),
	}); err != nil {
		t.Fatal(err)
	}
	names := func(resp circulation.Response) []string {
		out := []string{}
		items, _ := scopeMap(t, resp.Payload)[circulation.KeyResult].([]any)
		for _, raw := range items {
			out = append(out, raw.(map[string]any)["contextPath"].(string))
		}
		return out
	}
	if got := names(f.local("ui.list", map[string]any{}, f.loop.capUIList)); !reflect.DeepEqual(got, []string{"/root/catalog/public", "/root/hidden", "/root/other"}) {
		t.Fatalf("a local caller sees every UI: %v", got)
	}
	// "holes" reads the whole instance except /root/hidden.
	if resp := f.rawCall("holes", "ui.list", map[string]any{}); !reflect.DeepEqual(names(resp), []string{"/root/catalog/public", "/root/other"}) {
		t.Fatalf("a reader without /root/hidden: %s", shapeOf(resp))
	}
	if got := names(f.callHandlerOnly("catalog", "ui.list", map[string]any{}, f.loop.capUIList)); !reflect.DeepEqual(got, []string{"/root/catalog/public"}) {
		t.Fatalf("the catalog reader: %v", got)
	}

	opened := f.rawCall("holes", "ui.open", map[string]any{"contextPath": "/root/other", "uiName": "main"})
	if opened.Status != circulation.ValueStatusOK {
		t.Fatalf("a readable UI: %#v", opened)
	}
	refused := shapeOf(f.rawCall("holes", "ui.open", map[string]any{"contextPath": "/root/hidden", "uiName": "main"}))
	absent := shapeOf(f.rawCall("holes", "ui.open", map[string]any{"contextPath": "/root/other", "uiName": "ghost"}))
	if refused != absent || !strings.Contains(refused, `"not_found"`) {
		t.Fatalf("a refused UI must answer like an absent one:\n  %s\n  %s", refused, absent)
	}
}
