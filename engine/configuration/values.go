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

package configuration

const (
	// context.json
	ValueConfigIntModeServer    = "server"
	ValueConfigIntModeClient    = "client"
	ValueConfigIntModeBoth      = "both"
	ValueConfigStyleDSL         = "dsl"
	ValueConfigStyleCompiled    = "compiled"
	ValueConfigStyleInterpreted = "interpreted"

	// trace level
	ValueConfigTraceLevelIntentions = "intentions"
	ValueConfigTraceLevelExchanges  = "exchanges"
	ValueConfigTraceLevelNormal     = "normal"
	ValueConfigTraceLevelDebug      = "debug"
	ValueConfigTraceLevelUser       = "user"
	// ValueConfigTraceLevelMinimal is kept as a configuration migration alias
	// for intentions. New descriptors must use "intentions".
	ValueConfigTraceLevelMinimal = "minimal"
)
