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

/*
 * Catalogue of the editor's keyboard shortcuts and hidden mouse gestures.
 * It is the single source the Help dialog renders. Any change to a key or
 * mouse handler in the editor updates this catalogue in the same step.
 */

export type ShortcutEntry = {
  /** The gesture, e.g. "{Mod} + E" or "Middle-click". {Mod} {Alt} {Shift} {Ctrl} are rendered per platform by formatGesture. */
  gesture: string;
  /** What the gesture does. */
  effect: string;
  /** Where the gesture applies, when narrower than the section. */
  where?: string;
};

export type ShortcutSection = {
  title: string;
  entries: ShortcutEntry[];
};

/** Names that carry these gestures: element names, references, result rows. */
const ELEMENT_TARGETS = "element names, references in flows, Browse / Search / Inspect results, History entries";

export const SHORTCUT_CATALOG: ShortcutSection[] = [
  {
    title: "Elements and references",
    entries: [
      { gesture: "Click", effect: "Select the element and show it in Inspection (a capacity reference in a flow opens in the Flow projection)", where: ELEMENT_TARGETS },
      { gesture: "{Mod} + click", effect: "Activate the element's context", where: ELEMENT_TARGETS },
      { gesture: "{Shift} + click", effect: "Open the document or matter (file, path, content)", where: "documents and matters" },
      { gesture: "Hold {Ctrl} + hover", effect: "Show a quick preview window of the element", where: ELEMENT_TARGETS + ", hierarchy nodes" },
      { gesture: "Middle-click", effect: "Open the element or context in a new tab", where: "elements, contexts, breadcrumb, lineage, hierarchy nodes" },
      { gesture: "Click outside the preview", effect: "Close the preview window" },
    ],
  },
  {
    title: "Context navigation (Structure)",
    entries: [
      { gesture: "Click", effect: "Activate an ancestor context", where: "breadcrumb segments" },
      { gesture: "Click", effect: "Inspect the active context's descriptor", where: "context summary" },
      { gesture: "Double-click", effect: "Activate the context", where: "child context bubbles, lineage, parent / children relations, hierarchy nodes" },
      { gesture: "Scroll up", effect: "Dive into the child context under the pointer", where: "child context bubbles" },
      { gesture: "Scroll down", effect: "Go up to the parent context", where: "context map" },
      { gesture: "Click", effect: "Expand hidden children", where: "overflow node of the hierarchy" },
      { gesture: "Drag", effect: "Pan the hierarchy", where: "hierarchy overview" },
    ],
  },
  {
    title: "Canvases (Semantic, Flow)",
    entries: [
      { gesture: "Drag the background", effect: "Pan the canvas" },
      { gesture: "Scroll", effect: "Pan the canvas" },
      { gesture: "{Ctrl} + scroll / pinch", effect: "Zoom around the pointer" },
    ],
  },
  {
    title: "Semantic projection and Inspection",
    entries: [
      { gesture: "{Mod} + E", effect: "Switch between Edit and Use mode (Use, or the Use button, selects the default values and shows Browse; {Mod} + Enter runs it)", where: "Semantic projection, while no element is inspected" },
      { gesture: "Click Default", effect: "Choose the defaults of the window: the values or keys clicked while it is on are selected when the view is used", where: "Semantic projection, Edit mode, window header" },
      { gesture: "Click a value or key", effect: "Default on: make it a default (dashed outline). Default off: a value is marked for the remove (−) button, a key opens", where: "Semantic projection, Edit mode" },
      { gesture: "Click a value or key", effect: "Select it for Browse ({Mod} + Enter runs the query): a value finds the elements whose meaning has this value at the window's path, a key the elements whose meaning has this key under it", where: "Semantic projection, Use mode" },
      { gesture: "Click a value", effect: "Add it to or remove it from the inspected element's meaning ({Mod} + Enter applies). A key is not part of a meaning: it is dimmed, and a click on it changes nothing and says why", where: "Semantic projection, Inspection in Inspect mode" },
      { gesture: "Click OR / AND", effect: "Match any (OR) or all (AND) of the values or keys selected in the window; windows combine with AND (in Edit, for the default values)", where: "Semantic projection, window header" },
      { gesture: "{Mod} + Enter", effect: "Run the Browse query with the current selection (Browse says when the selection changed since the last run)", where: "Inspection, Browse mode" },
      { gesture: "{Mod} + Enter", effect: "Apply the meaning changes to the inspected element (Inspection says when changes are waiting, and when changes not applied were discarded by selecting another element)", where: "Inspection, Inspect mode, Semantic projection" },
      { gesture: "Enter", effect: "Run the search", where: "Search field" },
    ],
  },
  {
    title: "Tabs and windows",
    entries: [
      { gesture: "Drag a tab", effect: "Reorder the tabs" },
      { gesture: "Drag a file name", effect: "Open the file in another application", where: "Open dialog of a document or matter" },
      { gesture: "Enter", effect: "Confirm", where: "dialogs and inline forms" },
      { gesture: "Escape", effect: "Close or cancel", where: "dialogs, value entry, capacity list" },
      { gesture: "Enter / Space", effect: "Select the intention", where: "Trace flow nodes" },
    ],
  },
];
