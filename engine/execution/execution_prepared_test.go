//go:build !windows

/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
)

type preparedTestRegistry struct {
	junction.ContextCommInRegistry
	inventory *deployment.Prepared
}

func (r preparedTestRegistry) PreparedWrappers() *deployment.Prepared { return r.inventory }

func TestPreparedWrapperStartsWithoutBuildAndRejectsChangedDefinitions(t *testing.T) {
	for _, mode := range []string{"compiled", "interpreted"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("UNSEALED_TEST_VARIABLE", "present in parent")
			definition := map[string]any{
				configuration.KeyWrpName:    "w1",
				configuration.KeyWrpMode:    mode,
				configuration.KeyWrpReadyTO: 5000,
				configuration.KeyWrpBuild: map[string]any{
					configuration.KeyWrpCmd: []any{"/no/development/compiler"},
				},
				configuration.KeyWrpRun: map[string]any{
					configuration.KeyWrpCmd: []any{"/no/development/wrapper"},
				},
			}
			digest, err := deployment.DefinitionDigest(definition)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			executable := []byte("#!/bin/sh\nprintf '%s|%s' \"$PWD\" \"${UNSEALED_TEST_VARIABLE-unset}\" > \"$BRIQUE_WORKDIR/launched\"\nexec /bin/sleep 20\n")
			command := []string{deployment.WrapperImageRoot + "/wrapper"}
			files := []deployment.File{{Path: "wrapper", Size: int64(len(executable)), Digest: deployment.Digest(executable)}}
			if mode == "interpreted" {
				command = []string{deployment.WrapperImageRoot + "/interpreter", deployment.WrapperImageRoot + "/wrapper"}
				sh := []byte("#!/bin/sh\nexec /bin/sh \"$@\"\n")
				if err := os.WriteFile(filepath.Join(dir, "interpreter"), sh, 0755); err != nil {
					t.Fatal(err)
				}
				files = append([]deployment.File{{Path: "interpreter", Size: int64(len(sh)), Digest: deployment.Digest(sh)}}, files...)
			}
			if err := os.WriteFile(filepath.Join(dir, "wrapper"), executable, 0755); err != nil {
				t.Fatal(err)
			}
			manifest := deployment.WrapperManifest{
				Format: deployment.WrapperFormat, Version: deployment.Version, Platform: "linux/arm64",
				Files: files, Wrappers: []deployment.Wrapper{{
					Name: "w1", Context: "/root", Mode: mode, Command: command, DefinitionDigest: digest,
					Bindings: []deployment.Binding{{Context: "/root", Capacity: "example.call"}},
				}},
			}
			raw, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			inventory, err := deployment.ReadPrepared(bytes.NewReader(raw), deployment.Digest(raw), manifest.Platform, dir)
			if err != nil {
				t.Fatal(err)
			}
			base, output, _ := newExecutionLoopHarness(nil)
			base.frame.ContextDir = t.TempDir()
			base.frame.CtxId = "/root"
			base.frame.CtxCommReg = preparedTestRegistry{base.frame.CtxCommReg, inventory}
			cfg := map[string]any{configuration.KeyWrappers: []any{definition}}
			loop, err := NewContextExecutionLoop(base.frame, cfg)
			if err != nil {
				t.Fatal(err)
			}
			st := loop.frame.Wrappers["w1"]
			t.Cleanup(func() {
				st.Lock()
				pid := st.PID
				st.Unlock()
				loop.killWrapperProc("w1", pid)
			})
			intent := circulation.Intention{IntentionID: "prepared", To: circulation.Address{Cap: "example.call"}}
			loop.capCache["example.call"] = CapEntry{CapName: "example.call", Kind: mode, Wrapper: "w1"}
			if _, _, refused := loop.resolveIn(intent); refused {
				t.Fatal("declared binding was refused")
			}
			dsl := intent
			dsl.To.Cap = "example.dsl"
			loop.capCache[dsl.To.Cap] = CapEntry{CapName: dsl.To.Cap, Kind: "dsl"}
			if _, _, refused := loop.resolveIn(dsl); refused {
				t.Fatal("a declarative composition was refused in prepared mode")
			}
			intent.To.Cap = "other.call"
			loop.capCache["other.call"] = CapEntry{CapName: "other.call", Kind: mode, Wrapper: "w1"}
			if _, _, refused := loop.resolveIn(intent); !refused {
				t.Fatal("undeclared binding was accepted")
			}
			_ = recvExecMsg(t, output, "prepared binding refusal")
			result := make(chan bool, 1)
			go func() { result <- loop.ensureWrapperReady("w1", intent) }()
			work, _ := loop.wrapperWorkDir("w1")
			var data []byte
			waitProc(t, 3*time.Second, func() bool {
				data, _ = os.ReadFile(filepath.Join(work, "launched"))
				return len(data) > 0
			}, "prepared wrapper marker")
			st.Lock()
			st.Ready = true
			if ready := st.GetReadyCh(); ready != nil {
				close(ready)
				st.ResetReadyCh()
			}
			built := st.BuiltAt
			st.Unlock()
			if failed := <-result; failed || !built.IsZero() || !strings.HasSuffix(string(data), "|unset") {
				t.Fatalf("prepared launch: failed=%v built=%v marker=%q", failed, built, data)
			}
			if _, err := os.Stat(filepath.Join(base.frame.ContextDir, "build")); !os.IsNotExist(err) {
				t.Fatalf("unexpected development build path: %v", err)
			}
			run := definition[configuration.KeyWrpRun].(map[string]any)
			run[configuration.KeyWrpCmd] = []any{"/another/wrapper"}
			if _, err := NewContextExecutionLoop(base.frame, cfg); err == nil {
				t.Fatal("new Context accepted a changed launch definition")
			}
		})
	}
}
