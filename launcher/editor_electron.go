/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"brique_engine/engine/localruntime"
)

type EditorTools struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	binary    string
	assets    string
	packaged  bool
}

// DetectEditorTools locates the built Spark assets and the Electron distributed
// with setup or with Brique Launcher.
func DetectEditorTools(executable string) EditorTools {
	repository := filepath.Dir(filepath.Dir(executable))
	tools := EditorTools{
		binary:   os.Getenv("BRIQUE_EDITOR_ELECTRON"),
		assets:   os.Getenv("BRIQUE_EDITOR_ASSETS"),
		packaged: os.Getenv("BRIQUE_EDITOR_PACKAGED") == "1",
	}
	if tools.assets == "" {
		tools.assets = filepath.Join(repository, "dist")
	}
	if tools.binary == "" {
		electron := filepath.Join(repository, "node_modules", "electron")
		if raw, err := os.ReadFile(filepath.Join(electron, "path.txt")); err == nil {
			location := strings.TrimSpace(string(raw))
			distribution := os.Getenv("ELECTRON_OVERRIDE_DIST_PATH")
			if distribution == "" {
				distribution = filepath.Join(electron, "dist")
			}
			if filepath.IsLocal(location) {
				tools.binary = filepath.Join(distribution, location)
			}
		}
	}
	for _, entry := range []string{
		"spark/hosts/electron/main.cjs", "spark/hosts/electron/window.cjs", "spark/hosts/electron/preload.cjs",
		"spark/hosts/electron/renderer/main.js", "briqueEditorUI/BriqueEditorRoot.js",
	} {
		if !filepath.IsAbs(tools.assets) || !isFile(filepath.Join(tools.assets, filepath.FromSlash(entry))) {
			tools.Reason = "The Brique Editor files are missing. Run npm run setup or update the Brique Launcher application."
			return tools
		}
	}
	if !filepath.IsAbs(tools.binary) || !isFile(tools.binary) {
		tools.Reason = "Electron is unavailable. Run npm run setup or use the packaged Brique Launcher."
		return tools
	}
	if info, err := os.Stat(tools.binary); err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		tools.Reason = "The Electron executable is unavailable."
		return tools
	}
	tools.Available = true
	return tools
}

func (ui *WebUI) openElectronEditor(ctx context.Context, instance Instance, step func(string)) (string, string, error) {
	if err := verifyRegisteredObjects(instance); err != nil {
		return "", "", err
	}
	tools := ui.options.Editor
	if !tools.Available {
		if tools.Reason == "" {
			return "", "", errors.New("Electron editor is unavailable")
		}
		return "", "", errors.New(tools.Reason)
	}
	engine, err := ui.readyWorkspaceEngine(ctx, instance.Alias)
	if err != nil {
		return "", "", err
	}
	discovery, err := localruntime.ResolveDiscoveryDirectory(ui.options.RuntimeDirectory)
	if err != nil {
		return "", "", err
	}
	step("editor")
	if err := tools.open(ctx, instance.RootPath, discovery, engine.Generation); err != nil {
		return "", "", err
	}
	return engine.Generation, "", nil
}

func (tools EditorTools) open(ctx context.Context, root, discovery, generation string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var args []string
	if !tools.packaged {
		args = append(args, filepath.Join(tools.assets, "spark", "hosts", "electron", "main.cjs"))
	}
	args = append(args, "--brique-editor="+tools.assets, "--brique-root="+root,
		"--brique-discovery="+discovery, "--brique-generation="+generation)

	// Once the editor is ready its lifecycle is independent from this UI request.
	cmd := exec.Command(tools.binary, args...)
	for _, variable := range os.Environ() {
		key, _, _ := strings.Cut(variable, "=")
		switch strings.ToUpper(key) {
		case "ELECTRON_RUN_AS_NODE", "NODE_OPTIONS":
			continue
		}
		cmd.Env = append(cmd.Env, variable)
	}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		pipe.Close()
		return fmt.Errorf("start Electron: %w", err)
	}

	result := make(chan error, 1)
	go func() {
		reported := false
		scanner := bufio.NewScanner(pipe)
		for scanner.Scan() {
			if reported {
				continue
			}
			line := scanner.Text()
			if line == "BRIQUE_EDITOR_READY" {
				result <- nil
				reported = true
			} else if detail, ok := strings.CutPrefix(line, "BRIQUE_EDITOR_ERROR "); ok {
				var message string
				if json.Unmarshal([]byte(detail), &message) == nil && message != "" {
					result <- fmt.Errorf("open Electron: %s", message)
					reported = true
				}
			}
		}
		if !reported {
			result <- errors.New("Electron closed before Brique Editor became ready")
		}
		_ = cmd.Wait()
	}()
	startup, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	select {
	case err := <-result:
		return err
	case <-startup.Done():
		_ = cmd.Process.Kill()
		return errors.New("Brique Editor did not become ready in Electron")
	}
}
