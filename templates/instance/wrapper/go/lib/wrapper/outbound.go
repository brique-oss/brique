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

package wrapper

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"sync/atomic"
	"time"
)

// RunningFunc is notified for each intermediate running acknowledgement.
// count starts at one and elapsed is measured since the intention was sent.
type RunningFunc = func(count int, elapsed time.Duration)

// OutboundParams describes an outbound intention emitted by hosted code.
type OutboundParams struct {
	ToContext     string
	ToCap         string
	ToType        string
	FromContext   string
	FromCap       string
	FromType      string
	Params        map[string]any
	Matters       []map[string]any
	AwaitResponse bool
	Correlation   Correlation
	OnRunning     RunningFunc
	BusyAttempts  int // attempts in all for a call refused because its callee is busy; 0 for BRIQUE_BUSY_ATTEMPTS
}

// SendRawIntention sends a complete Brique intention map and waits for its
// terminal response when await_response is true.
func (o *OutboundAPI) SendRawIntention(intention map[string]any) (map[string]any, error) {
	return o.SendRawIntentionWithProgress(intention, nil)
}

// SendRawIntentionWithProgress also exposes intermediate running
// acknowledgements without treating them as the final response.
//
// An intention that awaits its response and is refused because its callee is busy is sent again (BRIQUE_BUSY_ATTEMPTS in all), like a call
// made with EmitAndWait: the refusal comes before the execution. The first attempt keeps the intention_id given; each new attempt has an id of
// its own, since the refused one is spent.
func (o *OutboundAPI) SendRawIntentionWithProgress(intention map[string]any, onRunning RunningFunc) (map[string]any, error) {
	if awaiting, _ := intention["await_response"].(bool); !awaiting {
		return o.sendRawOnce(intention, onRunning)
	}
	attempts := busyAttempts()
	for attempt := 0; ; attempt++ {
		next := intention
		if attempt > 0 {
			next = maps.Clone(intention)
			delete(next, "intention_id")
		}
		payload, err := o.sendRawOnce(next, onRunning)
		var refused *CallError
		if err == nil || attempt >= attempts-1 || !errors.As(err, &refused) || !refused.IsBusy() {
			return payload, err
		}
		resume := o.yieldSlot() // the pause does not hold an execution slot
		time.Sleep(randomPause(attempt))
		resume()
	}
}

func (o *OutboundAPI) sendRawOnce(intention map[string]any, onRunning RunningFunc) (map[string]any, error) {
	id, _ := intention["intention_id"].(string)
	if id == "" {
		id = newID()
		intention["intention_id"] = id
	}
	awaitResponse, _ := intention["await_response"].(bool)
	if o.delegation != "" {
		identity, correlation := o.secureFields()
		if correlation.RootIntentionID == "" || correlation.ParentIntentionID == "" {
			return nil, fmt.Errorf("delegated outbound intention has no valid parent")
		}
		intention["identity"] = identity
		intention["correlation"] = map[string]any{
			"root_intention_id":   correlation.RootIntentionID,
			"parent_intention_id": correlation.ParentIntentionID,
		}
	}

	var ch <-chan *ResponseMsg
	if awaitResponse {
		var err error
		ch, err = o.correlator.Register(id)
		if err != nil {
			return nil, err
		}
		defer o.correlator.Unregister(id)
	}

	if err := o.transport.SendWithDelegation(map[string]any{
		"kind":      KindIntention,
		"ts":        utcNow(),
		"intention": intention,
	}, o.delegation); err != nil {
		return nil, fmt.Errorf("outbound send: %w", err)
	}
	if !awaitResponse {
		return nil, nil
	}

	resume := o.yieldSlot()
	resp, ok := awaitFinalResponseWith(ch, callSilence(), onRunning)
	resume()
	if !ok {
		return nil, &TimeoutError{IntentionID: id}
	}
	return responsePayload(resp)
}

// OutboundAPI is the hosted-code-facing API for emitting Brique intentions.
type OutboundAPI struct {
	transport   *TransportClient
	correlator  *AwaitCorrelator
	wrapperName string
	ctxID       string
	delegation  string
	origin      *IntentionMsg
	scheduler   *WorkScheduler
}

// yieldSlot gives the execution slot of the call this API is scoped to back while it waits
// for an answer. It returns the function that takes it back.
func (o *OutboundAPI) yieldSlot() func() {
	if o == nil || o.scheduler == nil || o.origin == nil {
		return func() {}
	}
	return o.scheduler.LeaseOf(o.origin).Yield()
}

func (o *OutboundAPI) scoped(origin *IntentionMsg, delegation string) *OutboundAPI {
	if o == nil {
		return nil
	}
	clone := *o
	clone.origin = origin
	clone.delegation = delegation
	return &clone
}

func (o *OutboundAPI) secureFields() (map[string]any, Correlation) {
	if o.delegation == "" {
		return map[string]any{"id": o.wrapperName, "kind": "wrapper"}, Correlation{}
	}
	if o.origin == nil || o.origin.IntentionID == "" {
		return map[string]any{}, Correlation{}
	}
	root := o.origin.Correlation.RootIntentionID
	if root == "" {
		root = o.origin.IntentionID
	}
	return map[string]any{}, Correlation{RootIntentionID: root, ParentIntentionID: o.origin.IntentionID}
}

func NewOutboundAPI(transport *TransportClient, correlator *AwaitCorrelator, wrapperName, ctxID string) *OutboundAPI {
	return &OutboundAPI{
		transport:   transport,
		correlator:  correlator,
		wrapperName: wrapperName,
		ctxID:       ctxID,
	}
}

// EmitIntention sends an outbound intention. If AwaitResponse is true it blocks until the response arrives.
func (o *OutboundAPI) EmitIntention(p OutboundParams) error {
	_, err := o.emitInternal(p)
	return err
}

// EmitAndWait sends an outbound intention and returns the response payload.
func (o *OutboundAPI) EmitAndWait(p OutboundParams) (map[string]any, error) {
	p.AwaitResponse = true
	return o.emitInternal(p)
}

func (o *OutboundAPI) emitInternal(p OutboundParams) (map[string]any, error) {
	if !p.AwaitResponse {
		return o.emitOnce(p)
	}
	attempts := busyAttempts()
	if p.BusyAttempts > 0 {
		attempts = p.BusyAttempts
	}
	for attempt := 0; ; attempt++ {
		payload, err := o.emitOnce(p)
		var refused *CallError
		if err == nil || attempt >= attempts-1 || !errors.As(err, &refused) || !refused.IsBusy() {
			return payload, err
		}
		resume := o.yieldSlot() // the pause does not hold an execution slot
		time.Sleep(randomPause(attempt))
		resume()
	}
}

func (o *OutboundAPI) emitOnce(p OutboundParams) (map[string]any, error) {
	id := newID()
	fromCtx := p.FromContext
	fromCap := p.FromCap
	fromType := p.FromType
	if fromType == "" {
		fromType = TypeExecution
	}
	identity := map[string]any{"id": o.wrapperName, "kind": "wrapper"}
	correlation := p.Correlation
	if o.delegation != "" {
		identity, correlation = o.secureFields()
	}

	env := Envelope{
		Kind: KindIntention,
		Ts:   utcNow(),
		Intention: &IntentionMsg{
			IntentionID:   id,
			AwaitResponse: p.AwaitResponse,
			To: Address{
				Context: p.ToContext,
				Cap:     p.ToCap,
				Type:    p.ToType,
			},
			From: Address{
				Context: fromCtx,
				Cap:     fromCap,
				Type:    fromType,
			},
			Identity:    identity,
			Params:      p.Params,
			Matters:     p.Matters,
			Correlation: correlation,
		},
	}

	var ch <-chan *ResponseMsg
	if p.AwaitResponse {
		var err error
		ch, err = o.correlator.Register(id)
		if err != nil {
			return nil, err
		}
		defer o.correlator.Unregister(id)
	}

	if err := o.transport.SendWithDelegation(env, o.delegation); err != nil {
		return nil, fmt.Errorf("outbound send: %w", err)
	}

	if !p.AwaitResponse {
		return nil, nil
	}

	resume := o.yieldSlot()
	resp, ok := awaitFinalResponseWith(ch, callSilence(), p.OnRunning)
	resume()
	if !ok {
		return nil, &TimeoutError{IntentionID: id}
	}
	return responsePayload(resp)
}

func responsePayload(resp *ResponseMsg) (map[string]any, error) {
	if resp == nil || resp.Status != StatusOK {
		failure := callErrorFrom(nil)
		failure.Message = "outbound intention failed"
		if resp != nil && resp.Error != nil {
			failure = callErrorFrom(map[string]any{"code": resp.Error.Code, "message": resp.Error.Message, "details": resp.Error.Details})
			if resp.Error.Message == "" {
				failure.Message = "outbound intention failed"
			}
		}
		return nil, failure
	}
	return resp.Payload, nil
}

// awaitFinalResponse treats running as a heartbeat and renews the timeout.
// Only a terminal response completes the wait.
func awaitFinalResponse(ch <-chan *ResponseMsg, timeout time.Duration) (*ResponseMsg, bool) {
	return awaitFinalResponseWith(ch, timeout, nil)
}

// callSilence is how long an awaited call may hear nothing (no answer and no `running`) before it is given up (BRIQUE_CALL_SILENCE_MS).
func callSilence() time.Duration {
	return time.Duration(settingInt("BRIQUE_CALL_SILENCE_MS")) * time.Millisecond
}

func awaitFinalResponseWith(ch <-chan *ResponseMsg, timeout time.Duration, onRunning RunningFunc) (*ResponseMsg, bool) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	started := time.Now()
	count := 0
	for {
		select {
		case resp, open := <-ch:
			if !open {
				return nil, false
			}
			if resp != nil && resp.Status == StatusRunning {
				count++
				if onRunning != nil {
					onRunning(count, time.Since(started))
				}
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(timeout)
				continue
			}
			return resp, true
		case <-timer.C:
			return nil, false
		}
	}
}

func utcNow() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func newID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		fallback := sha256.Sum256([]byte(fmt.Sprintf("%d:%d", time.Now().UnixNano(), fallbackID.Add(1))))
		copy(raw[:], fallback[:16])
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16])
}

var fallbackID atomic.Uint64
