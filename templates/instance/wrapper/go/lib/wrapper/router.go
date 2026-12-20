/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package wrapper

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

type Router struct{ runtime *Runtime }

func NewRouter(runtime *Runtime) *Router { return &Router{runtime: runtime} }

// Route keeps responses and stop control outside the bounded work scheduler.
func (r *Router) Route(raw []byte) {
	env, delegation, err := decodeWrapperFrame(raw)
	if err != nil {
		r.runtime.log("event=incoming_message_rejected reason=invalid_json error=%v", err)
		return
	}
	if env.Kind == KindResponse && env.Response != nil {
		if !r.runtime.correlator.Resolve(env.Response) {
			r.runtime.log("event=orphan_response intention_id=%s", env.Response.IntentionID)
		}
		return
	}
	if env.Kind != KindIntention || env.Intention == nil {
		r.runtime.log("event=incoming_message_rejected reason=invalid_envelope")
		return
	}
	msg := env.Intention
	if msg.To.Type == TypeExecution && msg.To.Cap == CapWrapperStop {
		r.runtime.requestStop()
		return
	}
	key := r.workKey(msg)
	work := func() { r.handleIntention(msg, delegation) }
	if !r.runtime.scheduler.SubmitFor(msg, key, r.ordered(msg), work) {
		r.runtime.log("event=scheduler_overloaded queued=%d key=%s", r.runtime.scheduler.Queued(), key)
		r.sendFailure(msg, delegation, newPublicError("refused", "wrapper pending-work queue is full", "busy"))
	}
}

// decodeWrapperFrame decodes a message of the engine. The payload of a response keeps an integer above 2^53 exactly (a Matter revision is a
// nanosecond timestamp, and a float64 would not give it back): such a number is a json.Number, every other number is a float64 as ever.
func decodeWrapperFrame(raw []byte) (Envelope, string, error) {
	env, delegation, err := decodeWrapperFrameLoose(raw)
	if err == nil && env.Kind == KindResponse && env.Response != nil && len(env.Response.Payload) > 0 {
		if exact := exactResponsePayload(raw, delegation != ""); exact != nil {
			env.Response.Payload = exact
		}
	}
	return env, delegation, err
}

func decodeWrapperFrameLoose(raw []byte) (Envelope, string, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return Envelope{}, "", err
	}
	if _, framed := probe["brique_wrapper_frame"]; !framed {
		var env Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return Envelope{}, "", err
		}
		return env, "", nil
	}
	var frame WrapperFrame
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&frame); err != nil {
		return Envelope{}, "", err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return Envelope{}, "", fmt.Errorf("wrapper frame has trailing JSON")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(frame.Delegation)
	if err != nil || len(decoded) != 32 || frame.Format != WrapperFrameFormat || (frame.Message.Kind != KindIntention && frame.Message.Kind != KindResponse) {
		return Envelope{}, "", fmt.Errorf("invalid wrapper frame")
	}
	return frame.Message, frame.Delegation, nil
}

// ordered says whether the work of a message must wait for the earlier work of its key. Matters
// are ordered per matter. A capacity runs in parallel unless it is declared Serial.
func (r *Router) ordered(msg *IntentionMsg) bool {
	if msg.To.Type != TypeUser {
		return true
	}
	binding, err := r.runtime.registry.ResolveCapacity(r.relativeContext(msg.To.Context), msg.To.Cap)
	return err == nil && binding.Serial
}

func (r *Router) workKey(msg *IntentionMsg) string {
	rel := r.relativeContext(msg.To.Context)
	name := msg.To.Cap
	if msg.To.Type == TypeMatter {
		if msg.To.Cap == CapMatterSubscribe || msg.To.Cap == CapMatterUnsubscribe {
			name = "subscription:" + stringParam(msg.Params, "sub_id")
		} else {
			name = stringParam(msg.Params, "matter_id")
		}
	}
	return msg.To.Type + ":" + rel + ":" + name
}

// incomingMatterParams turns intention.matters into the "@matter" parameter map,
// keyed by repr (or by id when repr is missing). An entry without context or id
// is not a reference and is ignored. Every wrapper language applies this rule.
func incomingMatterParams(matters []map[string]any) map[string]any {
	out := make(map[string]any)
	for _, matter := range matters {
		ref, valid := newMatterRef(matter["context"], matter["id"], matter["mode"])
		if !valid {
			continue
		}
		repr, _ := matter["repr"].(string)
		if repr = strings.TrimSpace(repr); repr == "" {
			repr = ref.ID
		}
		entry := map[string]any{"context": ref.Context, "id": ref.ID}
		if ref.Mode != "" {
			entry["mode"] = ref.Mode
		}
		// several Matters under one name are an ordered list under that name, in the order of the array
		switch held := out[repr].(type) {
		case nil:
			out[repr] = entry
		case []any:
			out[repr] = append(held, entry)
		default:
			out[repr] = []any{held, entry}
		}
	}
	return out
}

func (r *Router) handleIntention(msg *IntentionMsg, delegation string) {
	var call *callState
	// A panic of hosted code answers the caller with a bounded internal failure instead of leaving it waiting for a response that
	// would never come; the scheduler's own recovery remains the last resort.
	defer func() {
		if recovered := recover(); recovered != nil && (call == nil || call.claim()) {
			r.sendFailure(msg, delegation, fmt.Errorf("handler panic: %T", recovered))
		}
	}()
	switch msg.To.Type {
	case TypeUser:
		params := make(map[string]any, len(msg.Params)+1)
		for key, value := range msg.Params {
			params[key] = value
		}
		matterParams := incomingMatterParams(msg.Matters)
		if len(matterParams) > 0 {
			params["@matter"] = matterParams
		}
		rel := r.relativeContext(msg.To.Context)
		limit := maxDuration(rel, msg.To.Cap)
		call = newCallState(r.runtime.work, limit)
		defer call.cancel()
		// Past its maximum duration the caller is answered at once; the hosted code keeps its slot until it returns.
		expiry := time.AfterFunc(limit, func() {
			if call.claim() {
				r.sendFailure(msg, delegation, newPublicError("timeout", "capacity exceeded its maximum duration", "max_duration_exceeded"))
			}
		})
		result, err := r.runtime.executor.execute(call, rel, msg.To.Cap, params, msg, delegation)
		expiry.Stop()
		if !call.claim() {
			r.runtime.log("event=late_result_dropped intention_id=%s cap=%s", msg.IntentionID, msg.To.Cap)
			return
		}
		r.sendResponse(msg, delegation, result, err)
	case TypeMatter:
		r.handleMatter(msg, delegation)
	default:
		r.sendFailure(msg, delegation, newPublicError("invalid", "unsupported wrapper intention", "unsupported_type"))
	}
}

func (r *Router) handleMatter(msg *IntentionMsg, delegation string) {
	rel := r.relativeContext(msg.To.Context)
	matterID := stringParam(msg.Params, "matter_id")
	switch msg.To.Cap {
	case CapMatterRead:
		result, err := r.runtime.matters.Read(rel, matterID)
		r.sendResponse(msg, delegation, result, err)
	case CapMatterWrite:
		value, err := extractWriteValue(msg.Params)
		if err != nil {
			r.sendResponse(msg, delegation, nil, err)
			return
		}
		result, err := r.runtime.matters.Write(rel, matterID, value, r.runtime.outbound.scoped(msg, delegation))
		r.sendResponse(msg, delegation, result, err)
	case CapMatterSubscribe:
		r.subscribe(msg, delegation, rel, matterID)
	case CapMatterUnsubscribe:
		r.unsubscribe(msg, delegation, matterID)
	default:
		r.sendFailure(msg, delegation, newPublicError("invalid", "unsupported wrapper matter operation", "unsupported_matter_cap"))
	}
}

func (r *Router) subscribe(msg *IntentionMsg, delegation, rel, matterID string) {
	id := stringParam(msg.Params, "sub_id")
	if id == "" {
		id = newID()
	}
	target := msg.From
	if raw, ok := msg.Params["target"].(map[string]any); ok {
		target = Address{Context: stringParam(raw, "context"), Cap: stringParam(raw, "cap"), Type: stringParam(raw, "type")}
	}
	if matterID == "" || target.Context == "" || target.Cap == "" || target.Type == "" {
		r.sendFailure(msg, delegation, newPublicError("invalid", "matter_id and a complete notification target are required", "invalid_subscription"))
		return
	}
	sub := &Subscription{ID: id, MatterID: matterID, Context: rel, ToContext: target.Context, ToCap: target.Cap, ToType: target.Type, Owner: msg.From}
	if err := r.runtime.matters.AddSubscription(sub); err != nil {
		r.sendFailure(msg, delegation, err)
		return
	}
	r.sendResponse(msg, delegation, map[string]any{"ok": true, "matter_id": matterID, "sub_id": id, "substance_mode": ModeWrapper}, nil)
}

func (r *Router) unsubscribe(msg *IntentionMsg, delegation, matterID string) {
	id := stringParam(msg.Params, "sub_id")
	if matterID == "" || id == "" {
		r.sendFailure(msg, delegation, newPublicError("invalid", "matter_id and sub_id are required", "invalid_subscription"))
		return
	}
	removed, err := r.runtime.matters.RemoveSubscription(id, msg.From)
	if err != nil {
		r.sendFailure(msg, delegation, err)
		return
	}
	r.sendResponse(msg, delegation, map[string]any{"ok": true, "matter_id": matterID, "sub_id": id, "removed": removed, "substance_mode": ModeWrapper}, nil)
}

// sendResponse answers every capacity and Matter call, as every wrapper runtime does (Wrapper.md §14, "Answers"): the engine
// correlates the answer of a call it delivered even when the intention does not ask for one.
func (r *Router) sendResponse(msg *IntentionMsg, delegation string, payload map[string]any, err error) {
	if err != nil {
		r.sendFailure(msg, delegation, err)
		return
	}
	resp := &ResponseMsg{
		IntentionID: msg.IntentionID,
		To:          msg.From,
		From:        Address{Context: r.responseFromContext(msg.To.Context), Cap: msg.To.Cap, Type: msg.To.Type},
		Identity:    responseIdentity(r.runtime.wrapperName, delegation),
		Status:      StatusOK,
		Payload:     payload,
	}
	if err := r.runtime.transport.SendWithDelegation(Envelope{Kind: KindResponse, Ts: utcNow(), Response: resp}, delegation); err != nil {
		r.runtime.log("event=response_send_failed error=%v", err)
	}
}

// sendFailure answers a failure as every runtime does: a *CallError (the typed error of a call the capacity made, or one it
// returned on purpose) travels up unchanged; a *PublicError and a *TransitError give their code and reason; any other error is a
// generic internal failure carrying an error_id, its text kept in the log only.
func (r *Router) sendFailure(msg *IntentionMsg, delegation string, err error) {
	var resp *ResponseMsg
	var typed *CallError
	var transit *TransitError
	if public, ok := err.(*PublicError); ok {
		resp = r.errorResponse(msg, delegation, public)
	} else if errors.As(err, &typed) {
		resp = r.errorResponse(msg, delegation, newPublicError(typed.Code, typed.Message, ""))
		resp.Error.Details = map[string]any{}
		for key, value := range typed.Details {
			resp.Error.Details[key] = value
		}
	} else if errors.As(err, &transit) {
		resp = r.errorResponse(msg, delegation, newPublicError(transit.Code(), transit.Message, transit.Reason))
	} else {
		errorID := newID()
		r.runtime.log("event=work_failed error_id=%s error=%v", errorID, err)
		generic := newPublicError("internal", "wrapper capacity failed", "wrapper_capacity_failed")
		if msg.To.Type == TypeMatter {
			generic = newPublicError("internal", "wrapper matter operation failed", "wrapper_matter_failed")
		}
		resp = r.errorResponse(msg, delegation, generic)
		resp.Error.Details["error_id"] = errorID
	}
	if sendErr := r.runtime.transport.SendWithDelegation(Envelope{Kind: KindResponse, Ts: utcNow(), Response: resp}, delegation); sendErr != nil {
		r.runtime.log("event=response_send_failed error=%v", sendErr)
	}
}

func (r *Router) errorResponse(msg *IntentionMsg, delegation string, err *PublicError) *ResponseMsg {
	return &ResponseMsg{
		IntentionID: msg.IntentionID,
		To:          msg.From,
		From:        Address{Context: r.responseFromContext(msg.To.Context), Cap: msg.To.Cap, Type: msg.To.Type},
		Identity:    responseIdentity(r.runtime.wrapperName, delegation),
		Status:      StatusError,
		Error:       &ResponseError{Origin: "wrapper", Code: err.Code, Message: err.Message, Details: map[string]any{"reason": err.Reason}},
	}
}

// runningResponse is the message a capacity sends to say it is still working (vectors/running_response.json): it answers the intention being
// served, with no payload.
func (r *Router) runningResponse(msg *IntentionMsg, delegation string) *ResponseMsg {
	return &ResponseMsg{
		IntentionID: msg.IntentionID,
		To:          msg.From,
		From:        Address{Context: r.responseFromContext(msg.To.Context), Cap: msg.To.Cap, Type: msg.To.Type},
		Identity:    responseIdentity(r.runtime.wrapperName, delegation),
		Status:      StatusRunning,
		Payload:     map[string]any{},
	}
}

func responseIdentity(wrapperName, delegation string) map[string]any {
	if delegation != "" {
		return map[string]any{}
	}
	return map[string]any{"id": wrapperName, "kind": "wrapper"}
}

func (r *Router) relativeContext(raw string) string {
	prefix := fmt.Sprintf("@wrapper_%s:/", r.runtime.wrapperName)
	if strings.HasPrefix(raw, prefix) {
		return normalizeContext(strings.TrimPrefix(raw, prefix))
	}
	return normalizeContext(raw)
}

func (r *Router) responseFromContext(raw string) string {
	prefix := fmt.Sprintf("@wrapper_%s:/", r.runtime.wrapperName)
	if strings.HasPrefix(raw, prefix) {
		return normalizeContext(strings.TrimPrefix(raw, prefix))
	}
	return ""
}

func stringParam(params map[string]any, key string) string {
	value, _ := params[key].(string)
	return strings.TrimSpace(value)
}
