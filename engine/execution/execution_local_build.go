/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
	"brique_engine/platform/filesystem"
)

const localBuildRecordName = ".brique-local-build-v1.json"

type localBuildRecord struct {
	Inputs   string `json:"inputs"`
	Artifact string `json:"artifact"`
}

// PrepareLocalWrapperBuild builds a declared wrapper while its instance is stopped.
// The caller owns the instance directory lock. The execution loop reuses the result
// if the recipe, watched inputs and executable still match.
func PrepareLocalWrapperBuild(ctx context.Context, contextDir, contextID string, cfg WrapperRuntimeCfg, output io.Writer) error {
	if cfg.Mode != configuration.ValueConfigStyleCompiled || cfg.Build == nil || !filepath.IsLocal(cfg.Name) ||
		filepath.Base(cfg.Name) != cfg.Name || cfg.Name == "." {
		return fmt.Errorf("invalid compiled wrapper %q", cfg.Name)
	}
	loop := &ExecutionLoop{frame: &junction.ContextRegistry{ContextDir: contextDir, CtxId: contextID}}
	inputs, err := loop.localBuildInputs(cfg)
	if err != nil {
		return err
	}
	if err := loop.runWrapperBuild(ctx, cfg, output, output); err != nil {
		return err
	}
	currentInputs, err := loop.localBuildInputs(cfg)
	if err != nil {
		return err
	}
	if inputs != currentInputs {
		return fmt.Errorf("wrapper inputs changed during compilation")
	}
	artifact, err := loop.localBuildArtifact(cfg)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(localBuildRecord{Inputs: inputs, Artifact: artifact})
	if err != nil {
		return err
	}
	buildDir, _ := loop.wrapperBuildDir(cfg.Name)
	return filesystem.WriteFileAtomic(filepath.Join(buildDir, localBuildRecordName), raw, 0o644)
}

func (l *ExecutionLoop) localPreparedBuildTime(cfg WrapperRuntimeCfg) time.Time {
	buildDir, _ := l.wrapperBuildDir(cfg.Name)
	record, err := os.Open(filepath.Join(buildDir, localBuildRecordName))
	if err != nil {
		return time.Time{}
	}
	defer record.Close()
	info, err := record.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return time.Time{}
	}
	var saved localBuildRecord
	if err := json.NewDecoder(io.LimitReader(record, 1024)).Decode(&saved); err != nil {
		return time.Time{}
	}
	inputs, err := l.localBuildInputs(cfg)
	if err != nil || inputs != saved.Inputs {
		return time.Time{}
	}
	artifact, err := l.localBuildArtifact(cfg)
	if err != nil || artifact != saved.Artifact {
		return time.Time{}
	}
	return info.ModTime()
}

func (l *ExecutionLoop) localBuildInputs(cfg WrapperRuntimeCfg) (string, error) {
	sourceDir, _ := l.wrapperSourceDir(cfg.Name)
	digest := sha256.New()
	encode := json.NewEncoder(digest)
	if err := encode.Encode([]any{runtime.GOOS, runtime.GOARCH, l.frame.CtxId, sourceDir, cfg.Build, cfg.Run.Cmd, cfg.Run.Shell}); err != nil {
		return "", err
	}
	for _, root := range append([]string{sourceDir}, wrapperWatchPaths(sourceDir, cfg)...) {
		if err := encode.Encode(root); err != nil {
			return "", err
		}
		err := walkWrapperSources(root, func(path string, entry fs.DirEntry) error {
			if !entry.Type().IsRegular() {
				return fmt.Errorf("unsupported build input %s", path)
			}
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			defer file.Close()
			sum, err := buildFileDigest(file)
			if err != nil {
				return err
			}
			return encode.Encode([]string{path, sum})
		})
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func (l *ExecutionLoop) localBuildArtifact(cfg WrapperRuntimeCfg) (string, error) {
	if cfg.Run.Shell || len(cfg.Run.Cmd) == 0 || !filepath.IsLocal(cfg.Run.Cmd[0]) ||
		!strings.ContainsAny(cfg.Run.Cmd[0], `/\`) {
		return "", fmt.Errorf("a relative executable under the wrapper build directory is required")
	}
	buildDir, _ := l.wrapperBuildDir(cfg.Name)
	root, err := os.OpenRoot(buildDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	executable := ensurePlatformExeExt(cfg.Run.Cmd[0])
	info, err := root.Stat(executable)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0) {
		return "", fmt.Errorf("build output %s is not an executable file", executable)
	}
	file, err := root.Open(executable)
	if err != nil {
		return "", err
	}
	defer file.Close()
	return buildFileDigest(file)
}

func buildFileDigest(file *os.File) (string, error) {
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
