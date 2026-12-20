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

// <brique:import name="/root/mcp/brique_framework" signature="matter" resolution="engine_external">
// <brique:import name="/root/mcp/matter.read" signature="capacity" resolution="engine_external">
// <brique:import name="/root/mcp/read.state" signature="capacity" resolution="engine_external">

package main

import (
	"fmt"
	"path/filepath"

	"brique/wrapper/wrapper"
)

// BriqueCapacityClient implements BriqueOutbound by emitting outbound intentions
// through the Brique wrapper runtime.
type BriqueCapacityClient struct {
	rt    *wrapper.Runtime
	names wrapperNames
}

// wrapperNames is what tells this wrapper from another one that runs the same code. The engine routes the response to an outbound
// intention to the wrapper that owns the capacity named in `from`: two wrappers must not name the same one, or they would take each
// other's answers. Without configuration the names are those of the wrapper mcp_server_go.
type wrapperNames struct {
	responseCap string // the routing anchor capacity of this wrapper (BRIQUE_MCP_RESPONSE_CAP)
	identity    string // the wrapper's own name (BRIQUE_WRAPPER_NAME, which the engine sets)
}

func wrapperNamesFromEnv() wrapperNames {
	return wrapperNames{responseCap: envOr("BRIQUE_MCP_RESPONSE_CAP", "mcp.response"), identity: envOr("BRIQUE_WRAPPER_NAME", "mcp_server_go")}
}

func NewBriqueCapacityClient(rt *wrapper.Runtime, names wrapperNames) *BriqueCapacityClient {
	return &BriqueCapacityClient{rt: rt, names: names}
}

func (c *BriqueCapacityClient) Framework() (string, error) {
	// #read_framework — retrieve the Brique framework matter via engine_external intention.
	frameworkResp, err := c.rt.Outbound().EmitAndWait(wrapper.OutboundParams{
		ToContext:     "",
		ToCap:         "matter.read",
		ToType:        "matter",
		FromCap:       c.names.responseCap,
		Params:        map[string]any{"matter_id": "brique_framework", "read_mode": "data"},
		AwaitResponse: true,
	})
	if err != nil {
		return "", fmt.Errorf("mcp.bootstrap #read_framework: %w", err)
	}

	return extractText(frameworkResp), nil
}

// FrameworkPath returns the absolute path of the Brique framework file, resolved
// from the context_dir reported by the engine (read.state).
func (c *BriqueCapacityClient) FrameworkPath() (string, error) {
	resp, err := c.rt.Outbound().EmitAndWait(wrapper.OutboundParams{
		ToContext:     "",
		ToCap:         "read.state",
		ToType:        "reflexive",
		FromCap:       c.names.responseCap,
		Params:        map[string]any{"include": []any{"context"}},
		AwaitResponse: true,
	})
	if err != nil {
		return "", fmt.Errorf("mcp.bootstrap #framework_path: %w", err)
	}
	return frameworkPathFromState(resp)
}

// frameworkPathFromState extracts context_dir from a read.state response.
func frameworkPathFromState(resp map[string]any) (string, error) {
	dir := ""
	if ctx, ok := resp["context"].(map[string]any); ok {
		dir, _ = ctx["context_dir"].(string)
	}
	if dir == "" {
		return "", fmt.Errorf("mcp.bootstrap #framework_path: context_dir missing from read.state")
	}
	return filepath.Join(dir, "matter", "brique_framework.md"), nil
}

func extractText(resp map[string]any) string {
	if data, ok := resp["data"].(map[string]any); ok {
		if b, ok := data["bytes"].(string); ok && b != "" {
			return b
		}
		if t, ok := data["text"].(string); ok {
			return t
		}
	}
	if t, ok := resp["text"].(string); ok {
		return t
	}
	return ""
}
