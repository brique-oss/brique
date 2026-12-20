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
	"fmt"
	"regexp"
	"strings"
)

// A wrapper launched from the instance (not prepared) starts from a minimal environment: what a program needs to
// run on this machine (the search path, the home folder, the account, the temporary folder, the language and the
// time zone, the system variables Windows needs) and the engine's own BRIQUE_* settings. Everything else the
// engine inherited (an API key exported in the shell, a proxy, a certificate bundle) stays out unless the wrapper
// asks for it by name in run.inherit_env. A secret reaches a wrapper only through its declaration and the policy
// (execution_wrapper_secrets.go). A prepared wrapper keeps its own fixed environment; a build keeps the inherited
// one, because toolchains read many variables of their own.

// wrapperBaseVariables are kept from the engine's environment for every wrapper. Names are compared in upper case,
// as Windows does.
var wrapperBaseVariables = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true,
	"TMPDIR": true, "TEMP": true, "TMP": true, "LANG": true, "LANGUAGE": true, "TZ": true,
	// Windows
	"SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true, "COMSPEC": true, "PATHEXT": true, "OS": true,
	"USERPROFILE": true, "USERNAME": true, "HOMEDRIVE": true, "HOMEPATH": true, "APPDATA": true, "LOCALAPPDATA": true,
	"PROGRAMDATA": true, "PROGRAMFILES": true, "PROGRAMFILES(X86)": true, "COMMONPROGRAMFILES": true,
	"NUMBER_OF_PROCESSORS": true, "PROCESSOR_ARCHITECTURE": true,
}

// wrapperBasePrefixes are kept too: the locale categories, the user folders of the XDG convention, and the
// engine's own settings (the reserved ones are removed after, see withoutMachineDirectory).
var wrapperBasePrefixes = []string{"LC_", "XDG_", "BRIQUE_"}

// inheritedVariableName is one entry of run.inherit_env: a variable name, or a prefix ending with "*". "*" alone
// gives back the whole environment, as before this rule.
var inheritedVariableName = regexp.MustCompile(`^(\*|[A-Za-z_][A-Za-z0-9_]*\*?)$`)

// engineSetVariables are what the engine itself gives a wrapper: where it runs, how it reaches the engine (with
// the launch secret), its folders, its capacities' bounds. run.env cannot replace them (review C-06): a wrapper
// would connect elsewhere or not at all, without a clear message. BRIQUE_SECURITY_DIR (the machine directory)
// never reaches a wrapper (SECURITY §8.7). Names are compared in upper case, as Windows does. The BRIQUE_*
// settings the wrapper libraries read (BRIQUE_MAX_CONCURRENCY, BRIQUE_CALL_SILENCE_MS…) stay free.
var engineSetVariables = map[string]bool{
	"BRIQUE_CTX_DIR": true, "BRIQUE_CTX_ID": true, "BRIQUE_WS_ADDR": true, "BRIQUE_WS_URL": true,
	"BRIQUE_WRAPPER_SRC_DIR": true, "BRIQUE_WRAPPER_BUILD_DIR": true, "BRIQUE_WORKDIR": true,
	"BRIQUE_WRAPPER_SECRETS": true, "BRIQUE_WRAPPER_STORE": true, "BRIQUE_SECURITY_DIR": true,
	envCapacityDurations: true,
}

// checkRunEnv refuses a run.env that names a variable the engine sets. BRIQUE_WRAPPER_NAME may be repeated with
// the wrapper's own name (many descriptors do), never changed.
func checkRunEnv(wrapper string, env map[string]string) error {
	for name, value := range env {
		upper := strings.ToUpper(name)
		if engineSetVariables[upper] {
			return fmt.Errorf("wrapper %s: run.env: %s is set by the engine and cannot be given here", wrapper, name)
		}
		if upper == "BRIQUE_WRAPPER_NAME" && value != wrapper {
			return fmt.Errorf("wrapper %s: run.env: BRIQUE_WRAPPER_NAME is set by the engine to the wrapper's name", wrapper)
		}
	}
	return nil
}

// checkInheritEnv refuses an entry of run.inherit_env that is not a variable name or a prefix.
func checkInheritEnv(wrapper string, names []string) error {
	for _, name := range names {
		if !inheritedVariableName.MatchString(name) {
			return fmt.Errorf("wrapper %s: run.inherit_env: %q is not a variable name or a prefix ending with '*'", wrapper, name)
		}
	}
	return nil
}

// wrapperBaseEnv keeps from parent the variables every wrapper gets and those inherit names (case is ignored), then
// removes the values reserved for the engine's secret delivery.
func wrapperBaseEnv(parent []string, inherit []string) []string {
	out := make([]string, 0, len(parent))
	for _, entry := range parent {
		name, _, found := strings.Cut(entry, "=")
		if !found || name == "" {
			continue
		}
		if wrapperBaseVariable(name) || inheritedVariable(name, inherit) {
			out = append(out, entry)
		}
	}
	return withoutMachineDirectory(out)
}

func wrapperBaseVariable(name string) bool {
	upper := strings.ToUpper(name)
	if wrapperBaseVariables[upper] {
		return true
	}
	for _, prefix := range wrapperBasePrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

func inheritedVariable(name string, inherit []string) bool {
	upper := strings.ToUpper(name)
	for _, entry := range inherit {
		entry = strings.ToUpper(entry)
		if prefix, ok := strings.CutSuffix(entry, "*"); ok {
			if strings.HasPrefix(upper, prefix) {
				return true
			}
		} else if upper == entry {
			return true
		}
	}
	return false
}
