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

import { useCallback, useMemo, useState } from "react";
import { useBriqueSubstrate } from "../../../React_Substrate_Adapter/context.js";
import { createCapabilityClient } from "../../../Brique_Substrate/capability/index.js";
import { COMPLETE_HIERARCHY_READ, INCOMPLETE_SUBTREE_NOTICE, subtreeContexts } from "../subtreeContexts.js";
import { refusalText } from "../refusal.js";

export type ContextLifecycleSectionProps = {
  selectedContext: string | undefined;
};

function parentAndChild(contextPath: string): { parent: string; child: string } | undefined {
  const parts = contextPath.split("/").filter(Boolean);
  if (parts.length === 0) return undefined;
  const child = parts[parts.length - 1];
  const parent = "/" + parts.slice(0, -1).join("/");
  return { parent: parent || "/root", child };
}

export function ContextLifecycleSection({ selectedContext }: ContextLifecycleSectionProps) {
  const substrate = useBriqueSubstrate();
  const capabilityClient = useMemo(() => createCapabilityClient(substrate), [substrate]);
  const canAct = !!selectedContext;
  const [flashContext, setFlashContext] = useState(false);
  const [flashChildren, setFlashChildren] = useState(false);
  const isRoot = selectedContext === "/root";
  const derived = selectedContext && !isRoot ? parentAndChild(selectedContext) : undefined;

  // A restart is awaited: a refusal (control not granted, unknown child, stopped context) is shown, never lost (review X3-14).
  const [failure, setFailure] = useState<string | undefined>();

  const restart = useCallback(async (parent: string, child: string): Promise<string | undefined> => {
    try {
      const result = await substrate.mutate({ context: parent, capability: "restart", params: { child } });
      return refusalText(result.response);
    } catch (error) {
      return error instanceof Error ? error.message : String(error);
    }
  }, [substrate]);

  const handleRestartContext = useCallback(async () => {
    if (!derived) return;
    setFailure(undefined);
    setFailure(await restart(derived.parent, derived.child));
  }, [restart, derived]);

  const handleRestartChildren = useCallback(async () => {
    if (!selectedContext) return;
    setFailure(undefined);
    try {
      const result = await capabilityClient.read.structure(selectedContext, COMPLETE_HIERARCHY_READ);
      if (!result.ok || !result.payload) {
        setFailure("the children could not be read");
        return;
      }
      const subtree = subtreeContexts(result.payload, selectedContext);
      const failures: string[] = subtree.incomplete ? [INCOMPLETE_SUBTREE_NOTICE] : [];
      for (const child of subtree.children) {
        const refused = await restart(selectedContext, child);
        if (refused) failures.push(`${child}: ${refused}`);
      }
      setFailure(failures.length ? failures.join(" · ") : undefined);
    } catch (error) {
      setFailure(error instanceof Error ? error.message : String(error));
    }
  }, [restart, capabilityClient, selectedContext]);

  return (
    <section aria-label="Context Lifecycle" style={styles.root}>
      <div style={styles.label}>Context Lifecycle</div>
      {!canAct ? (
        <p style={styles.empty}>No context selected.</p>
      ) : (
        <div style={styles.actions}>
          <button
            disabled={isRoot}
            onClick={handleRestartContext}
            onMouseDown={() => !isRoot && setFlashContext(true)}
            onMouseUp={() => setFlashContext(false)}
            onMouseLeave={() => setFlashContext(false)}
            style={{ ...styles.button, ...(isRoot ? styles.buttonDisabled : undefined), ...(flashContext ? styles.buttonFlash : undefined) }}
            title={isRoot ? "Root context has no parent" : `Restart via ${derived?.parent}`}
            type="button"
          >
            Restart Context
          </button>
          <button
            onClick={handleRestartChildren}
            onMouseDown={() => setFlashChildren(true)}
            onMouseUp={() => setFlashChildren(false)}
            onMouseLeave={() => setFlashChildren(false)}
            style={{ ...styles.button, ...(flashChildren ? styles.buttonFlash : undefined) }}
            title="Restart all direct children"
            type="button"
          >
            Restart Children
          </button>
          {failure ? <p role="alert" style={styles.failure}>{failure}</p> : null}
        </div>
      )}
    </section>
  );
}

const styles: Record<string, React.CSSProperties> = {
  root: { display: "flex", flexDirection: "column", gap: 6, padding: "8px 10px", borderBottom: "1px solid var(--syn-border-soft)" },
  label: { fontSize: 9, fontWeight: 700, textTransform: "uppercase", letterSpacing: "0.08em", opacity: 0.4 },
  empty: { margin: 0, fontSize: 11, opacity: 0.4 },
  actions: { display: "flex", flexDirection: "column", gap: 4 },
  button: { alignSelf: "flex-start", border: "1px solid var(--syn-control-border)", borderRadius: 4, background: "var(--syn-control-bg)", color: "inherit", cursor: "pointer", fontFamily: "inherit", fontSize: 11, padding: "3px 8px" },
  buttonDisabled: { opacity: 0.3, cursor: "default" },
  failure: { margin: 0, fontSize: 11, color: "var(--syn-feedback-error)", overflowWrap: "anywhere" },
  buttonFlash: { background: "var(--syn-feedback-error-bg)", borderColor: "var(--syn-feedback-error)", color: "var(--syn-feedback-error)" },
};
