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
	// context loop
	KeyContextName   = "ctx_name"
	KeyEngineVersion = "engine_version"
	KeyCxtExtName    = "ctx_ext_name"
	KeyEngineCfg     = "engine_config"
	KeyChildList     = "children_list"
	KeyCtxVersion    = "ctx_version"

	// comm loop
	KeyInterfaces            = "interfaces"
	KeyIngressBuffer         = "ingress_buffer"
	KeyEgressBuffer          = "egress_buffer"
	KeyEgressWaitMs          = "egress_wait_ms"
	KeyExternalCallSilenceMs = "external_call_silence_ms"
	KeyIntName               = "name"
	KeyIntType               = "type"
	KeyIntDriver             = "driver"
	KeyIntConfig             = "config"
	KeyWrapBound             = "wrapper_boundary"
	KeyIntHTTPMode           = "mode"
	KeyIntIngressEnabled     = "ingress_enabled"
	KeyIntEgressEnabled      = "egress_enabled"
	KeyIntAddr               = "addr"
	KeyIntPath               = "path"
	KeyIntRdLim              = "read_limit"
	KeyIntAddressRate        = "address_rate"
	KeyIntTrustedProxy       = "trusted_proxy"
	KeyIntRqTO               = "request_timeout_ms"
	KeyIntWrTO               = "write_timeout_ms"
	KeyIntRdTO               = "read_timeout_ms"
	KeyIntIdleTO             = "idle_timeout_ms"
	KeyIntTargets            = "targets"
	KeyIntPingInter          = "ping_interval_ms"
	KeyIntIngressWait        = "ingress_wait_ms"
	KeyIntWrapperAuth        = "wrapper_auth"
	KeyIntAnyOri             = "allow_any_origin"
	KeyIntAllowedHosts       = "allowed_hosts"
	KeyIntAllowedOri         = "allowed_origins"
	KeyIntWS                 = "ws"
	KeyIntHTTP               = "http"
	KeyIntHTTPS              = "https"
	KeyTLSCertFile           = "tls_cert_file"
	KeyTLSKeyFile            = "tls_key_file"
	KeyTLSCAFile             = "tls_ca_file"
	KeyTLSInsecureSkipVerify = "tls_insecure_skip_verify"
	KeyTLSServerName         = "tls_server_name"
	KeyBrowserWSS            = "browser_wss"
	KeyBrowserWSSEnabled     = "enabled"
	KeyBrowserWSSEndpoint    = "endpoint_name"
	KeyBrowserWSSURL         = "endpoint_url"
	KeyBrowserWSSUIOrigins   = "ui_origins"
	KeyBrowserBridge         = "browser_bridge"
	KeyBrowserBridgeEnabled  = "enabled"
	KeyBrowserAllowPublic    = "allow_public_internet"
	KeyBrowserAllowLoopback  = "allow_cleartext_loopback"
	KeyBrowserAllowedPrefix  = "allowed_prefixes"
	KeyBrowserMaxAddresses   = "max_addresses"
	KeyBrowserOpenTimeoutMS  = "open_timeout_ms"
	KeyScatter               = "scattered"
	KeyScatterMaxItems       = "scattered_max_items"
	KeyScatterAllowed        = "scattered_allowed"

	// matter loop
	KeyMatterInlineMaxBytes         = "inline_max_bytes"
	KeyMatterMaxUploadBytes         = "max_upload_bytes"
	KeyMatterLeaseTTLms             = "lease_ttl_ms"
	KeyMatterMaxHandlers            = "max_handlers"
	KeyMatterPublicURL              = "public_url"
	KeyMatterLeaseListen            = "lease_listen"
	KeyMatterMaxTransfers           = "lease_max_transfers"
	KeyMatterLeaseMaxLifeMS         = "lease_max_life_ms"
	KeyMatterReadIdleMS             = "lease_read_idle_ms"
	KeyMatterMinFreeDiskMiB         = "min_free_disk_mib"
	KeyMatterOutboxTTLHours         = "outbox_ttl_hours"
	KeyMatterHeavyPerSecond         = "heavy_per_second"
	KeyMatterHeavyBurst             = "heavy_burst"
	KeyMatterOwnerBytesBurstMiB     = "owner_bytes_burst_mib"
	KeyMatterOwnerBytesPerMinuteMiB = "owner_bytes_per_minute_mib"
	KeyMatterDurableWrites          = "durable_writes"

	// execution loop
	KeyWrappers             = "wrappers"
	KeyWrpName              = "wrapper_name"
	KeyWrpMode              = "mode"
	KeyWrpReadyTO           = "ready_timeout_ms"
	KeyWrpStopTO            = "stop_timeout_ms"
	KeyWrpSourceCheckMs     = "source_check_interval_ms"
	KeyWrpBuild             = "build"
	KeyWrpShell             = "shell"
	KeyWrpTO                = "timeout_ms"
	KeyWrpArti              = "artifact"
	KeyWrpArtiKind          = "artifact_kind"
	KeyWrpWatch             = "watch"
	KeyWrpCmd               = "cmd"
	KeyWrpRun               = "run"
	KeyWrpEnv               = "env"
	KeyWrpSecrets           = "secrets"
	KeyWrpSecretPrefix      = "secret_prefix"
	KeyWrpSecretName        = "name"
	KeyWrpSecretEnv         = "env"
	KeyWrpSecretOptional    = "optional"
	KeyWrpStore             = "store"
	KeyWrpInheritEnv        = "inherit_env"
	KeyWrpEnvName           = "env_name"
	KeyWrpLog               = "log"
	KeyWrpLogEnabled        = "enabled"
	KeyWrpLogMaxBytes       = "max_bytes"
	KeyExecDefaultTimeoutMs = "default_invoke_timeout_ms"
	KeyExecMaxJobs          = "max_concurrent_jobs"
	KeyCapName              = "cap_name"
	KeyCapRelCtx            = "rel_ctx"
	KeyCapWrp               = "wrapper"
	KeyCapLang              = "lang"
	KeyCapKind              = "kind"
	// KeyCapMaxDurationS is the longest run of a capacity, in seconds (1 to 172800); absent: the default of 2 min.
	KeyCapMaxDurationS = "max_duration_s"

	// trace loop
	KeyTraceEnabled  = "enabled"
	KeyTraceLevel    = "level"
	KeyTracePayloads = "payloads"
	KeyTraceInCap    = "inchan_capacity"
	KeyTraceRingCap  = "ring_capacity"
	KeyTraceFlushN   = "flush_every_n"
	KeyTraceFlushInt = "flush_every_interval"
	KeyTraceSegMax   = "segment_max_bytes"
	KeyTraceMaxSegs  = "max_segments"
	KeyTraceMaxTotal = "max_total_bytes"

	// Reflexive projection auto-sync (root only; 0 disables).
	KeyProjectionSyncIntervalMs   = "projection_sync_interval_ms"
	KeyProjectionVerifyIntervalMs = "projection_verify_interval_ms"
	KeyProjectionSyncOnEdit       = "projection_sync_on_edit"
	KeyDepth                      = "depth"
	KeyMaxPerPath                 = "max_per_path"
)
