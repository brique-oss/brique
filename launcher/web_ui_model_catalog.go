/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"brique_engine/platform/filesystem"
)

const modelCatalogURL = "https://models.dev/api.json"
const maxModelCatalogBytes = 32 << 20

type catalogModel struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Reasoning        bool            `json:"reasoning"`
	ToolCall         bool            `json:"tool_call"`
	StructuredOutput bool            `json:"structured_output"`
	Attachment       bool            `json:"attachment"`
	OpenWeights      bool            `json:"open_weights"`
	Description      string          `json:"description,omitempty"`
	Family           string          `json:"family,omitempty"`
	Status           string          `json:"status,omitempty"`
	Knowledge        string          `json:"knowledge,omitempty"`
	ReleaseDate      string          `json:"release_date,omitempty"`
	ReasoningOptions json.RawMessage `json:"reasoning_options,omitempty"`
	Limit            map[string]int  `json:"limit,omitempty"`
	Modalities       json.RawMessage `json:"modalities,omitempty"`
	Cost             json.RawMessage `json:"cost,omitempty"`
}

type catalogProvider struct {
	ID     string                  `json:"id"`
	Name   string                  `json:"name"`
	API    string                  `json:"api,omitempty"`
	NPM    string                  `json:"npm,omitempty"`
	Doc    string                  `json:"doc,omitempty"`
	Models map[string]catalogModel `json:"models"`
}

type catalogChoice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	API      string `json:"api,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Doc      string `json:"doc,omitempty"`
}

func (provider catalogProvider) choice() catalogChoice {
	choice := catalogChoice{ID: provider.ID, Name: provider.Name, API: provider.API, Doc: provider.Doc}
	switch {
	case provider.ID == "anthropic" || provider.NPM == "@ai-sdk/anthropic":
		choice.Protocol = "anthropic"
	case provider.ID == "openai" || provider.NPM == "@ai-sdk/openai":
		choice.Protocol = "openai-responses"
	case provider.NPM == "@ai-sdk/openai-compatible" || provider.ID == "mistral" || provider.ID == "scaleway":
		choice.Protocol = "openai-chat"
	}
	return choice
}

func parseModelCatalog(raw []byte) (map[string]catalogProvider, error) {
	var providers map[string]catalogProvider
	if err := json.Unmarshal(raw, &providers); err != nil || len(providers) == 0 {
		return nil, errors.New("Models.dev returned an invalid provider catalog")
	}
	for id, entry := range providers {
		if !modelProviderID.MatchString(id) || entry.ID != id || strings.TrimSpace(entry.Name) == "" || entry.Models == nil {
			return nil, errors.New("Models.dev returned an invalid provider entry")
		}
		for modelID, model := range entry.Models {
			if modelID == "" || model.ID != modelID || strings.TrimSpace(model.Name) == "" {
				return nil, errors.New("Models.dev returned an invalid model entry")
			}
		}
	}
	return providers, nil
}

func downloadModelCatalog(ctx context.Context, client *http.Client, source string) ([]byte, map[string]catalogProvider, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, nil, errors.New("Models.dev is unreachable")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, nil, errors.New("Models.dev could not provide the catalog")
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxModelCatalogBytes+1))
	if err != nil || len(raw) > maxModelCatalogBytes {
		return nil, nil, errors.New("could not read the Models.dev catalog within its size limit")
	}
	providers, err := parseModelCatalog(raw)
	return raw, providers, err
}

func (ui *WebUI) modelCatalog(r *http.Request) (any, int, error) {
	ui.modelCatalogLock.Lock()
	defer ui.modelCatalogLock.Unlock()
	path := filepath.Join(ui.options.DataDirectory, "models-dev.json")
	var providers map[string]catalogProvider
	var fetched time.Time
	if file, err := os.Stat(path); err == nil && file.Size() <= maxModelCatalogBytes {
		if raw, err := os.ReadFile(path); err == nil {
			providers, _ = parseModelCatalog(raw)
			fetched = file.ModTime()
		}
	}
	var warning string
	if (providers == nil && r.URL.Query().Get("provider") == "") || r.Method == http.MethodPost {
		client := &http.Client{Timeout: 12 * time.Second}
		raw, updated, err := downloadModelCatalog(r.Context(), client, modelCatalogURL)
		if err == nil {
			err = filesystem.WriteFileAtomic(path, raw, 0600)
		}
		if err != nil {
			if providers == nil {
				return nil, http.StatusBadGateway, err
			}
			warning = "Refresh failed. Showing the last saved Models.dev catalog."
		} else {
			fetched, providers = time.Now(), updated
		}
	}
	if providerID := r.URL.Query().Get("provider"); providerID != "" {
		models := make([]catalogModel, 0)
		for _, model := range providers[providerID].Models {
			models = append(models, model)
		}
		sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
		return map[string]any{"models": models}, 0, nil
	}
	choices := make([]catalogChoice, 0, len(providers))
	for _, provider := range providers {
		choices = append(choices, provider.choice())
	}
	sort.Slice(choices, func(i, j int) bool { return choices[i].ID < choices[j].ID })
	return map[string]any{"providers": choices, "source": modelCatalogURL, "fetched_at": fetched, "warning": warning}, 0, nil
}
