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
      { gesture: "{Mod} + E", effect: "Switch between Edit and Use mode", where: "Semantic projection" },
      { gesture: "{Mod} + Enter", effect: "Commit the current selection", where: "Semantic projection, Use mode" },
      { gesture: "{Mod} + Enter", effect: "Run the Browse query with the current filter", where: "Inspection, Browse mode" },
      { gesture: "{Mod} + Enter", effect: "Apply the meaning changes to the inspected element", where: "Inspection, Inspect mode, Semantic projection" },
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
