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

import {
  isIntentionMessage,
  isResponseMessage,
  type CirculationMessage,
  type Intention,
  type Response,
} from "../circulation/index.js";
import { createIntentionId } from "../circulation/intention.js";
import { awaitResponse } from "./awaitResponse.js";

import type { TransportConnectionState, Unsubscribe } from "../transport/Transport.js";
import { TransportManager } from "../transport/TransportManager.js";
import { WebSocketTransport } from "../transport/WebSocketTransport.js";

import { SubscriptionRegistry } from "../flow/SubscriptionRegistry.js";
import {
  FlowRegistry,
  type Flow,
  type FlowSnapshot,
} from "../flow/FlowRegistry.js";
import { DispatchEngine } from "../dispatch/DispatchEngine.js";
import { ProjectionState } from "../projection/ProjectionState.js";
import type { PathSnapshot } from "../projection/PathRegistry.js";
import { UIRuntimeIdentity } from "../ui/UIRuntimeIdentity.js";
import { MatterRuntime } from "../matter/MatterRuntime.js";
import {
  UIActionBuilder,
  type UIIntentionInput,
} from "../action/UIActionBuilder.js";

import type {
  IntentionId,
  UIPath,
  SubscriptionCallback,
  DisplayMode,
} from "./types.js";

export type PreparedIntention = {
  intentionId: IntentionId;
  message: CirculationMessage & { kind: "intention" };
};

export type PulseRuntimeConfig = {
  transportManager?: TransportManager;
  transportName?: string;
  webSocketUrl?: string;
  maxMessagesPerFlow?: number;
  terminalFlowTtlMs?: number;
  uiName?: string;
  uiAddressPrefix?: string;
  responseTimeoutMs?: number;
  fetchMatterLease?: typeof fetch;
  identity?: UIIntentionInput["identity"];
};

export class PulseRuntime {
  private readonly transports: TransportManager;
  private readonly transportName?: string;
  private readonly transportSubscriptions: Unsubscribe[] = [];
  private readonly subscriptions: SubscriptionRegistry;
  private readonly flows: FlowRegistry;
  private readonly dispatch: DispatchEngine;
  private readonly projection: ProjectionState;
  private readonly responseTimeoutMs: number;
  private readonly actions: UIActionBuilder;
  readonly ui: UIRuntimeIdentity;
  readonly matter: MatterRuntime;
  /** Requests written to the transport and not yet answered, by the way to reject them. */
  private readonly inFlight: Set<(err: Error) => void> = new Set();
  private connected = false;
  private hadConnection = false;
  private closed = false;

  constructor(config: PulseRuntimeConfig) {
    this.transports = config.transportManager ?? new TransportManager();

    if (config.transportManager) {
      this.transportName = config.transportName;
    } else {
      const transportName = config.transportName ?? "websocket";
      this.transportName = transportName;

      if (!config.webSocketUrl) {
        throw new Error(
          "PulseRuntime requires webSocketUrl when no transportManager is provided"
        );
      }

      this.transports.register(
        transportName,
        new WebSocketTransport(config.webSocketUrl)
      );
    }

    this.subscriptions = new SubscriptionRegistry();
    this.flows = new FlowRegistry(config.maxMessagesPerFlow, config.terminalFlowTtlMs);
    this.projection = new ProjectionState();
    this.responseTimeoutMs = config.responseTimeoutMs ?? 30_000;
    this.ui = new UIRuntimeIdentity({
      uiName: config.uiName,
      uiAddressPrefix: config.uiAddressPrefix,
    });
    this.actions = new UIActionBuilder({
      addressForPath: (pathUI) => this.ui.addressForPath(pathUI),
      identity: config.identity,
    });
    this.matter = new MatterRuntime({
      emitAndWait: (input, targetPathUI) =>
        this.emitIntentionAndWait(input, targetPathUI),
      sourceAddressForPath: (pathUI) => this.ui.addressForPath(pathUI),
      identity: config.identity,
      fetchLease: config.fetchMatterLease,
    });
    this.dispatch = new DispatchEngine(
      this.subscriptions,
      this.flows,
      this.projection,
      this.matter
    );

    this.subscribeToConfiguredTransport();
    this.watchConnection();
    this.keepShownFlows();
  }

  /**
   * I-07: finished flows are cleaned after a delay, but the flow a UI path
   * shows stays while the path shows it; the flow it replaces is let go.
   */
  private keepShownFlows(): void {
    const shown = new Map<UIPath, IntentionId>();
    this.transportSubscriptions.push(this.projection.paths.subscribe((path, intentionId) => {
      const previous = shown.get(path);
      if (previous === intentionId) return;
      if (intentionId) {
        this.flows.pin(intentionId);
        shown.set(path, intentionId);
      } else {
        shown.delete(path);
      }
      if (previous) this.flows.unpin(previous);
    }));
  }

  /**
   * A connection lost takes with it the answers owed to the requests written on
   * it: they are rejected at once (their outcome is unknown, the error says so)
   * instead of waiting for the timeout, and when the connection returns the
   * Matters held are subscribed and read again.
   */
  private watchConnection(): void {
    const transport = this.transports.get(this.transportName);
    if (!transport.subscribeToConnectionState) return;
    const unsubscribe = transport.subscribeToConnectionState((state) => {
      if (state === "connected") {
        const returning = this.hadConnection && !this.connected;
        this.connected = true;
        this.hadConnection = true;
        if (returning) this.matter.resumeAfterReconnect();
        return;
      }
      this.connected = false;
      this.matter.handleTransportDisconnect();
      const rejects = Array.from(this.inFlight);
      this.inFlight.clear();
      for (const reject of rejects) {
        reject(connectionLostError());
      }
    });
    this.transportSubscriptions.push(unsubscribe);
  }

  async emitIntention(
    input: Omit<Intention, "intention_id">,
    targetPathUI?: UIPath
  ): Promise<IntentionId> {
    const prepared = this.prepareIntention(input, targetPathUI);
    await this.sendPrepared(prepared);
    return prepared.intentionId;
  }

  /**
   * Builds and activates the outbound message without sending it, so the
   * caller can subscribe to intentionId before the network write — sending
   * first and subscribing after leaves a real window where a fast response
   * arrives and is dropped (SubscriptionRegistry does not buffer).
   */
  prepareIntention(
    input: Omit<Intention, "intention_id">,
    targetPathUI?: UIPath
  ): PreparedIntention {
    const intentionId = createIntentionId();

    const intention: Intention = {
      ...input,
      intention_id: intentionId,
      await_response: input.await_response !== false,
      correlation: normalizeCorrelation(input.correlation, intentionId),
    };

    const message: CirculationMessage & { kind: "intention" } = {
      kind: "intention",
      ts: new Date().toISOString(),
      intention,
    };

    if (targetPathUI) {
      this.activatePath(targetPathUI, intentionId);
    }

    return { intentionId, message };
  }

  sendPrepared(prepared: PreparedIntention): Promise<void> {
    const intention = prepared.message.intention;
    console.info(
      [
        "[pulse:intention] emit",
        `id=${prepared.intentionId}`,
        `to=${intention.to.context}`,
        `cap=${intention.to.cap}`,
        `from=${intention.from.context}`,
      ].join(" ")
    );

    return this.transports.get(this.transportName).send(prepared.message);
  }

  createUIIntention(input: UIIntentionInput): Omit<Intention, "intention_id"> {
    return this.actions.create(input);
  }

  emitUIIntention(input: UIIntentionInput): Promise<IntentionId> {
    return this.emitIntention(
      this.createUIIntention(input),
      input.targetPathUI
    );
  }

  prepareUIIntention(input: UIIntentionInput): PreparedIntention {
    return this.prepareIntention(
      this.createUIIntention(input),
      input.targetPathUI
    );
  }

  emitUIIntentionAndWait(input: UIIntentionInput): Promise<Response> {
    return this.emitIntentionAndWait(
      this.createUIIntention(input),
      input.targetPathUI
    );
  }

  /** Returns the encrypted file text for the UI to download explicitly. */
  async exportIntentionFile(principalId: string, intention: Intention, sourcePathUI?: UIPath): Promise<string> {
    const result = await this.requestIntentionFileAction("intention.export", {
      principal_id: principalId,
      intention,
    }, sourcePathUI);
    if (typeof result.envelope !== "object" || result.envelope === null || Array.isArray(result.envelope)) {
      throw new Error("Missing encrypted Intention file");
    }
    return JSON.stringify(result.envelope);
  }

  /** Submits the dropped file text and reports local admission. */
  async importIntentionFile(envelope: string, sourcePathUI?: UIPath): Promise<void> {
    await this.requestIntentionFileAction("intention.import", { envelope }, sourcePathUI);
  }

  private requestIntentionFileAction(
    action: "intention.export" | "intention.import",
    params: Record<string, unknown>,
    sourcePathUI?: UIPath,
  ): Promise<Record<string, unknown>> {
    if (this.closed) return Promise.reject(runtimeClosedError());
    const prepared = this.prepareUIIntention({
      to: { context: "/root", type: "communication", cap: action },
      sourcePathUI,
      awaitResponse: false,
      params,
    });
    const transport = this.transports.get(this.transportName);
    return new Promise((resolve, reject) => {
      let unsubscribe: Unsubscribe = () => {};
      const cleanup = () => {
        unsubscribe();
        clearTimeout(timeout);
        this.inFlight.delete(onLoss);
      };
      const onLoss = (err: Error) => {
        cleanup();
        reject(err);
      };
      const timeout = setTimeout(() => onLoss(new Error(`Timed out waiting for ${action}`)), this.responseTimeoutMs);
      this.inFlight.add(onLoss);
      unsubscribe = transport.subscribe((message) => {
        if (!isIntentionMessage(message)) return;
        const { from, to, correlation, params: result } = message.intention;
        if (from.context !== "/root" || from.type !== "communication" || from.cap !== "intention.file.result" ||
            to.cap !== "intention.file.result" || correlation?.parent_intention_id !== prepared.intentionId ||
            result?.action !== action) return;
        cleanup();
        if (result.ok === true) {
          resolve(result);
        } else {
          reject(intentionFileRefusal(result.reason));
        }
      });
      try {
        this.sendPrepared(prepared).catch(onLoss);
      } catch (error) {
        cleanup();
        reject(error);
      }
    });
  }

  async emitIntentionAndWait(
    input: Omit<Intention, "intention_id">,
    targetPathUI?: UIPath
  ): Promise<Response> {
    const intentionId = createIntentionId();

    const intention: Intention = {
      ...input,
      intention_id: intentionId,
      await_response: true,
      correlation: normalizeCorrelation(input.correlation, intentionId),
    };

    const message: CirculationMessage = {
      kind: "intention",
      ts: new Date().toISOString(),
      intention,
    };

    if (targetPathUI) {
      this.activatePath(targetPathUI, intentionId);
    }

    console.info(
      [
        "[pulse:intention] emit-and-wait",
        `id=${intentionId}`,
        `to=${intention.to.context}`,
        `cap=${intention.to.cap}`,
        `from=${intention.from.context}`,
        `targetPathUI=${targetPathUI ?? "none"}`,
      ].join(" ")
    );

    return awaitResponse<Response>({
      subscribe: (onMessage) => this.subscribeToIntention(intentionId, onMessage),
      send: () => this.transports.get(this.transportName).send(message),
      extract: (msg) => (isResponseMessage(msg as CirculationMessage) ? (msg as { response: Response }).response : undefined),
      isRunning: (response) => response.status === "running",
      timeoutMs: this.responseTimeoutMs,
      timeoutError: () => new Error(`Timed out waiting for response: ${intentionId}`),
      afterSend: (fail) => {
        if (this.closed) {
          fail(runtimeClosedError());
          return;
        }
        this.inFlight.add(fail);
        return () => { this.inFlight.delete(fail); };
      },
    });
  }

  subscribeToIntention(
    intentionId: IntentionId,
    callback: SubscriptionCallback
  ): () => void {
    return this.subscriptions.subscribe(intentionId, callback);
  }

  getFlow(intentionId: IntentionId): Flow | undefined {
    return this.flows.get(intentionId);
  }

  getFlowSnapshot(intentionId: IntentionId | null): FlowSnapshot {
    return this.flows.getSnapshot(intentionId);
  }

  subscribeToFlow(
    intentionId: IntentionId,
    callback: () => void
  ): () => void {
    return this.flows.subscribe(intentionId, callback);
  }

  activatePath(path: UIPath, intentionId: IntentionId): void {
    this.projection.paths.activatePath(path, intentionId);
  }

  deactivatePath(path: UIPath): void {
    this.projection.paths.deactivatePath(path);
  }

  isPathActive(path: UIPath): boolean {
    return this.projection.paths.isPathActive(path);
  }

  getIntentionIdForPath(path: UIPath): IntentionId | null {
    return this.projection.paths.getIntentionIdForPath(path);
  }

  getPathSnapshot(path: UIPath): PathSnapshot {
    return this.projection.paths.getSnapshot(path);
  }

  subscribeToPath(
    path: UIPath,
    callback: (intentionId: IntentionId | null) => void
  ): () => void {
    return this.projection.paths.subscribe((changedPath, intentionId) => {
      if (changedPath === path) {
        callback(intentionId);
      }
    });
  }

  subscribeToPathSnapshot(path: UIPath, callback: () => void): () => void {
    return this.projection.paths.subscribePath(path, callback);
  }

  registerBlock(pathUI: UIPath, componentName: string): void {
    this.projection.paths.registerBlock(pathUI, componentName);
  }

  unregisterBlock(pathUI: UIPath): void {
    this.projection.paths.unregisterBlock(pathUI);
  }

  getActiveBlocks() {
    return this.projection.paths.getActiveBlocks();
  }

  getDisplayMode(): DisplayMode {
    return this.projection.getDisplayMode();
  }

  setDisplayMode(mode: DisplayMode): void {
    this.projection.setDisplayMode(mode);
  }

  subscribeToConnectionState(callback: (state: TransportConnectionState) => void): () => void {
    const transport = this.transports.get(this.transportName);
    if (transport.subscribeToConnectionState) {
      return transport.subscribeToConnectionState(callback);
    }
    callback("connected");
    return () => {};
  }

  /** Opens the transport again now; after "replaced" this takes the route back from the other window. */
  reconnect(): void {
    this.transports.get(this.transportName).reconnect?.();
  }

  subscribeToDisplayMode(callback: (mode: DisplayMode) => void): () => void {
    return this.projection.subscribeToDisplayMode(callback);
  }

  clearProjection(): void {
    this.projection.clear();
  }

  clearFlows(): void {
    this.flows.clear();
  }

  teardown(): void {
    if (this.closed) return;
    this.closed = true;
    this.matter.teardown();
    const rejects = Array.from(this.inFlight);
    this.inFlight.clear();
    for (const reject of rejects) {
      reject(runtimeClosedError());
    }
    for (const unsubscribe of this.transportSubscriptions) {
      unsubscribe();
    }

    this.transportSubscriptions.length = 0;
    this.transports.get(this.transportName).close();
    this.subscriptions.clear();
    this.clearFlows();
    this.clearProjection();
    this.matter.clear();
    this.matter.clearListeners();
    this.flows.clearListeners();
    this.projection.clearListeners();
  }

  private subscribeToConfiguredTransport(): void {
    const transport = this.transports.get(this.transportName);
    const unsubscribe = transport.subscribe((msg) => {
      this.dispatch.dispatch(msg);
    });

    this.transportSubscriptions.push(unsubscribe);
  }
}

function normalizeCorrelation(
  correlation: Intention["correlation"],
  intentionId: IntentionId
): NonNullable<Intention["correlation"]> {
  return {
    root_intention_id: correlation?.root_intention_id ?? intentionId,
    parent_intention_id: correlation?.parent_intention_id ?? null,
  };
}

/** The error of a request whose connection was lost before its answer: it may have been executed. */
function connectionLostError(): Error {
  const err = new Error("Connection lost before the response") as Error & { code?: string };
  err.code = "connection_lost";
  return err;
}

/** The engine's refusal of an intention file action: `code` is "refused" and `reason` the engine's typed reason
 * (replay_quota, authentication_failed…), for the caller to decide on (review X3-14). */
function intentionFileRefusal(reason: unknown): Error {
  const typed = typeof reason === "string" && reason !== "" ? reason : "refused";
  const err = new Error(typed === "refused" ? "Intention file action refused" : typed) as Error & { code?: string; reason?: string };
  err.code = "refused";
  err.reason = typed;
  return err;
}

function runtimeClosedError(): Error {
  const err = new Error("Pulse runtime closed before the response") as Error & { code?: string };
  err.code = "runtime_closed";
  return err;
}
