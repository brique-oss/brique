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

package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/contracts/publication"
	"brique_engine/engine/browserbridge"
	comm "brique_engine/engine/communication"
	context "brique_engine/engine/context"
	"brique_engine/engine/junction"
	"brique_engine/engine/localruntime"
	securitycatalog "brique_engine/engine/security/catalog"
	"brique_engine/engine/security/hostdir"
	securitymanager "brique_engine/engine/security/manager"
	"brique_engine/engine/security/trust"
	"brique_engine/engine/shared"
	"brique_engine/platform/locking"
)

type securityReloader interface {
	Reload(trust.Catalog) error
}

type securityCatalogBuilder func(string) (trust.Catalog, error)

func runSecurityReloadWorker(rootDir string, reloader securityReloader, build securityCatalogBuilder, requests <-chan struct{}, results chan<- error, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-requests:
			closedWorld, err := build(rootDir)
			if err == nil {
				err = reloader.Reload(closedWorld)
			}
			select {
			case results <- err:
			case <-stop:
				return
			}
		}
	}
}

// engineStopBudget is the time the engine gives itself to stop (engine/README.md, "Stopping"): below the 15 s after
// which its supervisor kills it, so an orderly stop always ends on its own.
const engineStopBudget = 10 * time.Second

func main() {
	os.Exit(runEngine())
}

// runEngine runs the engine and returns its exit code: 0 for a stop that was asked for (a signal, a local control
// stop), 1 for a stop forced by a failure (an unpublishable security generation, a lost supervisor, a security
// shutdown that failed) or for a failed start.
func runEngine() int {
	shared.ApplyEngineGC()
	flags := parseEngineFlags()
	if flags.buildInfoJSON {
		if err := writeBuildInfoJSON(os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "Brique build information unavailable: %s\n", err)
			return 1
		}
		return 0
	}
	// Signals are taken from the first instant: before engine.pid is published, brique-sec could otherwise send a
	// SIGHUP whose default action ends the process in the middle of its start. A signal received during the start is
	// handled once the engine is ready: a reload is then done, a stop is then an orderly stop.
	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigCh)
	supervisorLost, closeSupervisorLifetime, err := startSupervisorLifetime(flags.supervisorLifetimeHandle)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Brique failed to start supervisor lifetime: %s\n", err)
		return 1
	}
	defer closeSupervisorLifetime()

	e := &engineRun{flags: flags, sigCh: sigCh, supervisorLost: supervisorLost}
	// Whatever has been started is released on every return, in reverse order: a failed start leaves no
	// listener, lock or engine.pid behind.
	defer e.release()
	done, code := e.start()
	if done {
		return code
	}
	fmt.Printf("Brique Engine Started v%s. rootDir=%s rootId=%s generation=%s\n", shared.EngineBinaryVersion, e.rootDir, shared.RootContextID, e.generation)
	return e.serveUntilStopped()
}

// engineFlags are the command-line options of the engine.
type engineFlags struct {
	rootPath                    string
	securityDirectory           string
	securityGeneration          string
	runtimeDirectory            string
	webSocketAddr               string
	webPublication              string
	preparedManifest            string
	preparedDigest              string
	expectedSecurityKey         string
	deploymentWebOrigin         string
	deploymentSignedIngress     bool
	deploymentIdentifiedBrowser bool
	checkPrepared               bool
	auditMaxFileMiB             int
	auditRetentionDays          int
	buildInfoJSON               bool
	supervisorLifetimeHandle    string
}

func parseEngineFlags() engineFlags {
	var f engineFlags
	flag.StringVar(&f.rootPath, "root_path", "", "Path to Brique instance root directory (contains instance root context.json)")
	flag.StringVar(&f.securityDirectory, "security_dir", "", "Host-local protected security directory (optional: an instance with a security/ folder finds ~/.brique/<instance> by itself)")
	flag.StringVar(&f.securityGeneration, "security_generation", "", "Initial protected security generation (required only for first activation)")
	flag.StringVar(&f.runtimeDirectory, "runtime_dir", "", "Private machine-local runtime directory for discovery and control (optional)")
	flag.StringVar(&f.webSocketAddr, "websocket_addr", "", "Host-local loopback override for the shared WebSocket listener (for example 127.0.0.1:0)")
	flag.StringVar(&f.webPublication, "web_publication", "", "Verified immutable Spark web publication associated with this instance")
	flag.StringVar(&f.preparedManifest, "prepared_wrappers", "", "Immutable prepared wrapper manifest for this deployment")
	flag.StringVar(&f.preparedDigest, "prepared_wrappers_digest", "", "Expected sha256 digest of the prepared wrapper manifest")
	flag.StringVar(&f.expectedSecurityKey, "expected_security_key", "", "Expected active signing key fingerprint for a prepared deployment")
	flag.StringVar(&f.deploymentWebOrigin, "deployment_web_origin", "", "HTTPS origin for a deployed Matter listener")
	flag.BoolVar(&f.deploymentSignedIngress, "deployment_signed_ingress", false, "Require a root signed HTTPS listener for the deployment proxy")
	flag.BoolVar(&f.deploymentIdentifiedBrowser, "deployment_identified_browser", false, "Require the deployment's signed browser descriptor and transport")
	flag.BoolVar(&f.checkPrepared, "check_prepared_wrappers", false, "Verify prepared wrappers and Context definitions, then exit")
	flag.IntVar(&f.auditMaxFileMiB, "audit_max_file_mib", 0, "Maximum size in MiB of one denial-journal file (default 64)")
	flag.IntVar(&f.auditRetentionDays, "audit_retention_days", 0, "Days of denial journal kept (default 14)")
	flag.BoolVar(&f.buildInfoJSON, "build_info_json", false, "Print brique.build-info/1 as JSON and exit")
	flag.StringVar(&f.supervisorLifetimeHandle, "supervisor_lifetime_handle", "", "Inherited launcher lifetime handle (launcher-managed engines only), or stdin to take the standard input as that pipe")
	flag.Parse()
	return f
}

// engineRun is one run of the engine: what it started, and what release undoes.
type engineRun struct {
	flags          engineFlags
	sigCh          chan os.Signal
	supervisorLost <-chan struct{}

	rootDir           string
	registry          *junction.ContextCommRegistry
	locations         hostdir.Locations
	securityDirectory string
	runtimeDirectory  string
	generation        string
	localControl      *localruntime.ControlServer
	securityManager   *securitymanager.Manager
	root              *context.ContextLoop
	browserBridge     *browserbridge.EngineIPCListener
	publicWeb         *comm.PublicWebServer

	releases []func()
}

// onRelease records what release must undo, in reverse order of the start.
func (e *engineRun) onRelease(undo func()) { e.releases = append(e.releases, undo) }

func (e *engineRun) release() {
	for i := len(e.releases) - 1; i >= 0; i-- {
		e.releases[i]()
	}
	e.releases = nil
}

// failed reports a failed start: the message goes to stderr, the code is 1.
func failed(format string, args ...any) (bool, int) {
	fmt.Fprintf(os.Stderr, format, args...)
	return true, 1
}

// start runs every step of the start. done reports that runEngine returns code
// now: a failed start, or a check that ends the run.
func (e *engineRun) start() (done bool, code int) {
	for _, step := range []func() (bool, int){
		e.resolveRoot, e.prepareRegistry, e.resolveSecurityDirectory, e.lockInstance, e.startLocalControl,
		e.startSecurity, e.startRoot, e.startIngress,
	} {
		if done, code := step(); done {
			return true, code
		}
	}
	return false, 0
}

func (e *engineRun) resolveRoot() (bool, int) {
	if e.flags.rootPath == "" {
		return failed("Brique failed to start invalid empty root dir\n")
	}
	canonicalRoot, err := canonicalExistingDirectory(e.flags.rootPath, "root")
	if err != nil {
		return failed("Brique failed to start invalid root dir: %s\n", err)
	}
	e.rootDir = canonicalRoot
	return false, 0
}

// prepareRegistry creates the communication registry and installs what the
// options give it: the deployment proxy, the prepared wrappers, the web
// publication, the WebSocket address.
func (e *engineRun) prepareRegistry() (bool, int) {
	f := e.flags
	e.registry = junction.NewContextCommRegistry()
	if f.deploymentWebOrigin != "" {
		e.registry.EnableDeploymentProxy()
	}
	if f.preparedManifest != "" || f.preparedDigest != "" || f.checkPrepared {
		if err := installPreparedWrappers(e.registry, e.rootDir, f.preparedManifest, f.preparedDigest); err != nil {
			return failed("Brique failed to prepare wrappers: %s\n", err)
		}
		if f.checkPrepared {
			fmt.Fprintln(os.Stdout, "Prepared wrappers and Context definitions verified")
			return true, 0
		}
	}
	if f.webPublication != "" {
		inspection, err := publication.Inspect(f.webPublication)
		if err != nil {
			return failed("Brique failed to start: invalid web publication: %s\n", err)
		}
		published := make([]junction.PublishedUI, 0, len(inspection.UIs))
		for _, ui := range inspection.UIs {
			published = append(published, junction.PublishedUI{ContextPath: shared.ContextAddr(ui.ContextPath), UIName: ui.UIName, URL: ui.URL})
		}
		if err := e.registry.InstallPublishedUIInventory(inspection.PublicationID, published); err != nil {
			return failed("Brique failed to start: install web publication: %s\n", err)
		}
	}
	if err := e.registry.SetWebSocketListenerAddrOverride(f.webSocketAddr); err != nil {
		return failed("Brique failed to start: %s\n", err)
	}
	return false, 0
}

func (e *engineRun) resolveSecurityDirectory() (bool, int) {
	locations, err := hostdir.Resolve(e.rootDir, e.flags.securityDirectory)
	if err != nil {
		return failed("Brique failed to start: %s\n", err)
	}
	if locations.Machine == "" && (e.flags.securityGeneration != "" || e.flags.expectedSecurityKey != "") {
		return failed("Brique failed to start: security options require a security directory\n")
	}
	if locations.Machine != "" {
		canonicalSecurity, err := canonicalExistingDirectory(locations.Machine, "security")
		if err != nil {
			return failed("Brique failed to start: the security directory %s does not exist; create it with brique-sec init\n", locations.Machine)
		}
		locations.Machine = canonicalSecurity
	}
	e.locations = locations
	return false, 0
}

// lockInstance takes the root and security directory locks, then engine.pid.
func (e *engineRun) lockInstance() (bool, int) {
	instanceLocks, err := acquireInstanceDirectoryLocks(e.rootDir, e.locations.Machine)
	if err != nil {
		return failed("Brique failed to start: %s\n", err)
	}
	e.onRelease(func() { instanceLocks.Close() })
	e.registry.SetMachineDirectory(e.locations.Machine)

	// Keep compatibility with running engines that predate directory-object
	// locks: their engine.pid lock must also exclude this startup. An unavailable
	// PID file is ambiguous and therefore fails closed before any security store.
	if e.locations.Machine == "" {
		return false, 0
	}
	e.securityDirectory = e.locations.Machine
	pidFile := filepath.Join(e.securityDirectory, "engine.pid")
	handle, err := acquireEnginePID(pidFile)
	if err != nil {
		if errors.Is(err, errEnginePIDOwned) {
			return failed("Brique failed to start: security directory is already owned: %s\n", err)
		}
		return failed("Brique failed to start: engine.pid is unavailable: %s\n", err)
	}
	e.onRelease(func() { releaseEnginePID(handle, pidFile) })
	return false, 0
}

func (e *engineRun) startLocalControl() (bool, int) {
	runtimeDirectory, err := localruntime.ResolveDiscoveryDirectory(e.flags.runtimeDirectory)
	if err != nil {
		return failed("Brique failed to start local control: %s\n", err)
	}
	e.runtimeDirectory = runtimeDirectory
	rootObject, err := locking.DirectoryObjectIdentity(e.rootDir)
	if err != nil {
		return failed("Brique failed to identify root for local control: %s\n", err)
	}
	generation, err := localruntime.NewGeneration()
	if err != nil {
		return failed("Brique failed to create local control generation: %s\n", err)
	}
	e.generation = generation
	localControl, err := localruntime.StartControl(localruntime.ControlOptions{
		DiscoveryDirectory: runtimeDirectory, RootPath: e.rootDir,
		RootObject: rootObject, Generation: generation,
		Diagnose: e.registry.DiagnoseConnection,
	})
	if err != nil {
		return failed("Brique failed to start local control: %s\n", err)
	}
	e.localControl = localControl
	e.onRelease(func() {
		if err := localControl.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "Local control shutdown failed: %s\n", err)
		}
	})
	return false, 0
}

// startSecurity starts the security runtime when the instance has a security
// directory, and activates or adopts its generation.
func (e *engineRun) startSecurity() (bool, int) {
	if e.locations.Machine == "" {
		return false, 0
	}
	f := e.flags
	closedWorld, err := securitycatalog.Build(e.rootDir)
	if err != nil {
		return failed("Brique security catalog failed to initialize: %s\n", err)
	}
	manager, err := securitymanager.Start(securitymanager.Options{
		SecurityDirectory: e.locations.Machine, PolicyDirectory: e.locations.Policy, InitialGeneration: f.securityGeneration,
		ExpectedMessageKeyID:    f.expectedSecurityKey,
		RequireReadOnlyKeyFiles: true,
		AuditMaxFileMiB:         f.auditMaxFileMiB, AuditRetentionDays: f.auditRetentionDays,
	}, closedWorld, e.registry)
	if err != nil {
		return failed("Brique security runtime failed to initialize: %s\n", err)
	}
	e.securityManager = manager
	// The orderly stop closes it itself, and reports its failure in the exit code.
	e.onRelease(func() { _ = e.securityManager.Close() })
	if f.expectedSecurityKey != "" {
		if err := manager.Reload(closedWorld); err != nil {
			return failed("Brique security activation before readiness failed: %s\n", err)
		}
		installPreparedSecurityControl(e.localControl, manager, e.rootDir)
		return false, 0
	}
	if err := manager.AdoptInstalled(closedWorld); err != nil {
		// Generations installed while the engine was stopped (or that a reload refused) are
		// adopted now. A refused one leaves the engine on its durable generation, as before;
		// only a publication failure stops it.
		fmt.Fprintf(os.Stderr, "Security generations installed meanwhile were not adopted: %s\n", err)
		if errors.Is(err, securitymanager.ErrPublication) {
			return true, 1
		}
	}
	return false, 0
}

// startRoot starts the root Context and checks what the deployment requires of
// it, then that the supervisor is still there.
func (e *engineRun) startRoot() (bool, int) {
	f := e.flags
	root, err := context.NewDeployedRoot(e.rootDir, e.registry, f.deploymentWebOrigin)
	if err != nil {
		return failed("Brique root context failed to initialize: %s\n", err.Error())
	}
	if root == nil || root.State() == shared.ContextFailed {
		return failed("Brique root context failed to initialize\n")
	}
	e.root = root
	e.onRelease(func() { e.root.Stop() })
	if f.deploymentSignedIngress || f.deploymentIdentifiedBrowser {
		loop, ok := root.RootCommunicationLoop()
		browserOrigin := ""
		if f.deploymentIdentifiedBrowser {
			browserOrigin = f.deploymentWebOrigin
		}
		if !ok || !loop.HasDeploymentHTTPSIngress(deployment.SignedLoopback, deployment.SignedPath, browserOrigin) {
			return failed("Brique failed to start: deployment signed HTTPS listener is unavailable\n")
		}
	}
	if supervisorLifetimeAlreadyLost(e.supervisorLost) {
		return failed("Brique launcher supervisor was lost during startup\n")
	}
	return false, 0
}

// startIngress starts the browser bridge and the public web ingress, then
// publishes the UI address and readiness through local control.
func (e *engineRun) startIngress() (bool, int) {
	browserBridge, err := startBrowserBridge(e.root, e.runtimeDirectory, e.localControl)
	if err != nil {
		return failed("Brique browser bridge failed to start: %s\n", err)
	}
	e.browserBridge = browserBridge
	e.onRelease(func() { _ = e.browserBridge.Close() })
	if e.flags.webPublication != "" && e.registry.SecurityRuntime() != nil {
		publicWeb, err := startPublicWeb(e.root, e.localControl)
		if err != nil {
			return failed("Brique public web ingress failed to start: %s\n", err)
		}
		e.publicWeb = publicWeb
		e.onRelease(func() { _ = e.publicWeb.Close() })
	}
	if err := e.localControl.SetUIWebSocketAddress(e.registry.WebSocketListenerAddr()); err != nil {
		return failed("Brique local control failed to publish UI address: %s\n", err)
	}
	if err := e.localControl.SetState(localruntime.StateReady); err != nil {
		return failed("Brique local control failed to publish readiness: %s\n", err)
	}
	return false, 0
}

// serveUntilStopped serves signals, security reloads, a local control stop and
// the loss of the supervisor until one of them stops the engine, then stops it.
func (e *engineRun) serveUntilStopped() int {
	if e.securityManager != nil && e.securityDirectory != "" {
		// Where the platform has no SIGHUP, brique-sec asks for a reload through a file.
		defer startReloadWatcher(e.securityDirectory, e.sigCh)()
	}
	reloadRequests := make(chan struct{}, 1)
	reloadResults := make(chan error, 1)
	reloadStop := make(chan struct{})
	var reloadWorkers sync.WaitGroup
	if e.securityManager != nil {
		reloadWorkers.Add(1)
		go func() {
			defer reloadWorkers.Done()
			runSecurityReloadWorker(e.rootDir, e.securityManager, securitycatalog.Build, reloadRequests, reloadResults, reloadStop)
		}()
	}
	shutdownSignal, exitCode := e.waitForStop(reloadRequests, reloadResults)
	fmt.Printf("Stopping... (signal=%v)\n", shutdownSignal)
	// The stop has a budget: past it, the engine exits by itself, with a failure code, before its supervisor kills it.
	forcedStop := time.AfterFunc(engineStopBudget, func() {
		fmt.Fprintf(os.Stderr, "Brique did not stop within %s: forced exit.\n", engineStopBudget)
		os.Exit(1)
	})
	defer forcedStop.Stop()
	if err := e.localControl.SetState(localruntime.StateStopping); err != nil {
		fmt.Fprintf(os.Stderr, "Local control failed to publish stopping state: %s\n", err)
	}
	go func() {
		for sig := range e.sigCh {
			if sig != syscall.SIGHUP {
				fmt.Println("Force exit.")
				os.Exit(1)
			}
		}
	}()
	close(reloadStop)
	reloadWorkers.Wait()
	return e.stop(exitCode)
}

// waitForStop returns the signal that stops the engine and the exit code it
// implies. A SIGHUP asks for a security reload and is not a stop.
func (e *engineRun) waitForStop(reloadRequests chan<- struct{}, reloadResults <-chan error) (os.Signal, int) {
	for {
		select {
		case sig := <-e.sigCh:
			if sig != syscall.SIGHUP {
				return sig, 0
			}
			if e.securityManager == nil {
				fmt.Println("Security reload ignored: security is not configured.")
				continue
			}
			select {
			case reloadRequests <- struct{}{}:
				fmt.Println("Security reload requested.")
			default:
				fmt.Println("Security reload coalesced with an outstanding request.")
			}
		case err := <-reloadResults:
			if err == nil {
				fmt.Println("Security generation reloaded.")
				continue
			}
			fmt.Fprintf(os.Stderr, "Security reload rejected: %s\n", err)
			if errors.Is(err, securitymanager.ErrPublication) {
				return syscall.SIGTERM, 1
			}
		case <-e.localControl.StopRequested():
			return syscall.SIGTERM, 0
		case <-e.supervisorLost:
			fmt.Fprintln(os.Stderr, "Brique launcher supervisor was lost: stopping.")
			return syscall.SIGTERM, 1
		}
	}
}

// stop is the orderly stop: the ingress first, then the root, then security,
// whose failure to close is a failure code. Local control, engine.pid and the
// locks are released by release.
func (e *engineRun) stop(exitCode int) int {
	if err := e.browserBridge.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "Browser bridge shutdown failed: %s\n", err)
	}
	if e.publicWeb != nil {
		if err := e.publicWeb.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "Public web shutdown failed: %s\n", err)
		}
	}
	e.root.Stop()
	if err := e.securityManager.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "Security runtime shutdown failed: %s\n", err)
		exitCode = 1
	}
	fmt.Println("Stopped.")
	return exitCode
}

func installPreparedWrappers(registry *junction.ContextCommRegistry, root, manifest, digest string) error {
	if manifest == "" || digest == "" {
		return errors.New("prepared_wrappers and prepared_wrappers_digest are both required")
	}
	if runtime.GOOS != "linux" {
		return errors.New("prepared wrapper engine profile requires Linux")
	}
	info, err := os.Lstat(manifest)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("prepared wrapper manifest must be a regular file")
	}
	file, err := os.Open(manifest)
	if err != nil {
		return err
	}
	defer file.Close()
	inventory, err := deployment.ReadPrepared(file, digest, runtime.GOOS+"/"+runtime.GOARCH, deployment.WrapperImageRoot)
	if err != nil {
		return err
	}
	if err := context.ValidatePreparedTree(root, inventory); err != nil {
		return err
	}
	return registry.InstallPreparedWrappers(inventory)
}
