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

import type { ConnectionState } from "../types.js";

// What the editor knows about its link to the engine. `epoch` counts the
// returns to "connected" after a loss: the views read again when it changes,
// since anything they hold may have moved while the link was down.
export type ConnectionTrack = {
  state: ConnectionState;
  everConnected: boolean;
  epoch: number;
};

export const INITIAL_CONNECTION_TRACK: ConnectionTrack = {
  state: "disconnected",
  everConnected: false,
  epoch: 0,
};

export function trackConnection(previous: ConnectionTrack, state: ConnectionState): ConnectionTrack {
  if (state === previous.state) return previous;
  const reconnected = state === "connected" && previous.everConnected;
  return {
    state,
    everConnected: previous.everConnected || state === "connected",
    epoch: reconnected ? previous.epoch + 1 : previous.epoch,
  };
}

// The banner text, or undefined while the link is up.
export function connectionBanner(track: ConnectionTrack): string | undefined {
  switch (track.state) {
    case "connected":
      return undefined;
    case "replaced":
      return "This editor was opened in another window; this one no longer receives the engine.";
    case "error":
      return "Connection to the engine failed.";
    default:
      return track.everConnected
        ? "Connection to the engine lost; reconnecting… The views will be read again on return."
        : "Connecting to the engine…";
  }
}
