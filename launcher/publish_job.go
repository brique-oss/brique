/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// PublishTools describes the Spark publisher and its Node runtime, from a checkout
// or the runtime bundled with the desktop launcher.
type PublishTools struct {
	Available  bool   `json:"available"`
	Reason     string `json:"reason,omitempty"`
	repository string
	node       string
	electron   bool
}

// DetectPublishTools finds the publisher next to the launcher or in its bundled runtime.
func DetectPublishTools(executable string) PublishTools {
	root := filepath.Join(filepath.Dir(executable), "..")
	tools := PublishTools{Reason: "the publication script was not found next to the launcher"}
	for _, directory := range []string{root, currentRuntimePackage(root)} {
		if directory == "" || !isFile(filepath.Join(directory, "scripts", "publish-spark-web.mjs")) {
			continue
		}
		source := isFile(filepath.Join(directory, "dist", "spark", "index.js"))
		packaged := isFile(filepath.Join(directory, "lib", "spark", "index.js"))
		if !source && !packaged {
			tools.Reason = "the interface is not built: run npm run setup"
			continue
		}
		if electron := os.Getenv("BRIQUE_EDITOR_ELECTRON"); packaged && filepath.IsAbs(electron) && isFile(electron) {
			return PublishTools{Available: true, repository: directory, node: electron, electron: true}
		}
		if node, err := exec.LookPath("node"); err == nil {
			return PublishTools{Available: true, repository: directory, node: node}
		}
		tools.Reason = "Node was not found"
	}
	return tools
}

// PublishStatus is the progress of the publication of one instance.
type PublishStatus struct {
	State   string `json:"state"` // idle, running, done, failed
	Step    string `json:"step,omitempty"`
	Message string `json:"message,omitempty"`
}

type publisher struct {
	mu          sync.Mutex
	jobs        map[string]*PublishStatus
	fingerprint map[string]cachedFingerprint
}

type cachedFingerprint struct {
	value string
	at    time.Time
}

func newPublisher() *publisher {
	return &publisher{jobs: map[string]*PublishStatus{}, fingerprint: map[string]cachedFingerprint{}}
}

func (p *publisher) status(alias string) PublishStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	if job := p.jobs[alias]; job != nil {
		return *job
	}
	return PublishStatus{State: "idle"}
}

func (p *publisher) set(alias, step, state, message string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.jobs[alias] = &PublishStatus{State: state, Step: step, Message: message}
}

func (p *publisher) clearStatus(alias string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.jobs, alias)
}

// begin marks the job running unless one is already.
func (p *publisher) begin(alias string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if job := p.jobs[alias]; job != nil && job.State == "running" {
		return false
	}
	p.jobs[alias] = &PublishStatus{State: "running", Step: "preparation"}
	return true
}

func (p *publisher) currentFingerprint(rootPath string) (string, bool) {
	p.mu.Lock()
	cached, ok := p.fingerprint[rootPath]
	p.mu.Unlock()
	if ok && time.Since(cached.at) < fingerprintCacheTime {
		return cached.value, true
	}
	value, err := sourceFingerprint(rootPath)
	if err != nil {
		return "", false
	}
	p.mu.Lock()
	p.fingerprint[rootPath] = cachedFingerprint{value: value, at: time.Now()}
	p.mu.Unlock()
	return value, true
}

func (p *publisher) forget(rootPath string) {
	p.mu.Lock()
	delete(p.fingerprint, rootPath)
	p.mu.Unlock()
}

// publicationState tells how the instance's published web UIs relate to its sources, and which
// interfaces changed when the publication knows what each was built from.
func (ui *WebUI) publicationState(instance Instance) (string, []string) {
	if instance.PublicationID == "" {
		return "none", nil
	}
	record, ok := readPublicationRecord(ui.options.DataDirectory, instance.Alias)
	if !ok || record.PublicationID != instance.PublicationID {
		return "unknown", nil // associated by hand: the launcher does not know what it was built from
	}
	if len(record.Interfaces) > 0 {
		changed, err := changedInterfaces(instance.RootPath, record.Interfaces)
		if err != nil {
			return "unknown", nil
		}
		if len(changed) > 0 {
			return "obsolete", changed
		}
		return "current", nil
	}
	current, ok := ui.publisher.currentFingerprint(instance.RootPath)
	if !ok {
		return "unknown", nil
	}
	if current != record.Fingerprint {
		return "obsolete", nil
	}
	return "current", nil
}

// startPublish begins the publication of an instance in the background.
func (ui *WebUI) startPublish(instance Instance, force bool) error {
	tools := ui.options.Publish
	if !tools.Available {
		return errors.New(tools.Reason)
	}
	if state, _ := ui.publicationState(instance); state == "current" && !force {
		return errors.New("the publication is already up to date: no interface changed")
	}
	ui.workspaceMu.Lock()
	defer ui.workspaceMu.Unlock()
	if ui.workspaces[instance.Alias].State == "running" {
		return inProgress("wait for the VS Code workspace to finish opening")
	}
	if !ui.publisher.begin(instance.Alias) {
		return inProgress("a publication is already running for this instance")
	}
	go ui.runPublish(instance, tools)
	return nil
}

func (ui *WebUI) runPublish(instance Instance, tools PublishTools) {
	alias := instance.Alias
	failed := func(step string, err error) { ui.publisher.set(alias, step, "failed", err.Error()) }
	webRoot, err := webRootFor(instance.RootPath)
	if err != nil {
		failed("preparation", err)
		return
	}
	step := "preparation"
	record, err := ui.buildPublicationRecord(ui.workspaceContext, tools, alias, instance.RootPath, webRoot, func() {
		step = "build"
		ui.publisher.set(alias, step, "running", "")
	})
	if err != nil {
		failed(step, err)
		return
	}
	output := record.Directory

	// the MCP profiles the operator runs now: a restart stops their wrappers, and they are started again after it
	profiles := ui.runningMCPProfiles(alias)
	ui.publisher.set(alias, "stop", "running", "")
	wasRunning, err := ui.stopForPublication(alias)
	if err != nil {
		failed("stop", err)
		return
	}
	restart := func() {
		if wasRunning {
			if _, err := ui.call(LauncherControlRequest{Operation: "start", Alias: alias}); err == nil {
				ui.restoreMCPProfiles(alias, profiles)
			}
		}
	}

	if instance.RuntimePath == "" {
		ui.publisher.set(alias, "runtime", "running", "")
		if ui.options.Creation.runtime == "" {
			restart()
			failed("runtime", errors.New("this instance runs from a bare engine and no runtime package was built: run npm run setup"))
			return
		}
		if _, err := ui.call(LauncherControlRequest{Operation: "update_runtime", Alias: alias, RuntimePath: ui.options.Creation.runtime}); err != nil {
			restart()
			failed("runtime", err)
			return
		}
	}

	ui.publisher.set(alias, "associate", "running", "")
	if _, err := ui.call(LauncherControlRequest{Operation: "update_publication", Alias: alias, PublicationPath: output}); err != nil {
		restart()
		failed("associate", err)
		return
	}
	_ = ui.recordPublication(alias, instance.RootPath, record)

	if wasRunning {
		ui.publisher.set(alias, "start", "running", "")
		if _, err := ui.call(LauncherControlRequest{Operation: "start", Alias: alias}); err != nil {
			failed("start", fmt.Errorf("published, but the instance did not restart: %w", err))
			return
		}
		if len(profiles) > 0 {
			ui.publisher.set(alias, "mcp", "running", "")
			if missing := ui.restoreMCPProfiles(alias, profiles); len(missing) > 0 {
				failed("mcp", fmt.Errorf("published and restarted, but these MCP profiles did not start again: %s", strings.Join(missing, ", ")))
				return
			}
		}
	}
	ui.publisher.set(alias, "", "done", "")
}

// buildPublicationRecord builds and inspects a publication before any registry or runtime change.
func (ui *WebUI) buildPublicationRecord(ctx context.Context, tools PublishTools, alias, root, webRoot string, building func()) (PublicationRecord, error) {
	if !tools.Available {
		return PublicationRecord{}, errors.New(tools.Reason)
	}
	fingerprint, err := sourceFingerprint(root)
	if err != nil {
		return PublicationRecord{}, err
	}
	folder := publicationFolder(ui.options.DataDirectory, alias)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return PublicationRecord{}, err
	}
	output, err := os.MkdirTemp(folder, time.Now().UTC().Format("20060102T150405Z")+"-")
	if err != nil {
		return PublicationRecord{}, err
	}
	// The publisher atomically renames its own staging directory into a vacant destination.
	if err := os.Remove(output); err != nil {
		return PublicationRecord{}, err
	}
	building()
	publicationID, interfaces, err := buildPublication(ctx, tools, root, output, webRoot)
	if err != nil {
		_ = os.RemoveAll(output)
		return PublicationRecord{}, err
	}
	_, inspectedID, err := ui.options.Store.resolvePublication(output)
	if err == nil && inspectedID != publicationID {
		err = errors.New("publication id does not match the publication report")
	}
	if err != nil {
		_ = os.RemoveAll(output)
		return PublicationRecord{}, err
	}
	return PublicationRecord{PublicationID: publicationID, Fingerprint: fingerprint, Directory: output,
		At: time.Now().UTC().Format(time.RFC3339), Interfaces: interfaces}, nil
}

func (ui *WebUI) recordPublication(alias, root string, record PublicationRecord) error {
	ui.publisher.forget(root)
	if err := writePublicationRecord(ui.options.DataDirectory, alias, record); err != nil {
		return err
	}
	prunePublications(ui.options.DataDirectory, alias, record.Directory)
	return nil
}

// buildPublication runs the publication script and returns the publication id it reports.
func buildPublication(ctx context.Context, tools PublishTools, root, output, webRoot string) (string, []InterfaceSnapshot, error) {
	args := []string{filepath.Join(tools.repository, "scripts", "publish-spark-web.mjs"),
		"--context", filepath.Join(root, "context.json"), "--output", output}
	if webRoot != "" {
		args = append(args, "--web-root", webRoot)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, tools.node, args...)
	command.Dir = tools.repository
	if tools.electron {
		command.Env = append(os.Environ(), "ELECTRON_RUN_AS_NODE=1")
	}
	command.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		message := lastBytes(stderr.String(), 1500)
		if message == "" {
			message = lastBytes(stdout.String(), 1500)
		}
		return "", nil, fmt.Errorf("the publication script failed: %v: %s", err, message)
	}
	var report struct {
		PublicationID string `json:"publication_id"`
		Interfaces    []struct {
			ContextPath string   `json:"context_path"`
			UIName      string   `json:"ui_name"`
			Inputs      []string `json:"inputs"`
		} `json:"interfaces"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || report.PublicationID == "" {
		return "", nil, errors.New("the publication script did not report a publication id")
	}
	snapshots := make([]InterfaceSnapshot, 0, len(report.Interfaces))
	for _, published := range report.Interfaces {
		snapshots = append(snapshots, snapshotInterface(published.ContextPath, published.UIName, published.Inputs))
	}
	return report.PublicationID, snapshots, nil
}

// stopForPublication stops the engine of the instance when it runs (associating a publication needs
// a stopped instance) and says whether it was running. An engine started outside the launcher is not
// the launcher's to stop.
// runningMCPProfiles names the MCP profiles the engine of the instance runs now; none when it does not run or does not answer.
func (ui *WebUI) runningMCPProfiles(alias string) []string {
	instance, address, err := ui.mcpTarget(alias)
	if err != nil {
		return nil
	}
	lock := ui.engineLock(alias)
	lock.Lock()
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	states, err := ReadMCPStates(ctx, instance, address)
	if err != nil {
		return nil
	}
	return runningProfiles(states)
}

// runningProfiles are the profiles whose wrapper runs or is starting.
func runningProfiles(states []MCPState) []string {
	var running []string
	for _, state := range states {
		if state.State == "running" || state.State == "starting" {
			running = append(running, state.Name)
		}
	}
	return running
}

// restoreMCPProfiles starts again, once the restarted instance is ready, the MCP profiles that ran before the restart: the operator
// had started them, and confirmed the architect profile, so the publication does not take them away. It returns those that did not start.
func (ui *WebUI) restoreMCPProfiles(alias string, profiles []string) []string {
	return restoreProfiles(profiles, func() (Instance, string, error) { return ui.mcpTarget(alias) }, ui.engineLock(alias), 60*time.Second)
}

// restoreProfiles waits, at most wait, for target to name a ready instance, then starts each profile.
func restoreProfiles(profiles []string, target func() (Instance, string, error), engine *sync.Mutex, wait time.Duration) []string {
	if len(profiles) == 0 {
		return nil
	}
	var instance Instance
	var address string
	deadline := time.Now().Add(wait)
	for {
		var err error
		if instance, address, err = target(); err == nil {
			break
		}
		if time.Now().After(deadline) {
			return profiles
		}
		time.Sleep(200 * time.Millisecond)
	}
	engine.Lock()
	defer engine.Unlock()
	var missing []string
	for _, name := range profiles {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		if err := SetMCP(ctx, instance, address, name, "start", true); err != nil {
			missing = append(missing, name)
		}
		cancel()
	}
	return missing
}

func (ui *WebUI) stopForPublication(alias string) (bool, error) {
	response, err := ui.call(LauncherControlRequest{Operation: "status", Alias: alias})
	if err != nil || response.Status == nil {
		return false, errors.New("the supervisor does not answer")
	}
	if response.Status.State == StateStopped || response.Status.State == StateFailed || response.Status.State == StateInterrupted {
		return false, nil
	}
	if !response.Status.Owned {
		return false, errors.New("the engine was started outside the launcher: stop it where it was started, then publish")
	}
	if _, err := ui.call(LauncherControlRequest{Operation: "stop", Alias: alias}); err != nil {
		return false, err
	}
	return true, nil
}

func lastBytes(value string, limit int) string {
	if len(value) > limit {
		return value[len(value)-limit:]
	}
	return value
}

// bundledRuntimeID is the runtime_id of the runtime package this Launcher carries, or "" when it carries none or
// its manifest cannot be read. The package does not change while the Launcher runs, so it is read once.
func (ui *WebUI) bundledRuntimeID() string {
	ui.bundledRuntime.once.Do(func() {
		if ui.options.Creation.runtime == "" {
			return
		}
		if manifest, err := readRuntimeManifest(ui.options.Creation.runtime); err == nil {
			ui.bundledRuntime.id = manifest.RuntimeID
		}
	})
	return ui.bundledRuntime.id
}

// runtimeUpdateAvailable says whether the Launcher can move a local instance to the runtime package it carries: the
// instance runs from a bare engine or from another package. Runtime identities carry no order (two builds of one
// commit share their dates), so another package is offered, not judged older; in practice the Launcher carries the
// latest build. A prepared instance is excluded: its deployment manages its runtime.
func (ui *WebUI) runtimeUpdateAvailable(instance Instance) bool {
	bundled := ui.bundledRuntimeID()
	if instance.Prepared != nil || bundled == "" {
		return false
	}
	return instance.RuntimePath == "" || instance.RuntimeID != bundled
}

// useRuntime moves an instance to the runtime package this Launcher carries: from a bare engine (an instance needs a
// package to serve a web page or to carry the browser extension's native host) or from another package, such as
// the one an earlier Launcher carried. A running engine owned by the launcher is stopped for the change and started
// again. The caller holds the instance's engine lock.
func (ui *WebUI) useRuntime(alias string) error {
	instance, err := ui.options.Store.Get(alias)
	if err != nil {
		return err
	}
	if instance.Prepared != nil {
		return errors.New("a prepared instance gets its runtime from its deployment")
	}
	if !ui.runtimeUpdateAvailable(instance) {
		if instance.RuntimePath != "" {
			return nil
		}
		return errors.New("no runtime package: run npm run setup")
	}
	wasRunning, err := ui.stopForPublication(alias)
	if err != nil {
		return err
	}
	if _, err := ui.call(LauncherControlRequest{Operation: "update_runtime", Alias: alias, RuntimePath: ui.options.Creation.runtime}); err != nil {
		if wasRunning {
			_, _ = ui.call(LauncherControlRequest{Operation: "start", Alias: alias})
		}
		return err
	}
	if wasRunning {
		if _, err := ui.call(LauncherControlRequest{Operation: "start", Alias: alias}); err != nil {
			return fmt.Errorf("the package was applied, but the instance did not restart: %w", err)
		}
	}
	return nil
}
