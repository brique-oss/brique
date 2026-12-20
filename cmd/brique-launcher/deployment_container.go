/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"runtime"
	"strings"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/contracts/publication"
	"brique_engine/launcher"
)

const (
	containerManifest    = deployment.ContainerManifest
	containerWrappers    = "/opt/brique/wrappers.json"
	containerDigest      = "/opt/brique/wrappers.digest"
	containerRuntime     = "/opt/brique/runtime"
	containerRoot        = deployment.ContainerRoot
	containerMachine     = deployment.ContainerMachine
	containerPublication = "/var/lib/brique/publication"
	containerRegistry    = "/var/lib/brique/launcher"
	containerDiscovery   = deployment.ContainerDiscovery
	containerControl     = "/run/brique/control"
)

func runContainerDeployment(ctx context.Context, args []string, stdout, stderr io.Writer, fail func(error) int) int {
	if len(args) < 1 || (args[0] == "publish" && len(args) != 2) || (args[0] == "diagnose" && len(args) != 3) ||
		(args[0] == "models" && len(args) != 2) ||
		(args[0] != "publish" && args[0] != "diagnose" && args[0] != "models" && len(args) != 1) {
		fmt.Fprint(stderr, usage)
		return 2
	}
	store := launcher.Store{Directory: containerRegistry}
	if args[0] == "serve" {
		file, err := openDeploymentDocument(containerManifest)
		if err != nil {
			return fail(fmt.Errorf("deployment manifest: %w", err))
		}
		defer file.Close()
		if err := bootstrapContainer(ctx, store, file); err != nil {
			return fail(err)
		}
		return serve(ctx, store, containerDiscovery, containerControl, "", stdout, fail)
	}

	registry, err := store.List()
	if err != nil {
		return fail(err)
	}
	if len(registry.Instances) != 1 || registry.Instances[0].Prepared == nil {
		return fail(errors.New("launcher registry has no prepared deployment"))
	}
	instance := registry.Instances[0]
	switch args[0] {
	case "publish":
		response, err := launcher.CallLauncherControl(store.Directory, containerControl, launcher.LauncherControlRequest{
			Operation: "publish_prebuilt", Alias: instance.Alias, PublicationID: args[1]})
		if err != nil {
			return fail(err)
		}
		if response.Instance == nil {
			return fail(errors.New("supervisor response without publication selection"))
		}
		fmt.Fprintln(stdout, response.Instance.PublicationID)
		return 0
	case "diagnose":
		// A signed exchange with a declared peer, from this deployment: diagnose <principal> <destination>.
		response, err := launcher.CallLauncherControl(store.Directory, containerControl, launcher.LauncherControlRequest{
			Operation: "diagnose_connection", Alias: instance.Alias, Peer: args[1], Endpoint: args[2]})
		if err != nil {
			return fail(err)
		}
		if response.Diagnosis == nil {
			return fail(errors.New("supervisor response without diagnosis"))
		}
		encoded, err := json.Marshal(response.Diagnosis)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, string(encoded))
		return 0
	case "models":
		// models read|write|restart|probe: the request on standard input, the answer in JSON (engine/README.md).
		input, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
		if err != nil {
			return fail(err)
		}
		call := func(request launcher.LauncherControlRequest) (launcher.LauncherControlResponse, error) {
			return launcher.CallLauncherControl(store.Directory, containerControl, request)
		}
		modelsContext, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		fmt.Fprintln(stdout, string(launcher.ModelsCommand(modelsContext, instance, call, args[1], input)))
		return 0
	case "logs":
		content, err := store.LatestLog(instance.Alias)
		if err != nil {
			return fail(err)
		}
		if _, err := stdout.Write(content); err != nil {
			return fail(err)
		}
		return 0
	case "health", "status", "start", "stop", "restart":
		return controlContainer(ctx, args[0], store, instance, stdout, fail)
	default:
		fmt.Fprint(stderr, usage)
		return 2
	}
}

func bootstrapContainer(ctx context.Context, store launcher.Store, file io.Reader) error {
	wrapperFile, err := openDeploymentDocument(containerWrappers)
	if err != nil {
		return fmt.Errorf("wrapper manifest: %w", err)
	}
	defer wrapperFile.Close()
	manifest, wrappers, err := deployment.ReadBundle(file, wrapperFile)
	if err != nil {
		return err
	}
	digest, err := os.ReadFile(containerDigest)
	if err != nil || string(digest) != manifest.Runtime.WrapperManifestDigest+"\n" {
		return errors.New("deployment wrapper digest differs from the image")
	}
	options, err := containerOptions(manifest, runtime.GOOS+"/"+runtime.GOARCH, os.Getenv("BRIQUE_IMAGE"),
		os.Getenv("BRIQUE_DEPLOY_DIR"), os.Getenv("BRIQUE_PUBLICATION_DIR"))
	if err != nil {
		return err
	}
	bind := os.Getenv("BRIQUE_BIND_IP")
	if manifest.Web != nil && manifest.Web.Profile != "local" {
		if err := manifest.Web.ValidateBindIP(bind); err != nil {
			return err
		}
		expected, err := deployment.Caddyfile(manifest.Web)
		if err != nil {
			return err
		}
		caddyfile, err := openDeploymentDocument(deployment.ContainerCaddyfile)
		if err != nil {
			return errors.New("generated Caddyfile is unavailable")
		}
		defer caddyfile.Close()
		actual, err := io.ReadAll(io.LimitReader(caddyfile, int64(len(expected)+1)))
		if err != nil || string(actual) != expected {
			return errors.New("Caddyfile must be generated from the installed deployment manifest")
		}
		if manifest.Web.RemoteMCP {
			installed := false
			for _, wrapper := range wrappers.Wrappers {
				installed = installed || wrapper.Name == "mcp_remote"
			}
			if !installed {
				return errors.New("remote MCP requires the prepared mcp_remote Wrapper")
			}
		}
	} else if bind != "" {
		return errors.New("a TLS port mapping requires a private or server web profile")
	}
	profile := launcher.PreparedProfile{Manifest: manifest, WrapperManifest: containerWrappers}
	if options.PublicationPath != "" {
		// A direct mounted snapshot remains usable. Mount a parent containing
		// generations by ID to enable independent publication selection.
		if _, err := os.Lstat(path.Join(options.PublicationPath, publication.ManifestName)); errors.Is(err, os.ErrNotExist) {
			profile.PublicationStore = options.PublicationPath
		} else if err != nil {
			return err
		}
	}
	_, err = store.BootstrapPrepared(ctx, profile, options)
	return err
}

func containerOptions(manifest deployment.Manifest, platform, image, deploymentDir, publicationDir string) (launcher.AddOptions, error) {
	if err := manifest.ValidateContainerSelection(platform, image, deploymentDir); err != nil {
		return launcher.AddOptions{}, err
	}
	if manifest.Paths.Publication != publicationDir {
		return launcher.AddOptions{}, errors.New("Compose mount sources differ from the deployment paths")
	}
	options := launcher.AddOptions{RootPath: containerRoot, SecurityDirectory: containerMachine, RuntimePath: containerRuntime}
	if manifest.Web != nil && manifest.Web.Profile != "local" {
		host, err := manifest.Web.TLSHost()
		if err != nil {
			return launcher.AddOptions{}, err
		}
		options.Web = &launcher.WebProfile{Mode: launcher.WebProfileServer, Address: deployment.WebLoopback,
			AllowedHosts: []string{host}, PublicOrigins: []string{manifest.Web.PublicOrigin},
			TrustedProxies: []string{"127.0.0.1"}}
	}
	if manifest.Publication != nil {
		if manifest.Publication.Strategy != "prebuilt" {
			return launcher.AddOptions{}, errors.New("this Compose service requires a prebuilt publication")
		}
		for _, name := range []string{"instance", "machine", "launcher", "deployment.json"} {
			protected := path.Join(deploymentDir, name)
			if publicationDir == protected || strings.HasPrefix(publicationDir, protected+"/") || strings.HasPrefix(protected, publicationDir+"/") {
				return launcher.AddOptions{}, errors.New("publication mount overlaps service data")
			}
		}
		options.PublicationPath = containerPublication
	}
	return options, nil
}

func controlContainer(ctx context.Context, operation string, store launcher.Store, instance launcher.Instance, stdout io.Writer, fail func(error) int) int {
	request := launcher.LauncherControlRequest{Operation: operation, Alias: instance.Alias}
	if operation == "health" {
		request.Operation = "status"
	}
	response, err := launcher.CallLauncherControl(store.Directory, containerControl, request)
	if err != nil {
		return fail(err)
	}
	if response.Status == nil {
		return fail(errors.New("supervisor response without state"))
	}
	status := *response.Status
	if status.State == launcher.StateReady && status.Owned && instance.PublicationPath != "" {
		if err := checkWebReadiness(ctx, status.WebURL); err != nil {
			status.State, status.Error = launcher.StateFailed, err.Error()
		}
	}
	if operation == "health" || operation == "start" || operation == "restart" {
		if status.State != launcher.StateReady || !status.Owned {
			if status.Error != "" {
				return fail(fmt.Errorf("instance %s: %s", status.Alias, status.Error))
			}
			return fail(fmt.Errorf("instance %s: %s", status.Alias, status.State))
		}
		if operation == "health" {
			return 0
		}
	}
	current, err := store.Get(instance.Alias)
	if err != nil {
		return fail(err)
	}
	return writeJSON(stdout, struct {
		launcher.Status
		DesiredRunning bool   `json:"desired_running"`
		ImageDigest    string `json:"image_digest"`
		PublicationID  string `json:"publication_id,omitempty"`
	}{status, current.Autostart, instance.Prepared.Manifest.Runtime.ImageDigest, current.PublicationID}, fail)
}

func checkWebReadiness(ctx context.Context, address string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, address, nil)
	if err != nil || request.URL.Scheme != "http" || request.URL.Hostname() != "127.0.0.1" || request.URL.User != nil {
		return errors.New("web host is not ready")
	}
	request.URL.Path = "/__brique/health"
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return errors.New("web host is not responding")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("web host readiness returned HTTP %d", response.StatusCode)
	}
	return nil
}
