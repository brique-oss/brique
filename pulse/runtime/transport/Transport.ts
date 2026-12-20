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

import type { CirculationMessage } from "../circulation/index.js";

export type Unsubscribe = () => void;
/**
 * "replaced": the engine gave this route to a newer client (close code 4001,
 * one client per route). The transport stays down until reconnect() is called
 * — the user taking back control — so two windows never fight over the route.
 */
export type TransportConnectionState = "connected" | "disconnected" | "replaced";

export interface Transport {
  send(message: CirculationMessage): Promise<void>;
  subscribe(callback: (message: CirculationMessage) => void): Unsubscribe;
  subscribeToConnectionState?(callback: (state: TransportConnectionState) => void): Unsubscribe;
  /** Opens the connection again now, the retry delay reset; this takes the route back after "replaced". */
  reconnect?(): void;
  close(): void;
}
