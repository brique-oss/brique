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

package launcher

import "testing"

// A pull that found the checkout current is known by the result line brique-git ends
// with, not by the sentence it writes for people.
func TestARemotePullIsCurrentOnlyByItsResultLine(t *testing.T) {
	for out, want := range map[string]bool{
		`{"kind":"pull","result":"current"}`:                                                       true,
		"Checking the candidate\n{\"kind\":\"pull\",\"result\":\"current\"}":                       true,
		"Checkout already matches the declared branch.":                                            false,
		`{"kind":"pull","before":"aaaa","after":"bbbb","ui_changed":false,"policy_changed":false}`: false,
		"": false,
	} {
		if got := remotePullIsCurrent(out); got != want {
			t.Errorf("remotePullIsCurrent(%q) = %v, want %v", out, got, want)
		}
	}
}
