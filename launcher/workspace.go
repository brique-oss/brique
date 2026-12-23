/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"brique_engine/engine/localruntime"
	"brique_engine/platform/protectedfile"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type workspaceStatus struct {
	State      string `json:"state,omitempty"`
	Host       string `json:"host,omitempty"`
	Step       string `json:"step,omitempty"`
	Error      string `json:"error,omitempty"`
	MCPURL     string `json:"mcp_url,omitempty"`
	generation string
}

func (ui *WebUI) workspaceStatus(alias string, engine Status) workspaceStatus {
	ui.workspaceMu.Lock()
	defer ui.workspaceMu.Unlock()
	job := ui.workspaces[alias]
	if job.State == "done" && (engine.State != StateReady || job.generation != engine.Generation) {
		return workspaceStatus{}
	}
	// A failure belongs to the engine it happened with: once that engine is gone or replaced, it is history.
	if job.State == "failed" && job.generation != engine.Generation {
		return workspaceStatus{}
	}
	return job
}

func (ui *WebUI) openWorkspace(r *http.Request) (any, int, error) {
	var request struct {
		Host string `json:"host"`
	}
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	if request.Host == "" {
		request.Host = "vscode"
	}
	if request.Host != "vscode" && request.Host != "electron" {
		return nil, http.StatusBadRequest, errors.New("choose VS Code or Electron")
	}
	if request.Host == "electron" && !ui.options.Editor.Available {
		reason := ui.options.Editor.Reason
		if reason == "" {
			reason = "Electron editor is unavailable"
		}
		return nil, http.StatusServiceUnavailable, errors.New(reason)
	}
	alias := r.PathValue("alias")
	if !validAlias(alias) {
		return nil, http.StatusBadRequest, errors.New("invalid alias")
	}
	lock, busy := ui.tryEngineLock(alias)
	if busy != nil {
		// The workspace being prepared holds the lock itself: answer with its progress, as a second click did.
		ui.workspaceMu.Lock()
		job := ui.workspaces[alias]
		ui.workspaceMu.Unlock()
		if job.State == "running" {
			return job, http.StatusAccepted, nil
		}
		return nil, http.StatusLocked, busy
	}
	defer lock.Unlock()
	instance, err := ui.options.Store.Get(alias)
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	if instance.Prepared != nil {
		return nil, http.StatusConflict, errors.New("open the editable source instance in Brique Editor")
	}
	ui.workspaceMu.Lock()
	defer ui.workspaceMu.Unlock()
	if job := ui.workspaces[alias]; job.State == "running" {
		return job, http.StatusAccepted, nil
	}
	if ui.publisher.status(alias).State == "running" {
		return nil, http.StatusConflict, inProgress("wait for publication to finish")
	}
	job := workspaceStatus{State: "running", Host: request.Host, Step: "engine"}
	ui.workspaces[alias] = job
	go ui.prepareWorkspace(instance, request.Host)
	return job, http.StatusAccepted, nil
}

func (ui *WebUI) prepareWorkspace(instance Instance, host string) {
	ctx, cancel := context.WithTimeout(ui.workspaceContext, 4*time.Minute)
	defer cancel()
	set := func(status workspaceStatus) {
		ui.workspaceMu.Lock()
		ui.workspaces[instance.Alias] = status
		ui.workspaceMu.Unlock()
	}
	start := ui.startWorkspace
	if host == "electron" {
		start = ui.openElectronEditor
	}
	generation, endpoint, err := start(ctx, instance, func(step string) {
		set(workspaceStatus{State: "running", Host: host, Step: step})
	})
	if err != nil {
		failed := workspaceStatus{State: "failed", Host: host, Error: err.Error()}
		if current, statusErr := ui.call(LauncherControlRequest{Operation: "status", Alias: instance.Alias}); statusErr == nil && current.Status != nil {
			failed.generation = current.Status.Generation
		}
		set(failed)
		return
	}
	set(workspaceStatus{State: "done", Host: host, MCPURL: endpoint, generation: generation})
}

func (ui *WebUI) startWorkspace(ctx context.Context, instance Instance, step func(string)) (string, string, error) {
	if err := verifyRegisteredObjects(instance); err != nil {
		return "", "", err
	}
	open := ui.options.OpenWorkspace
	if open == nil {
		var err error
		open, err = findVSCode()
		if err != nil {
			return "", "", err
		}
	}
	contextDir := filepath.Join(instance.RootPath, "mcp")
	endpoint, err := architectEndpoint(contextDir)
	if err != nil {
		return "", "", err
	}

	engine, err := ui.readyWorkspaceEngine(ctx, instance.Alias)
	if err != nil {
		return "", "", err
	}

	step("mcp")
	if err := ui.prepareArchitect(ctx, instance, engine.UIWebSocket, contextDir, endpoint); err != nil {
		return "", "", fmt.Errorf("MCP Architect: %w", err)
	}
	current, err := ui.call(LauncherControlRequest{Operation: "status", Alias: instance.Alias})
	if err != nil || current.Status == nil || current.Status.State != StateReady ||
		current.Status.Generation != engine.Generation || current.Status.PID != engine.PID {
		return "", "", errors.New("the engine changed while preparing VS Code; try again")
	}

	step("editor")
	if err := open(ctx, instanceWorkspace(instance)); err != nil {
		return "", "", fmt.Errorf("open VS Code: %w", err)
	}
	if err := requestBriqueEditor(instance, engine.Generation, ui.options.RuntimeDirectory); err != nil {
		return "", "", fmt.Errorf("request BriqueEditor: %w", err)
	}
	return engine.Generation, endpoint, nil
}

func (ui *WebUI) readyWorkspaceEngine(ctx context.Context, alias string) (*Status, error) {
	response, err := ui.call(LauncherControlRequest{Operation: "status", Alias: alias})
	if err == nil && response.Status != nil && response.Status.State != StateReady {
		response, err = ui.call(LauncherControlRequest{Operation: "start", Alias: alias})
	}
	if err != nil {
		return nil, fmt.Errorf("start the instance: %w", err)
	}
	engine := response.Status
	if engine == nil || engine.State != StateReady {
		return nil, errors.New("the instance did not become ready")
	}
	// A ready engine publishes its WebSocket address; read the status again briefly before giving up on it.
	for wait := 0; engine.UIWebSocket == "" && wait < 20; wait++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		if again, err := ui.call(LauncherControlRequest{Operation: "status", Alias: alias}); err == nil && again.Status != nil && again.Status.State == StateReady {
			engine = again.Status
		}
	}
	if engine.UIWebSocket == "" {
		return nil, errors.New("the running engine has not published its local UI listener")
	}
	return engine, nil
}

func requestBriqueEditor(instance Instance, generation, runtimeDirectory string) error {
	discovery, err := localruntime.ResolveDiscoveryDirectory(runtimeDirectory)
	if err != nil {
		return err
	}
	handoff, err := localruntime.ResolveDiscoveryDirectory("")
	if err != nil {
		return err
	}
	key, err := localruntime.DiscoveryKey(instance.RootObject)
	if err != nil {
		return err
	}
	workspace, err := filepath.EvalSymlinks(instanceWorkspace(instance))
	if err != nil {
		return err
	}
	request := struct {
		Workspace  string `json:"workspace"`
		Root       string `json:"root"`
		Discovery  string `json:"discovery"`
		Generation string `json:"generation"`
		ExpiresAt  int64  `json:"expires_at"`
	}{workspace, instance.RootPath, discovery, generation, time.Now().Add(2 * time.Minute).UnixMilli()}
	raw, err := json.Marshal(request)
	if err != nil {
		return err
	}
	if err := protectedfile.CreateProtectedDirectory(handoff); err != nil {
		return err
	}
	return protectedfile.WriteProtectedFile(handoff, "editor-workspace/"+key+".json", raw, 0o600)
}

func (ui *WebUI) prepareArchitect(ctx context.Context, instance Instance, address, contextDir, endpoint string) error {
	lock := ui.engineLock(instance.Alias)
	lock.Lock()
	defer lock.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	route, err := engineRouteURL(instance, address)
	if err != nil {
		return err
	}
	profile, _ := mcpProfile("architect")
	// The initial wrapper build may take longer than a regular engine request.
	startContext, cancel := context.WithTimeout(ctx, 195*time.Second)
	defer cancel()
	if _, err := engineCallWithDeadline(startContext, route, "wrapper.start", "execution", map[string]any{"name": profile.Wrapper}); err != nil {
		return err
	}

	// wrapper.start confirms the engine connection. Verify the SDK listener by
	// asking the MCP server to resolve the framework in its own Context.
	probeContext, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		err = checkArchitect(probeContext, contextDir, endpoint)
		if err == nil {
			return nil
		}
		if errors.Is(err, errOtherArchitect) {
			return err
		}
		select {
		case <-probeContext.Done():
			return fmt.Errorf("could not connect to %s: %w", endpoint, err)
		case <-ticker.C:
		}
	}
}

func architectEndpoint(contextDir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(contextDir, "context.json"))
	if err != nil {
		return "", fmt.Errorf("read the MCP Context: %w", err)
	}
	var descriptor struct {
		Brique struct {
			EngineConfig struct {
				Execution struct {
					Wrappers []struct {
						Name string `json:"wrapper_name"`
						Run  struct {
							Env map[string]string `json:"env"`
						} `json:"run"`
					} `json:"wrappers"`
				} `json:"execution"`
			} `json:"engine_config"`
		} `json:"brique"`
	}
	if err := json.Unmarshal(raw, &descriptor); err != nil {
		return "", fmt.Errorf("read the MCP Context: %w", err)
	}
	profile, _ := mcpProfile("architect")
	for _, wrapper := range descriptor.Brique.EngineConfig.Execution.Wrappers {
		if wrapper.Name != profile.Wrapper {
			continue
		}
		address := wrapper.Run.Env["BRIQUE_MCP_SDK_ADDR"]
		host, port, err := net.SplitHostPort(address)
		portNumber, portErr := strconv.Atoi(port)
		if err != nil || portErr != nil || portNumber < 1 || portNumber > 65535 ||
			(host != "localhost" && !net.ParseIP(host).IsLoopback()) {
			return "", errors.New("MCP Architect needs a fixed loopback BRIQUE_MCP_SDK_ADDR")
		}
		return (&url.URL{Scheme: "http", Host: address, Path: "/mcp"}).String(), nil
	}
	return "", errors.New("the MCP Context has no Architect wrapper")
}

var errOtherArchitect = errors.New("the MCP address is serving another Context; give this instance a separate MCP port")

// protectedArchitect is true when the endpoint answers an MCP initialize with 401: a server that asks for a token.
func protectedArchitect(ctx context.Context, client *http.Client, endpoint string) bool {
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"brique-launcher","version":"1"}}}`
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return false
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	_ = response.Body.Close()
	return response.StatusCode == http.StatusUnauthorized
}

func checkArchitect(ctx context.Context, contextDir, endpoint string) error {
	client := mcp.NewClient(&mcp.Implementation{Name: "brique-launcher", Version: "1"}, nil)
	httpClient := &http.Client{Transport: &http.Transport{}, CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	defer httpClient.CloseIdleConnections()
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: httpClient, DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		// The owner may have turned the Architect's optional tokens on (root/mcp/document/mcp_server_security.md):
		// the server then answers 401 to the Launcher, which holds no token. It is running, and the client the owner
		// configured carries the token; its Context cannot be checked without one.
		if protectedArchitect(ctx, httpClient, endpoint) {
			return nil
		}
		return err
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "brique.bootstrap"})
	if err != nil {
		return err
	}
	if result.IsError || len(result.Content) != 1 {
		return errors.New("MCP bootstrap failed")
	}
	content, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		return errors.New("unreadable MCP bootstrap result")
	}
	path, ok := strings.CutPrefix(content.Text, "Read the whole Brique framework before any call to `brique`: ")
	if !ok {
		return errors.New("unrecognized MCP bootstrap result")
	}
	// The bootstrap gives the framework path as resolved by the running engine.
	// Resolve the Context directories even when the file is in a later draft.
	if !filepath.IsAbs(path) || filepath.Base(path) != "brique_framework.md" || filepath.Base(filepath.Dir(path)) != "matter" {
		return errOtherArchitect
	}
	found, err := os.Stat(filepath.Dir(filepath.Dir(path)))
	if err != nil {
		return errOtherArchitect
	}
	wanted, err := os.Stat(contextDir)
	if err != nil {
		return err
	}
	if !os.SameFile(found, wanted) {
		return errOtherArchitect
	}
	return nil
}

func instanceWorkspace(instance Instance) string {
	if filepath.Base(instance.RootPath) == "root" {
		return filepath.Dir(instance.RootPath)
	}
	return instance.RootPath
}

func findVSCode() (func(context.Context, string) error, error) {
	if runtime.GOOS != "windows" {
		if binary, err := exec.LookPath("code"); err == nil {
			return func(ctx context.Context, folder string) error {
				return exec.CommandContext(ctx, binary, "--new-window", folder).Run()
			}, nil
		}
	}
	if runtime.GOOS == "darwin" {
		return func(ctx context.Context, folder string) error {
			return exec.CommandContext(ctx, "/usr/bin/open", "-a", "Visual Studio Code", folder).Run()
		}, nil
	}
	if runtime.GOOS == "windows" {
		binary := windowsVSCodePath(os.Getenv, isFile, exec.LookPath)
		if isFile(binary) {
			return func(ctx context.Context, folder string) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				cmd := exec.Command(binary, "--new-window", folder)
				if err := cmd.Start(); err != nil {
					return err
				}
				go cmd.Wait()
				return nil
			}, nil
		}
	}
	return nil, errors.New("VS Code was not found; install its code command on PATH")
}

// windowsVSCodePath is Code.exe: on PATH, next to the code command (…\bin\code.cmd), then where the user and the
// system installers put it.
func windowsVSCodePath(getenv func(string) string, exists func(string) bool, lookPath func(string) (string, error)) string {
	var candidates []string
	if found, err := lookPath("Code.exe"); err == nil {
		candidates = append(candidates, found)
	}
	if cli, err := lookPath("code"); err == nil {
		candidates = append(candidates, windowsDir(windowsDir(cli))+`\Code.exe`)
	}
	for _, root := range []struct{ env, relative string }{
		{"LOCALAPPDATA", `\Programs\Microsoft VS Code\Code.exe`},
		{"ProgramFiles", `\Microsoft VS Code\Code.exe`},
		{"ProgramW6432", `\Microsoft VS Code\Code.exe`},
	} {
		if base := strings.TrimRight(getenv(root.env), `\/`); base != "" {
			candidates = append(candidates, base+root.relative)
		}
	}
	for _, candidate := range candidates {
		if exists(candidate) {
			return candidate
		}
	}
	return ""
}
