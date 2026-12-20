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

package main

import (
	"encoding/json"
	"fmt"
	"time"

	"brique/wrapper/wrapper"
)

// ForwardIntention extracts the Brique intention from an MCP tools/call message,
// dispatches it to the Brique engine, and returns the wrapped response.
//
// <brique:capacity name="brique.intention">
// <brique:section id="#root">
func (c *BriqueCapacityClient) ForwardIntention(intention map[string]any) (map[string]any, error) {
	return c.ForwardIntentionWithProgress(intention, nil)
}

// ForwardIntentionWithProgress is ForwardIntention that tells onRunning about each `running`
// acknowledgement of a long-running capacity, before the single final response.
func (c *BriqueCapacityClient) ForwardIntentionWithProgress(intention map[string]any, onRunning wrapper.RunningFunc) (map[string]any, error) {
	// <brique:section id="#extract_intention">
	// #extract_intention — validate that a non-empty intention is present.
	if len(intention) == 0 {
		return nil, fmt.Errorf("brique.intention #extract_intention: missing intention")
	}

	// <brique:section id="#dispatch">
	// #dispatch — complete the intention with wrapper-managed fields before forwarding.
	id := fmt.Sprintf("mcp_%d", time.Now().UnixNano())
	patched := make(map[string]any, len(intention))
	for k, v := range intention {
		patched[k] = v
	}
	patched["intention_id"] = id
	patched["await_response"] = true
	patched["from"] = map[string]any{
		"context": "",
		"cap":     c.names.responseCap,
		"type":    "execution",
	}
	patched["identity"] = map[string]any{
		"id":   c.names.identity,
		"kind": "wrapper",
	}
	patched["correlation"] = map[string]any{
		"root_intention_id": id,
	}

	result, err := c.rt.Outbound().SendRawIntentionWithProgress(patched, onRunning)
	if err != nil {
		return nil, fmt.Errorf("brique.intention #dispatch: %w", err)
	}

	// <brique:section id="#wrap_response">
	// #wrap_response — wrap the Brique response as MCP content.
	data, _ := json.Marshal(result)
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": string(data)}},
	}, nil
}

// </brique:capacity>
