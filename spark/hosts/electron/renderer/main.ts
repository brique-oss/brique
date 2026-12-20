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

import type { EditorHostBridge } from "../../../../briqueEditorUI/types.js";
import type { PulseAdapterRenderer } from "../../../../pulse/adapters/renderer.js";
import type { SerializedTransportBridge } from "../../../../pulse/runtime/index.js";
import type { SparkRendererPayload } from "../../rendererPayload.js";
import { createRendererPulse } from "../../rendererTransport.js";
import { installReplacedNotice } from "../../replacedNotice.js";

type DesktopBridge = {
  payload(): Promise<SparkRendererPayload>;
  ready(): void;
  failed(): void;
  transport: SerializedTransportBridge;
  editor?: EditorHostBridge;
};

const host = (globalThis as { __SPARK_ELECTRON__?: DesktopBridge }).__SPARK_ELECTRON__;

async function bootstrap() {
  if (!host) throw new Error("The Spark desktop bridge is unavailable.");
  const payload = await host.payload();
  Object.assign(globalThis, { __SPARK_TRANSPORT_BRIDGE__: host.transport });
  const pulse = createRendererPulse(payload, (input, init) => {
    const target = new URL("/lease", location.href);
    target.searchParams.set("url", String(input));
    return fetch(target, init);
  });
  const adapter = await import(payload.adapterRendererPath) as PulseAdapterRenderer;
  const container = document.getElementById("root");
  if (!container) throw new Error("The Spark renderer root is unavailable.");

  installReplacedNotice(pulse, document, payload.rootViewName);
  window.addEventListener("pagehide", () => pulse.teardown(), { once: true });
  await adapter.mountPulseRoot({
    container, pulse,
    contextPath: payload.contextPath,
    childContextPaths: payload.childContextPaths,
    rootContextId: payload.rootContextId,
    hostBridge: host.editor,
    transportUrl: payload.uiTransportUrl,
    rootViewName: payload.rootViewName,
    rootViewPath: payload.rootViewPath,
  });
  host.ready();
}

bootstrap().catch((error: unknown) => {
  const message = document.createElement("pre");
  message.textContent = error instanceof Error ? error.message : "The Spark view could not be opened.";
  document.body.replaceChildren(message);
  host?.failed();
});
