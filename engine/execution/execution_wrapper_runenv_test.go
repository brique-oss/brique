//go:build !windows

/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package execution

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Review C-06: run.env cannot replace what the engine gives a wrapper (its folders, its address and launch
// secret, the machine directory). Such a wrapper is not started at all.
func TestRunEnvCannotReplaceAVariableTheEngineSets(t *testing.T) {
	for _, name := range []string{"BRIQUE_SECURITY_DIR", "BRIQUE_CTX_DIR", "BRIQUE_WS_URL", "brique_workdir", "BRIQUE_CAPACITY_MAX_DURATION_MS"} {
		t.Run(name, func(t *testing.T) {
			l, _, _, out := secretsLoop(t, 0, nil, activeSecretsRuntime(t, nil))
			cfg, _ := l.getWrapperCfg("w1")
			cfg.Run.Env = map[string]string{"OUT": out, name: "/elsewhere"}
			pid, err := l.startWrapperProcess(cfg)
			if err == nil || pid != 0 {
				t.Fatalf("run.env replaced %s: pid=%d err=%v", name, pid, err)
			}
			if _, statErr := os.Stat(out); statErr == nil {
				t.Fatal("a process ran although run.env was refused")
			}
		})
	}
}

func TestRunEnvKeepsTheWrapperSettingsAndItsOwnName(t *testing.T) {
	env := map[string]string{"BRIQUE_WRAPPER_NAME": "w1", "BRIQUE_MAX_CONCURRENCY": "4", "BRIQUE_CALL_SILENCE_MS": "20000", "MY_SETTING": "x"}
	if err := checkRunEnv("w1", env); err != nil {
		t.Fatalf("an ordinary run.env was refused: %v", err)
	}
	if err := checkRunEnv("w1", map[string]string{"BRIQUE_WRAPPER_NAME": "other"}); err == nil {
		t.Fatal("run.env renamed the wrapper")
	}
}

// Review C-07: a launched wrapper that prints a secret it was given never has it written to its log, so the tail
// that reaches a caller in an error cannot carry it either.
func TestAWrapperLogNeverHoldsTheSecretsOfItsLaunch(t *testing.T) {
	l, _, machine, _ := secretsLoop(t, 0, []any{need("anthropic", "MYKEY")}, activeSecretsRuntime(t, grantW1("anthropic")))
	storeSecret(t, machine, "anthropic", secretTestValue)
	cfg, _ := l.getWrapperCfg("w1")
	cfg.Run.Cmd = []string{"sh", "-c", `echo "config: key=$MYKEY url=https://x/?k=$MYKEY"; exit 3`}
	cfg.Run.Log = WrapperLogCfg{Enabled: true}
	if _, err := l.startWrapperProcess(cfg); err != nil {
		t.Fatal(err)
	}
	workDir, _ := l.wrapperWorkDir("w1")
	logPath := filepath.Join(workDir, wrapperLogFileName)
	var data []byte
	waitProc(t, 5*time.Second, func() bool {
		data, _ = os.ReadFile(logPath)
		return strings.Contains(string(data), "\nconfig:")
	}, "the wrapper to write its output")
	if strings.Contains(string(data), secretTestValue) {
		t.Fatalf("the log holds the secret: %q", data)
	}
	if !strings.Contains(string(data), "key=<redacted>") {
		t.Fatalf("the masked line is missing: %q", data)
	}
}

func TestAShortValueIsNotMasked(t *testing.T) {
	dir := t.TempDir()
	log, err := openWrapperLog(dir, WrapperLogCfg{Enabled: true}, "abc", "a-long-secret-value")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = log.Write([]byte("abc and a-long-secret-value\n"))
	if tail := log.Tail(); tail != "abc and <redacted>" {
		t.Fatalf("tail %q", tail)
	}
	log.Close()
}
