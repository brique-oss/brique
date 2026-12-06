/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Backups and Web UI publication of a deployed instance (engine/README.md, "Administering a deployed instance").

var backupName = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9A-Za-z]+$`)

// remoteBackup lists the backups of a deployment (GET) or takes one (POST): the instance is stopped, backed up cold
// and started again if it was running.
func (ui *WebUI) remoteBackup(r *http.Request, entry remoteDeployment) (any, int, error) {
	if r.Method == http.MethodGet {
		if r.URL.Query().Get("job") != "" {
			ui.deploymentMu.Lock()
			defer ui.deploymentMu.Unlock()
			return ui.deployments[updateJobPrefix+entry.ID], 0, nil
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		raw, err := sshScript(ctx, entry.deploymentTarget, nil, `set -eu; if [ -d "$1/backups" ]; then ls -1 "$1/backups"; fi`)
		if err != nil {
			return nil, 0, err
		}
		backups := []string{}
		for _, name := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			if backupName.MatchString(name) {
				backups = append([]string{name}, backups...)
			}
		}
		return map[string]any{"backups": backups, "directory": entry.Directory + "/backups"}, 0, nil
	}
	return ui.remoteJob(entry, "Backing up (stop, cold copy, start)", func(ctx context.Context, _ func(string)) (string, error) {
		output, err := entry.admin(ctx, nil, "backup", "create")
		if err != nil {
			return "", err
		}
		lines := strings.Split(strings.TrimSpace(output), "\n")
		return "Backed up: " + lines[len(lines)-1], nil
	})
}

// remotePublish sends the Web UI publication of a local instance, the deployment's source by default, to the
// deployment's publication store and selects it there (./admin publish).
func (ui *WebUI) remotePublish(r *http.Request, entry remoteDeployment) (any, int, error) {
	if r.Method == http.MethodGet {
		ui.deploymentMu.Lock()
		defer ui.deploymentMu.Unlock()
		return ui.deployments[updateJobPrefix+entry.ID], 0, nil
	}
	var request struct {
		Source string `json:"source,omitempty"`
	}
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	ui.deploymentMu.Lock()
	defer ui.deploymentMu.Unlock()
	source := request.Source
	if source == "" {
		current, err := ui.options.Store.remote(entry.ID)
		if err != nil {
			return nil, http.StatusNotFound, err
		}
		source = current.Source
	}
	if source == "" {
		return nil, http.StatusBadRequest, errors.New("choose the local instance whose Web UI to publish")
	}
	instance, err := ui.options.Store.Get(source)
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	if instance.PublicationPath == "" || instance.PublicationID == "" {
		return nil, http.StatusConflict, fmt.Errorf("publish the Web UI of %s first", source)
	}
	if entry.WebURL == "" {
		return nil, http.StatusConflict, errors.New("this deployment does not serve a Web UI")
	}
	return ui.startRemoteJob(entry, "Sending the Web UI publication", instance.Alias, func(ctx context.Context, step func(string)) (string, error) {
		// The publication directory as it is, sent with tar (no extended attributes) and renamed into place.
		pack := exec.CommandContext(ctx, "tar", "--no-xattrs", "-C", instance.PublicationPath, "-cf", "-", ".")
		pack.Env = append(os.Environ(), "COPYFILE_DISABLE=1")
		archive, err := pack.StdoutPipe()
		if err != nil {
			return "", err
		}
		if err := pack.Start(); err != nil {
			return "", fmt.Errorf("pack the publication: %w", err)
		}
		_, sendErr := sshScript(ctx, entry.deploymentTarget, archive, `set -eu
cd -- "$1/publication"
if [ -e "$2" ]; then cat > /dev/null; exit 0; fi
stage=$(mktemp -d ".incoming.XXXXXX")
tar -xf - -C "$stage" --no-same-owner
chmod 700 "$stage"
mv -- "$stage" "$2"
`, instance.PublicationID)
		if err := errors.Join(sendErr, pack.Wait()); err != nil {
			return "", fmt.Errorf("send the publication: %w", err)
		}
		step("Selecting the publication on the server")
		if _, err := entry.admin(ctx, nil, "publish", instance.PublicationID); err != nil {
			return "", err
		}
		return "Published " + instance.PublicationID, nil
	})
}
