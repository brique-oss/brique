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

// circulation/trace_wire.go
package circulation

type TraceWire struct {
	Timestamp string `json:"ts"` // (RFC3339Nano)
	ContextID string `json:"context_id"`

	TraceKind string `json:"trace_kind"`
	Family    string `json:"family"`

	// Correlation anchor: the ingress intention id for this context execution.
	IntentionId      string     `json:"intention_id,omitempty"`
	MsgKind          string     `json:"msg_kind,omitempty"`
	FromContext      string     `json:"from_context,omitempty"`
	ToContext        string     `json:"to_context,omitempty"`
	Capacity         string     `json:"cap,omitempty"`
	MessageType      string     `json:"type,omitempty"`
	ResponseStatus   string     `json:"status,omitempty"`
	ErrorCode        string     `json:"error_code,omitempty"`
	Intention        *Intention `json:"intention,omitempty"` // optional CommIngress/CommEgress payload
	Response         *Response  `json:"response,omitempty"`  // optional CommIngress/CommEgress payload
	MessageTruncated bool       `json:"message_truncated,omitempty"`
	MessageBytes     int64      `json:"message_bytes,omitempty"`
	MessageSHA256    string     `json:"message_sha256,omitempty"`
	PayloadKeys      []string   `json:"payload_keys,omitempty"`

	ParentIntentionId string `json:"parent_intention_id,omitempty"`
	RootIntentionId   string `json:"root_intention_id,omitempty"`

	// Provenance (D12): who the work is done for, stamped by the engine from the
	// admission of the request's root. Never taken from a message.
	Principal string `json:"principal,omitempty"`
	Actor     string `json:"actor,omitempty"`

	ReasonCode string `json:"reason_code,omitempty"`
	UserText   string `json:"user_text,omitempty"`
}
