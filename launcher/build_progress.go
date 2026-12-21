/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"unicode"
)

// An image build runs as one long command, on the destination or on this computer. To show what it is doing, the build
// script and deployment prepare-wrappers write, on standard error, lines that start with buildProgressPrefix; the
// launcher reports each as the job's current step while it reads the rest for the error message.
const buildProgressPrefix = "brique-build-progress: "

const maxBuildProgressText = 160

// BuildProgressLine is the line that announces text during an image build.
func BuildProgressLine(text string) string {
	return buildProgressPrefix + text + "\n"
}

// buildProgressOutput is the standard error of an image build: a marked line is reported as it arrives, any other is
// kept, bounded, for the error message, as commandOutput keeps it.
type buildProgressOutput struct {
	kept   deploymentOutput
	line   []byte
	report func(string)
}

func (output *buildProgressOutput) Write(value []byte) (int, error) {
	rest := value
	for len(rest) != 0 {
		end := bytes.IndexByte(rest, '\n')
		if end < 0 {
			output.line = append(output.line, rest...)
			// A line without its end yet that is already longer than any announcement is no announcement.
			if len(output.line) > len(buildProgressPrefix)+4*maxBuildProgressText {
				output.kept.Write(output.line)
				output.line = output.line[:0]
			}
			break
		}
		output.line = append(output.line, rest[:end+1]...)
		output.handle()
		rest = rest[end+1:]
	}
	return len(value), nil
}

// flush handles a last line that ended without a newline.
func (output *buildProgressOutput) flush() {
	if len(output.line) != 0 {
		output.handle()
	}
}

func (output *buildProgressOutput) handle() {
	text, marked := strings.CutPrefix(strings.TrimRight(string(output.line), "\r\n"), buildProgressPrefix)
	if !marked {
		output.kept.Write(output.line)
	} else if text = cleanBuildProgress(text); text != "" && output.report != nil {
		output.report(text)
	}
	output.line = output.line[:0]
}

// cleanBuildProgress keeps an announcement to one short line of printable text: it comes from the build, on another
// machine, and is shown as the job's step.
func cleanBuildProgress(text string) string {
	var result strings.Builder
	count := 0
	for _, r := range strings.TrimSpace(text) {
		if count == maxBuildProgressText {
			result.WriteString("…")
			break
		}
		if !unicode.IsPrint(r) {
			r = ' '
		}
		result.WriteRune(r)
		count++
	}
	return result.String()
}

// commandOutputReporting is commandOutput for an image build: it reports the announcements of cmd as they arrive.
func commandOutputReporting(cmd *exec.Cmd, report func(string)) ([]byte, error) {
	stdout := deploymentOutput{limit: maxRuntimeManifest + 128}
	stderr := buildProgressOutput{kept: deploymentOutput{limit: 64 << 10}, report: report}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	stderr.flush()
	if err != nil {
		detail := strings.TrimSpace(string(stderr.kept.bytes))
		if detail == "" {
			detail = strings.TrimSpace(string(stdout.bytes))
		}
		if detail == "" {
			return nil, err
		}
		return nil, fmt.Errorf("%s: %w", detail, err)
	}
	return stdout.bytes, nil
}

// sshScriptReporting is sshScript for an image build on the destination: see commandOutputReporting.
func sshScriptReporting(ctx context.Context, target deploymentTarget, report func(string), script string, args ...string) ([]byte, error) {
	cmd, err := sshCommand(ctx, target, nil, script, args...)
	if err != nil {
		return nil, err
	}
	return commandOutputReporting(cmd, report)
}

// buildProgressScript defines progress in a build script: it announces its argument on standard error.
const buildProgressScript = `progress() { printf '` + buildProgressPrefix + `%s\n' "$*" >&2; }
`
