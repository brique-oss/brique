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

package trust

import (
	"crypto/ed25519"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxPrincipals          = 1024
	maxSigningKeysPerUser  = 8
	maxSigningKeysTotal    = 4096
	maxScopes              = 2048
	maxAssignedScopes      = 128
	maxSourcePermissions   = 16384
	maxAtomicPermissions   = 65536
	maxContextSegments     = 32
	maxContextBytes        = 1024
	maxPermissionListItems = 256
)

var identifierPattern = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)

func validatePolicy(policy *Policy) error {
	if policy.Format != PolicyFormat || !oneOf(policy.FormatVersion, PolicyFormatVersion, PolicyFormatVersionV2, PolicyFormatVersionV3, PolicyFormatVersionV4, PolicyFormatVersionV5) {
		return fmt.Errorf("unsupported trust policy format %q version %q", policy.Format, policy.FormatVersion)
	}
	if err := validateIdentifier("policy_id", policy.PolicyID); err != nil {
		return err
	}
	if err := validateIdentifier("instance_id", policy.InstanceID); err != nil {
		return err
	}
	if err := validateRevision(policy.Revision); err != nil {
		return err
	}
	if err := validateExternalPeers(policy); err != nil {
		return err
	}
	if err := validateWrapperSecrets(policy); err != nil {
		return err
	}
	if err := validateProtectedCapacities(policy); err != nil {
		return err
	}
	if policy.PreviousPolicyHash != "" && !validDigestID(policy.PreviousPolicyHash, "bp1_") {
		return fmt.Errorf("previous_policy_hash is not a canonical policy hash")
	}
	if _, err := parseUTCTime("issued_at", policy.IssuedAt); err != nil {
		return err
	}
	if policy.Principals == nil || len(policy.Principals) > maxPrincipals {
		return fmt.Errorf("principals must be present and contain at most %d entries", maxPrincipals)
	}
	if policy.Scopes == nil || len(policy.Scopes) > maxScopes {
		return fmt.Errorf("scopes must be present and contain at most %d entries", maxScopes)
	}

	scopeIDs := make(map[string]struct{}, len(policy.Scopes))
	permissionIDs := make(map[string]struct{})
	sourcePermissions := 0
	atomicPermissions := 0
	for index := range policy.Scopes {
		scope := &policy.Scopes[index]
		if err := validateIdentifier("scope_id", scope.ScopeID); err != nil {
			return fmt.Errorf("scope[%d]: %w", index, err)
		}
		if _, exists := scopeIDs[scope.ScopeID]; exists {
			return fmt.Errorf("duplicate scope_id %q", scope.ScopeID)
		}
		scopeIDs[scope.ScopeID] = struct{}{}
		sets := []struct {
			label string
			set   *PermissionSet
		}{{"allow", &scope.Allow}, {"deny", &scope.Deny}}
		for _, candidate := range sets {
			source, atomic, err := validatePermissionSet(policy.FormatVersion, scope.ScopeID, candidate.label, candidate.set, permissionIDs)
			if err != nil {
				return err
			}
			sourcePermissions += source
			atomicPermissions += atomic
			if sourcePermissions > maxSourcePermissions || atomicPermissions > maxAtomicPermissions {
				return fmt.Errorf("policy permission expansion exceeds its hard bound")
			}
		}
	}

	principalIDs := make(map[string]struct{}, len(policy.Principals))
	keyIDs := make(map[string]string)
	totalKeys := 0
	publicWebPrincipals := 0
	for index := range policy.Principals {
		principal := &policy.Principals[index]
		if err := validatePrincipal(policy.FormatVersion, principal, scopeIDs, keyIDs); err != nil {
			return fmt.Errorf("principal[%d]: %w", index, err)
		}
		if _, exists := principalIDs[principal.PrincipalID]; exists {
			return fmt.Errorf("duplicate principal_id %q", principal.PrincipalID)
		}
		principalIDs[principal.PrincipalID] = struct{}{}
		if principal.PrincipalID == PublicWebPrincipalID && principal.Kind == PrincipalKindPublic {
			publicWebPrincipals++
		}
		totalKeys += len(principal.SigningKeys)
		if totalKeys > maxSigningKeysTotal {
			return fmt.Errorf("policy has more than %d signing keys", maxSigningKeysTotal)
		}
	}
	if policy.FormatVersion == PolicyFormatVersionV4 && publicWebPrincipals != 1 {
		return fmt.Errorf("trust policy format version %s requires exactly one %q principal", PolicyFormatVersionV4, PublicWebPrincipalID)
	}
	if publicWebPrincipals > 1 {
		return fmt.Errorf("trust policy has more than one %q principal", PublicWebPrincipalID)
	}
	if err := validateSend(policy); err != nil {
		return err
	}
	return validateOwners(policy)
}

// validateSend checks the send rights (format version 5): only a local principal
// holds one, and each names, once, a principal of kind instance of the policy.
func validateSend(policy *Policy) error {
	kinds := make(map[string]string, len(policy.Principals))
	for index := range policy.Principals {
		kinds[policy.Principals[index].PrincipalID] = policy.Principals[index].Kind
	}
	for index := range policy.Principals {
		principal := &policy.Principals[index]
		if len(principal.Send) == 0 {
			continue
		}
		if policy.FormatVersion != PolicyFormatVersionV5 {
			return fmt.Errorf("principal %q: send requires format version %s", principal.PrincipalID, PolicyFormatVersionV5)
		}
		if principal.Kind != PrincipalKindLocal {
			return fmt.Errorf("principal %q: only a local principal holds send", principal.PrincipalID)
		}
		seen := map[string]bool{}
		for _, peer := range principal.Send {
			if kinds[peer] != "instance" {
				return fmt.Errorf("principal %q: send %q must name a principal of kind instance of the policy", principal.PrincipalID, peer)
			}
			if seen[peer] {
				return fmt.Errorf("principal %q: send names %q twice", principal.PrincipalID, peer)
			}
			seen[peer] = true
		}
	}
	return nil
}

// validateOwners checks every as_owner against the principals: the owner must be
// a local principal of the policy, and a principal that is an owner cannot itself
// hand authority to another owner (no chain of facades).
func validateOwners(policy *Policy) error {
	kinds := make(map[string]string, len(policy.Principals))
	for index := range policy.Principals {
		kinds[policy.Principals[index].PrincipalID] = policy.Principals[index].Kind
	}
	owners := map[string]struct{}{}
	byScope := map[string][]string{} // scope id -> owners its permissions name
	for index := range policy.Scopes {
		scope := &policy.Scopes[index]
		for _, permission := range scope.Allow.Resources {
			if permission.AsOwner == "" {
				continue
			}
			if kinds[permission.AsOwner] != PrincipalKindLocal {
				return fmt.Errorf("permission %q: as_owner %q must be a local principal of the policy", permission.PermissionID, permission.AsOwner)
			}
			owners[permission.AsOwner] = struct{}{}
			byScope[scope.ScopeID] = append(byScope[scope.ScopeID], permission.AsOwner)
		}
	}
	for index := range policy.Principals {
		principal := &policy.Principals[index]
		if _, isOwner := owners[principal.PrincipalID]; !isOwner {
			continue
		}
		assigned := append([]string(nil), principal.ScopeIDs...)
		for _, actor := range principal.Actors {
			assigned = append(assigned, actor.ScopeIDs...)
		}
		for _, scopeID := range assigned {
			if len(byScope[scopeID]) > 0 {
				return fmt.Errorf("principal %q is an owner and cannot itself use as_owner", principal.PrincipalID)
			}
		}
	}
	return nil
}

func validatePrincipal(version string, principal *Principal, scopes map[string]struct{}, keys map[string]string) error {
	if err := validateIdentifier("principal_id", principal.PrincipalID); err != nil {
		return err
	}
	if !oneOf(principal.Kind, "instance", "service", "user", PrincipalKindLocal, PrincipalKindPublic) {
		return fmt.Errorf("principal %q has invalid kind %q", principal.PrincipalID, principal.Kind)
	}
	isLocalName := strings.HasPrefix(principal.PrincipalID, LocalPrincipalPrefix)
	if (principal.Kind == PrincipalKindLocal) != isLocalName {
		return fmt.Errorf("principal %q: the %q prefix and the %q kind go together", principal.PrincipalID, LocalPrincipalPrefix, PrincipalKindLocal)
	}
	if principal.Kind == PrincipalKindLocal && version == PolicyFormatVersion {
		return fmt.Errorf("principal %q: local principals require format version %s", principal.PrincipalID, PolicyFormatVersionV2)
	}
	isPublicWeb := principal.Kind == PrincipalKindPublic || principal.PrincipalID == PublicWebPrincipalID
	if isPublicWeb && (principal.Kind != PrincipalKindPublic || principal.PrincipalID != PublicWebPrincipalID) {
		return fmt.Errorf("principal %q: kind %q and the reserved id %q go together", principal.PrincipalID, PrincipalKindPublic, PublicWebPrincipalID)
	}
	if isPublicWeb && version != PolicyFormatVersionV4 && version != PolicyFormatVersionV5 {
		return fmt.Errorf("principal %q: public web admission requires format version %s", principal.PrincipalID, PolicyFormatVersionV4)
	}
	if principal.ContentMode != "" && (!oneOf(principal.ContentMode, ContentModeClear, ContentModeHPKE) || principal.Kind == PrincipalKindLocal || isPublicWeb) {
		return fmt.Errorf("principal %q has invalid content_mode", principal.PrincipalID)
	}
	if err := ValidateLimits(principal.Limits); err != nil {
		return fmt.Errorf("principal %q: %w", principal.PrincipalID, err)
	}
	if !oneOf(principal.Status, "active", "disabled", "revoked") {
		return fmt.Errorf("principal %q has invalid status %q", principal.PrincipalID, principal.Status)
	}
	if principal.ScopeIDs == nil || len(principal.ScopeIDs) > maxAssignedScopes {
		return fmt.Errorf("principal %q scope_ids must be present and bounded", principal.PrincipalID)
	}
	seenScopes := make(map[string]struct{}, len(principal.ScopeIDs))
	for _, scopeID := range principal.ScopeIDs {
		if _, exists := scopes[scopeID]; !exists {
			return fmt.Errorf("principal %q references unknown scope %q", principal.PrincipalID, scopeID)
		}
		if _, duplicate := seenScopes[scopeID]; duplicate {
			return fmt.Errorf("principal %q repeats scope %q", principal.PrincipalID, scopeID)
		}
		seenScopes[scopeID] = struct{}{}
	}
	if err := validateActors(version, principal, scopes); err != nil {
		return err
	}
	if isPublicWeb && len(principal.Actors) != 0 {
		return fmt.Errorf("principal %q must not declare actors", principal.PrincipalID)
	}
	if principal.SigningKeys == nil || len(principal.SigningKeys) > maxSigningKeysPerUser {
		return fmt.Errorf("principal %q signing_keys must be present and bounded", principal.PrincipalID)
	}
	if (principal.Kind == PrincipalKindLocal || isPublicWeb) && len(principal.SigningKeys) != 0 {
		// A local principal is authenticated by its channel (the wrapper secret),
		// never by a signature: a key here would let a signed message impersonate it.
		return fmt.Errorf("principal %q of kind %q must not have a signing key", principal.PrincipalID, principal.Kind)
	}
	if principal.Kind != PrincipalKindLocal && !isPublicWeb && principal.Status == "active" && len(principal.SigningKeys) == 0 {
		return fmt.Errorf("active principal %q has no signing key", principal.PrincipalID)
	}
	for index := range principal.SigningKeys {
		if err := validateSigningKey(principal.PrincipalID, &principal.SigningKeys[index], keys); err != nil {
			return err
		}
	}
	return nil
}

const maxActorsPerPrincipal = 256

func validateActors(version string, principal *Principal, scopes map[string]struct{}) error {
	if len(principal.Actors) == 0 {
		return nil
	}
	if version == PolicyFormatVersion {
		return fmt.Errorf("principal %q: actors require format version %s", principal.PrincipalID, PolicyFormatVersionV2)
	}
	if len(principal.Actors) > maxActorsPerPrincipal {
		return fmt.Errorf("principal %q declares more than %d actors", principal.PrincipalID, maxActorsPerPrincipal)
	}
	seen := make(map[string]struct{}, len(principal.Actors))
	for _, actor := range principal.Actors {
		if err := validateIdentifier("actor_id", actor.ActorID); err != nil {
			return fmt.Errorf("principal %q: %w", principal.PrincipalID, err)
		}
		if _, duplicate := seen[actor.ActorID]; duplicate {
			return fmt.Errorf("principal %q repeats actor %q", principal.PrincipalID, actor.ActorID)
		}
		seen[actor.ActorID] = struct{}{}
		if actor.ScopeIDs == nil || len(actor.ScopeIDs) > maxAssignedScopes {
			return fmt.Errorf("principal %q actor %q scope_ids must be present and bounded", principal.PrincipalID, actor.ActorID)
		}
		repeated := make(map[string]struct{}, len(actor.ScopeIDs))
		for _, scopeID := range actor.ScopeIDs {
			if _, exists := scopes[scopeID]; !exists {
				return fmt.Errorf("principal %q actor %q references unknown scope %q", principal.PrincipalID, actor.ActorID, scopeID)
			}
			if _, duplicate := repeated[scopeID]; duplicate {
				return fmt.Errorf("principal %q actor %q repeats scope %q", principal.PrincipalID, actor.ActorID, scopeID)
			}
			repeated[scopeID] = struct{}{}
		}
	}
	return nil
}

func validateSigningKey(principalID string, key *SigningKey, keys map[string]string) error {
	if key.Algorithm != SigningAlgorithm {
		return fmt.Errorf("principal %q key %q uses unsupported algorithm %q", principalID, key.KeyID, key.Algorithm)
	}
	if !oneOf(key.Status, "active", "disabled", "retired", "revoked") {
		return fmt.Errorf("principal %q key %q has invalid status %q", principalID, key.KeyID, key.Status)
	}
	publicKey, err := rawBase64.DecodeString(key.PublicKey)
	if err != nil || len(publicKey) != ed25519.PublicKeySize {
		return fmt.Errorf("principal %q key %q has invalid public_key", principalID, key.KeyID)
	}
	derived, _ := SigningKeyID(ed25519.PublicKey(publicKey))
	if key.KeyID != derived {
		return fmt.Errorf("principal %q key_id is not derived from public_key", principalID)
	}
	if owner, duplicate := keys[key.KeyID]; duplicate {
		return fmt.Errorf("signing key %q belongs to both %q and %q", key.KeyID, owner, principalID)
	}
	keys[key.KeyID] = principalID

	var notBefore, notAfter time.Time
	if key.NotBefore != "" {
		notBefore, err = parseUTCTime("not_before", key.NotBefore)
		if err != nil {
			return fmt.Errorf("principal %q key %q: %w", principalID, key.KeyID, err)
		}
	}
	if key.NotAfter != "" {
		notAfter, err = parseUTCTime("not_after", key.NotAfter)
		if err != nil {
			return fmt.Errorf("principal %q key %q: %w", principalID, key.KeyID, err)
		}
	}
	if !notBefore.IsZero() && !notAfter.IsZero() && !notBefore.Before(notAfter) {
		return fmt.Errorf("principal %q key %q validity window is empty", principalID, key.KeyID)
	}
	return nil
}

func validatePermissionSet(version, scopeID, label string, set *PermissionSet, permissionIDs map[string]struct{}) (int, int, error) {
	if set.Capabilities == nil || set.Resources == nil {
		return 0, 0, fmt.Errorf("scope %q %s permission lists must be present", scopeID, label)
	}
	if version == PolicyFormatVersion && len(set.Verbs) > 0 {
		return 0, 0, fmt.Errorf("scope %q %s: verbs require format version %s", scopeID, label, PolicyFormatVersionV2)
	}
	source := len(set.Capabilities) + len(set.Resources) + len(set.Verbs)
	atomic := 0
	for index := range set.Verbs {
		permission := &set.Verbs[index]
		if err := registerPermissionID(permission.PermissionID, permissionIDs); err != nil {
			return 0, 0, fmt.Errorf("scope %q %s verb[%d]: %w", scopeID, label, index, err)
		}
		if err := validateContextSelector(permission.Context); err != nil {
			return 0, 0, fmt.Errorf("permission %q: %w", permission.PermissionID, err)
		}
		if permission.Verbs == nil || len(permission.Verbs) == 0 || len(permission.Verbs) > maxPermissionListItems {
			return 0, 0, fmt.Errorf("permission %q: verbs must contain between 1 and %d entries", permission.PermissionID, maxPermissionListItems)
		}
		seen := make(map[string]struct{}, len(permission.Verbs))
		for _, verb := range permission.Verbs {
			if !oneOf(verb, VerbRead, VerbWrite, VerbCreate, VerbDefine, VerbControl) {
				return 0, 0, fmt.Errorf("permission %q: unknown verb %q", permission.PermissionID, verb)
			}
			if _, duplicate := seen[verb]; duplicate {
				return 0, 0, fmt.Errorf("permission %q: duplicate verb %q", permission.PermissionID, verb)
			}
			seen[verb] = struct{}{}
		}
		atomic += len(permission.Verbs)
	}
	for index := range set.Capabilities {
		permission := &set.Capabilities[index]
		if err := registerPermissionID(permission.PermissionID, permissionIDs); err != nil {
			return 0, 0, fmt.Errorf("scope %q %s capability[%d]: %w", scopeID, label, index, err)
		}
		if err := validateContextSelector(permission.Context); err != nil {
			return 0, 0, fmt.Errorf("permission %q: %w", permission.PermissionID, err)
		}
		if err := validateIdentifier("family", permission.Family); err != nil {
			return 0, 0, fmt.Errorf("permission %q: %w", permission.PermissionID, err)
		}
		if version != PolicyFormatVersion {
			return 0, 0, fmt.Errorf("permission %q: capacity names are not allowed in format version %s; grant verbs and capacity/execute resources", permission.PermissionID, PolicyFormatVersionV2)
		}
		if err := validateIdentifierList("names", permission.Names, false); err != nil {
			return 0, 0, fmt.Errorf("permission %q: %w", permission.PermissionID, err)
		}
		atomic += len(permission.Names)
	}
	for index := range set.Resources {
		permission := &set.Resources[index]
		if err := registerPermissionID(permission.PermissionID, permissionIDs); err != nil {
			return 0, 0, fmt.Errorf("scope %q %s resource[%d]: %w", scopeID, label, index, err)
		}
		if !oneOf(permission.Kind, "context", "matter", "schema", "structure", "document", "capacity", "trace") {
			return 0, 0, fmt.Errorf("permission %q has invalid resource kind %q", permission.PermissionID, permission.Kind)
		}
		if err := validateContextSelector(permission.Context); err != nil {
			return 0, 0, fmt.Errorf("permission %q: %w", permission.PermissionID, err)
		}
		if permission.Kind == "context" {
			if permission.Selector != nil {
				return 0, 0, fmt.Errorf("permission %q: context resource must omit selector", permission.PermissionID)
			}
		} else if err := validateResourceSelector(permission.PermissionID, permission.Selector); err != nil {
			return 0, 0, err
		}
		if err := validateIdentifierList("actions", permission.Actions, false); err != nil {
			return 0, 0, fmt.Errorf("permission %q: %w", permission.PermissionID, err)
		}
		resourceCount := 1
		if permission.Selector != nil && permission.Selector.All == nil {
			resourceCount = len(permission.Selector.IDs) + len(permission.Selector.Patterns)
		}
		atomic += resourceCount * len(permission.Actions)
		if permission.AsOwner != "" {
			if version != PolicyFormatVersionV3 && version != PolicyFormatVersionV4 && version != PolicyFormatVersionV5 {
				return 0, 0, fmt.Errorf("permission %q: as_owner requires format version %s", permission.PermissionID, PolicyFormatVersionV3)
			}
			if label != "allow" || permission.Kind != "capacity" || len(permission.Actions) != 1 || permission.Actions[0] != "execute" {
				return 0, 0, fmt.Errorf("permission %q: as_owner belongs to an allow capacity/execute permission", permission.PermissionID)
			}
			if err := validateIdentifier("as_owner", permission.AsOwner); err != nil {
				return 0, 0, fmt.Errorf("permission %q: %w", permission.PermissionID, err)
			}
		}
	}
	return source, atomic, nil
}

func validateResourceSelector(permissionID string, selector *ResourceSelector) error {
	if selector == nil {
		return fmt.Errorf("permission %q requires a resource selector", permissionID)
	}
	hasIDs := selector.IDs != nil
	hasAll := selector.All != nil
	hasPatterns := selector.Patterns != nil
	count := 0
	for _, present := range []bool{hasIDs, hasAll, hasPatterns} {
		if present {
			count++
		}
	}
	if count != 1 || (hasAll && !*selector.All) {
		return fmt.Errorf("permission %q selector must contain exactly ids, patterns or all=true", permissionID)
	}
	if hasIDs {
		if err := validateIdentifierList("ids", selector.IDs, false); err != nil {
			return fmt.Errorf("permission %q: %w", permissionID, err)
		}
	}
	if hasPatterns {
		if len(selector.Patterns) == 0 || len(selector.Patterns) > MaxNamePatterns {
			return fmt.Errorf("permission %q: patterns must contain between 1 and %d entries", permissionID, MaxNamePatterns)
		}
		seen := make(map[string]struct{}, len(selector.Patterns))
		for _, pattern := range selector.Patterns {
			if err := validateNamePattern(pattern); err != nil {
				return fmt.Errorf("permission %q: %w", permissionID, err)
			}
			if _, duplicate := seen[pattern]; duplicate {
				return fmt.Errorf("permission %q: duplicate pattern %q", permissionID, pattern)
			}
			seen[pattern] = struct{}{}
		}
	}
	return nil
}

func validateContextSelector(selector ContextSelector) error {
	if selector.IncludeDescendants == nil {
		return fmt.Errorf("context.include_descendants is required")
	}
	if len(selector.Path) == 0 || len(selector.Path) > maxContextBytes || !utf8.ValidString(selector.Path) {
		return fmt.Errorf("context path has invalid size or encoding")
	}
	if selector.Path == "/root" {
		return nil
	}
	if !strings.HasPrefix(selector.Path, "/root/") || strings.HasSuffix(selector.Path, "/") {
		return fmt.Errorf("context path %q is not canonical and absolute", selector.Path)
	}
	segments := strings.Split(strings.TrimPrefix(selector.Path, "/"), "/")
	if len(segments) > maxContextSegments {
		return fmt.Errorf("context path %q has too many segments", selector.Path)
	}
	for _, segment := range segments[1:] {
		if !identifierPattern.MatchString(segment) || segment == "." || segment == ".." {
			return fmt.Errorf("context path %q has invalid segment %q", selector.Path, segment)
		}
	}
	return nil
}

func registerPermissionID(id string, seen map[string]struct{}) error {
	if err := validateIdentifier("permission_id", id); err != nil {
		return err
	}
	if _, duplicate := seen[id]; duplicate {
		return fmt.Errorf("duplicate permission_id %q", id)
	}
	seen[id] = struct{}{}
	return nil
}

func validateIdentifierList(label string, values []string, allowEmpty bool) error {
	if values == nil || (!allowEmpty && len(values) == 0) || len(values) > maxPermissionListItems {
		return fmt.Errorf("%s must contain between 1 and %d entries", label, maxPermissionListItems)
	}
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if err := validateIdentifier(label, value); err != nil {
			return err
		}
		if _, duplicate := seen[value]; duplicate {
			return fmt.Errorf("%s contains duplicate %q", label, value)
		}
		seen[value] = struct{}{}
	}
	return nil
}

func validateIdentifier(label, value string) error {
	if !identifierPattern.MatchString(value) {
		return fmt.Errorf("%s %q is not a canonical identifier", label, value)
	}
	return nil
}

func validateRevision(value string) error {
	if value == "" || (len(value) > 1 && value[0] == '0') {
		return fmt.Errorf("revision %q is not canonical decimal", value)
	}
	revision, err := strconv.ParseUint(value, 10, 64)
	if err != nil || revision == 0 {
		return fmt.Errorf("revision %q is not a positive canonical decimal", value)
	}
	return nil
}

func parseUTCTime(label, value string) (time.Time, error) {
	if value == "" || !strings.HasSuffix(value, "Z") {
		return time.Time{}, fmt.Errorf("%s must be an RFC3339 UTC timestamp", label)
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil || parsed.Location() != time.UTC {
		return time.Time{}, fmt.Errorf("%s must be an RFC3339 UTC timestamp", label)
	}
	return parsed, nil
}

func validDigestID(value, prefix string) bool {
	if !strings.HasPrefix(value, prefix) {
		return false
	}
	decoded, err := rawBase64.DecodeString(strings.TrimPrefix(value, prefix))
	return err == nil && len(decoded) == 32
}

func oneOf(value string, accepted ...string) bool {
	for _, candidate := range accepted {
		if value == candidate {
			return true
		}
	}
	return false
}

const maxExternalPeers = 1024

// validateExternalPeers checks the shape of the peers; the engine's peer directory applies
// the transport rules (https, host, port) when it installs them.
func validateExternalPeers(policy *Policy) error {
	if len(policy.ExternalPeers) == 0 {
		return nil
	}
	if policy.FormatVersion == PolicyFormatVersion {
		return fmt.Errorf("external peers require format version %s", PolicyFormatVersionV2)
	}
	if len(policy.ExternalPeers) > maxExternalPeers {
		return fmt.Errorf("a policy carries at most %d external peers", maxExternalPeers)
	}
	known := make(map[string]struct{}, len(policy.Principals))
	keysOf := make(map[string]map[string]struct{}, len(policy.Principals))
	for _, principal := range policy.Principals {
		known[principal.PrincipalID] = struct{}{}
		keys := make(map[string]struct{}, len(principal.SigningKeys))
		for _, key := range principal.SigningKeys {
			keys[key.KeyID] = struct{}{}
		}
		keysOf[principal.PrincipalID] = keys
	}
	seen := make(map[string]struct{}, len(policy.ExternalPeers))
	for _, peer := range policy.ExternalPeers {
		if err := validateIdentifier("external peer principal_id", peer.PrincipalID); err != nil {
			return err
		}
		if err := validateIdentifier("external peer audience_instance_id", peer.AudienceInstanceID); err != nil {
			return err
		}
		if peer.Interface != "" || peer.Target != "" || len(peer.Endpoints) != 0 {
			if peer.Interface == "" {
				return fmt.Errorf("external peer %q needs an interface for its network destination", peer.PrincipalID)
			}
			if err := validatePeerEndpoints(&peer, keysOf[peer.PrincipalID]); err != nil {
				return err
			}
		}
		if _, declared := known[peer.PrincipalID]; !declared {
			return fmt.Errorf("external peer %q is not a principal of the policy", peer.PrincipalID)
		}
		if _, duplicate := seen[peer.PrincipalID]; duplicate {
			return fmt.Errorf("duplicate external peer %q", peer.PrincipalID)
		}
		seen[peer.PrincipalID] = struct{}{}
	}
	return nil
}

// validatePeerEndpoints checks that a peer is reached either on one machine (a target) or on
// named machines (endpoints), and that every key an endpoint names is a key of the principal and
// lives on one machine only.
func validatePeerEndpoints(peer *ExternalPeer, principalKeys map[string]struct{}) error {
	if len(peer.Endpoints) == 0 {
		if peer.Target == "" {
			return fmt.Errorf("external peer %q needs a target or endpoints", peer.PrincipalID)
		}
		return nil
	}
	if peer.Target != "" {
		return fmt.Errorf("external peer %q has both a target and endpoints", peer.PrincipalID)
	}
	if len(peer.Endpoints) > MaxPeerEndpoints {
		return fmt.Errorf("external peer %q has more than %d endpoints", peer.PrincipalID, MaxPeerEndpoints)
	}
	names := make(map[string]struct{}, len(peer.Endpoints))
	bound := make(map[string]string)
	for _, endpoint := range peer.Endpoints {
		if err := validateIdentifier("external peer endpoint name", endpoint.Name); err != nil {
			return fmt.Errorf("external peer %q: %w", peer.PrincipalID, err)
		}
		if _, duplicate := names[endpoint.Name]; duplicate {
			return fmt.Errorf("external peer %q has two endpoints named %q", peer.PrincipalID, endpoint.Name)
		}
		names[endpoint.Name] = struct{}{}
		if endpoint.Target == "" {
			return fmt.Errorf("external peer %q endpoint %q needs a target", peer.PrincipalID, endpoint.Name)
		}
		if endpoint.AudienceInstanceID != "" {
			if err := validateIdentifier("external peer endpoint audience_instance_id", endpoint.AudienceInstanceID); err != nil {
				return fmt.Errorf("external peer %q endpoint %q: %w", peer.PrincipalID, endpoint.Name, err)
			}
		}
		if len(endpoint.KeyIDs) == 0 || len(endpoint.KeyIDs) > maxSigningKeysPerUser {
			return fmt.Errorf("external peer %q endpoint %q needs between 1 and %d keys", peer.PrincipalID, endpoint.Name, maxSigningKeysPerUser)
		}
		for _, keyID := range endpoint.KeyIDs {
			if _, owned := principalKeys[keyID]; !owned {
				return fmt.Errorf("external peer %q endpoint %q names a key that is not one of the principal's", peer.PrincipalID, endpoint.Name)
			}
			if other, taken := bound[keyID]; taken {
				return fmt.Errorf("external peer %q: a key lives on endpoints %q and %q", peer.PrincipalID, other, endpoint.Name)
			}
			bound[keyID] = endpoint.Name
		}
	}
	return nil
}

// ValidateLimits checks the request budget of a principal: unlimited alone, or any of a rate
// with a burst of at least that rate, a number of chain calls and a chain depth.
func ValidateLimits(limits *Limits) error {
	if limits == nil {
		return nil
	}
	rated := limits.RatePerSecond != 0 || limits.Burst != 0
	chained := limits.ChainCalls != 0 || limits.ChainDepth != 0
	switch {
	case limits.Unlimited && (rated || chained):
		return fmt.Errorf("invalid limits: unlimited stands alone")
	case limits.Unlimited:
		return nil
	case !rated && !chained:
		return fmt.Errorf("invalid limits: empty")
	case rated && (limits.RatePerSecond < 1 || limits.RatePerSecond > MaxRatePerSecond || limits.Burst < limits.RatePerSecond || limits.Burst > MaxBurst):
		return fmt.Errorf("invalid limits: a rate_per_second from 1 and a burst of at least that rate")
	case limits.ChainCalls < 0 || limits.ChainCalls > MaxChainCalls || limits.ChainDepth < 0 || limits.ChainDepth > MaxChainDepth:
		return fmt.Errorf("invalid limits: chain_calls and chain_depth are positive and bounded")
	}
	return nil
}
