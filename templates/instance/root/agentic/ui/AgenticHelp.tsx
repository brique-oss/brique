/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 *
 * Agentic in Brique — conceptual, user-facing help.
 * Drop-in replacement for agentic/ui/AgenticHelp.tsx.
 */
import React, { useId, useRef, useState } from "react";
import { styles } from "./styles.ts";

type Topic = "overview" | "world" | "vocabularies" | "memory" | "requirements" | "continuities" | "examples";
const topics: { id: Topic; label: string }[] = [
  { id: "overview", label: "The whole picture" },
  { id: "world", label: "Act in the world" },
  { id: "vocabularies", label: "Action & cognition" },
  { id: "memory", label: "Memory" },
  { id: "requirements", label: "Requirements" },
  { id: "continuities", label: "Continuities" },
  { id: "examples", label: "In practice" },
];

const t: Record<string, React.CSSProperties> = {
  dialog: { boxSizing: "border-box", width: "calc(100% - 24px)", maxWidth: 950, height: "min(790px, calc(100dvh - 24px))", maxHeight: "calc(100dvh - 24px)", padding: 0, borderRadius: 14, border: "1px solid var(--syn-border-medium, #353745)", background: "var(--syn-surface-overlay, #191a26)", color: "var(--syn-text-primary, #e8eaed)", font: "inherit", lineHeight: 1.65, overflow: "hidden" },
  shell: { display: "flex", flexDirection: "column", height: "100%", minHeight: 0 },
  head: { padding: "21px 24px 16px", borderBottom: "1px solid var(--syn-border-medium, #353745)", display: "flex", alignItems: "start", justifyContent: "space-between", gap: 12 },
  title: { margin: "3px 0 2px", fontSize: 24, lineHeight: 1.2 },
  eyebrow: { fontSize: 10, textTransform: "uppercase", letterSpacing: "0.13em", color: "var(--syn-text-secondary, #b4b5c2)", fontWeight: 700 },
  lead: { margin: "4px 0 0", color: "var(--syn-text-secondary, #b4b5c2)", fontSize: 13 },
  nav: { display: "flex", gap: 5, flexWrap: "wrap", padding: "11px 20px", borderBottom: "1px solid var(--syn-border-medium, #353745)" },
  tab: { font: "inherit", fontSize: 12, cursor: "pointer", background: "transparent", color: "var(--syn-text-secondary, #b4b5c2)", border: "1px solid transparent", padding: "6px 10px", borderRadius: 7 },
  selected: { background: "var(--syn-surface-raised, #292b39)", color: "var(--syn-text-primary, #fff)", border: "1px solid var(--syn-border-medium, #45475b)" },
  body: { padding: "22px 26px 40px", overflowY: "auto", flex: 1, minHeight: 0, fontSize: 14 },
  h2: { margin: "0 0 11px", fontSize: 20, lineHeight: 1.3 },
  h3: { margin: "22px 0 7px", fontSize: 15 },
  p: { margin: "8px 0 12px" },
  muted: { color: "var(--syn-text-secondary, #b4b5c2)" },
  callout: { borderLeft: "3px solid var(--syn-accent, #8a9cff)", background: "var(--syn-surface-raised, #252733)", padding: "11px 15px", margin: "16px 0", borderRadius: 5 },
  grid: { display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(210px, 1fr))", gap: 10, margin: "15px 0" },
  card: { border: "1px solid var(--syn-border-medium, #353745)", borderRadius: 10, padding: "12px 14px", background: "var(--syn-surface-raised, #222431)" },
  cap: { fontSize: 10, letterSpacing: ".07em", textTransform: "uppercase", color: "var(--syn-text-secondary, #b4b5c2)", marginBottom: 5 },
  code: { fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace", fontSize: ".91em" },
  details: { borderTop: "1px solid var(--syn-border-medium, #353745)", padding: "10px 0" },
  summary: { cursor: "pointer", fontWeight: 600 },
  detailBody: { paddingTop: 10, color: "var(--syn-text-secondary, #b4b5c2)" },
  example: { border: "1px solid var(--syn-border-medium, #353745)", padding: "12px 14px", borderRadius: 9, margin: "12px 0" },
  diagram: { background: "var(--syn-surface-raised, #222431)", border: "1px solid var(--syn-border-medium, #353745)", borderRadius: 11, padding: 14, overflowX: "auto", margin: "16px 0" },
  diagramText: { fill: "var(--syn-text-primary, #e8eaed)", fontFamily: "inherit" },
};

function Box({ label, children }: { label: string; children: React.ReactNode }) {
  return <article style={t.card}><div style={t.cap}>{label}</div><div>{children}</div></article>;
}
function Note({ children }: { children: React.ReactNode }) { return <div style={t.callout}>{children}</div>; }
function More({ title, children }: { title: string; children: React.ReactNode }) {
  return <details style={t.details}><summary style={t.summary}>{title}</summary><div style={t.detailBody}>{children}</div></details>;
}
function Example({ title, children }: { title: string; children: React.ReactNode }) { return <div style={t.example}><div style={t.cap}>{title}</div>{children}</div>; }

/** Explanatory diagram, not a map of internal runtime functions. */
function WorldDiagram() {
  const nodes = [
    { x: 12, y: 8, w: 656, h: 46, title: "INTENTION", sub: "What the person asks the agent to understand or accomplish" },
    { x: 12, y: 98, w: 656, h: 46, title: "PILOT · CONTINUITY", sub: "Interpret, discover, act, observe and continue" },
    { x: 12, y: 189, w: 208, h: 80, title: "WORLD", sub: "Contexts · Capacities · Matters · Documents" },
    { x: 237, y: 189, w: 208, h: 80, title: "MEMORY", sub: "Situated experiences, evoked when relevant" },
    { x: 462, y: 189, w: 206, h: 80, title: "REQUIREMENTS", sub: "Needs for the world to evolve" },
  ];
  return <div style={t.diagram} role="img" aria-label="An intention drives a Pilot in a Continuity, which can mobilize resources of the world, memories and requirements.">
    <svg viewBox="0 0 680 286" style={{ width: "100%", minWidth: 510, display: "block" }} aria-hidden="true">
      <defs><marker id="brique-arrow" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse"><path d="M0 0 L10 5 L0 10 z" fill="#8b91ad" /></marker></defs>
      {nodes.map((n, i) => <g key={n.title}><rect x={n.x} y={n.y} width={n.w} height={n.h} rx="10" fill={i === 1 ? "#343b52" : "#292d3b"} stroke="#68708b" strokeWidth="1"/><text x={n.x + n.w / 2} y={n.y + (i < 2 ? 18 : 28)} fill="#fafaff" textAnchor="middle" fontSize="12" fontWeight="700">{n.title}</text><text x={n.x + n.w / 2} y={n.y + (i < 2 ? 34 : 50)} textAnchor="middle" fill="#d3d5e0" fontSize="10">{n.sub}</text></g>)}
      <path d="M340 54 V96 M340 144 V164 H116 V187 M340 164 V187 M340 164 H565 V187" fill="none" stroke="#8b91ad" strokeWidth="2" markerEnd="url(#brique-arrow)" />
    </svg>
    <div style={{ ...t.muted, fontSize: 12 }}>A conceptual view: the same activity can engage the world, recall past experience and express what is missing.</div>
  </div>;
}
function LoopDiagram() {
  const steps = ["Discover by meaning", "Read the contract", "Mobilize a resource", "Observe the result", "Continue / delegate / report"];
  return <div style={t.diagram} role="img" aria-label="The pilot discovers, reads a contract, acts, observes the result, then continues, delegates or reports.">
    <svg viewBox="0 0 720 130" style={{ width: "100%", minWidth: 530, display: "block" }} aria-hidden="true">
      {steps.map((s, i) => { const x = 7 + i * 143; return <g key={s}><rect x={x} y="26" width="132" height="70" rx="9" fill={i === 2 ? "#37455a" : "#292d3b"} stroke="#66718a"/><text x={x + 66} y="55" fill="#fff" textAnchor="middle" fontSize="10.5" fontWeight="600">{s.split(" ").slice(0, i === 4 ? 1 : 2).join(" ")}</text><text x={x + 66} y="71" fill="#cfd3e0" textAnchor="middle" fontSize="10">{s.split(" ").slice(i === 4 ? 1 : 2).join(" ")}</text>{i < 4 && <path d={`M${x + 132} 61 h9`} stroke="#aab1c9" strokeWidth="1.7"/>}</g>; })}
    </svg>
  </div>;
}

export function AgenticHelp() {
  const dialog = useRef<HTMLDialogElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const id = useId();
  const [topic, setTopic] = useState<Topic>("overview");
  const select = (value: Topic) => { setTopic(value); content.current?.scrollTo({ top: 0 }); };
  return <>
    <button type="button" style={styles.ghost} aria-haspopup="dialog" aria-controls={id} onClick={() => { select("overview"); dialog.current?.showModal(); }}>Agentic in Brique</button>
    <dialog id={id} aria-labelledby={`${id}-title`} ref={dialog} style={t.dialog} onClick={(event) => { if (event.target === dialog.current) dialog.current.close(); }}>
      <div style={t.shell}>
        <header style={t.head}>
          <div><div style={t.eyebrow}>BRIQUE · AGENTIC WORLD</div><h2 id={`${id}-title`} style={t.title}>Agentic in Brique</h2><p style={t.lead}>What an agent can discover, mobilize, remember and express in Brique.</p></div>
          <button type="button" style={styles.ghost} aria-label="Close help" onClick={() => dialog.current?.close()}>Close ×</button>
        </header>
        <nav style={t.nav} aria-label="Help chapters">{topics.map(x => <button key={x.id} type="button" aria-current={x.id === topic ? "page" : undefined} onClick={() => select(x.id)} style={{ ...t.tab, ...(x.id === topic ? t.selected : {}) }}>{x.label}</button>)}</nav>
        <div ref={content} style={t.body}>
          {topic === "overview" && <section>
            <h2 style={t.h2}>An agent inhabits a world it can understand and transform</h2>
            <p style={t.p}>In Brique, an agent activity takes place in a structured world: <strong>Contexts</strong> give resources a place, <strong>Capacities</strong> describe possible transformations, <strong>Matters</strong> hold substance, and <strong>Documents</strong> preserve descriptions, understanding and situated experiences.</p>
            <WorldDiagram />
            <p style={t.p}>As it works, the agent can discover what exists by meaning, mobilize authorized resources, distribute a task into another Continuity, recall relevant experiences, and express what the world still needs through Requirements.</p>
            <div style={t.grid}>
              <Box label="Action">Find an existing resource and use its current contract.</Box>
              <Box label="Cognition">Discover resources that support a way of reasoning or working.</Box>
              <Box label="Memory">Preserve experiences in the world and encounter them again.</Box>
              <Box label="Requirement">Make a missing or insufficient possibility explicit and discoverable.</Box>
            </div>
            <Note><strong>The connecting idea:</strong> action, cognition, memory and requirements are not four separate chat histories. They become discoverable through the meanings and elements of the Brique world.</Note>
          </section>}

          {topic === "world" && <section>
            <h2 style={t.h2}>The world gives the agent a vocabulary of action</h2>
            <p style={t.p}>An agent does not need to start with a hard-coded list of everything it can do. It can explore Brique's semantic vocabulary, discover elements matching an intention and consult their current descriptions.</p>
            <LoopDiagram />
            <div style={t.grid}>
              <Box label="Context">Where an element belongs and where its responsibility is situated.</Box>
              <Box label="Capacity">What transformation is available, with which inputs, outputs and conditions.</Box>
              <Box label="Matter">What substance or state may be consulted or transformed.</Box>
              <Box label="Document · Schema · Structure">What can be understood, what forms are expected and how the world is organized.</Box>
            </div>
            <h3 style={t.h3}>Discovery is not invocation</h3>
            <p style={t.p}>A Pilot may discover a Capacity through <code style={t.code}>vocabulary.query</code> and <code style={t.code}>meaning.query</code>, then read its contract through the appropriate reading Capacity. Finding an element never means that it has been executed or that the agent is authorized to use it.</p>
            <Example title="A real kind of request"><em>“Find the LLM Capacity that calls Anthropic. Explain its contract without invoking it.”</em><p style={t.muted}>The Pilot can navigate the semantic field, identify the element and report what its contract establishes.</p></Example>
            <More title="Why contracts matter">The current contract, not the model's recollection, defines how an element is used. Responses must be interpreted by their actual status and content; a successful tool transport does not necessarily mean a successful operation.</More>
          </section>}

          {topic === "vocabularies" && <section>
            <h2 style={t.h2}>Two complementary forms of discovery: action and cognition</h2>
            <p style={t.p}>Brique can qualify resources by <strong>what they do</strong> and by <strong>what cognitive possibilities they offer</strong>. The agent can travel through meanings rather than depend on remembering names.</p>
            <div style={t.grid}>
              <Box label="Action · Resources"><strong>“What can I mobilize?”</strong><p style={t.p}>Search the world's semantic vocabulary to find Capacities and other elements relevant to an intended transformation.</p><div style={t.muted}>Explore vocabulary → discover elements → read their contracts → act if authorized.</div></Box>
              <Box label="Cognition · Possibilities"><strong>“What can help me think or organize this work?”</strong><p style={t.p}>Resources can be qualified under <code style={t.code}>objective.cognition</code>, including paths of reasoning or planning.</p><div style={t.muted}>Explore cognitive meanings → find qualified resources → inspect their actual descriptions.</div></Box>
            </div>
            <Note>The cognitive vocabulary is supplied to <strong>Matter Pilots</strong> at effective activation, gathered from <code style={t.code}>objective.cognition</code>. It advertises semantic possibilities, <strong>not</strong> permissions or guaranteed access. Capacity Pilot steps do not automatically receive it.</Note>
            <h3 style={t.h3}>A concrete example</h3>
            <Example title="An intention that needs reasoning">The Pilot encounters a task with simultaneous constraints. It can look for resources qualified with a cognitive meaning such as <code style={t.code}>reasoning / method / constraint_resolution</code>. If an accessible resource exists, it can read its contract. If it does not, that limitation can become a Requirement — but an incomplete search is not proof of absence.</Example>
            <More title="Why the vocabulary can evolve">The semantic vocabulary describes resources currently represented in the world. Adding or qualifying resources can enrich what a future Pilot activation discovers. The cognitive vocabulary remains stable during one activation; the Pilot can query for a fresher view if needed.</More>
          </section>}

          {topic === "memory" && <section>
            <h2 style={t.h2}>Memory: an experience remains in the world</h2>
            <p style={t.p}>The Brique memory is a <strong>situated Document</strong> that preserves a concrete experience in the Context where it makes sense, with its own semantic qualifications and associations to relevant elements.</p>
            <div style={t.grid}>
              <Box label="Crystallize">A Pilot can prepare an experience for publication as a memory. Its content can preserve what happened, where and to which elements it relates.</Box>
              <Box label="Evocation">When a Context or a related element is mobilized, a short memory evocation may join the Pilot's inference context.</Box>
              <Box label="Deepen">The agent can read a memory at increasing depths rather than load the full experience every time.</Box>
              <Box label="Relate">Memories may explicitly <code style={t.code}>revise</code>, <code style={t.code}>complement</code> or <code style={t.code}>contradict</code> earlier memories on the same instance.</Box>
            </div>
            <div style={t.diagram}><strong>Element mobilized</strong> → <strong>Associated memory</strong> → <strong>Short evocation</strong> → <strong>Optional deeper reading</strong></div>
            <Example title="Example · An observed error">An agent once tried a slightly incorrect Capacity identifier, encountered a failed read, then found the exact identifier. The concrete event can be retained as a memory. When the related element is encountered later, the experience may be evoked without replaying the old conversation.</Example>
            <More title="The existing memory entry points">The source tree contains <code style={t.code}>memory.prepare</code>, <code style={t.code}>memory.memorize</code>, <code style={t.code}>memory.perceive</code> and <code style={t.code}>memory.read</code>. Preparation, publication, contextual perception and reading are separate responsibilities. Their actual use follows their contracts and the Pilot's permissions.</More>
            <Note>Memory is evidence of a past experience, not a replacement for the present contract or an instruction with higher authority. Consolidation or broad generalization should remain distinguishable from original facts.</Note>
          </section>}

          {topic === "requirements" && <section>
            <h2 style={t.h2}>Requirements: make the world's unmet needs visible</h2>
            <p style={t.p}>During an activity, an agent may discover that a needed resource, capability, substance or organization is missing or insufficient. Brique provides a way to <strong>express that need as a Requirement</strong>, so it can be found, understood and addressed later.</p>
            <div style={t.diagram}><strong>Intended activity</strong> → <strong>Identified limitation</strong> → <strong>Situated Requirement</strong> → <strong>Architectural response</strong></div>
            <div style={t.grid}>
              <Box label="What it preserves">The situation, the need, its purpose, constraints, expected outcomes and the related elements.</Box>
              <Box label="What it does not do">A Requirement is not a new Capacity. Recording a need does not implement it or grant permission to transform the world.</Box>
            </div>
            <Example title="Example · A missing reasoning resource">The Pilot needs explicit constraint satisfaction, checks whether a suitable resource is available and identifies a genuine gap. It can describe that gap as a Requirement. An architect may later add an appropriate resource and record the Requirement's resolution.</Example>
            <h3 style={t.h3}>Requirement and Memory are different</h3>
            <p style={t.p}><strong>Memory:</strong> “This happened during an activity.” <strong>Requirement:</strong> “This evolution of the world is needed for an activity.” Both are situated Documents, but they serve different purposes and semantic qualifications.</p>
            <More title="Requirement lifecycle and entry points">The provided module describes <code style={t.code}>requirement.prepare</code>, <code style={t.code}>requirement.emit</code>, <code style={t.code}>requirement.perceive</code>, <code style={t.code}>requirement.read</code> and <code style={t.code}>requirement.resolve</code>. Requirements are qualified under <code style={t.code}>objective.requirement.meaning</code>, not <code style={t.code}>objective.cognition</code>. The design document includes implementation instructions; installation and integration should be verified in the target instance.</More>
          </section>}

          {topic === "continuities" && <section>
            <h2 style={t.h2}>Continuity: the activity can continue and branch</h2>
            <p style={t.p}>An <strong>Intention</strong> gives direction to a <strong>Pilot</strong>. Its <strong>Continuity</strong> keeps the activity across messages, tool calls, observations and waits. An agent can delegate a focused intention to another Pilot, creating a sub-continuity with its own journal.</p>
            <div style={t.diagram}>
              <div style={{ ...t.card, maxWidth: 480, margin: "0 auto", textAlign: "center" }}><strong>Parent Continuity</strong><div style={t.muted}>One intention, ongoing interpretation and coordination</div></div>
              <div style={{ textAlign: "center", color: "#aeb4ca", padding: 7 }}>↙ &nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;&nbsp; ↘</div>
              <div style={{ ...t.grid, margin: 0 }}><Box label="Sub-continuity A">Investigate a specific Capacity.</Box><Box label="Sub-continuity B">Prepare a situated memory or another focused task.</Box></div>
              <div style={{ textAlign: "center", color: "#aeb4ca", padding: 7 }}>↓ Results return to the parent activity</div>
            </div>
            <h3 style={t.h3}>The Continuity has an observable history</h3>
            <p style={t.p}>The journal records the conversation, intentions, tool results and significant transitions. The model sees a selected projection of that history at each inference. Long-running conversations can continue through succession, keeping earlier generations available as history.</p>
            <More title="Matter Pilot versus Capacity Pilot">A Matter Pilot conducts cognitive activity through a model and a disposition. A Capacity Pilot follows a defined workflow; a step that needs autonomous cognition can delegate to a sub-continuity driven by a Matter Pilot. These are different kinds of Pilot, not interchangeable prompt styles.</More>
            <More title="Where the Pilot's disposition comes from">A Matter Pilot can compose its initial instructions from ordered Prompt Matters. The guide's composition covers world, operations, native Capacities, search, distributed cognition, activity, memory and Requirements, plus its own activity-specific disposition. The composition is stable during an activation.</More>
          </section>}

          {topic === "examples" && <section>
            <h2 style={t.h2}>What you can ask an agent to do in Brique</h2>
            <p style={t.p}>These examples show how the different possibilities work together. The agent's actual actions depend on accessible resources, contracts and permissions.</p>
            <Example title="Discover the world"><em>“Find the Capacity responsible for Anthropic inference in the LLM Context. Explain its contract; do not invoke it.”</em><p style={t.muted}>Semantic discovery → contract reading → grounded explanation.</p></Example>
            <Example title="Investigate an experience"><em>“This operation failed. Examine the returned result, identify which Context and elements are concerned, and check whether earlier memories describe a similar event.”</em><p style={t.muted}>Observation → situated memory perception → optional deeper reading.</p></Example>
            <Example title="Preserve an experience"><em>“Prepare a memory of the exact failure we observed and the steps that resolved it, associated with the relevant Capacity.”</em><p style={t.muted}>Specific facts → memory preparation → authorized publication.</p></Example>
            <Example title="Express a need"><em>“Find out whether Brique already offers a resource for solving this kind of constraint problem. If not, formulate the need as a Requirement; do not implement it.”</em><p style={t.muted}>Cognitive discovery → gap identification → Requirement.</p></Example>
            <Example title="Delegate focused work"><em>“Investigate these two independent parts in separate sub-continuities, then summarize their reported findings.”</em><p style={t.muted}>Parent intention → child activities → results → parent synthesis.</p></Example>
            <Note><strong>Getting started:</strong> with a model configured, select <strong>+ New</strong> in Conversations and describe an intention. Open tool results to inspect what was actually executed. You can reply, stop or resume as the work progresses. A conversation shown <strong>interrupted</strong> lost its run when the agentic wrapper stopped: <strong>Resume</strong> picks it up where it was.</Note>
          </section>}
        </div>
      </div>
    </dialog>
  </>;
}
