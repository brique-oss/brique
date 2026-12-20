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

import { useEffect, useState } from "react";
import { SHORTCUT_CATALOG } from "./shortcutCatalog.js";
import { formatGesture } from "../shared/platformKeys.js";

export function HelpButton() {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button
        type="button"
        aria-label="Show shortcuts and gestures"
        title="Shortcuts and gestures"
        onClick={() => setOpen(true)}
        style={styles.button}
      >
        ?
      </button>
      {open && <HelpDialog onClose={() => setOpen(false)} />}
    </>
  );
}

function HelpDialog({ onClose }: { onClose: () => void }) {
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [onClose]);

  return (
    <div style={styles.overlay} role="presentation" onMouseDown={(e) => { if (e.target === e.currentTarget) onClose(); }}>
      <div style={styles.dialog} role="dialog" aria-modal="true" aria-label="Shortcuts and gestures">
        <div style={styles.header}>
          <div>
            <div style={styles.title}>Shortcuts and gestures</div>
            <div style={styles.subtitle}>Keyboard shortcuts and the actions hidden behind clicks, scrolls and drags · Escape to close</div>
          </div>
          <button type="button" aria-label="Close" style={styles.closeButton} onClick={onClose}>×</button>
        </div>
        <div style={styles.body}>
          {SHORTCUT_CATALOG.map((section) => (
            <section key={section.title} style={styles.section}>
              <div style={styles.sectionTitle}>{section.title}</div>
              <table style={styles.table}>
                <tbody>
                  {section.entries.map((entry, index) => (
                    <tr key={index}>
                      <td style={styles.gestureCell}><kbd style={styles.kbd}>{formatGesture(entry.gesture)}</kbd></td>
                      <td style={styles.effectCell}>
                        {entry.effect}
                        {entry.where && <div style={styles.where}>{entry.where}</div>}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </section>
          ))}
        </div>
      </div>
    </div>
  );
}

const styles: Record<string, React.CSSProperties> = {
  button: {
    alignSelf: "stretch",
    border: "1px solid var(--syn-border-medium, rgba(255,255,255,0.2))",
    borderRadius: 4,
    padding: "0 10px",
    background: "var(--syn-nav-panel-bg, rgba(255,255,255,0.08))",
    color: "var(--syn-text-secondary, rgba(232,234,237,0.75))",
    cursor: "pointer",
    fontFamily: "inherit",
    fontWeight: 700,
    fontSize: 14,
    whiteSpace: "nowrap",
    minWidth: 34,
  },
  overlay: {
    position: "fixed",
    inset: 0,
    zIndex: 2000,
    display: "flex",
    alignItems: "center",
    justifyContent: "center",
    background: "rgba(0,0,0,0.52)",
    color: "var(--syn-text-primary, #e8eaed)",
    fontFamily: "monospace",
  },
  dialog: {
    width: 760,
    maxWidth: "calc(100vw - 40px)",
    maxHeight: "calc(100vh - 60px)",
    display: "flex",
    flexDirection: "column",
    borderRadius: 12,
    border: "1px solid var(--syn-border-medium, rgba(255,255,255,0.16))",
    background: "var(--syn-surface-overlay, #202124)",
    boxShadow: "0 24px 70px rgba(0,0,0,0.45)",
    overflow: "hidden",
  },
  header: {
    display: "flex",
    alignItems: "flex-start",
    justifyContent: "space-between",
    gap: 16,
    padding: "16px 18px",
    borderBottom: "1px solid var(--syn-border-soft, rgba(255,255,255,0.1))",
  },
  title: { fontSize: 14, fontWeight: 800 },
  subtitle: { marginTop: 4, fontSize: 11, color: "var(--syn-text-muted, rgba(232,234,237,0.55))" },
  closeButton: {
    border: 0,
    background: "transparent",
    color: "var(--syn-text-secondary, rgba(232,234,237,0.75))",
    cursor: "pointer",
    font: "inherit",
    fontSize: 18,
  },
  body: { overflowY: "auto", padding: "8px 18px 18px" },
  section: { marginTop: 14 },
  sectionTitle: {
    fontSize: 11,
    fontWeight: 800,
    textTransform: "uppercase",
    letterSpacing: 0.6,
    color: "var(--syn-text-muted, rgba(232,234,237,0.55))",
    marginBottom: 6,
  },
  table: { width: "100%", borderCollapse: "collapse", fontSize: 12 },
  gestureCell: { width: 200, padding: "5px 12px 5px 0", verticalAlign: "top", whiteSpace: "nowrap" },
  effectCell: {
    padding: "5px 0",
    verticalAlign: "top",
    borderBottom: "1px solid var(--syn-border-soft, rgba(255,255,255,0.06))",
  },
  kbd: {
    display: "inline-block",
    padding: "2px 7px",
    borderRadius: 4,
    border: "1px solid var(--syn-border-medium, rgba(255,255,255,0.2))",
    background: "var(--syn-nav-panel-bg, rgba(255,255,255,0.08))",
    fontFamily: "inherit",
    fontSize: 11,
  },
  where: { marginTop: 2, fontSize: 11, color: "var(--syn-text-muted, rgba(232,234,237,0.55))" },
};
