/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"brique_engine/engine/configuration"
	"brique_engine/engine/execution"
)

type createInstanceJob struct {
	Alias   string                `json:"alias"`
	Running bool                  `json:"running"`
	Stage   string                `json:"stage"`
	Current string                `json:"current,omitempty"`
	Index   int                   `json:"index,omitempty"`
	Total   int                   `json:"total,omitempty"`
	Error   string                `json:"error,omitempty"`
	Result  *createInstanceResult `json:"result,omitempty"`
}

type createInstanceResult struct {
	Alias             string             `json:"alias"`
	Root              string             `json:"root"`
	Authority         MCPAuthorityResult `json:"mcp_authority"`
	EnvironmentsReady bool               `json:"environments_ready"`
	DependenciesReady bool               `json:"dependencies_ready"`
	WrapperReady      bool               `json:"wrappers_ready"`
	Publication       string             `json:"publication"`
	Warnings          []string           `json:"warnings,omitempty"`
	// PolicyNotes are the warnings of the access policy compiler for the new instance: what it grants that amounts to
	// running code or calling widely (engine/SECURITY.md §1.4). They describe the template's choices, not a failure.
	PolicyNotes []string `json:"policy_notes,omitempty"`
}

func (ui *WebUI) createInstance(r *http.Request) (any, int, error) {
	var request struct {
		Name      string `json:"name"`
		Parent    string `json:"parent"`
		Directory string `json:"directory"`
	}
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	defaults := ui.options.Creation
	activate := request.Directory != ""
	if !defaults.Available && !(activate && defaults.ActivationAvailable) {
		return nil, http.StatusConflict, errors.New(defaults.Reason)
	}
	if activate && request.Parent != "" {
		return nil, http.StatusBadRequest, errors.New("choose either an existing instance folder or a parent folder for a new instance")
	}
	if !activate && request.Parent == "" {
		request.Parent = defaults.Parent
	}
	if !instanceNamePattern.MatchString(request.Name) || request.Name == templateInstanceName {
		return nil, http.StatusBadRequest, errors.New("enter a valid instance name")
	}
	directory := request.Parent
	if activate {
		directory = request.Directory
	}
	if !filepath.IsAbs(directory) {
		return nil, http.StatusBadRequest, errors.New("enter an absolute folder path")
	}

	ui.creationMu.Lock()
	defer ui.creationMu.Unlock()
	if ui.creationJob.Running {
		return nil, http.StatusConflict, inProgress(fmt.Sprintf("creation of %q is already in progress", ui.creationJob.Alias))
	}
	if err := ui.workspaceContext.Err(); err != nil {
		return nil, http.StatusServiceUnavailable, err
	}
	job := createInstanceJob{Alias: request.Name, Stage: "copy", Running: true}
	if activate {
		job.Stage = "inspect"
	}
	ui.creationJob = job
	done := make(chan struct{})
	ui.creationDone = done
	options := CreateInstanceOptions{
		Name: request.Name, ParentDirectory: request.Parent, ExistingDirectory: request.Directory, TemplateDirectory: defaults.template,
		SecurityBinary: defaults.security, RuntimePath: defaults.runtime, EnginePath: defaults.engine,
	}
	go func() {
		defer close(done)
		ui.runInstanceCreation(options)
	}()
	return job, 0, nil
}

func (ui *WebUI) createInstanceStatus(r *http.Request) (any, int, error) {
	ui.creationMu.Lock()
	defer ui.creationMu.Unlock()
	if ui.creationJob.Alias != r.PathValue("alias") {
		return nil, http.StatusNotFound, errors.New("creation job not found")
	}
	return ui.creationJob, 0, nil
}

func (ui *WebUI) runInstanceCreation(options CreateInstanceOptions) {
	var result createInstanceResult
	var publication PublicationRecord
	progress := func(stage, current string, index, total int) {
		ui.creationMu.Lock()
		defer ui.creationMu.Unlock()
		ui.creationJob.Stage, ui.creationJob.Current = stage, current
		ui.creationJob.Index, ui.creationJob.Total = index, total
	}
	options.stage = func(stage string) { progress(stage, "", 0, 0) }
	options.prepare = func(ctx context.Context, root string) string {
		result = prepareNewInstance(ctx, options.SecurityBinary, root, progress)
		progress("publication", "", 0, 0)
		var err error
		publication, err = ui.firstPublication(ctx, options, root)
		switch {
		case errors.Is(err, errNoWebHome):
			result.Publication = "skipped"
		case err != nil:
			result.Publication = "failed"
			result.Warnings = append(result.Warnings, fmt.Sprintf("The first Web publication failed (%v). Use Publish from the instance overview to retry.", err))
		default:
			result.Publication = "published"
		}
		progress("registration", "", 0, 0)
		return publication.Directory
	}
	instance, err := ui.options.Store.CreateInstance(ui.workspaceContext, options)
	if publication.Directory != "" {
		if err != nil {
			_ = os.RemoveAll(publication.Directory)
		} else if recordErr := ui.recordPublication(instance.Alias, instance.RootPath, publication); recordErr != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("The Web UI is available, but publication metadata could not be saved (%v).", recordErr))
		}
	}

	ui.creationMu.Lock()
	defer ui.creationMu.Unlock()
	ui.creationJob.Running = false
	if err != nil {
		ui.creationJob.Error = err.Error()
		return
	}
	result.Alias, result.Root = instance.Alias, instance.RootPath
	result.PolicyNotes = policyNotes(ui.workspaceContext, options.SecurityBinary, instance.RootPath)
	ui.creationJob.Result = &result
}

// policyNotes asks brique-sec, without changing anything, what the compiler warns about in the instance's access
// source. Nothing is returned when it cannot tell: the notes inform, they never block a creation.
func policyNotes(ctx context.Context, securityBinary, root string) []string {
	if securityBinary == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, securityBinary, "--root", root, "compile")
	var output bytes.Buffer
	command.Stdout = &output
	if err := command.Run(); err != nil {
		return nil
	}
	var notes []string
	for _, line := range strings.Split(output.String(), "\n") {
		if note, ok := strings.CutPrefix(strings.TrimSpace(line), "warning: "); ok && note != "" {
			notes = append(notes, note)
		}
	}
	return notes
}

func (ui *WebUI) firstPublication(ctx context.Context, options CreateInstanceOptions, root string) (PublicationRecord, error) {
	webRoot, err := webRootFor(root)
	if err != nil {
		return PublicationRecord{}, err
	}
	if options.RuntimePath == "" {
		return PublicationRecord{}, errors.New("web publication requires a runtime package")
	}
	if err := ui.options.Store.validateWebRuntime(ctx, options.RuntimePath); err != nil {
		return PublicationRecord{}, err
	}
	return ui.buildPublicationRecord(ctx, ui.options.Publish, options.Name, root, webRoot, func() {})
}

func prepareNewInstance(ctx context.Context, securityBinary, root string,
	progress func(stage, current string, index, total int)) (result createInstanceResult) {
	progress("mcp", "", 0, 0)
	authorityContext, cancel := context.WithTimeout(ctx, 2*time.Minute)
	var err error
	result.Authority, err = ProvisionMCPAuthority(authorityContext, securityBinary, root)
	cancel()
	if err != nil {
		result.Warnings = append(result.Warnings, err.Error()+". See root/mcp/document/mcp_operations.md §4 to finish by hand.")
	}
	progress("environments", "", 0, 0)
	environmentWarnings := prepareEnvironments(ctx, filepath.Dir(root), func(name string, index, total int) {
		progress("environments", name, index, total)
	})
	result.EnvironmentsReady = len(environmentWarnings) == 0
	result.Warnings = append(result.Warnings, environmentWarnings...)
	progress("dependencies", "", 0, 0)
	dependencyWarnings := prepareNodeDependencies(ctx, filepath.Dir(root))
	result.DependenciesReady = len(dependencyWarnings) == 0
	result.Warnings = append(result.Warnings, dependencyWarnings...)
	progress("wrappers", "", 0, 0)
	wrapperWarnings := prepareLocalWrappers(ctx, root, func(name string, index, total int) {
		progress("wrappers", name, index, total)
	})
	result.WrapperReady = len(wrapperWarnings) == 0
	result.Warnings = append(result.Warnings, wrapperWarnings...)
	return result
}

func prepareLocalWrappers(ctx context.Context, root string, progress func(string, int, int)) []string {
	type wrapper struct {
		context, directory string
		config             execution.WrapperRuntimeCfg
	}
	var wrappers []wrapper
	err := walkDeclaredContexts(root, func(address, directory string, config execution.ExecutionCfg) error {
		for _, cfg := range config.Wrappers {
			if cfg.Mode == configuration.ValueConfigStyleCompiled {
				wrappers = append(wrappers, wrapper{address, directory, cfg})
			}
		}
		return nil
	})
	var warnings []string
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("Could not read all wrapper declarations (%v).", err))
	}
	for index, wrapper := range wrappers {
		if ctx.Err() != nil {
			break
		}
		name := wrapper.context + "/" + wrapper.config.Name
		progress(name, index+1, len(wrappers))
		var output bytes.Buffer
		if err := execution.PrepareLocalWrapperBuild(ctx, wrapper.directory, wrapper.context, wrapper.config, &output); err != nil {
			message := strings.TrimSpace(output.String())
			if len(message) > 800 {
				message = "…" + message[len(message)-800:]
			}
			warning := fmt.Sprintf("Wrapper %s was not prepared (%v). The engine will try to build it when first called.", name, err)
			if message != "" {
				warning += " " + message
			}
			warnings = append(warnings, warning)
		}
	}
	return warnings
}
