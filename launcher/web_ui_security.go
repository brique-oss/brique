/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"brique_engine/contracts/connectiondiagnosis"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"brique_engine/contracts/securityadmin"
)

type securityForm struct {
	Principal   string `json:"principal,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Key         string `json:"key,omitempty"`
	Verb        string `json:"verb,omitempty"`
	Target      string `json:"target,omitempty"`
	Except      string `json:"except,omitempty"`
	Actor       string `json:"actor,omitempty"`
	Owner       string `json:"owner,omitempty"`
	Rank        string `json:"rank,omitempty"`
	Mode        string `json:"mode,omitempty"`
	Rate        string `json:"rate,omitempty"`
	Burst       string `json:"burst,omitempty"`
	Depth       string `json:"depth,omitempty"`
	NotBefore   string `json:"not_before,omitempty"`
	Description string `json:"description,omitempty"`
	Audience    string `json:"audience,omitempty"`
	Interface   string `json:"interface,omitempty"`
	Name        string `json:"name,omitempty"`
	Endpoint    string `json:"endpoint,omitempty"`
	URL         string `json:"url,omitempty"`
	Wrapper     string `json:"wrapper,omitempty"`
	Value       string `json:"value,omitempty"`
	Path        string `json:"path,omitempty"`
	Hosts       string `json:"hosts,omitempty"`
	Address     string `json:"address,omitempty"`
	Days        string `json:"days,omitempty"`
	Force       bool   `json:"force,omitempty"`
	Since       string `json:"since,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Limit       string `json:"limit,omitempty"`
	Digest      string `json:"digest,omitempty"`
	// Fingerprint is the SHA-256 fingerprint of the certificate the person inspected and confirms.
	Fingerprint string           `json:"fingerprint,omitempty"`
	Connection  *modelConnection `json:"connection,omitempty"`
	// Providers names the provider connections whose key status model-credentials reports.
	Providers map[string]*modelConnection `json:"providers,omitempty"`
}

var certificateFingerprint = regexp.MustCompile(`^[0-9a-f]{64}$`)

type securityResult struct {
	Output  string `json:"output"`
	Digest  string `json:"digest,omitempty"`
	Applied bool   `json:"applied,omitempty"`
}

// policyInSync reads the output of brique-sec diff: true when the source matches the installed policy.
func policyInSync(diff string) bool {
	return strings.Contains(diff, "\nNo difference.") || strings.HasPrefix(diff, "No difference.")
}

type modelCredentialStatus struct {
	// Secret is the BriqueSec secret name; empty when the provider needs no key.
	Secret string `json:"secret,omitempty"`
	// State is "missing_connection", "stored", "missing", "unauthorized" or "not_required".
	State string `json:"state"`
}

func modelCredentialStatuses(providers map[string]*modelConnection, secrets []struct {
	Name     string   `json:"name"`
	Stored   bool     `json:"stored"`
	Wrappers []string `json:"wrappers"`
}, wrappers []string) map[string]modelCredentialStatus {
	statuses := make(map[string]modelCredentialStatus, len(providers))
	for provider, connection := range providers {
		if connection == nil {
			statuses[provider] = modelCredentialStatus{State: "missing_connection"}
			continue
		}
		name, required := modelCredentialName(provider, connection)
		if !required {
			statuses[provider] = modelCredentialStatus{State: "not_required"}
			continue
		}
		status := modelCredentialStatus{Secret: name, State: "missing"}
		for _, secret := range secrets {
			if secret.Name != name || !secret.Stored {
				continue
			}
			status.State = "stored"
			for _, wrapper := range wrappers {
				if !slices.Contains(secret.Wrappers, wrapper) {
					status.State = "unauthorized"
				}
			}
		}
		statuses[provider] = status
	}
	return statuses
}

func (ui *WebUI) securityAction(r *http.Request) (any, int, error) {
	var form securityForm
	if err := decodeWebUIBody(r, &form); err != nil {
		return nil, http.StatusBadRequest, err
	}
	action := r.PathValue("action")
	args, err := securityArguments(action, form)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var instance Instance
	var runWithInput func(input []byte, subcommand ...string) (string, error)
	// The LLM wrappers a model API key is given to: from the instance's llm/context.json, here or on the server.
	var credentialWrappers func() ([]string, error)
	if remote := r.PathValue("remote"); remote != "" {
		entry, err := ui.options.Store.remote(remote)
		if err != nil {
			return nil, http.StatusNotFound, err
		}
		// Everything BriqueSec does runs on the server through ./admin, a destination diagnosis and the model keys
		// included.
		credentialWrappers = func() ([]string, error) {
			content, err := sshScript(ctx, entry.target(), nil, `set -eu; cat -- "$1/instance/root/llm/context.json"`)
			if err != nil {
				return nil, fmt.Errorf("read the llm context of the remote instance: %w", err)
			}
			return modelCredentialWrappersIn(content)
		}
		switch action {
		case "key-activate":
			// The deployment identity procedure: stop, activate offline, record the new pin, start again.
			procedureContext, cancelProcedure := context.WithTimeout(r.Context(), 4*time.Minute)
			defer cancelProcedure()
			output, err := entry.admin(procedureContext, nil, "identity", "activate", form.Key)
			if err != nil {
				return nil, 0, err
			}
			// The deployment now pins the new key; the Launcher's entry follows, or no later operation would pass.
			if _, err := ui.options.Store.adoptRemoteFingerprint(procedureContext, entry, form.Key); err != nil {
				return nil, 0, fmt.Errorf("the key is active on the server, but this Launcher could not record it: %w", err)
			}
			return securityResult{Output: output}, 0, nil
		case "peer-diagnose":
			diagnosisContext, cancelDiagnosis := context.WithTimeout(r.Context(), 90*time.Second)
			defer cancelDiagnosis()
			output, err := entry.admin(diagnosisContext, nil, "diagnose", form.Principal, form.Endpoint)
			if err != nil {
				return nil, 0, err
			}
			var result connectiondiagnosis.Result
			if err := json.Unmarshal([]byte(strings.TrimSpace(output)), &result); err != nil {
				return nil, 0, errors.New("the remote instance returned an unreadable diagnosis")
			}
			return &result, 0, nil
		}
		runWithInput = func(input []byte, subcommand ...string) (string, error) {
			return entry.admin(ctx, bytes.NewReader(input), append([]string{"security"}, subcommand...)...)
		}
	} else {
		instance, err = ui.options.Store.Get(r.PathValue("alias"))
		if err != nil {
			return nil, http.StatusNotFound, err
		}
		if instance.Prepared != nil {
			return nil, http.StatusConflict, errors.New("use the deployment's security administration")
		}
		credentialWrappers = func() ([]string, error) { return modelCredentialWrappers(instance.RootPath) }
		if err := verifyRegisteredObjects(instance); err != nil {
			return nil, http.StatusConflict, err
		}
		if action == "peer-diagnose" {
			result, err := ui.call(LauncherControlRequest{Operation: "diagnose_connection", Alias: instance.Alias,
				Peer: form.Principal, Endpoint: form.Endpoint})
			if err != nil {
				return nil, 0, err
			}
			return result.Diagnosis, 0, nil
		}

		binary, err := ui.securityBinary(ctx, instance)
		if err != nil {
			return nil, http.StatusServiceUnavailable, err
		}
		runWithInput = func(input []byte, subcommand ...string) (string, error) {
			base := []string{"--root", instance.RootPath}
			if instance.SecurityDirectory != "" {
				base = append(base, "--dir", instance.SecurityDirectory)
			}
			command := exec.CommandContext(ctx, binary, append(base, subcommand...)...)
			if input != nil {
				command.Stdin = bytes.NewReader(input)
			}
			var stdout, stderr limitedBuffer
			command.Stdout, command.Stderr = &stdout, &stderr
			if err := command.Run(); err != nil {
				if ctx.Err() != nil {
					return "", ctx.Err()
				}
				detail := strings.TrimSpace(string(stderr.Bytes()) + "\n" + string(stdout.Bytes()))
				if detail == "" {
					detail = err.Error()
				}
				return "", errors.New(detail)
			}
			return strings.TrimSpace(string(stdout.Bytes())), nil
		}
	}

	run := func(subcommand ...string) (string, error) { return runWithInput(nil, subcommand...) }

	if action == "review" {
		result, err := reviewSecurityPolicy(run)
		return result, 0, err
	}
	if action == "model-credential" {
		name, _ := modelCredentialName(form.Name, form.Connection)
		wrappers, err := credentialWrappers()
		if err != nil {
			return nil, http.StatusConflict, err
		}
		// The key is applied at once only when it is the sole change: other pending edits keep their review.
		before, err := run("diff")
		if err != nil {
			return nil, 0, err
		}
		value := []byte(form.Value)
		_, storeErr := runWithInput(value, "secret", "add", name)
		clear(value)
		if storeErr != nil {
			return nil, 0, storeErr
		}
		for _, wrapper := range wrappers {
			if _, err := run("secret", "allow", name, wrapper); err != nil {
				return nil, 0, fmt.Errorf("the key was stored, but a wrapper permission failed: %w", err)
			}
		}
		result, err := reviewSecurityPolicy(run)
		if err != nil || !policyInSync(before) {
			return result, 0, err
		}
		if policyInSync(result.Output) {
			result.Applied = true
			return result, 0, nil
		}
		applied, err := run("apply", "--reload", "--if-source="+result.Digest)
		if err != nil {
			return nil, 0, fmt.Errorf("the key was stored, but its permission could not be applied: %w", err)
		}
		return securityResult{Output: applied, Applied: true}, 0, nil
	}
	if action == "model-credential-remove" {
		name, _ := modelCredentialName(form.Name, form.Connection)
		output, err := run("secret", "remove", name)
		return securityResult{Output: output}, 0, err
	}
	if action == "model-credentials" {
		output, err := run("overview", "--json")
		if err != nil {
			return nil, 0, err
		}
		var overview struct {
			Secrets []struct {
				Name     string   `json:"name"`
				Stored   bool     `json:"stored"`
				Wrappers []string `json:"wrappers"`
			} `json:"secrets"`
		}
		if err := json.Unmarshal([]byte(output), &overview); err != nil {
			return nil, 0, errors.New("BriqueSec returned an unreadable security inventory")
		}
		wrappers, err := credentialWrappers()
		if err != nil {
			return nil, http.StatusConflict, err
		}
		return modelCredentialStatuses(form.Providers, overview.Secrets, wrappers), 0, nil
	}
	if action == "provider-add" {
		value := []byte(form.Value)
		stored, storeErr := runWithInput(value, "secret", "add", form.Name)
		for index := range value {
			value[index] = 0
		}
		if storeErr != nil {
			return nil, 0, storeErr
		}
		allowed, allowErr := run("secret", "allow", form.Name, form.Wrapper)
		if allowErr != nil {
			return nil, 0, fmt.Errorf("the value was stored, but the wrapper permission failed: %w", allowErr)
		}
		return securityResult{Output: stored + "\n" + allowed}, 0, nil
	}
	var output string
	if action == "secret-add" || action == "tls-trust" || action == "tls-inspect" {
		value := []byte(form.Value)
		output, err = runWithInput(value, args...)
		for index := range value {
			value[index] = 0
		}
	} else {
		output, err = run(args...)
	}
	if err != nil {
		return nil, 0, err
	}
	if action == "tls-state" {
		var status securityadmin.TLSStatus
		if err := json.Unmarshal([]byte(output), &status); err != nil {
			return nil, 0, errors.New("BriqueSec returned an unreadable HTTPS state")
		}
		return status, 0, nil
	}
	if action == "identity-info" {
		var identity securityadmin.Identity
		if err := json.Unmarshal([]byte(output), &identity); err != nil {
			return nil, 0, errors.New("BriqueSec returned an unreadable identity")
		}
		return identity, 0, nil
	}
	if action == "tls-inspect" {
		var inspection struct {
			Certificates []securityadmin.TLSCertificate `json:"certificates"`
		}
		if err := json.Unmarshal([]byte(output), &inspection); err != nil {
			return nil, 0, errors.New("BriqueSec returned an unreadable certificate inspection")
		}
		return inspection, 0, nil
	}
	if action == "key-status" {
		var status securityadmin.MessageKeyStatus
		if err := json.Unmarshal([]byte(output), &status); err != nil {
			return nil, 0, errors.New("BriqueSec returned unreadable message key status")
		}
		return status, 0, nil
	}
	if action == "principals" {
		var principals []struct {
			ID          string `json:"id"`
			Kind        string `json:"kind"`
			Disabled    bool   `json:"disabled"`
			Permissions int    `json:"permissions"`
		}
		if err := json.Unmarshal([]byte(output), &principals); err != nil {
			return nil, 0, errors.New("BriqueSec returned an unreadable principal list")
		}
		return principals, 0, nil
	}
	if action == "inventory" {
		var inventory map[string]any
		if err := json.Unmarshal([]byte(output), &inventory); err != nil {
			return nil, 0, errors.New("BriqueSec returned an unreadable security inventory")
		}
		return inventory, 0, nil
	}
	if action == "open" {
		info, err := os.Lstat(output)
		if err != nil || !filepath.IsAbs(output) || !info.Mode().IsRegular() {
			return nil, http.StatusNotFound, errors.New("the access source file was not found")
		}
		open := ui.options.OpenWorkspace
		if open == nil {
			open, err = findVSCode()
			if err != nil {
				return nil, http.StatusServiceUnavailable, err
			}
		}
		if err := open(ctx, output); err != nil {
			return nil, 0, fmt.Errorf("open the access source: %w", err)
		}
		output = "Opened " + output
	}
	return securityResult{Output: output}, 0, nil
}

func (ui *WebUI) securityBinary(ctx context.Context, instance Instance) (string, error) {
	if binary := ui.options.Creation.security; isFile(binary) {
		return binary, nil
	}
	if instance.RuntimePath == "" {
		return "", errors.New("BriqueSec is unavailable for this launcher installation")
	}
	inspect := ui.options.Store.InspectPackage
	if inspect == nil {
		inspect = InspectRuntimePackage
	}
	result, err := inspect(ctx, instance.RuntimePath)
	if err != nil || !result.Compatible || result.Manifest.RuntimeID != instance.RuntimeID {
		return "", errors.New("the registered runtime package could not be verified")
	}
	return filepath.Join(result.Directory, filepath.FromSlash(result.Manifest.Entrypoints.Security)), nil
}

func reviewSecurityPolicy(run func(...string) (string, error)) (securityResult, error) {
	digest, err := run("source", "digest")
	if err != nil {
		return securityResult{}, err
	}
	compiled, err := run("compile")
	if err != nil {
		return securityResult{}, err
	}
	diff, err := run("diff")
	if err != nil {
		return securityResult{}, err
	}
	current, err := run("source", "digest")
	if err != nil {
		return securityResult{}, err
	}
	if current != digest || !sha256Pattern.MatchString(digest) {
		return securityResult{}, errors.New("the access source changed during review; review the changes again")
	}
	return securityResult{Output: compiled + "\n\n" + diff, Digest: digest}, nil
}

// fixedSecurityArguments are the actions whose brique-sec arguments do not
// depend on the form. A nil list is an action the Launcher does itself.
var fixedSecurityArguments = map[string][]string{
	"inventory":         {"overview", "--json"},
	"open":              {"source", "path"},
	"identity":          {"key", "show"},
	"key-status":        {"key", "status"},
	"key-prepare":       {"key", "prepare"},
	"principals":        {"principal", "list", "--json"},
	"principal-details": {"principal", "list"},
	"diff":              {"diff"},
	"check":             {"compile"},
	"doctor":            {"doctor"},
	"review":            nil,
	"peers":             {"peer", "list"},
	"secrets":           {"secret", "list"},
	"protections":       {"protect", "list"},
	"tls-show":          {"tls", "show"},
	"tls-state":         {"tls", "show", "--json"},
	"identity-info":     {"key", "show", "--json"},
}

// securityArguments checks the form of a security action and returns the
// brique-sec arguments that carry it out (nil when the Launcher does the action
// itself).
func securityArguments(action string, form securityForm) ([]string, error) {
	if args, fixed := fixedSecurityArguments[action]; fixed {
		return args, nil
	}
	switch {
	case strings.HasPrefix(action, "model-credential"):
		return modelCredentialArguments(action, form)
	case strings.HasPrefix(action, "key-"):
		return keyArguments(action, form)
	case action == "apply":
		if !sha256Pattern.MatchString(form.Digest) {
			return nil, errors.New("review the policy changes before applying them")
		}
		return []string{"apply", "--reload", "--if-source=" + form.Digest}, nil
	case action == "permissions" || strings.HasPrefix(action, "principal"):
		return principalArguments(action, form)
	case action == "grant" || action == "simulate" || action == "grant-remove":
		return grantArguments(action, form)
	case strings.HasPrefix(action, "peer-"):
		return peerArguments(action, form)
	case strings.HasPrefix(action, "secret-") || action == "provider-add":
		return secretArguments(action, form)
	case action == "protect-add" || action == "protect-remove":
		if !strings.HasPrefix(form.Target, "/") {
			return nil, errors.New("enter an absolute Brique target")
		}
		return []string{"protect", strings.TrimPrefix(action, "protect-"), form.Target}, nil
	case strings.HasPrefix(action, "wrapper-file"):
		return wrapperFileArguments(action, form)
	case strings.HasPrefix(action, "tls-"):
		return tlsArguments(action, form)
	case action == "denials":
		return denialsArguments(form)
	}
	return nil, errors.New("unknown security action")
}

// addSecurityOption appends flag=value when value is given, and refuses a value
// that is not a safe token.
func addSecurityOption(args []string, flag, value string) ([]string, error) {
	if value == "" {
		return args, nil
	}
	if !safeSecurityToken(value) {
		return nil, fmt.Errorf("invalid %s", strings.TrimPrefix(flag, "--"))
	}
	return append(args, flag+"="+value), nil
}

func requirePrincipal(form securityForm) error {
	if !safeSecurityToken(form.Principal) {
		return errors.New("enter a valid principal name")
	}
	return nil
}

func modelCredentialArguments(action string, form securityForm) ([]string, error) {
	switch action {
	case "model-credential", "model-credential-remove":
		if !modelProviderID.MatchString(form.Name) || form.Name == "fake" || form.Name == "recorded" {
			return nil, errors.New("select a provider")
		}
		if form.Connection == nil {
			return nil, errors.New("configure the provider connection before storing or removing its key")
		}
		if err := form.Connection.validate(); err != nil {
			return nil, err
		}
		if _, required := modelCredentialName(form.Name, form.Connection); !required {
			return nil, errors.New("this provider connection does not use an API key")
		}
		if action == "model-credential" && (form.Value == "" || strings.ContainsAny(form.Value, "\r\n\x00") ||
			strings.TrimSpace(form.Value) != form.Value) {
			return nil, errors.New("enter an API key on a single line")
		}
		return nil, nil
	case "model-credentials":
		if len(form.Providers) > 256 {
			return nil, errors.New("too many providers")
		}
		for provider, connection := range form.Providers {
			if !modelProviderID.MatchString(provider) {
				return nil, errors.New("invalid provider")
			}
			if connection != nil {
				if err := connection.validate(); err != nil {
					return nil, err
				}
			}
		}
		return nil, nil
	}
	return nil, errors.New("unknown security action")
}

func keyArguments(action string, form securityForm) ([]string, error) {
	switch action {
	case "key-activate", "key-revoke", "key-discard":
		if !safeSecurityToken(form.Key) {
			return nil, errors.New("select the signing key to change")
		}
		args := []string{"key", strings.TrimPrefix(action, "key-"), form.Key}
		if action != "key-discard" {
			args = append(args, "--reload")
		}
		return args, nil
	case "key-reload":
		if !safeSecurityToken(form.Name) {
			return nil, errors.New("select the installed generation")
		}
		return []string{"key", "reload", form.Name}, nil
	}
	return nil, errors.New("unknown security action")
}

func principalArguments(action string, form securityForm) ([]string, error) {
	switch action {
	case "permissions":
		if err := requirePrincipal(form); err != nil {
			return nil, err
		}
		return addSecurityOption([]string{"grant", "list", form.Principal}, "--actor", form.Actor)
	case "principal":
		if err := requirePrincipal(form); err != nil {
			return nil, err
		}
		switch form.Kind {
		case "instance", "service", "user", "local", "public":
		default:
			return nil, errors.New("select a principal type")
		}
		args := []string{"principal", "add", form.Principal, "--kind=" + form.Kind}
		if form.Kind != "local" && form.Kind != "public" {
			if !safeSecurityToken(form.Key) {
				return nil, errors.New("enter a valid public signing key")
			}
			args = append(args, "--key="+form.Key)
		}
		return args, nil
	case "principal-key-add":
		if requirePrincipal(form) != nil || !safeSecurityToken(form.Key) {
			return nil, errors.New("enter a principal and a valid public key")
		}
		return addSecurityOption([]string{"principal", "key", "add", form.Principal, form.Key}, "--not-before", form.NotBefore)
	case "principal-key-remove", "principal-key-revoke":
		if requirePrincipal(form) != nil || !safeSecurityToken(form.Key) {
			return nil, errors.New("enter a principal and a key or key identifier")
		}
		return []string{"principal", "key", strings.TrimPrefix(action, "principal-key-"), form.Principal, form.Key}, nil
	case "principal-key-describe":
		if requirePrincipal(form) != nil || !safeSecurityToken(form.Key) || strings.ContainsAny(form.Description, "\x00\r\n") {
			return nil, errors.New("enter a principal, public key and single-line description")
		}
		return []string{"principal", "key", "describe", form.Principal, form.Key, "--description=" + form.Description}, nil
	case "principal-enable", "principal-disable", "principal-remove":
		if err := requirePrincipal(form); err != nil {
			return nil, err
		}
		return []string{"principal", strings.TrimPrefix(action, "principal-"), form.Principal}, nil
	case "principal-encryption":
		if err := requirePrincipal(form); err != nil {
			return nil, err
		}
		switch form.Mode {
		case "required", "none", "default":
		default:
			return nil, errors.New("select an encryption mode")
		}
		return []string{"principal", "encryption", form.Principal, form.Mode}, nil
	case "principal-limits":
		return principalLimitsArguments(form)
	}
	return nil, errors.New("unknown security action")
}

func principalLimitsArguments(form securityForm) ([]string, error) {
	if err := requirePrincipal(form); err != nil {
		return nil, err
	}
	if form.Mode == "chain" {
		if !positiveNumber(form.Rate) {
			return nil, errors.New("enter a positive call limit")
		}
		return addSecurityOption([]string{"principal", "limits", form.Principal, "chain", form.Rate}, "--depth", form.Depth)
	}
	if form.Mode != "default" && form.Mode != "unlimited" && !positiveNumber(form.Rate) {
		return nil, errors.New("select default/unlimited or enter a positive request rate")
	}
	value := form.Mode
	if value == "rate" {
		value = form.Rate
	}
	args := []string{"principal", "limits", form.Principal, value}
	if form.Burst != "" {
		if !positiveNumber(form.Burst) {
			return nil, errors.New("burst must be a positive number")
		}
		args = append(args, form.Burst)
	}
	return args, nil
}

func grantArguments(action string, form securityForm) ([]string, error) {
	validPrincipal := safeSecurityToken(form.Principal)
	if action == "grant-remove" {
		if !validPrincipal || !positiveNumber(form.Rank) {
			return nil, errors.New("select a principal and enter a permission number")
		}
		return addSecurityOption([]string{"grant", "remove", form.Principal, form.Rank}, "--actor", form.Actor)
	}
	targets := splitSecurityValues(form.Target)
	if !validPrincipal || len(targets) == 0 {
		return nil, errors.New("enter a principal name and an absolute Brique target")
	}
	for _, target := range targets {
		if !strings.HasPrefix(target, "/") {
			return nil, errors.New("enter only absolute Brique targets")
		}
	}
	if action == "simulate" && len(targets) != 1 {
		return nil, errors.New("test one Brique target at a time")
	}
	switch form.Verb {
	case "read", "write", "create", "call", "define", "control":
	default:
		return nil, errors.New("select an action")
	}
	if action == "simulate" {
		args := append([]string{"simulate", form.Principal, form.Verb}, targets...)
		return addSecurityOption(args, "--actor", form.Actor)
	}
	args := append([]string{"grant", "add", form.Principal, form.Verb}, targets...)
	for _, exception := range splitSecurityValues(form.Except) {
		if !strings.HasPrefix(exception, "/") {
			return nil, errors.New("exceptions must be absolute Brique targets")
		}
		args = append(args, "--except="+exception)
	}
	args, err := addSecurityOption(args, "--actor", form.Actor)
	if err != nil {
		return nil, err
	}
	return addSecurityOption(args, "--as-owner", form.Owner)
}

func peerArguments(action string, form securityForm) ([]string, error) {
	switch action {
	case "peer-add":
		if requirePrincipal(form) != nil || !safeSecurityToken(form.Audience) {
			return nil, errors.New("enter a principal and an audience instance")
		}
		args := []string{"peer", "add", form.Principal, "--audience=" + form.Audience}
		if form.Interface != "" || form.URL != "" {
			if !safeSecurityToken(form.Interface) || !safeSecurityToken(form.URL) {
				return nil, errors.New("interface and target URL must both be provided")
			}
			args = append(args, "--interface="+form.Interface, "--target="+form.URL)
		}
		return args, nil
	case "peer-endpoint-add", "peer-update":
		return peerEndpointArguments(action, form)
	case "peer-diagnose":
		if !validDiagnosisName(form.Principal) || form.Endpoint != "" && !validDiagnosisName(form.Endpoint) {
			return nil, errors.New("select an instance and endpoint to diagnose")
		}
		return nil, nil
	case "peer-remove", "peer-endpoint-remove":
		if err := requirePrincipal(form); err != nil {
			return nil, err
		}
		args := []string{"peer", "remove", form.Principal}
		if action == "peer-endpoint-remove" {
			if !safeSecurityToken(form.Name) {
				return nil, errors.New("enter a machine name")
			}
			args = append(args, "--name="+form.Name)
		}
		return args, nil
	}
	return nil, errors.New("unknown security action")
}

func peerEndpointArguments(action string, form securityForm) ([]string, error) {
	if err := requirePrincipal(form); err != nil {
		return nil, err
	}
	args := []string{"peer", "add", form.Principal}
	if action == "peer-update" {
		args[1] = "update"
		if form.Endpoint != "" {
			if !safeSecurityToken(form.Endpoint) || !validDiagnosisName(form.Endpoint) {
				return nil, errors.New("invalid existing destination name")
			}
			args = append(args, form.Endpoint)
		}
	}
	if action == "peer-endpoint-add" && form.Name == "" {
		return nil, errors.New("enter a destination name")
	}
	for _, argument := range []struct{ flag, value string }{
		{"--name", form.Name}, {"--target", form.URL}, {"--audience", form.Audience}, {"--interface", form.Interface},
	} {
		next, err := addSecurityOption(args, argument.flag, argument.value)
		if err != nil {
			return nil, err
		}
		args = next
	}
	keys := splitSecurityValues(form.Key)
	if form.Name != "" && (len(keys) == 0 || form.URL == "") {
		return nil, errors.New("enter an HTTPS endpoint and select at least one public key")
	}
	for _, key := range keys {
		if !safeSecurityToken(key) {
			return nil, errors.New("invalid public key")
		}
		args = append(args, "--key="+key)
	}
	return args, nil
}

func secretArguments(action string, form securityForm) ([]string, error) {
	switch action {
	case "secret-add":
		if !safeSecurityToken(form.Name) || form.Value == "" {
			return nil, errors.New("enter a secret name and value")
		}
		return []string{"secret", "add", form.Name}, nil
	case "provider-add":
		if !safeSecurityToken(form.Name) || form.Value == "" || !safeSecurityToken(form.Wrapper) {
			return nil, errors.New("enter a credential name, value, and wrapper")
		}
		return nil, nil
	case "secret-remove":
		if !safeSecurityToken(form.Name) {
			return nil, errors.New("enter a secret name")
		}
		return []string{"secret", "remove", form.Name}, nil
	case "secret-allow", "secret-deny":
		if !safeSecurityToken(form.Name) || !safeSecurityToken(form.Wrapper) {
			return nil, errors.New("enter a secret and wrapper name")
		}
		return []string{"secret", strings.TrimPrefix(action, "secret-"), form.Name, form.Wrapper}, nil
	}
	return nil, errors.New("unknown security action")
}

func wrapperFileArguments(action string, form securityForm) ([]string, error) {
	switch action {
	case "wrapper-files":
		if !safeSecurityToken(form.Wrapper) {
			return nil, errors.New("enter a wrapper name")
		}
		return []string{"wrapper-file", "list", form.Wrapper}, nil
	case "wrapper-file-show", "wrapper-file-remove":
		if !safeSecurityToken(form.Wrapper) || !safeSecurityToken(form.Name) {
			return nil, errors.New("enter a wrapper and file name")
		}
		return []string{"wrapper-file", strings.TrimPrefix(action, "wrapper-file-"), form.Wrapper, form.Name}, nil
	case "wrapper-file-install":
		if !safeSecurityToken(form.Wrapper) || !safeSecurityToken(form.Name) || !safeSecurityToken(form.Path) {
			return nil, errors.New("enter a wrapper, file name, and local path")
		}
		return []string{"wrapper-file", "install", form.Wrapper, form.Name, form.Path}, nil
	}
	return nil, errors.New("unknown security action")
}

func tlsArguments(action string, form securityForm) ([]string, error) {
	switch action {
	// A peer certificate comes as the content of a chosen file, inspected first, then trusted under the fingerprint
	// the person saw (SECURITY.md §7.7).
	case "tls-inspect":
		if form.Value == "" || form.Path != "" {
			return nil, errors.New("choose the public certificate file of the remote instance")
		}
		return []string{"tls", "inspect", "--json", "-"}, nil
	case "tls-trust":
		if form.Value == "" || form.Path != "" {
			return nil, errors.New("choose the public certificate file of the remote instance")
		}
		if !certificateFingerprint.MatchString(form.Fingerprint) {
			return nil, errors.New("inspect the certificate and confirm its fingerprint first")
		}
		return []string{"tls", "trust", "--fingerprint", form.Fingerprint, "-"}, nil
	case "tls-init":
		return tlsInitArguments(form)
	}
	return nil, errors.New("unknown security action")
}

func tlsInitArguments(form securityForm) ([]string, error) {
	hosts := splitSecurityValues(form.Hosts)
	if len(hosts) == 0 {
		return nil, errors.New("enter at least one host or address")
	}
	args := []string{"tls", "init"}
	for _, host := range hosts {
		if !safeSecurityToken(host) {
			return nil, errors.New("invalid host or address")
		}
		args = append(args, "--host="+host)
	}
	args, err := addSecurityOption(args, "--addr", form.Address)
	if err != nil {
		return nil, err
	}
	if form.Days != "" {
		if !positiveNumber(form.Days) {
			return nil, errors.New("validity must be a positive number of days")
		}
		args = append(args, "--days="+form.Days)
	}
	if form.Force {
		args = append(args, "--force")
	}
	return args, nil
}

func denialsArguments(form securityForm) ([]string, error) {
	switch form.Since {
	case "1h", "24h", "7d":
	default:
		return nil, errors.New("select a period")
	}
	limit := form.Limit
	if limit == "" {
		limit = "50"
	}
	if !positiveNumber(limit) {
		return nil, errors.New("limit must be a positive number")
	}
	args := []string{"denials", "--since=" + form.Since, "--limit=" + limit}
	if form.Principal != "" {
		if !safeSecurityToken(form.Principal) {
			return nil, errors.New("invalid principal name")
		}
		args = append(args, "--principal="+form.Principal)
	}
	if form.Reason != "" {
		if !safeSecurityToken(form.Reason) {
			return nil, errors.New("invalid refusal reason")
		}
		args = append(args, "--reason="+form.Reason)
	}
	return args, nil
}

func safeSecurityToken(value string) bool {
	return value != "" && !strings.HasPrefix(value, "-") && !strings.ContainsAny(value, "\x00\r\n")
}

func positiveNumber(value string) bool {
	if value == "" {
		return false
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return false
		}
	}
	return value != "0"
}

func splitSecurityValues(value string) []string {
	values := strings.FieldsFunc(value, func(character rune) bool {
		return character == ',' || character == '\n' || character == '\r'
	})
	for index := range values {
		values[index] = strings.TrimSpace(values[index])
	}
	return values
}
