/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"brique_engine/engine/matter"
	"brique_engine/engine/shared"
	"brique_engine/platform/locking"
)

const (
	modelContext = "/root/llm"
	modelMatter  = "model_configuration"
)

type modelRoute struct {
	Model  string `json:"model"`
	Effort string `json:"effort,omitempty"`
}

type modelProvider struct {
	Levels     map[string]modelRoute `json:"levels"`
	Connection *modelConnection      `json:"connection,omitempty"`
}

type modelConnection struct {
	Protocol       string `json:"protocol"`
	BaseURL        string `json:"base_url"`
	Authentication string `json:"authentication"`
}

type modelConfiguration struct {
	DefaultProvider string                   `json:"default_provider"`
	DefaultLevel    string                   `json:"default_level"`
	Providers       map[string]modelProvider `json:"providers"`
}

type modelConfigurationView struct {
	Configuration modelConfiguration `json:"configuration"`
	Revision      string             `json:"revision"`
	Running       bool               `json:"running"`
	Wrapper       string             `json:"wrapper,omitempty"`
}

var modelProviderID = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

func (connection modelConnection) validate() error {
	switch connection.Protocol {
	case "anthropic", "openai-responses", "openai-chat":
	default:
		return errors.New("select a supported API protocol")
	}
	if connection.Authentication != "api_key" && connection.Authentication != "none" {
		return errors.New("select how this connection authenticates")
	}
	endpoint, err := url.Parse(connection.BaseURL)
	if err != nil || len(connection.BaseURL) > 1024 || endpoint.Hostname() == "" || endpoint.User != nil ||
		strings.ContainsAny(connection.BaseURL, "?#\\ \t\r\n") || (endpoint.Scheme != "https" && endpoint.Scheme != "http") {
		return errors.New("enter an HTTP or HTTPS base URL without credentials, query or fragment")
	}
	if endpoint.Scheme == "http" && connection.Authentication == "api_key" {
		ip := net.ParseIP(endpoint.Hostname())
		if ip == nil || !ip.IsLoopback() {
			return errors.New("use HTTPS for a connection with an API key, or a numeric loopback address for a local server")
		}
	}
	return nil
}

func (connection modelConnection) secretName(provider string) string {
	digest := sha256.Sum256([]byte(provider + "\n" + connection.Protocol + "\n" + connection.BaseURL))
	return fmt.Sprintf("llm-%x", digest[:24])
}

// modelCredentialName identifies the BriqueSec key bound to a configured endpoint.
func modelCredentialName(provider string, connection *modelConnection) (string, bool) {
	if connection == nil || connection.Authentication != "api_key" {
		return "", false
	}
	return connection.secretName(provider), true
}

func validModelLevel(level string) bool {
	switch level {
	case "fast", "standard", "deep":
		return true
	}
	return false
}

func (config *modelConfiguration) validate() error {
	if config.DefaultLevel == "" {
		config.DefaultLevel = "fast"
	}
	if !validModelLevel(config.DefaultLevel) {
		return errors.New("select a default model level")
	}
	for provider, entry := range config.Providers {
		if !modelProviderID.MatchString(provider) || provider == "fake" || provider == "recorded" {
			return fmt.Errorf("invalid provider identifier %q", provider)
		}
		if entry.Connection == nil {
			return fmt.Errorf("configure the API connection for %s", provider)
		}
		if err := entry.Connection.validate(); err != nil {
			return fmt.Errorf("%s: %w", provider, err)
		}
		if entry.Levels == nil {
			entry.Levels = make(map[string]modelRoute)
			config.Providers[provider] = entry
		}
		for level, route := range entry.Levels {
			if !validModelLevel(level) || route.Model == "" || strings.TrimSpace(route.Model) != route.Model ||
				strings.TrimSpace(route.Effort) != route.Effort {
				return fmt.Errorf("invalid model or effort for %s / %s", provider, level)
			}
		}
	}
	if _, ok := config.Providers[config.DefaultProvider].Levels[config.DefaultLevel]; !ok {
		return errors.New("configure the default level on the default provider")
	}
	return nil
}

func decodeModelConfiguration(content []byte) (modelConfiguration, error) {
	var configuration modelConfiguration
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&configuration); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return configuration, errors.New("the model configuration is not valid")
	}
	if configuration.DefaultLevel == "" {
		configuration.DefaultLevel = "fast"
	}
	if configuration.Providers == nil {
		configuration.Providers = make(map[string]modelProvider)
	}
	return configuration, nil
}

// launcherCaller reaches the supervisor of an instance: this computer's, or the one inside a deployment's container.
type launcherCaller func(LauncherControlRequest) (LauncherControlResponse, error)

func (ui *WebUI) models(r *http.Request) (any, int, error) {
	instance, err := ui.options.Store.Get(r.PathValue("alias"))
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	lock, busy := ui.tryEngineLock(instance.Alias)
	if busy != nil {
		return nil, http.StatusLocked, busy
	}
	defer lock.Unlock()
	if err := verifyRegisteredObjects(instance); err != nil {
		return nil, http.StatusConflict, err
	}
	var request *modelConfigurationView
	if r.Method == http.MethodPut {
		request = &modelConfigurationView{}
		if err := decodeWebUIBody(r, request); err != nil {
			return nil, http.StatusBadRequest, err
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	return ModelsOperation(ctx, instance, ui.call, request)
}

// ModelsOperation reads the model configuration of instance, or writes request when it is not nil: offline under the
// instance lock when its engine does not run (a local instance only), through the engine otherwise.
func ModelsOperation(ctx context.Context, instance Instance, call launcherCaller, request *modelConfigurationView) (any, int, error) {
	wrapper, _ := modelConfigurationWrapper(instance.RootPath)
	var content []byte
	var expected int64
	var err error
	if request != nil {
		if err := request.Configuration.validate(); err != nil {
			return nil, http.StatusBadRequest, err
		}
		expected, err = strconv.ParseInt(request.Revision, 10, 64)
		if err != nil || expected <= 0 {
			return nil, http.StatusBadRequest, errors.New("reload the saved model configuration before editing")
		}
		content, err = json.MarshalIndent(request.Configuration, "", "  ")
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
		content = append(content, '\n')
	}

	// Offline edits use the same directory lock as an engine start.
	if instance.Prepared == nil {
		offline, err := locking.AcquireDirectoryLock(instance.RootPath)
		if err == nil {
			defer offline.Close()
			if offline.Identity().Key() != instance.RootObject.Key() {
				return nil, http.StatusConflict, errors.New("the instance root changed")
			}
			data, rev, err := matter.OfflineJSON(filepath.Join(instance.RootPath, "llm"), modelMatter, content, expected)
			if err != nil {
				return nil, http.StatusConflict, err
			}
			config, err := decodeModelConfiguration(data)
			return modelConfigurationView{Configuration: config, Revision: strconv.FormatInt(rev, 10), Wrapper: wrapper}, 0, err
		}
		if !errors.Is(err, locking.ErrDirectoryLocked) {
			return nil, http.StatusConflict, err
		}
	}
	url, err := modelEngineRoute(instance, call)
	if err != nil {
		return nil, http.StatusConflict, err
	}
	if content != nil {
		response, err := engineCallAt(ctx, url, modelContext, "matter.write", "matter", map[string]any{
			"matter_id": modelMatter, "expected_revision": strconv.FormatInt(expected, 10), "data": string(content),
		})
		if err != nil {
			return nil, http.StatusConflict, err
		}
		payload, _ := response["payload"].(map[string]any)
		revision, ok := payload["revision"].(json.Number)
		if !ok {
			return nil, http.StatusConflict, errors.New("the engine did not report the committed revision")
		}
		config, err := decodeModelConfiguration(content)
		return modelConfigurationView{Configuration: config, Revision: revision.String(), Running: true, Wrapper: wrapper}, 0, err
	}
	response, err := engineCallAt(ctx, url, modelContext, "matter.read", "matter", map[string]any{
		"matter_id": modelMatter, "read_mode": "brique|data",
	})
	if err != nil {
		return nil, http.StatusConflict, err
	}
	payload, _ := response["payload"].(map[string]any)
	brique, _ := payload["brique"].(map[string]any)
	data, _ := payload["data"].(map[string]any)
	revision, revOK := brique["revision"].(json.Number)
	substance, dataOK := data["bytes"].(string)
	if !revOK || !dataOK {
		return nil, http.StatusConflict, errors.New("the engine did not return an inline model configuration")
	}
	config, err := decodeModelConfiguration([]byte(substance))
	return modelConfigurationView{Configuration: config, Revision: revision.String(), Running: true, Wrapper: wrapper}, 0, err
}

func modelEngineRoute(instance Instance, call launcherCaller) (string, error) {
	response, err := call(LauncherControlRequest{Operation: "status", Alias: instance.Alias})
	if err != nil {
		return "", err
	}
	if response.Status == nil || response.Status.State != StateReady {
		return "", errors.New("the instance engine is not ready")
	}
	return engineRouteURL(instance, response.Status.UIWebSocket)
}

// ModelRestartRequest and ModelProbeRequest are the bodies of models/restart and models/probe, local or remote.
type ModelRestartRequest struct {
	Wrapper string `json:"wrapper,omitempty"`
}

type ModelProbeRequest struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Revision string `json:"revision"`
}

func (ui *WebUI) restartModelWrapper(r *http.Request) (any, int, error) {
	var request ModelRestartRequest
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	instance, err := ui.options.Store.Get(r.PathValue("alias"))
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	lock, busy := ui.tryEngineLock(instance.Alias)
	if busy != nil {
		return nil, http.StatusLocked, busy
	}
	defer lock.Unlock()
	if err := verifyRegisteredObjects(instance); err != nil {
		return nil, http.StatusConflict, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	return RestartModelWrappers(ctx, instance, ui.call, request)
}

// RestartModelWrappers restarts the LLM wrappers of instance so they load the saved configuration and keys.
func RestartModelWrappers(ctx context.Context, instance Instance, call launcherCaller, request ModelRestartRequest) (any, int, error) {
	if request.Wrapper != "" && request.Wrapper != "llm_core_rust" && request.Wrapper != "llm_core_python" {
		return nil, http.StatusBadRequest, errors.New("select an LLM wrapper")
	}
	url, err := modelEngineRoute(instance, call)
	if err != nil {
		return nil, http.StatusConflict, err
	}
	wrapper, err := modelConfigurationWrapper(instance.RootPath)
	if err != nil {
		return nil, http.StatusConflict, err
	}
	targets := []string{request.Wrapper}
	if request.Wrapper == "" {
		targets = []string{wrapper}
		state, err := engineCallAt(ctx, url, modelContext, "read.state", "reflexive", map[string]any{"include": []string{"wrappers"}})
		if err != nil {
			return nil, http.StatusConflict, err
		}
		payload, _ := state["payload"].(map[string]any)
		wrappers, _ := payload["wrappers"].([]any)
		for _, raw := range wrappers {
			item, _ := raw.(map[string]any)
			name, _ := item["name"].(string)
			pid, _ := item["pid"].(json.Number)
			if (name == "llm_core_rust" || name == "llm_core_python") && name != wrapper && pid != "" && pid != "0" {
				targets = append(targets, name)
			}
		}
	}
	for _, target := range targets {
		_, err := engineCallAt(ctx, url, modelContext, "wrapper.restart", "execution", map[string]any{"name": target})
		if err != nil {
			return nil, http.StatusConflict, fmt.Errorf("restart %s: %w", target, err)
		}
	}
	if request.Wrapper == "" || request.Wrapper == wrapper {
		if _, err := engineCallAt(ctx, url, modelContext, "infer.resolve", "user", nil); err != nil {
			return nil, http.StatusConflict, err
		}
	}
	return map[string]any{"wrappers": targets}, 0, nil
}

func (ui *WebUI) probeModelConnection(r *http.Request) (any, int, error) {
	var request ModelProbeRequest
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	instance, err := ui.options.Store.Get(r.PathValue("alias"))
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	lock, busy := ui.tryEngineLock(instance.Alias)
	if busy != nil {
		return nil, http.StatusLocked, busy
	}
	defer lock.Unlock()
	if err := verifyRegisteredObjects(instance); err != nil {
		return nil, http.StatusConflict, err
	}
	// Above the 48 s an infer.request may take (two attempts and their pause), so a slow provider answers.
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	return ProbeModelConnection(ctx, instance, ui.call, request)
}

// ProbeModelConnection makes one real inference call with the loaded configuration of instance.
func ProbeModelConnection(ctx context.Context, instance Instance, call launcherCaller, request ModelProbeRequest) (any, int, error) {
	if !modelProviderID.MatchString(request.Provider) || request.Provider == "fake" || request.Provider == "recorded" ||
		strings.TrimSpace(request.Model) == "" || len(request.Model) > 512 {
		return nil, http.StatusBadRequest, errors.New("select a provider and a model to test")
	}
	url, err := modelEngineRoute(instance, call)
	if err != nil {
		return nil, http.StatusConflict, err
	}
	current, err := engineCallAt(ctx, url, modelContext, "infer.resolve", "user", nil)
	if err != nil {
		return nil, http.StatusConflict, err
	}
	payload, _ := current["payload"].(map[string]any)
	loaded, _ := payload["configuration_revision"].(json.Number)
	if request.Revision == "" || loaded.String() != request.Revision {
		return nil, http.StatusConflict, errors.New("reload the saved models and restart the LLM wrapper before testing")
	}
	_, err = engineCallAt(ctx, url, modelContext, "infer", "user", map[string]any{
		"provider": request.Provider,
		"request": map[string]any{
			"provider": request.Provider, "model": request.Model,
			"messages":   []map[string]string{{"role": "user", "content": "Reply with OK."}},
			"parameters": map[string]int{"max_output_tokens": 64},
		},
	})
	if err != nil {
		return nil, http.StatusConflict, err
	}
	return struct{}{}, 0, nil
}

func modelConfigurationWrapper(root string) (string, error) {
	return llmCapacityWrapper(root, "infer.resolve")
}

// modelCredentialWrappers names every inference wrapper declared by llm/context.json: a provider key goes to
// all of them, so moving a capacity from one wrapper to the other never leaves it without its key.
func modelCredentialWrappers(root string) ([]string, error) {
	content, err := shared.ReadInstanceFile(root, "llm/context.json", 4<<20)
	if err != nil {
		return nil, fmt.Errorf("read the llm context: %w", err)
	}
	return modelCredentialWrappersIn(content)
}

// modelCredentialWrappersIn lists the wrappers an llm/context.json declares: every one receives a model API key.
func modelCredentialWrappersIn(content []byte) ([]string, error) {
	var descriptor struct {
		Brique struct {
			EngineConfig struct {
				Execution struct {
					Wrappers []struct {
						Name string `json:"wrapper_name"`
					} `json:"wrappers"`
				} `json:"execution"`
			} `json:"engine_config"`
		} `json:"brique"`
	}
	if err := json.Unmarshal(content, &descriptor); err != nil {
		return nil, errors.New("the llm context descriptor is unreadable")
	}
	var wrappers []string
	for _, wrapper := range descriptor.Brique.EngineConfig.Execution.Wrappers {
		if wrapper.Name != "" && !slices.Contains(wrappers, wrapper.Name) {
			wrappers = append(wrappers, wrapper.Name)
		}
	}
	if len(wrappers) == 0 {
		return nil, errors.New("the llm context declares no wrapper")
	}
	return wrappers, nil
}

func llmCapacityWrapper(root, capacity string) (string, error) {
	content, err := shared.ReadInstanceFile(root, "llm/capacity/"+capacity+".json", 1<<20)
	if err != nil {
		return "", fmt.Errorf("read %s capacity: %w", capacity, err)
	}
	var descriptor struct {
		Brique struct {
			Wrapper string `json:"wrapper"`
		} `json:"brique"`
	}
	if err := json.Unmarshal(content, &descriptor); err != nil || descriptor.Brique.Wrapper == "" {
		return "", fmt.Errorf("%s does not declare its wrapper", capacity)
	}
	return descriptor.Brique.Wrapper, nil
}

// ModelsCommand runs one Models operation of a deployment from JSON, for `./admin models <operation>` in its
// container: read (no input), write (a configuration and its revision), restart (a wrapper, or none for all LLM
// wrappers) or probe (a provider, a model and the loaded revision). It answers in JSON, an error as {"error": "…"}.
func ModelsCommand(ctx context.Context, instance Instance, call launcherCaller, operation string, input []byte) []byte {
	var result any
	var err error
	switch operation {
	case "read":
		result, _, err = ModelsOperation(ctx, instance, call, nil)
	case "write":
		var request modelConfigurationView
		if err = json.Unmarshal(input, &request); err == nil {
			result, _, err = ModelsOperation(ctx, instance, call, &request)
		}
	case "restart":
		var request ModelRestartRequest
		if err = json.Unmarshal(input, &request); err == nil {
			result, _, err = RestartModelWrappers(ctx, instance, call, request)
		}
	case "probe":
		var request ModelProbeRequest
		if err = json.Unmarshal(input, &request); err == nil {
			result, _, err = ProbeModelConnection(ctx, instance, call, request)
		}
	default:
		err = errors.New("models operation is read, write, restart or probe")
	}
	if err != nil {
		result = map[string]string{"error": err.Error()}
	}
	encoded, _ := json.Marshal(result)
	return encoded
}
