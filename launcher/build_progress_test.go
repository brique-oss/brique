/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestImageBuildAnnouncementsAreReportedAsTheyArrive(t *testing.T) {
	t.Run("marked lines are reported, others kept for the error", func(t *testing.T) {
		var reported []string
		output := buildProgressOutput{kept: deploymentOutput{limit: 1 << 10}, report: func(text string) { reported = append(reported, text) }}
		for _, chunk := range []string{"compiling crate\n" + buildProgressPrefix + "Wrapper 1/2 ", "· /root/a (compile)\r\n",
			buildProgressPrefix + "  bad\x1b[31m text  \n", buildProgressPrefix + strings.Repeat("x", 200) + "\n", "last error line"} {
			if _, err := output.Write([]byte(chunk)); err != nil {
				t.Fatal(err)
			}
		}
		output.flush()
		want := []string{"Wrapper 1/2 · /root/a (compile)", "bad [31m text", strings.Repeat("x", maxBuildProgressText) + "…"}
		if !slices.Equal(reported, want) {
			t.Fatalf("reported %q, want %q", reported, want)
		}
		if kept := string(output.kept.bytes); kept != "compiling crate\nlast error line" {
			t.Fatalf("kept %q", kept)
		}
	})

	t.Run("a failing command reports its steps and keeps its message", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("shell fixture")
		}
		var reported []string
		script := "set -eu\n" + buildProgressScript + "progress 'Preparing the builder image'\necho 'cargo: error' >&2\nexit 3\n"
		_, err := commandOutputReporting(exec.Command("sh", "-c", script), func(text string) { reported = append(reported, text) })
		if err == nil || !strings.Contains(err.Error(), "cargo: error") || strings.Contains(err.Error(), buildProgressPrefix) {
			t.Fatalf("error %v", err)
		}
		if !slices.Equal(reported, []string{"Preparing the builder image"}) {
			t.Fatalf("reported %q", reported)
		}
	})

	t.Run("the build scripts define progress before using it", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("shell fixture")
		}
		for name, script := range map[string]string{"build": buildDeploymentImage, "rebuild": rebuildRuntimeImage} {
			if output, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
				t.Fatalf("%s script: %v %s", name, err, output)
			}
			defined, used := strings.Index(script, "progress() {"), strings.Index(script, "\nprogress '")
			if defined < 0 || used < 0 || defined > used {
				t.Fatalf("%s script: progress defined at %d, used at %d", name, defined, used)
			}
		}
	})

	t.Run("each Wrapper is announced with its rank", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Linux builder shell fixture")
		}
		instance, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		build := `printf '#!/bin/sh\n' > "$BRIQUE_WRAPPER_BUILD_DIR/demo_bin" && chmod +x "$BRIQUE_WRAPPER_BUILD_DIR/demo_bin"`
		for name, content := range map[string]string{
			"root/context.json": `{"brique":{"engine_config":{"execution":{"wrappers":[` +
				`{"wrapper_name":"native","mode":"compiled","run":{"cmd":["./demo_bin"]},"build":{"cmd":["/bin/sh","-c",` + jsonString(build) + `]}},` +
				`{"wrapper_name":"script","mode":"interpreted","run":{"cmd":["python3","main.py"],"env_name":"demo"}}]}}}}`,
			"root/code/native/main.c":    "int main(void) { return 0; }\n",
			"root/code/script/main.py":   "pass\n",
			"envs/demo/environment.json": `{"prepare":{"type":"python-venv","requirements":"requirements.txt"}}`,
			"envs/demo/requirements.txt": "dependency\n",
		} {
			file := filepath.Join(instance, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		bin := t.TempDir()
		// Stand in for pip, without the network.
		if err := os.WriteFile(filepath.Join(bin, "python3"), []byte("#!/bin/sh\nset -eu\nwhile [ \"$#\" -gt 0 ]; do case \"$1\" in --target) mkdir -p \"$2\"; shift;; esac; shift; done\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		var reported []string
		if _, _, err := PrepareDeploymentWrappersHere(t.Context(), filepath.Join(instance, "root"), "linux/arm64", t.TempDir(),
			func(text string) { reported = append(reported, text) }); err != nil {
			t.Fatal(err)
		}
		want := []string{"Wrapper 1/2 · /root/native (compile)", "Wrapper 2/2 · /root/script (Python requirements of demo)"}
		if !slices.Equal(reported, want) {
			t.Fatalf("reported %q, want %q", reported, want)
		}
	})

	t.Run("a new step starts its clock, the same step keeps it", func(t *testing.T) {
		var job deployJob
		job.advance("Building the image · Wrapper 1/2")
		first := job.StepSince
		if first.IsZero() {
			t.Fatal("no start time")
		}
		time.Sleep(2 * time.Millisecond)
		job.advance("Building the image · Wrapper 1/2")
		if !job.StepSince.Equal(first) {
			t.Fatal("the same step restarted its clock")
		}
		job.advance("Building the image · Wrapper 2/2")
		if !job.StepSince.After(first) {
			t.Fatal("a new step kept the previous clock")
		}
	})
}

func jsonString(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
}
