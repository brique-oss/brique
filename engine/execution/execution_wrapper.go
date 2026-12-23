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
	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
	"brique_engine/platform/python"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ensureWrapperReady
//
// Functional role (Brique DSL):
// - >sequence:
//   - resolve wrapper config and wrapper runtime state
//   - fail fast on missing config, invalid mode, or prior readiness failure
//   - decide whether build, start, or wait is required
//   - for compiled wrappers: run build once when needed
//   - start wrapper process when not running
//   - wait for ready signal or timeout/stop
//   - emit traced error responses on build/start/readiness failure
//
//
// Expected Message Fields:
// - intention fields consumed directly or indirectly:
//   - `intention`
//   - `intention.intentionid`
//   - `intention.correlation.parent_intention_id`
//   - `intention.correlation.root_intention_id`
//   - `intention.from`
//   - `intention.to`
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none directly from this function.
// - On error:
//   - response.intentionid via `errorResp`.
//   - response.to via `errorResp`.
//   - response.from via `errorResp`.
//   - response.status via `errorResp`.
//   - response.error.origin via `errorResp`.
//   - response.error.code via `errorResp`.
//   - response.error.message via `errorResp`.
//   - response.error.details via `errorResp`.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - `circulation.KeyReason`
//   - `mode`
//
// Produced Trace:
// - Valid:
//   - emits wrapper lifecycle traces for build/start/wait progress when those phases are entered.
// - On error:
//   - emits wrapper lifecycle traces up to the failing phase and family-error traces for readiness/build/start failures.
//
// Produced Outbound Message:
// - Valid:
//   - emits wrapper lifecycle trace messages during build/start/wait orchestration.
// - On error:
//   - emits one wrapper readiness error response to Comm plus the associated trace traffic.
//
// State/Storage Effects:
// - reads and mutates wrapper runtime state in the shared frame.
// - may build and start wrapper processes.
// - may wait on the wrapper ready channel.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - wrapper string, in circulation.Intention.
//
//
// Outputs:
// - returns bool.
//
//
// Contract:
// - Returns `false` only when wrapper is ready to use; all failure paths emit an error response before returning `true`.
// - A build/start failure records readiness failure in wrapper state and unblocks current waiters best effort.
// - A call is told ready only when the process runs and is ready: a start ended by wrapper.stop or restart refuses,
//   reason wrapper_stopped, the call that started it and every call that waited for it.
// - Already-ready wrappers return immediately without rebuilding or restarting.

func (l *ExecutionLoop) ensureWrapperReady(wrapper string, in circulation.Intention) bool {
	// A build or a start may last minutes: the caller hears a `running` every heartbeatPeriod meanwhile, as it would
	// from the capacity itself (wrapper/Wrapper.md §9.1). A wrapper that is ready answers before the first one.
	defer l.runningHeartbeat(in, nil)()
	r, abort := l.newWrapperReadiness(wrapper, in)
	if abort {
		return true
	}
	// The state mutex is taken and released several times around long operations
	// (build, start, waits), so one deferred Unlock cannot cover it. Whatever is
	// held when the function ends, by return or by panic, is released: a mutex
	// left taken would block every later call for this wrapper.
	defer r.releaseLock()
	r.lock()
	if done, abort := r.decide(); done {
		return abort
	}
	if r.needBuildNow() {
		if abort := r.build(); abort {
			return true
		}
	}
	r.restartStaleProcess()
	if r.needStart() {
		return r.start()
	}
	return r.awaitOtherStart()
}

// wrapperReadiness is one call of ensureWrapperReady: the wrapper, its
// configuration and state, and whether this goroutine holds the state lock.
type wrapperReadiness struct {
	l              *ExecutionLoop
	in             circulation.Intention
	wrapper        string
	cfg            WrapperRuntimeCfg
	st             *junction.WrapperState
	locked         bool
	srcLatest      time.Time
	srcErr         error
	parentID       string
	rootID         string
	isCompiled     bool
	isInterpreted  bool
	sourceChanged  bool
	interpretedOld bool
}

// newWrapperReadiness resolves the wrapper and scans its sources. The scan reads
// the file system: it is done before the state lock is taken, and at most once
// per sourceCheckInterval.
func (l *ExecutionLoop) newWrapperReadiness(wrapper string, in circulation.Intention) (*wrapperReadiness, bool) {
	cfg, ok := l.getWrapperCfg(wrapper)
	if !ok || cfg.Name == "" {
		l.emitResponseError(errorResp(in, circulation.ValueCodeConfiguration,
			map[string]any{circulation.KeyReason: circulation.ValueReasonWrapperNotConfigured},
			"wrapper not configured in execution config"))
		return nil, true
	}
	st, ok := l.frame.Wrappers[wrapper]
	if !ok {
		l.emitResponseError(errorResp(in, circulation.ValueCodeConfiguration, map[string]any{circulation.KeyReason: circulation.ValueReasonWrapperNotConfigured}, "wrapper not configured"))
		return nil, true
	}
	r := &wrapperReadiness{l: l, in: in, wrapper: wrapper, cfg: cfg, st: st,
		isCompiled:    cfg.Mode == configuration.ValueConfigStyleCompiled,
		isInterpreted: cfg.Mode == configuration.ValueConfigStyleInterpreted,
	}
	r.parentID, r.rootID = executionCorrelationIDs(in)
	if !cfg.prepared && l.sourceCheckEnabled(cfg) && ((r.isCompiled && cfg.Build != nil) || r.isInterpreted) {
		r.srcLatest, r.srcErr = l.latestSourceModTime(cfg.Name)
	}
	return r, false
}

func (r *wrapperReadiness) lock()   { r.st.Lock(); r.locked = true }
func (r *wrapperReadiness) unlock() { r.locked = false; r.st.Unlock() }

func (r *wrapperReadiness) releaseLock() {
	if r.locked {
		r.unlock()
	}
}

// refuseReadiness answers the call once the lock is released: the send waits for room in
// the communication channel, and every other call for this wrapper would wait
// behind the lock meanwhile. It reports true, the abort of ensureWrapperReady.
func (r *wrapperReadiness) refuseReadiness(code string, details map[string]any, message string) bool {
	r.releaseLock()
	r.l.emitResponseError(errorResp(r.in, code, details, message))
	return true
}

func (r *wrapperReadiness) refuseReadinessNotRun(code, reason, message string) bool {
	return r.refuseReadiness(code, circulation.ReasonDetails(reason, circulation.ValueOutcomeNotRun), message)
}

func (r *wrapperReadiness) trace(kind string) {
	r.l.sendToTrace(circulation.ValueKindIntention, r.in.IntentionID, r.parentID, r.rootID, kind)
}

// failReadinessLocked records a failed readiness and wakes every waiter.
func (r *wrapperReadiness) failReadinessLocked(err error) {
	r.st.FailReadiness(err, false)
	r.wakeWaitersLocked()
}

func (r *wrapperReadiness) wakeWaitersLocked() {
	if ch := r.st.GetReadyCh(); ch != nil {
		close(ch)
		r.st.ResetReadyCh()
	}
}

// decide handles, under the lock, what needs neither a build nor a start: an
// invalid mode or source scan, a wrapper already ready and current, and a
// readiness failure of the current launch. done reports that the call is settled.
func (r *wrapperReadiness) decide() (done, abort bool) {
	st, cfg := r.st, r.cfg
	if !r.isCompiled && !r.isInterpreted {
		return true, r.refuseReadiness(circulation.ValueCodeConfiguration,
			map[string]any{circulation.KeyReason: circulation.ValueReasonWrapperNotConfigured, "mode": cfg.Mode},
			"invalid wrapper mode")
	}
	if r.isCompiled && cfg.Build != nil {
		changed, err := sourceChangedSince(st.BuiltAt, r.srcLatest, r.srcErr)
		if err != nil && st.BuiltAt.IsZero() {
			return true, r.refuseReadiness(circulation.ValueCodeConfiguration,
				map[string]any{circulation.KeyReason: circulation.ValueReasonWrapperNotConfigured}, err.Error())
		}
		r.sourceChanged = changed
	}
	runningStale := r.isCompiled && wrapperRuntimeStaleLocked(st)
	// An interpreted process keeps running the code it was started with: it is
	// stale when a source newer than that moment exists. A scan error means
	// "unknown", never "stale".
	r.interpretedOld = r.isInterpreted && r.srcErr == nil && interpretedRuntimeStaleLocked(st, r.srcLatest)

	if st.ProcState == junction.ProcRunning && st.Ready && st.ReadyErr == nil && !r.sourceChanged && !runningStale &&
		!r.interpretedOld && !st.GetBuilding() && !st.GetStarting() {
		r.unlock()
		return true, false
	}
	// If readiness failed for the current launch, fail fast. The failure ends with that launch (readinessRetryDue): a
	// later call starts the wrapper again. A failure that came from a secret is not final either: the value or the
	// right may have been added since (the start below clears it).
	if st.ReadyErr != nil && !isWrapperSecretError(st.ReadyErr) && !readinessRetryDue(st, r.srcLatest, time.Now()) {
		return true, r.refuseReadinessNotRun(circulation.ValueCodeRefused, circulation.ValueReasonWrapperFailedReady,
			"wrapper failed to be ready; it is started again when its sources change, after a short delay, or when its context restarts")
	}
	return false, false
}

// needBuildNow: a compiled wrapper with a build step that was never built or
// whose sources changed, and that no other call is building.
func (r *wrapperReadiness) needBuildNow() bool {
	st := r.st
	buildToDo := r.isCompiled && r.cfg.Build != nil && (st.BuiltAt.IsZero() || r.sourceChanged)
	if !buildToDo || st.GetBuilding() {
		return false
	}
	if st.GetReadyCh() == nil {
		st.SetReadyCh()
	}
	return true
}

// build runs the build with the lock released (single build in flight).
func (r *wrapperReadiness) build() bool {
	st := r.st
	st.SetBuilding(true)
	usePreparedBuild := st.BuiltAt.IsZero() && !r.cfg.prepared
	r.unlock()
	var builtAt time.Time
	if usePreparedBuild {
		builtAt = r.l.localPreparedBuildTime(r.cfg)
	}
	var buildErr error
	if builtAt.IsZero() {
		r.trace(circulation.ValueTraceWrpStartBuilding)
		buildErr = r.l.buildWrapper(r.cfg)
		if buildErr == nil {
			r.trace(circulation.ValueTraceWrpEndBuilding)
			builtAt = time.Now()
		}
	}
	r.lock()
	st.SetBuilding(false)
	if buildErr != nil {
		r.failReadinessLocked(&wrapperBuildError{buildErr})
		return r.refuseReadinessNotRun(circulation.ValueCodeRefused, circulation.ValueReasonWrapperBuildFailed, buildErr.Error())
	}
	st.BuiltAt = builtAt
	return false
}

// restartStaleProcess kills a ready process that runs an older build or older
// interpreted sources, so that the start below runs the current code.
func (r *wrapperReadiness) restartStaleProcess() {
	st := r.st
	live := st.ProcState == junction.ProcRunning && st.Ready && st.ReadyErr == nil
	if !live {
		return
	}
	if (r.isCompiled && wrapperRuntimeStaleLocked(st)) || r.interpretedOld {
		pid := markWrapperRestartingLocked(st)
		r.unlock()
		killWrapperPIDBestEffort(pid)
		r.lock()
	}
}

// needStart: the wrapper is not running, can be started (an interpreted or
// prepared wrapper, or a compiled one already built) and no other call starts it.
func (r *wrapperReadiness) needStart() bool {
	st := r.st
	startable := r.cfg.prepared || r.isInterpreted || (r.isCompiled && !st.BuiltAt.IsZero())
	need := st.ProcState != junction.ProcRunning && startable && !st.GetStarting()
	if need && st.GetReadyCh() == nil {
		st.SetReadyCh()
	}
	return need
}

// start launches the process and waits for its readiness. Only one call starts
// a wrapper: it sets starting before it releases the lock.
func (r *wrapperReadiness) start() bool {
	st := r.st
	r.trace(circulation.ValueTraceWrpStartRequested)
	// A previous process may still be alive (stop requested but not exited, or
	// readiness failed). Never run two processes for one wrapper: the old one is
	// killed, and forgetting its pid makes its exit watcher and kill timers inert
	// for the new process.
	oldPID := st.PID
	st.PID = 0
	st.SetStarting(true)
	st.Ready = false
	st.ReadyAt = time.Time{}
	st.ReadyErr = nil
	st.ProcState = junction.ProcStarting
	st.StartedAt = time.Now()
	r.unlock()

	r.l.killWrapperProc(r.wrapper, oldPID)
	pid, err := r.l.startWrapperProcess(r.cfg)
	if err != nil {
		r.lock()
		st.ProcState = junction.ProcUnknown
		st.SetStarting(false)
		st.LastError = err
		r.failReadinessLocked(err)
		return r.refuseReadinessNotRun(circulation.ValueCodeRefused, circulation.ValueReasonWrapperRunFailed, err.Error())
	}

	// Mark running early so wrapper_ready can unlock the waiter.
	r.lock()
	st.PID = pid
	st.ProcState = junction.ProcRunning
	r.l.watchWrapperProc(r.wrapper, pid)
	ch := st.GetReadyCh()
	// wrapper_ready may already have been processed between the process start
	// and this point: it closes and clears the channel.
	alreadySettled := st.Ready || st.ReadyErr != nil
	r.unlock()
	if ch == nil && !alreadySettled {
		return r.refuseReadiness(circulation.ValueCodeInternal,
			map[string]any{circulation.KeyReason: circulation.ValueReasonAlgoFailure},
			"internal error: wrapper started without ready channel")
	}
	if ch != nil {
		if err := r.l.waitWrapperReady(ch, r.cfg.ReadyTimeoutMs); err != nil {
			return r.startNotReady(pid, err)
		}
	}

	r.trace(circulation.ValueTraceWrpStartDone)
	r.lock()
	st.SetStarting(false)
	if r.isCompiled {
		st.RunningBuiltAt = st.BuiltAt
	}
	if r.isInterpreted {
		st.RunningSourceAt = r.srcLatest
	}
	return r.settledLocked()
}

// startNotReady ends a start whose process did not become ready in time, or
// whose context stopped: the process is not left running.
func (r *wrapperReadiness) startNotReady(pid int, err error) bool {
	st := r.st
	r.l.killWrapperProc(r.wrapper, pid)
	r.lock()
	st.SetStarting(false)
	st.ProcState = junction.ProcUnknown
	if err.Error() == "stopped" {
		r.failReadinessLocked(fmt.Errorf("wrapper context stopped"))
		return r.refuseReadinessNotRun(circulation.ValueCodeRefused, circulation.ValueReasonContextStopped, "Context has been stopped")
	}
	r.failReadinessLocked(fmt.Errorf("wrapper readiness timeout"))
	return r.refuseReadinessNotRun(circulation.ValueCodeRefused, circulation.ValueReasonWrapperTimeout, "wrapper readiness timeout")
}

// awaitOtherStart waits for the build or start that another call is doing.
func (r *wrapperReadiness) awaitOtherStart() bool {
	r.trace(circulation.ValueTraceWrpWaitStart)
	ch := r.st.GetReadyCh()
	if ch == nil {
		// Invariant violation: another job started, but no ready channel to wait on.
		// Do not create a new channel here (it would never be closed).
		return r.refuseReadiness(circulation.ValueCodeInternal,
			map[string]any{circulation.KeyReason: circulation.ValueReasonAlgoFailure},
			"internal error: wrapper starting without ready channel")
	}
	r.unlock()
	if err := r.l.waitWrapperReady(ch, r.cfg.ReadyTimeoutMs); err != nil {
		if err.Error() == "stopped" {
			return r.refuseReadinessNotRun(circulation.ValueCodeRefused, circulation.ValueReasonContextStopped, "Context has been stopped")
		}
		// Another call builds or starts the wrapper and did not finish within this wait: transient.
		return r.refuseReadinessNotRun(circulation.ValueCodeUnavailable, circulation.ValueReasonWrapperStarting,
			"wrapper is still building or starting; try again")
	}
	r.lock()
	return r.settledLocked()
}

// settledLocked reads, once the ready channel is closed, how the start ended.
// The channel is also closed when a wrapper.stop or restart ended the start
// (the process exited on request): that call is refused, never told ready.
func (r *wrapperReadiness) settledLocked() bool {
	st := r.st
	if readyErr := st.ReadyErr; readyErr != nil {
		return r.refuseReadinessNotRun(circulation.ValueCodeRefused, circulation.ValueReasonWrapperFailedReady, readyErr.Error())
	}
	if st.ProcState != junction.ProcRunning || !st.Ready {
		return r.refuseReadinessNotRun(circulation.ValueCodeRefused, circulation.ValueReasonWrapperStopped,
			"the wrapper was stopped before it became ready")
	}
	r.unlock()
	return false
}

func latestModTimeInTree(root string) (time.Time, error) {
	var latest time.Time
	err := walkWrapperSources(root, func(_ string, d fs.DirEntry) error {
		info, err := d.Info()
		if err != nil {
			return err
		}
		if mod := info.ModTime(); mod.After(latest) {
			latest = mod
		}
		return nil
	})
	if err != nil {
		return time.Time{}, err
	}
	return latest, nil
}

func walkWrapperSources(root string, visit func(string, fs.DirEntry) error) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d == nil {
			return nil
		}
		if d.IsDir() {
			// Interpreters write bytecode caches into the source tree while
			// running; counting them would see every start as an edit.
			if d.Name() == "__pycache__" || d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".pyc") {
			return nil
		}
		return visit(path, d)
	})
}

func wrapperRuntimeStaleLocked(st *junction.WrapperState) bool {
	if st == nil {
		return false
	}
	if st.ProcState != junction.ProcRunning || !st.Ready || st.ReadyErr != nil {
		return false
	}
	if st.BuiltAt.IsZero() {
		return false
	}
	if st.RunningBuiltAt.IsZero() {
		return true
	}
	return st.RunningBuiltAt.Before(st.BuiltAt)
}

// interpretedRuntimeStaleLocked reports whether the running interpreted process
// predates the newest source. Without a recorded start reference there is
// nothing to compare against, so it is never reported stale.
func interpretedRuntimeStaleLocked(st *junction.WrapperState, latest time.Time) bool {
	if st == nil || latest.IsZero() || st.RunningSourceAt.IsZero() {
		return false
	}
	if st.ProcState != junction.ProcRunning || !st.Ready || st.ReadyErr != nil {
		return false
	}
	return latest.After(st.RunningSourceAt)
}

func markWrapperRestartingLocked(st *junction.WrapperState) int {
	if st == nil {
		return 0
	}
	pid := st.PID
	st.ProcState = junction.ProcExited
	st.LastExitAt = time.Now()
	st.PID = 0
	st.Ready = false
	st.ReadyAt = time.Time{}
	st.ReadyErr = nil
	st.RunningBuiltAt = time.Time{}
	st.RunningSourceAt = time.Time{}
	st.SetStarting(false)
	ch := st.GetReadyCh()
	if ch != nil {
		close(ch)
		st.ResetReadyCh()
	}
	return pid
}

func killWrapperPIDBestEffort(pid int) {
	if pid <= 0 {
		return
	}
	p, err := os.FindProcess(pid)
	if err != nil || p == nil {
		return
	}
	_ = p.Kill()
}

// buildWrapper
//
// Functional role (Brique DSL):
// - execute configured wrapper build command with optional shell mode and timeout.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - derives wrapper source/build/work directories from the owning context dir.
// - creates build/work directories best effort before process start.
// - starts and waits on the configured build process.
// - streams build stdout/stderr to the current process.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - cfg WrapperRuntimeCfg.
//
//
// Outputs:
// - returns error.
//
//
// Contract:
// - Timeout applies only when `Build.TimeoutMs > 0`.
// - Wrapper build cwd is always derived as `<ctxDir>/code/<wrapper_name>`.
// - Wrapper build output directory is always derived as `<ctxDir>/build/<wrapper_name>`.
// - Wrapper private work directory is always derived as `<ctxDir>/tmp/wrapper_<wrapper_name>`.
// - Missing build config, empty command, empty wrapper name, or missing context dir fail before any process is started.

func (l *ExecutionLoop) buildWrapper(cfg WrapperRuntimeCfg) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-l.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	return l.runWrapperBuild(ctx, cfg, os.Stdout, os.Stderr)
}

func (l *ExecutionLoop) runWrapperBuild(ctx context.Context, cfg WrapperRuntimeCfg, stdout, stderr io.Writer) error {
	if cfg.Build == nil {
		return fmt.Errorf("wrapper %s: missing build config", cfg.Name)
	}
	b := cfg.Build
	if len(b.Cmd) == 0 {
		return fmt.Errorf("wrapper %s: empty build cmd", cfg.Name)
	}
	sourceDir, ok := l.wrapperSourceDir(cfg.Name)
	if !ok {
		return fmt.Errorf("wrapper %s: missing context dir", cfg.Name)
	}
	buildDir, _ := l.wrapperBuildDir(cfg.Name)
	workDir, _ := l.wrapperWorkDir(cfg.Name)
	if err := os.MkdirAll(buildDir, 0o755); err != nil {
		return fmt.Errorf("wrapper %s: prepare build dir: %w", cfg.Name, err)
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return fmt.Errorf("wrapper %s: prepare work dir: %w", cfg.Name, err)
	}

	// Timeout: if TimeoutMs > 0, cancel the build process.
	if b.TimeoutMs > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(b.TimeoutMs)*time.Millisecond)
		defer cancel()
	}

	buildCmd := b.Cmd
	if cfg.Mode == configuration.ValueConfigStyleCompiled {
		buildCmd = applyCompiledWrapperExeExt(buildCmd, false)
	}

	var cmd *exec.Cmd
	if b.Shell {
		// Build.Cmd is a shell command line
		s := strings.Join(buildCmd, " ")
		if runtime.GOOS == "windows" {
			cmd = exec.CommandContext(ctx, "cmd.exe", "/C", s)
		} else {
			cmd = exec.CommandContext(ctx, "sh", "-lc", s)
		}
	} else {
		cmd = exec.CommandContext(ctx, buildCmd[0], buildCmd[1:]...)
	}
	cmd.Dir = sourceDir
	cmd.Env = mergeEnv(os.Environ(), l.wrapperRuntimeEnv(cfg.Name, nil))

	cmd.Stdout, cmd.Stderr = stdout, stderr
	setWrapperProcGroup(cmd)
	setWrapperLifeLink(cmd)
	cmd.Cancel = func() error {
		killWrapperGroup(cmd.Process.Pid)
		return os.ErrProcessDone
	}
	cmd.WaitDelay = 2 * time.Second

	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded && b.TimeoutMs > 0 {
			return fmt.Errorf("wrapper %s: build timeout after %dms", cfg.Name, b.TimeoutMs)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("wrapper %s: build failed: %w", cfg.Name, err)
	}
	return nil
}

// startWrapperProcess
//
// Functional role (Brique DSL):
// - start wrapper runtime process from run config and return spawned process PID.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - derives wrapper source/build/work directories from the owning context dir.
// - creates build/work directories best effort before process start.
// - starts the configured wrapper runtime process.
// - streams child stdout/stderr to the current process.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - cfg WrapperRuntimeCfg.
//
//
// Outputs:
// - returns (pid int, err error).
//
//
// Contract:
// - Process supervision and readiness tracking continue outside this helper.
// - Interpreted wrappers run from `<ctxDir>/code/<wrapper_name>`.
// - Compiled wrappers run from `<ctxDir>/build/<wrapper_name>`.
// - `BRIQUE_WORKDIR` points to `<ctxDir>/tmp/wrapper_<wrapper_name>`.
// - Invalid wrapper mode or start failure returns an error without mutating wrapper runtime state by itself.

func (l *ExecutionLoop) startWrapperProcess(cfg WrapperRuntimeCfg) (pid int, err error) {
	if len(cfg.Run.Cmd) == 0 {
		return 0, fmt.Errorf("wrapper %s: empty run cmd", cfg.Name)
	}
	// The secrets come first: a wrapper that cannot be given what it declared does not start.
	secretEnv, err := l.wrapperSecretEnv(cfg)
	if err != nil {
		return 0, err
	}
	storeEnv, err := l.wrapperStoreEnv(cfg)
	if err != nil {
		return 0, err
	}
	sourceDir, ok := l.wrapperSourceDir(cfg.Name)
	if !ok {
		return 0, fmt.Errorf("wrapper %s: missing context dir", cfg.Name)
	}
	buildDir, _ := l.wrapperBuildDir(cfg.Name)
	workDir, _ := l.wrapperWorkDir(cfg.Name)
	if !cfg.prepared {
		if err := os.MkdirAll(buildDir, 0o755); err != nil {
			return 0, fmt.Errorf("wrapper %s: prepare build dir: %w", cfg.Name, err)
		}
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return 0, fmt.Errorf("wrapper %s: prepare work dir: %w", cfg.Name, err)
	}

	//we treat compiled/interpreted the same here:
	// - build step decides what exists
	// - run step decides how to execute it (binary or interpreter)
	// (Mode can still be validated upstream if you want.)
	switch cfg.Mode {
	case configuration.ValueConfigStyleCompiled, configuration.ValueConfigStyleInterpreted:
	default:
		return 0, fmt.Errorf("wrapper %s: invalid mode %q", cfg.Name, cfg.Mode)
	}

	run := cfg.Run
	if !cfg.prepared {
		if cfg.Mode == configuration.ValueConfigStyleCompiled {
			run.Cmd = applyCompiledWrapperExeExt(run.Cmd, true)
		}
		if venvBin, ok := l.instancePythonVenvBin(run.EnvName); ok {
			run.Cmd = rewriteCmdForVenv(run.Cmd, venvBin)
		} else if !run.Shell {
			cmd, err := systemPythonCommand(runtime.GOOS, exec.LookPath, python.Version, run.Cmd)
			if err != nil {
				return 0, fmt.Errorf("wrapper %s: %w", cfg.Name, err)
			}
			run.Cmd = cmd
		}
	}
	cmd := buildRunCommand(run)
	group := run.Shell || cfg.prepared
	if group {
		// A shell sits between the engine and the wrapper: put the whole tree
		// in one process group so termination does not leave children behind.
		setWrapperProcGroup(cmd)
	}
	setWrapperLifeLink(cmd)

	// Runtime cwd is derived from context ownership, never from config.
	switch {
	case cfg.prepared:
		cmd.Dir = filepath.Dir(run.Cmd[0])
		if cfg.Mode == configuration.ValueConfigStyleInterpreted {
			cmd.Dir = filepath.Dir(run.Cmd[1])
		}
	case cfg.Mode == configuration.ValueConfigStyleCompiled:
		cmd.Dir = buildDir
	default:
		cmd.Dir = sourceDir
	}

	// environment: the minimal base (execution_wrapper_env.go) + engine/runtime overrides
	// A secret wins over an inherited variable of the same name and over run.env (which a
	// declaration cannot name, see wrapperSecretEnv).
	if err := checkRunEnv(cfg.Name, cfg.Run.Env); err != nil {
		return 0, err
	}
	launchEnv := l.wrapperLaunchEnv(cfg.Name, cfg.Run.Env)
	delete(launchEnv, "BRIQUE_WRAPPER_SECRETS")
	var baseEnv []string
	if cfg.prepared {
		baseEnv = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "PYTHONNOUSERSITE=1", "PYTHONDONTWRITEBYTECODE=1"}
		launchEnv["BRIQUE_WRAPPER_SRC_DIR"] = cmd.Dir
		delete(launchEnv, "BRIQUE_WRAPPER_BUILD_DIR")
		launchEnv["TMPDIR"] = workDir
	} else {
		if err := checkInheritEnv(cfg.Name, run.InheritEnv); err != nil {
			return 0, err
		}
		baseEnv = wrapperBaseEnv(os.Environ(), run.InheritEnv)
	}
	for name, value := range secretEnv {
		launchEnv[name] = value
	}
	for name, value := range storeEnv {
		launchEnv[name] = value
	}
	cmd.Env = mergeEnv(baseEnv, launchEnv)

	// Wrapper runtimes are long-lived child processes. Do not inherit the test
	// process stdout/stderr directly, otherwise lingering wrapper shutdown can
	// keep go test I/O open after PASS and trip WaitDelay.
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard

	// Opt-in (run.log.enabled): keep the output of the wrapper in a bounded file of
	// its work dir. A log that cannot be opened never prevents the launch.
	var wlog *wrapperLog
	if run.Log.Enabled {
		secretValues := make([]string, 0, len(secretEnv))
		for _, value := range secretEnv {
			secretValues = append(secretValues, value)
		}
		if opened, err := openWrapperLog(workDir, run.Log, secretValues...); err == nil {
			wlog = opened
			cmd.Stdout, cmd.Stderr = wlog, wlog
			cmd.WaitDelay = 2 * time.Second // a descendant holding the pipe open must not block the reaper
			wlog.Marker("launch cmd=%s", strings.Join(run.Cmd, " "))
		}
	}

	if err := cmd.Start(); err != nil {
		wlog.Close()
		return 0, fmt.Errorf("wrapper %s: start failed: %w", cfg.Name, err)
	}
	if cmd.Process == nil {
		wlog.Close()
		return 0, fmt.Errorf("wrapper %s: started but no process handle", cfg.Name)
	}
	pid = cmd.Process.Pid
	// The handle is kept (no Release): the process must be reaped once it exits
	// and killed as a group when it runs under a shell. The caller records the
	// pid in the wrapper state and then calls watchWrapperProc.
	l.registerProc(cfg.Name, &wrapperProc{pid: pid, cmd: cmd, group: group, exited: make(chan struct{}), log: wlog})
	return pid, nil
}

// platformExeExt is the executable file suffix on the current OS: ".exe" on
// Windows, "" elsewhere.
func platformExeExt() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// ensurePlatformExeExt appends the platform's executable suffix to path when
// missing (a no-op on macOS/Linux, where the suffix is empty). An architect
// writes a compiled wrapper's build output path and run command as if always
// on macOS/Linux — never typing ".exe" — and the engine appends it here on
// Windows so the same config produces and launches the right file on every OS.
func ensurePlatformExeExt(path string) string {
	ext := platformExeExt()
	if ext == "" || strings.HasSuffix(path, ext) {
		return path
	}
	return path + ext
}

// applyCompiledWrapperExeExt returns a copy of a compiled wrapper's Build.Cmd
// or Run.Cmd with the platform's executable suffix applied to its binary
// output path — the element right after a "-o" flag for Build.Cmd, or the
// first element for Run.Cmd (isRunCmd true). Every other element is left
// untouched. No-op when cmd is empty, or (for Build.Cmd) when no "-o" flag is
// present — a build command with no explicit output path names nothing for
// the engine to correct, and is left to whatever default the build tool uses.
func applyCompiledWrapperExeExt(cmd []string, isRunCmd bool) []string {
	if len(cmd) == 0 {
		return cmd
	}
	out := make([]string, len(cmd))
	copy(out, cmd)
	if isRunCmd {
		out[0] = ensurePlatformExeExt(out[0])
		return out
	}
	for i := 0; i < len(out)-1; i++ {
		if out[i] == "-o" {
			out[i+1] = ensurePlatformExeExt(out[i+1])
			break
		}
	}
	return out
}

// buildRunCommand
//
// Functional role (Brique DSL):
// - build executable command from run config in shell or argv mode.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - allocates one `exec.Cmd` value.
//
// Inputs:
// - run RunCfg.
//
//
// Outputs:
// - returns `*exec.Cmd`.
//
//
// Contract:
// - Shell mode joins `Run.Cmd` into one command line before wrapping it in the platform shell.
// - Non-shell mode assumes `Run.Cmd` is non-empty and indexes `run.Cmd[0]` directly.

func buildRunCommand(run RunCfg) *exec.Cmd {
	if run.Shell {
		// Run.Cmd is interpreted as a shell command line, run through the
		// platform shell below (sh -lc on macOS/Linux, cmd.exe /C on Windows).
		// Example (macOS/Linux): []string{"source venv/bin/activate && python main.py"}
		// Example (Windows):     []string{"venv\\Scripts\\activate.bat && python main.py"}
		s := strings.Join(run.Cmd, " ")

		if runtime.GOOS == "windows" {
			return exec.Command("cmd.exe", "/C", s)
		}
		return exec.Command("sh", "-lc", s)
	}

	// Non-shell mode: classic exec with args
	return exec.Command(run.Cmd[0], run.Cmd[1:]...)
}

func (l *ExecutionLoop) wrapperSourceDir(wrapper string) (string, bool) {
	if l == nil || l.frame == nil || strings.TrimSpace(l.frame.ContextDir) == "" || strings.TrimSpace(wrapper) == "" {
		return "", false
	}
	return filepath.Join(l.frame.ContextDir, shared.ContextDirCode, wrapper), true
}

func (l *ExecutionLoop) wrapperBuildDir(wrapper string) (string, bool) {
	if l == nil || l.frame == nil || strings.TrimSpace(l.frame.ContextDir) == "" || strings.TrimSpace(wrapper) == "" {
		return "", false
	}
	return filepath.Join(l.frame.ContextDir, shared.ContextDirBuild, wrapper), true
}

func (l *ExecutionLoop) wrapperWorkDir(wrapper string) (string, bool) {
	if l == nil || l.frame == nil || strings.TrimSpace(l.frame.ContextDir) == "" || strings.TrimSpace(wrapper) == "" {
		return "", false
	}
	return filepath.Join(l.frame.ContextDir, shared.ContextDirTmp, "wrapper_"+wrapper), true
}

// venvBinDirName is the subdirectory holding a Python venv's executables:
// "Scripts" on Windows, "bin" everywhere else.
func venvBinDirName() string {
	if runtime.GOOS == "windows" {
		return "Scripts"
	}
	return "bin"
}

// instancePythonVenvBin resolves the bin directory of a shared Python venv
// living next to the instance root (sibling of the context whose
// brique.ctx_type == "root"), by walking up from the wrapper's own context dir.
//
// Named venvs are prepared outside the engine by the Launcher from environment.json;
// this helper only locates an already-existing bin dir, never creates one.
//
//   - envName == ""  => <instance_parent>/venv/<bin-dir> (single shared default env).
//   - envName != ""  => <instance_parent>/envs/<envName>/venv/<bin-dir> (named env, for
//     wrappers whose dependencies are incompatible with the default env).
//   - <bin-dir> is "Scripts" on Windows, "bin" on macOS/Linux.
func (l *ExecutionLoop) instancePythonVenvBin(envName string) (string, bool) {
	if l == nil || l.frame == nil || strings.TrimSpace(l.frame.ContextDir) == "" {
		return "", false
	}
	instanceParent, ok := instanceRootParentDir(l.frame.ContextDir)
	if !ok {
		return "", false
	}
	envName = strings.TrimSpace(envName)
	binDir := venvBinDirName()
	var venvBin string
	if envName == "" {
		venvBin = filepath.Join(instanceParent, "venv", binDir)
	} else {
		venvBin = filepath.Join(instanceParent, "envs", envName, "venv", binDir)
	}
	if info, err := os.Stat(venvBin); err != nil || !info.IsDir() {
		return "", false
	}
	return venvBin, true
}

// instanceRootParentDir walks up from ctxDir through parent context.json
// descriptors until it finds the one declaring brique.ctx_type == "root",
// and returns that root context directory's parent (where requirements.txt
// and venv/ live, as siblings of the instance root).
func instanceRootParentDir(ctxDir string) (string, bool) {
	dir := ctxDir
	for {
		if isRootContextDir(dir) {
			parent := filepath.Dir(dir)
			if parent == "" || parent == dir {
				return "", false
			}
			return parent, true
		}
		parent := filepath.Dir(dir)
		if parent == "" || parent == dir {
			return "", false
		}
		dir = parent
	}
}

func isRootContextDir(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, "context.json"))
	if err != nil {
		return false
	}
	var doc struct {
		Brique struct {
			CtxType string `json:"ctx_type"`
		} `json:"brique"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return false
	}
	return doc.Brique.CtxType == "root"
}

// venvPythonExecutableName is the interpreter filename inside a venv's bin
// directory: "python.exe" on Windows (python -m venv never creates a
// "python3.exe" there), "python3" everywhere else.
func venvPythonExecutableName() string {
	if runtime.GOOS == "windows" {
		return "python.exe"
	}
	return "python3"
}

// rewriteCmdForVenv replaces a bare "python3"/"python" interpreter at the
// front of cmd with the shared instance venv's interpreter, leaving any other
// command (compiled binaries, node, etc.) untouched.
func rewriteCmdForVenv(cmd []string, venvBin string) []string {
	if len(cmd) == 0 {
		return cmd
	}
	switch cmd[0] {
	case "python3", "python":
		out := make([]string, len(cmd))
		copy(out, cmd)
		out[0] = filepath.Join(venvBin, venvPythonExecutableName())
		return out
	default:
		return cmd
	}
}

// systemPythonCommand starts a Python wrapper that has no virtual environment. "python3" (or "python") is the portable
// name the descriptors use; it becomes the Python 3.10 or newer the Launcher also takes for the virtual environments
// (platform/python): on macOS python3 is often the 3.9 of the system, on Windows at best the Microsoft Store alias. When
// no such Python is found the wrapper is not started, with the reason. Any other program is left as written.
func systemPythonCommand(goos string, lookPath func(string) (string, error), version func([]string) (int, int, bool), cmd []string) ([]string, error) {
	if len(cmd) == 0 || (cmd[0] != "python3" && cmd[0] != "python") {
		return cmd, nil
	}
	interpreter, err := python.Interpreter(goos, lookPath, version)
	if err != nil {
		return nil, err
	}
	return append(interpreter, cmd[1:]...), nil
}

// wrapperSecretIssuer is implemented by the registry that owns the websocket
// listener. A registry without one (a routing-only stub) launches wrappers with
// the plain base URL, as before the secret existed.
type wrapperSecretIssuer interface {
	IssueWrapperSecret(owner shared.ContextAddr, wrapper string) (string, error)
	RevokeWrapperSecret(owner shared.ContextAddr, wrapper string)
}

// wrapperRuntimeEnv is the environment of a wrapper that is only built, not run:
// it never carries a secret.
func (l *ExecutionLoop) wrapperRuntimeEnv(wrapper string, override map[string]string) map[string]string {
	return l.wrapperEnv(wrapper, override, false)
}

// wrapperLaunchEnv is the environment of a wrapper process about to run. It
// carries a fresh per-launch secret in BRIQUE_WS_URL (model §8.3): the previous
// launch's secret stops working, and the three wrapper libraries need no change
// because they already append their path to the base URL.
func (l *ExecutionLoop) wrapperLaunchEnv(wrapper string, override map[string]string) map[string]string {
	return l.wrapperEnv(wrapper, override, true)
}

func (l *ExecutionLoop) wrapperEnv(wrapper string, override map[string]string, launch bool) map[string]string {
	out := map[string]string{}
	if l != nil && l.frame != nil && strings.TrimSpace(l.frame.ContextDir) != "" {
		out["BRIQUE_CTX_DIR"] = l.frame.ContextDir
		out["BRIQUE_CTX_ID"] = string(l.frame.CtxId)
	}
	if addr := l.webSocketListenerAddr(); addr != "" {
		out["BRIQUE_WS_ADDR"] = addr
		if baseURL := webSocketBaseURL(addr); baseURL != "" {
			if launch {
				if secret, ok := l.issueWrapperSecret(wrapper); ok {
					baseURL += "/k/" + secret
				}
			}
			out["BRIQUE_WS_URL"] = baseURL
		}
	}
	if strings.TrimSpace(wrapper) != "" {
		out["BRIQUE_WRAPPER_NAME"] = wrapper
		if v, ok := l.wrapperSourceDir(wrapper); ok {
			out["BRIQUE_WRAPPER_SRC_DIR"] = v
		}
		if v, ok := l.wrapperBuildDir(wrapper); ok {
			out["BRIQUE_WRAPPER_BUILD_DIR"] = v
		}
		if v, ok := l.wrapperWorkDir(wrapper); ok {
			out["BRIQUE_WORKDIR"] = v
		}
		if l != nil && l.frame != nil {
			if v := capacityDurationsEnv(l.frame.ContextDir, wrapper); v != "" {
				out[envCapacityDurations] = v
			}
		}
	}
	for k, v := range override {
		out[k] = v
	}
	return out
}

type webSocketListenerAddrProvider interface {
	WebSocketListenerAddr() string
}

func (l *ExecutionLoop) issueWrapperSecret(wrapper string) (string, bool) {
	if l == nil || l.frame == nil || l.frame.CtxCommReg == nil || strings.TrimSpace(wrapper) == "" {
		return "", false
	}
	issuer, ok := l.frame.CtxCommReg.(wrapperSecretIssuer)
	if !ok {
		return "", false
	}
	secret, err := issuer.IssueWrapperSecret(shared.ContextAddr(l.frame.CtxId), wrapper)
	return secret, err == nil
}

// revokeWrapperSecret invalidates the secret of a wrapper that stopped.
func (l *ExecutionLoop) revokeWrapperSecret(wrapper string) {
	if l == nil || l.frame == nil || l.frame.CtxCommReg == nil {
		return
	}
	if issuer, ok := l.frame.CtxCommReg.(wrapperSecretIssuer); ok {
		issuer.RevokeWrapperSecret(shared.ContextAddr(l.frame.CtxId), wrapper)
	}
}

func (l *ExecutionLoop) webSocketListenerAddr() string {
	if l == nil || l.frame == nil || l.frame.CtxCommReg == nil {
		return ""
	}
	provider, ok := l.frame.CtxCommReg.(webSocketListenerAddrProvider)
	if !ok {
		return ""
	}
	return strings.TrimSpace(provider.WebSocketListenerAddr())
}

func webSocketBaseURL(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	host := "127.0.0.1"
	if strings.HasPrefix(addr, ":") {
		port := strings.TrimPrefix(addr, ":")
		if port == "" {
			return ""
		}
		return fmt.Sprintf("ws://%s:%s", host, port)
	}
	h, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return ""
	}
	if h != "" && h != "0.0.0.0" && h != "::" {
		host = h
	}
	return fmt.Sprintf("ws://%s:%s", host, port)
}

// mergeEnv
//
// Functional role (Brique DSL):
// - merge environment overrides onto inherited environment list.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - allocates a merged environment slice when overrides are provided.
//
// Inputs:
// - base []string, override map[string]string.
//
//
// Outputs:
// - returns []string.
//
//
// Contract:
// - First occurrence order from `base` is preserved; override keys replace existing values or append new keys.
// - When `override` is empty, returns the original `base` slice unchanged.

func mergeEnv(base []string, override map[string]string) []string {
	if len(override) == 0 {
		return base
	}

	// Parse base into a map to avoid duplicates and ensure deterministic override.
	env := make(map[string]string, len(base)+len(override))
	order := make([]string, 0, len(base)+len(override))

	for _, kv := range base {
		if kv == "" {
			continue
		}
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		k := kv[:i]
		v := kv[i+1:]
		if _, seen := env[k]; !seen {
			order = append(order, k)
		}
		env[k] = v
	}

	for k, v := range override {
		if _, seen := env[k]; !seen {
			order = append(order, k)
		}
		env[k] = v
	}

	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+env[k])
	}
	return out
}

// waitWrapperReady
//
// Functional role (Brique DSL):
// - wait for wrapper readiness signal with optional timeout and loop-stop cancellation.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - waits on the ready channel, timeout timer, and execution loop shutdown channel.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - ch chan struct{}, timeoutMs int.
//
//
// Outputs:
// - returns error.
//
//
// Contract:
// - Non-positive timeout waits indefinitely until ready or loop stop.
// - Returns `"stopped"` when loop shutdown wins, and `"timeout"` when the timer wins.

func (l *ExecutionLoop) waitWrapperReady(ch chan struct{}, timeoutMs int) error {
	if timeoutMs <= 0 {
		select {
		case <-l.done:
			return fmt.Errorf("stopped")
		case <-ch:
			return nil
		}
	}

	t := time.NewTimer(time.Duration(timeoutMs) * time.Millisecond)
	defer t.Stop()

	select {
	case <-l.done:
		return fmt.Errorf("stopped")
	case <-ch:
		return nil
	case <-t.C:
		return fmt.Errorf("timeout")
	}
}

// getWrapperCfg
//
// Functional role (Brique DSL):
// - look up wrapper runtime config by name from parsed execution configuration.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - none.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - name string.
//
//
// Outputs:
// - returns (WrapperRuntimeCfg, bool).
//
//
// Contract:
// - Linear scan over configured wrappers.
// - Returns `(WrapperRuntimeCfg{}, false)` when no wrapper with the exact configured name exists.

func (l *ExecutionLoop) getWrapperCfg(name string) (WrapperRuntimeCfg, bool) {
	for i := range l.cfg.Wrappers {
		w := l.cfg.Wrappers[i]
		if w.Name == name {
			return w, true
		}
	}
	return WrapperRuntimeCfg{}, false
}

// stopAllWrappersBestEffort
//
// Functional role (Brique DSL):
// - >sequence:
//   - iterate configured wrappers
//   - mark local wrapper state as stopping
//   - emit wrapper-stop intention to wrapper transport root
//   - when stop timeout is configured and PID is known, spawn watchdog goroutine
//   - watchdog force-kills still-live wrapper after timeout and updates wrapper state best effort
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - kind and intention when forwarding wrapper-stop requests to Comm.
// - On error:
//   - none.
//
// State/Storage Effects:
// - mutates wrapper runtime state to stopping.
// - may spawn watchdog goroutines that force-kill wrapper processes after timeout.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
//
//
// Outputs:
// - no direct return value; observable outputs are side effects defined in this function.
//
//
// Contract:
// - Shutdown helper with best-effort process enforcement; absence of wrapper state or PID silently skips force-kill path.
// - Emits one wrapper-stop intention per configured wrapper with a non-empty name when wrapper state exists.
// - Watchdog force-kill is best effort and runs when a PID is known, after the wrapper's stop grace (stop_timeout_ms, at most 3 s).

func (l *ExecutionLoop) stopAllWrappersBestEffort() {
	type target struct {
		name  string
		pid   int
		grace time.Duration
	}
	var targets []target

	for i := range l.cfg.Wrappers {
		w := l.cfg.Wrappers[i]
		if w.Name == "" {
			continue
		}
		// Mark local state
		st, ok := l.frame.Wrappers[w.Name]
		if !ok {
			continue
		}
		st.Lock()
		st.ProcState = junction.ProcStopping
		st.StopRequestedAt = time.Now()
		pid := st.PID
		st.Unlock()

		// Emit stop intention via Comm. Shutdown runs after `done` is closed,
		// so the emission must not observe it (see emitToCommShutdown).
		l.emitToCommShutdown(l.wrapperStopIntention(w.Name))

		if pid > 0 {
			targets = append(targets, target{w.Name, pid, w.stopGrace()})
		}
	}

	// If a wrapper does not stop within its stop grace (stop_timeout_ms, at most 3 s), force-kill it. Wrappers
	// are awaited together so shutdown is bounded by the largest grace.
	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Add(1)
		go func(t target) {
			defer wg.Done()
			defer shared.Recover(l.tracePanic)
			l.terminateWrapper(t.name, t.pid, t.grace, false)
		}(t)
	}
	wg.Wait()
}

// readinessRetryAfter is how long a failed launch answers its failure at once before a call starts the wrapper again:
// a wrapper that cannot start is not relaunched by every call.
const readinessRetryAfter = 5 * time.Second

// wrapperBuildError is a readiness failure that came from the build: the same source would fail the same way.
type wrapperBuildError struct{ err error }

func (e *wrapperBuildError) Error() string { return e.err.Error() }
func (e *wrapperBuildError) Unwrap() error { return e.err }

// readinessRetryDue tells whether a call may start again a wrapper whose launch failed. Never while a build or a start
// is in flight (its callers wait for it). A build failure is retried once a source is newer than the failure; any
// other failure (readiness timeout, exit before ready, start error) after readinessRetryAfter. wrapper.restart clears
// the failure and always starts again. The caller holds the lock.
func readinessRetryDue(st *junction.WrapperState, srcLatest, now time.Time) bool {
	if st.GetBuilding() || st.GetStarting() || st.ReadyFailedAt.IsZero() {
		return false
	}
	var build *wrapperBuildError
	if errors.As(st.ReadyErr, &build) {
		return srcLatest.After(st.ReadyFailedAt)
	}
	return now.Sub(st.ReadyFailedAt) >= readinessRetryAfter
}
