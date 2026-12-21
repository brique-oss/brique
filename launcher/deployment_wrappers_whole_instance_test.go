/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A Wrapper is built and run against its instance as it is on the owner's computer: the build receives the whole
// instance, and a Python Wrapper finds its Context tree (sub-Contexts, descriptors, schemas) around its code, as an
// agentic Wrapper reading the schemas of its sub-Contexts expects.
func TestADeployedWrapperSeesTheWholeInstance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the preparation runs in the Linux builder image")
	}
	instance, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// The build fails unless the sub-Context's schema and a file of another Context are where they are locally.
	build := `test -f "$BRIQUE_CTX_DIR/continuity/schema/message.json" && test -f "$BRIQUE_CTX_DIR/../other/matter/note.json" && ` +
		`mkdir -p "$BRIQUE_WRAPPER_BUILD_DIR" && printf '#!/bin/sh\n' > "$BRIQUE_WRAPPER_BUILD_DIR/demo_bin" && chmod +x "$BRIQUE_WRAPPER_BUILD_DIR/demo_bin"`
	for name, content := range map[string]string{
		"root/context.json": `{"brique":{"children_list":["agentic","other"]}}`,
		"root/agentic/context.json": `{"brique":{"children_list":["continuity"],"engine_config":{"execution":{"wrappers":[` +
			`{"wrapper_name":"native","mode":"compiled","run":{"cmd":["./demo_bin"]},"build":{"cmd":["/bin/sh","-c",` + jsonString(build) + `]}},` +
			`{"wrapper_name":"script","mode":"interpreted","run":{"cmd":["python3","main.py"]}}]}}}}`,
		"root/agentic/code/native/main.c":                   "int main(void) { return 0; }\n",
		"root/agentic/code/script/main.py":                  "pass\n",
		"root/agentic/schema/state.json":                    `{}`,
		"root/agentic/continuity/context.json":              `{}`,
		"root/agentic/continuity/schema/message.json":       `{}`,
		"root/agentic/continuity/capacity/materialize.json": `{}`,
		"root/other/context.json":                           `{}`,
		"root/other/matter/note.json":                       `{}`,
	} {
		file := filepath.Join(instance, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var artifacts string
	_, artifacts, err = PrepareDeploymentWrappersHere(t.Context(), filepath.Join(instance, "root"), "linux/arm64", t.TempDir(), nil)
	if err != nil {
		t.Fatalf("the build did not see the whole instance: %v", err)
	}
	for _, name := range []string{
		"python/root/agentic/code/script/main.py",
		"python/root/agentic/schema/state.json",
		"python/root/agentic/continuity/context.json",
		"python/root/agentic/continuity/schema/message.json",
		"python/root/agentic/continuity/capacity/materialize.json",
		"python/root/other/matter/note.json",
	} {
		if _, err := os.Stat(filepath.Join(artifacts, filepath.FromSlash(name))); err != nil {
			t.Errorf("the Python Wrapper does not find %s: %v", name, err)
		}
	}
}
