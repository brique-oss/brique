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
	"slices"
	"strings"
	"testing"

	"brique_engine/engine/configuration"
)

func TestTheWrapperBaseEnvironmentKeepsOnlyWhatARunNeeds(t *testing.T) {
	parent := []string{
		"PATH=/usr/bin", "HOME=/home/a", "LANG=C.UTF-8", "LC_ALL=C", "TZ=UTC", "XDG_CONFIG_HOME=/x", "SystemRoot=C:\\Windows",
		"BRIQUE_WRAPPER_LIB=/lib", "BRIQUE_SECURITY_DIR=/machine", "BRIQUE_WRAPPER_SECRETS={}",
		"OPENAI_API_KEY=sk-x", "AWS_SECRET_ACCESS_KEY=y", "HTTPS_PROXY=http://p", "https_proxy=http://p", "SSL_CERT_FILE=/ca.pem",
		"MY_TOOL_A=1", "MY_TOOL_B=2", "broken", "=x",
	}
	names := func(env []string) []string {
		out := make([]string, 0, len(env))
		for _, entry := range env {
			name, _, _ := strings.Cut(entry, "=")
			out = append(out, name)
		}
		slices.Sort(out)
		return out
	}
	base := []string{"BRIQUE_WRAPPER_LIB", "HOME", "LANG", "LC_ALL", "PATH", "SystemRoot", "TZ", "XDG_CONFIG_HOME"}
	if got := names(wrapperBaseEnv(parent, nil)); !slices.Equal(got, base) {
		t.Fatalf("minimal environment = %v, want %v", got, base)
	}
	withProxy := names(wrapperBaseEnv(parent, []string{"HTTPS_PROXY", "MY_TOOL_*"}))
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "MY_TOOL_A", "MY_TOOL_B"} {
		if !slices.Contains(withProxy, name) {
			t.Errorf("%s was not inherited: %v", name, withProxy)
		}
	}
	for _, name := range []string{"OPENAI_API_KEY", "SSL_CERT_FILE"} {
		if slices.Contains(withProxy, name) {
			t.Errorf("%s was inherited without being named", name)
		}
	}
	// "*" gives back the whole environment, except what is reserved for the engine's secret delivery.
	all := names(wrapperBaseEnv(parent, []string{"*"}))
	for _, name := range []string{"OPENAI_API_KEY", "SSL_CERT_FILE", "MY_TOOL_A"} {
		if !slices.Contains(all, name) {
			t.Errorf("%s missing under '*'", name)
		}
	}
	for _, name := range []string{"BRIQUE_SECURITY_DIR", "BRIQUE_WRAPPER_SECRETS"} {
		if slices.Contains(all, name) {
			t.Errorf("reserved %s reached the wrapper", name)
		}
	}
}

func TestAnInheritEnvEntryThatIsNotANameIsRefused(t *testing.T) {
	if err := checkInheritEnv("w1", []string{"HTTPS_PROXY", "MY_*", "*", "_x"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "A=B", "*X", "A*B", "1A", "A B", "**"} {
		if err := checkInheritEnv("w1", []string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// A real launch: the wrapper sees an exported variable only when it names it in run.inherit_env.
func TestALaunchedWrapperInheritsOnlyTheVariablesItNames(t *testing.T) {
	t.Setenv("MYKEY", "inherited-value")
	for _, c := range []struct {
		inherit []any
		want    string
	}{{nil, "unset"}, {[]any{"MYKEY"}, "inherited-value"}, {[]any{"my*"}, "inherited-value"}, {[]any{"*"}, "inherited-value"}} {
		cfg := secretWrapperCfg(0, map[string]any{}, nil)
		out := t.TempDir() + "/out"
		run := cfg[configuration.KeyWrappers].([]any)[0].(map[string]any)[configuration.KeyWrpRun].(map[string]any)
		run[configuration.KeyWrpEnv] = map[string]any{"OUT": out}
		if c.inherit != nil {
			run[configuration.KeyWrpInheritEnv] = c.inherit
		}
		l, _, _ := newProcTestLoop(t, cfg)
		spawnTracked(t, l, true)
		if got := readWhenWritten(t, out); got != c.want {
			t.Errorf("inherit_env %v: the wrapper saw %q, want %q", c.inherit, got, c.want)
		}
	}
}
