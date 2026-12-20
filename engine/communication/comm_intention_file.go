/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package comm

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/security/admission"
	"brique_engine/engine/security/audit"
	"brique_engine/engine/security/inner"
	"brique_engine/engine/security/trust"
	"brique_engine/engine/security/wire"
	"brique_engine/engine/shared"
)

const (
	intentionExport     = "intention.export"
	intentionImport     = "intention.import"
	intentionFileResult = "intention.file.result"
)

type intentionFileAction struct {
	request circulation.Intention
	ui      *admission.Context
	origin  string
}

// routeIntentionFileAction consumes the two native root actions before ordinary
// family dispatch. The signed ingress workers also process files so the action
// cannot block the queue on which an admitted Intention arrives at the root.
func (l *CommLoop) routeIntentionFileAction(msg circulation.Message, endpoint string, source ...junction.Delivery) bool {
	in := msg.Intention
	if msg.Kind != circulation.ValueKindIntention || in.To.Type != circulation.ValueTypeCommunication ||
		(in.To.Cap != intentionExport && in.To.Cap != intentionImport) {
		return false
	}
	action := intentionFileAction{request: in}
	if hasExternalAuthority(source...) {
		ui, ok := source[0].LocalUI()
		if !ok {
			l.sendToTrace(msg, circulation.ValueTraceCommReject, "file_local_ui_required", "file actions require trusted local UI authority")
			return true
		}
		action.ui = ui
		action.origin = shared.RootContextID
	} else {
		owner, isUI := l.uiOwner(string(in.From.Context))
		if !isUI || owner == "" || (endpoint != EndpointUI && endpoint != EndpointInnerCtx) {
			l.sendToTrace(msg, circulation.ValueTraceCommReject, "file_local_ui_required", "file actions require trusted local UI authority")
			return true
		}
		action.origin = owner
	}
	if in.AwaitResponse {
		l.answerIntentionError(msg, circulation.ValueCodeInvalid, "file_response_not_allowed", "file actions require await_response=false")
		return true
	}
	if l.signedExternalIngress == nil {
		l.intentionFileFeedback(in, "security_runtime_unavailable", nil)
		return true
	}
	select {
	case <-l.done:
	case l.signedExternalIngress <- signedExternalIngressItem{fileAction: &action}:
	default:
		l.intentionFileFeedback(in, "file_action_queue_full", nil)
	}
	return true
}

func (l *CommLoop) runIntentionFileAction(action intentionFileAction) {
	defer shared.Recover(func(problem string) {
		l.tracePanic(problem)
		l.intentionFileFeedback(action.request, "file_action_failed", nil)
	})
	runtime := l.securityRuntime()
	if runtime == nil || runtime.Trust().Active() == nil {
		l.intentionFileFeedback(action.request, "security_runtime_unavailable", nil)
		return
	}
	if action.ui != nil {
		channels, ok := l.frame.CtxCommReg.(junction.UIChannelRegistry)
		if !ok || !channels.UIChannelActive("local_ui", action.ui.ChannelID()) ||
			!action.ui.AuthorizeVerb(runtime.Trust(), shared.RootContextID, "control") {
			l.intentionFileFeedback(action.request, "file_action_forbidden", nil)
			return
		}
	}
	var envelope []byte
	var reason string
	switch action.request.To.Cap {
	case intentionExport:
		envelope, reason = l.exportIntentionFile(action)
	case intentionImport:
		reason = l.importIntentionFile(action.request)
	}
	l.intentionFileFeedback(action.request, reason, envelope)
}

// exportIntentionFile resolves the signed audience and encrypts the entire envelope.
func (l *CommLoop) exportIntentionFile(action intentionFileAction) ([]byte, string) {
	runtime := l.securityRuntime()
	peerID, _ := action.request.Params["principal_id"].(string)
	if peerID == "" {
		return nil, "file_recipient_required"
	}
	if action.ui != nil && !action.ui.AuthorizeUIFileExport(runtime.Trust(), peerID) {
		return nil, "file_action_forbidden"
	}
	now := l.externalReplyTime().UTC()
	destination, err := runtime.FileDestination(peerID, now)
	if err != nil {
		return nil, "external_peer_unknown"
	}
	raw, err := marshalFileObject(action.request.Params["intention"])
	if err != nil {
		return nil, "invalid_file_intention"
	}
	origin := circulation.Address{Context: circulation.ContextID(action.origin), Cap: "ui", Type: circulation.ValueTypeUser}
	intention, err := inner.PrepareFileIntention(raw, origin)
	if err != nil {
		return nil, "invalid_file_intention"
	}
	payload, err := json.Marshal(circulation.Message{
		Kind: circulation.ValueKindIntention, TS: now.Format(time.RFC3339Nano), Intention: intention,
	})
	if err != nil {
		return nil, "invalid_file_intention"
	}
	// Too large to be signed is a size refusal, not a signing failure.
	if len(payload) > wire.MaxPayloadBytes {
		return nil, circulation.ValueReasonPayloadTooLarge
	}
	var recipient *wire.Recipient
	if runtime.Trust().Active().PeerRequiresSeal(peerID) {
		recipient = &wire.Recipient{KeyID: destination.Key.KeyID, PublicKey: destination.Key.PublicKey}
	}
	actor := actorFromIdentity(action.request.Identity)
	if action.ui != nil {
		actor = trust.ReservedUIActorID
	}
	ctx, cancel := context.WithTimeout(context.Background(), signedExternalSignTimeout)
	defer cancel()
	built, err := wire.BuildFileIntention(ctx, runtime.Signers().Active(), wire.ClearIntention{
		ActorID: actor, AudienceInstanceID: destination.Peer.AudienceInstanceID,
		IntentionID: intention.IntentionID, IssuedAt: now, Payload: payload, Seal: recipient,
	})
	if err != nil {
		return nil, "signed_external_signing_failed"
	}
	// Leave room for the surrounding local Circulation message at both ends.
	limit := wire.MaxEnvelopeBytes
	if action.ui != nil {
		limit = maxBridgeControlPayloadBytes
	}
	envelope, err := wire.SealIntentionFile(built.Bytes(), destination.Key.PublicKey, limit-(2<<10))
	if errors.Is(err, wire.ErrIntentionFileTooLarge) {
		return nil, circulation.ValueReasonPayloadTooLarge
	}
	if err != nil {
		return nil, "intention_file_encryption_failed"
	}
	return envelope, ""
}

// importIntentionFile opens the file and uses the same durable
// admission and routing as a network Intention.
func (l *CommLoop) importIntentionFile(request circulation.Intention) string {
	value := request.Params["envelope"]
	raw, isText := value.(string)
	var envelope []byte
	if isText {
		envelope = []byte(raw)
	} else {
		var err error
		envelope, err = marshalFileObject(value)
		if err != nil {
			return "invalid_file_envelope"
		}
	}
	runtime := l.securityRuntime()
	ctx, cancel := context.WithTimeout(context.Background(), signedExternalSignTimeout)
	signed, err := wire.OpenIntentionFile(ctx, envelope, runtime.Signers())
	cancel()
	if err != nil {
		l.auditUnauthenticated(wire.Diagnosis{Reason: audit.ReasonDecryptFailed})
		return "authentication_failed"
	}
	verified, diagnosis, err := wire.VerifyFileIntention(signed, runtime.InstanceID(), l.externalReplyTime().UTC(), runtime.Trust().Active())
	if err != nil {
		l.auditUnauthenticated(diagnosis)
		return "authentication_failed"
	}
	overRate := !l.withinRate(verified.Admission())
	if !l.openSigned(verified) {
		return "authentication_failed"
	}
	return l.admitVerifiedExternalIntention(verified, overRate, "")
}

func marshalFileObject(value any) ([]byte, error) {
	if _, ok := value.(map[string]any); !ok {
		return nil, errors.New("file action parameter must be an object")
	}
	return json.Marshal(value)
}

// intentionFileFeedback ends every file action that passed the local UI and
// await_response checks: one intention.file.result to the calling UI block, and
// for a refusal one CommReject trace with the same reason, whatever step refused.
func (l *CommLoop) intentionFileFeedback(request circulation.Intention, reason string, envelope []byte) {
	params := map[string]any{"action": request.To.Cap, "ok": reason == ""}
	if reason != "" {
		params["reason"] = reason
		l.sendToTrace(circulation.Message{Kind: circulation.ValueKindIntention, Intention: request},
			circulation.ValueTraceCommReject, reason, "intention file action refused")
	}
	if len(envelope) > 0 {
		params["envelope"] = json.RawMessage(envelope)
	}
	target := request.From
	target.Cap = intentionFileResult
	l.routeEgress(circulation.Message{Kind: circulation.ValueKindIntention, TS: l.externalReplyTime().UTC().Format(time.RFC3339Nano), Intention: circulation.Intention{
		IntentionID: circulation.NewIntentionID(), To: target,
		From:        circulation.Address{Context: shared.RootContextID, Type: circulation.ValueTypeCommunication, Cap: intentionFileResult},
		Correlation: &circulation.Correlation{ParentIntentionID: request.IntentionID},
		Params:      params,
	}})
}
