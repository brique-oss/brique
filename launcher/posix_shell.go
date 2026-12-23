/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// posixShell is a shell that runs the launcher's POSIX scripts on this computer (the image build here: the same
// script as on a Linux destination). macOS and Linux have sh. Windows has none of its own: the sh of Git for Windows
// is taken (next to git.exe, then its usual installation places, then PATH), never the bash.exe of System32, which
// starts WSL, another machine with other paths and another Docker. The environment is what the shell needs: no
// MSYS rewriting of the arguments (/stage, dst=/stage are paths in a container, not on Windows).
type posixShell struct {
	path string
	env  []string
}

var errNoPOSIXShell = errors.New("building on this computer needs a POSIX shell: install Git for Windows (its sh.exe), or build on the destination")

func findPOSIXShell(goos string, getenv func(string) string, exists func(string) bool, lookPath func(string) (string, error)) (posixShell, error) {
	if goos != "windows" {
		path, err := lookPath("sh")
		if err != nil {
			return posixShell{}, errors.New("sh was not found")
		}
		return posixShell{path: path}, nil
	}
	var candidates []string
	if git, err := lookPath("git.exe"); err == nil {
		// …\Git\cmd\git.exe or …\Git\bin\git.exe (or mingw64\bin): sh.exe is in …\Git\bin.
		for directory := windowsDir(git); ; {
			parent := windowsDir(directory)
			if parent == directory {
				break
			}
			if strings.EqualFold(windowsBase(directory), "Git") {
				candidates = append(candidates, directory+`\bin\sh.exe`)
				break
			}
			directory = parent
		}
	}
	for _, root := range []string{"ProgramFiles", "ProgramW6432", "ProgramFiles(x86)", "LOCALAPPDATA"} {
		if base := strings.TrimRight(getenv(root), `\/`); base != "" {
			candidates = append(candidates, base+`\Git\bin\sh.exe`)
			if root == "LOCALAPPDATA" {
				candidates = append(candidates, base+`\Programs\Git\bin\sh.exe`)
			}
		}
	}
	if found, err := lookPath("sh.exe"); err == nil && !isSystem32(found) {
		candidates = append(candidates, found)
	}
	for _, candidate := range candidates {
		if exists(candidate) {
			return posixShell{path: candidate, env: []string{"MSYS_NO_PATHCONV=1", "MSYS2_ARG_CONV_EXCL=*", "CHERE_INVOKING=1"}}, nil
		}
	}
	return posixShell{}, errNoPOSIXShell
}

func localPOSIXShell() (posixShell, error) {
	return findPOSIXShell(runtime.GOOS, os.Getenv, isFile, exec.LookPath)
}

// scriptPath is a path of this computer as the shell reads it: forward slashes on Windows (C:/Users/…), which the
// shell, tar and docker of Git for Windows all accept, where a backslash would be an escape.
func (shell posixShell) scriptPath(path string) string {
	if shell.env == nil {
		return path
	}
	return strings.ReplaceAll(path, `\`, "/")
}

func (shell posixShell) command(ctx context.Context, script string, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, shell.path, append([]string{"-c", script}, args...)...)
	if shell.env != nil {
		command.Env = append(os.Environ(), shell.env...)
	}
	return command
}

func windowsDir(path string) string {
	index := strings.LastIndexAny(path, `\/`)
	if index <= 2 { // C:\ or C:
		return path
	}
	return path[:index]
}

func windowsBase(path string) string {
	return path[strings.LastIndexAny(path, `\/`)+1:]
}

func isSystem32(path string) bool {
	lower := strings.ToLower(strings.ReplaceAll(path, "/", `\`))
	return strings.Contains(lower, `\windows\system32\`) || strings.Contains(lower, `\windowsapps\`)
}
