/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

type Application = {
  contextPath: string;
  uiName: string;
  title: string;
  description: string;
  firstStep: string;
  prerequisite?: string;
};

// Each entry describes an application for visitors. The engine provides its published URL.
export const applications: readonly Application[] = [
  {
    contextPath: "/root/agentic",
    uiName: "agentic",
    title: "Agentic",
    description: "Talk with an agent in your Brique instance. It can use the knowledge and capabilities it has access to, and you can return to the conversation later.",
    firstStep: "Choose + New in Agentic, then ask a question or describe a task.",
    prerequisite: "To start a conversation, configure a model in the Launcher’s Models tab.",
  },
];
