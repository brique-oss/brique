/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/deploy"
	"brique_engine/engine/security/hostdir"
	"brique_engine/engine/security/policysrc"
	"brique_engine/platform/locking"
)

var (
	remoteFingerprint = regexp.MustCompile(`^bk1_[A-Za-z0-9_-]{43}$`)
	stageName         = regexp.MustCompile(`^\.brique-install\.[A-Za-z0-9]{10}$`)
	composeProject    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
)

type deployRequest struct {
	deploymentTarget
	Platform    string `json:"platform"`
	Alias       string `json:"alias"`
	PauseSource bool   `json:"pause_source,omitempty"`
	WebOrigin   string `json:"web_origin,omitempty"`
	BindIP      string `json:"bind_ip,omitempty"`
	ProxyImage  string `json:"proxy_image,omitempty"`
	// Image is the image built on the destination or here from the deploy/ definition. The web API builds no other
	// image: an image made by hand is installed from the command line (review F-18).
	Image string `json:"-"`
	// BuildOn is where an automatic image is built: "destination" or "local"; empty takes the deploy/ default.
	BuildOn string `json:"build_on,omitempty"`
	// gitURL is the origin of the local instance repository, when the deployment is versioned with Git; GitImage is
	// the Git administration image built on the server.
	gitURL   string
	GitImage string `json:"-"`
}

type deployJob struct {
	Target      *deploymentTarget `json:"target,omitempty"`
	Step        string            `json:"step"`
	StepSince   time.Time         `json:"step_since,omitzero"`
	Running     bool              `json:"running"`
	Error       string            `json:"error,omitempty"`
	Remote      *remoteDeployment `json:"remote,omitempty"`
	sourceAlias string
}

// advance makes step the current step of the job. A new step starts its clock, which the page shows as the time spent
// on it; the same step announced again keeps it.
func (job *deployJob) advance(step string) {
	if step != job.Step || job.StepSince.IsZero() {
		job.StepSince = time.Now().UTC()
	}
	job.Step = step
}

func (ui *WebUI) deploymentJob(r *http.Request) (any, int, error) {
	alias := r.PathValue("alias")
	if r.Method == http.MethodGet {
		ui.deploymentMu.Lock()
		defer ui.deploymentMu.Unlock()
		return ui.deployments[alias], 0, nil
	}
	var request deployRequest
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	if err := request.deploymentTarget.validate(); err != nil {
		return nil, http.StatusBadRequest, err
	}
	if !composeProject.MatchString(request.Alias) || len(request.Alias) > 48 || request.Alias == hostdir.TemplateInstanceID {
		return nil, http.StatusBadRequest, errors.New("enter an instance name with lowercase letters, digits, hyphens or underscores")
	}
	if request.BuildOn != "" && request.BuildOn != buildOnDestination && request.BuildOn != buildHere {
		return nil, http.StatusBadRequest, errors.New("build the image on the destination or on this computer")
	}
	if request.Platform != "linux/amd64" && request.Platform != "linux/arm64" {
		return nil, http.StatusBadRequest, errors.New("check the destination first")
	}
	lock, busy := ui.tryEngineLock(alias)
	if busy != nil {
		return nil, http.StatusLocked, busy
	}
	defer lock.Unlock()
	instance, err := ui.options.Store.Get(alias)
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	if instance.Prepared != nil {
		return nil, http.StatusConflict, errors.New("select an editable local instance")
	}
	// The web server image of an automatic deployment comes from the deploy/ definition, like every other image.
	if request.WebOrigin != "" && request.ProxyImage == "" {
		if definition, err := deploymentDefinition(instance); err == nil {
			if images, err := readDeploymentImages(definition); err == nil {
				request.ProxyImage = images.Images["web_proxy"]
			}
		}
	}
	if err := request.validateWeb(instance); err != nil {
		return nil, http.StatusBadRequest, err
	}
	// A local instance that is a Git repository with an origin is deployed on a branch of its own.
	if request.gitURL, err = deploymentGitOrigin(r.Context(), filepath.Dir(instance.RootPath)); err != nil {
		return nil, http.StatusBadRequest, err
	}
	ui.deploymentMu.Lock()
	defer ui.deploymentMu.Unlock()
	for _, current := range ui.deployments {
		if current.Running {
			return nil, http.StatusConflict, inProgress("a deployment is already running")
		}
	}
	job := deployJob{Target: &request.deploymentTarget, Step: "Checking destination", Running: true}
	ui.deployments[alias] = job
	go ui.installDeployment(ui.workspaceContext, instance, request)
	return job, 0, nil
}

func (ui *WebUI) installDeployment(parent context.Context, instance Instance, request deployRequest) {
	ctx, cancel := context.WithTimeout(parent, 45*time.Minute)
	defer cancel()
	job := deployJob{Target: &request.deploymentTarget, Step: "Checking destination", Running: true}
	update := func(step string) {
		job.advance(step)
		ui.deploymentMu.Lock()
		ui.deployments[instance.Alias] = job
		ui.deploymentMu.Unlock()
	}
	defer func() { job.Running = false; update(job.Step) }()
	if err := ui.runInstallDeployment(ctx, instance, request, update, func(remote *remoteDeployment) { job.Remote = remote }); err != nil {
		job.Error = err.Error()
		return
	}
	update("Deployment ready")
}

const stageInstallation = `set -eu
dir=$1
[ "$(id -u)" = 10001 ] || { echo 'Use a deployment SSH account with UID 10001 (the Brique container user).' >&2; exit 1; }
command -v flock >/dev/null
command -v tar >/dev/null
parent=${dir%/*}
parent=${parent:-/}
umask 077
mktemp -d -- "${parent%/}/.brique-install.XXXXXXXXXX"
`

const readImageMetadata = `set -eu
image=$2
platform=$3
docker image inspect "$image" >/dev/null 2>&1 || docker pull --platform "$platform" "$image" >&2
test "$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$image")" = "$platform"
docker run --rm --pull never --network none --read-only --entrypoint /bin/cat "$image" /opt/brique/wrappers.digest
docker run --rm --pull never --network none --read-only --entrypoint /bin/cat "$image" /opt/brique/runtime/brique-runtime.json
`

const unpackInstallation = `set -eu
stage=$2
test -d "$stage" && test ! -L "$stage"
cd -- "$stage"
umask 077
tar --extract --file=- --no-same-owner --no-same-permissions
mkdir machine launcher
chmod 700 machine launcher
test -f instance/root/context.json
`

const preflightInstallation = `set -eu
stage=$2
image=$3
docker run --rm --pull never --network none --read-only \
  --mount "type=bind,src=$stage/instance,dst=/var/lib/brique/instance,readonly" "$image" check
`

const finishInstallation = `set -eu
dir=$1
stage=$2
cd -- "$stage"
umask 077
cat > deployment.json
test ! -e "$dir" && test ! -L "$dir"
mv --no-clobber --no-target-directory -- "$stage" "$dir"
test ! -e "$stage"
`

// undoInstallation moves an installed deployment back to its stage, before it was registered or started.
const undoInstallation = `set -eu
dir=$1
stage=$2
test -d "$dir" && test ! -L "$dir"
test ! -e "$stage" && test ! -L "$stage"
mv --no-clobber --no-target-directory -- "$dir" "$stage"
`

func (ui *WebUI) runInstallDeployment(ctx context.Context, instance Instance, request deployRequest, step func(string), registered func(*remoteDeployment)) error {
	if err := verifyRegisteredObjects(instance); err != nil {
		return err
	}
	target := request.deploymentTarget
	check, err := probeDeployment(ctx, target)
	if err != nil {
		return err
	}
	if request.Platform != check.Platform {
		return errors.New("the Docker platform changed since the destination check")
	}
	stageRaw, err := sshScript(ctx, target, nil, stageInstallation)
	if err != nil {
		return err
	}
	stage := strings.TrimSpace(string(stageRaw))
	if path.Dir(stage) != path.Dir(target.Directory) || !stageName.MatchString(path.Base(stage)) {
		return errors.New("the SSH host returned an invalid staging directory")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = sshScript(cleanup, target, nil, `if [ -d "$2" ] && [ ! -L "$2" ]; then rm -rf -- "$2"; fi`, stage)
	}()
	work, err := os.MkdirTemp("", "brique-deployment-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	step("Taking a consistent copy of the local instance")
	archive, err := ui.snapshotDeployment(instance, request, work)
	if err != nil {
		return err
	}
	defer archive.Close()
	step("Transferring instance data over SSH")
	if _, err := sshScript(ctx, target, archive, unpackInstallation, stage); err != nil {
		return err
	}
	if request.gitURL != "" {
		step("Versioning the deployment on its Git branch " + deploymentGitBranch(request.Alias))
		if err := prepareDeploymentGit(ctx, target, stage, instance, request); err != nil {
			return err
		}
	}
	if request.Image, err = buildAutomaticImage(ctx, target, stage, instance, request, archive, step); err != nil {
		return err
	}
	if _, err := sshScript(ctx, target, bytes.NewReader(deploymentAdminScript(request)), `set -eu; umask 077; cat > "$2/admin.new"; chmod 700 "$2/admin.new"; mv -f -- "$2/admin.new" "$2/admin"`, stage); err != nil {
		return fmt.Errorf("record the built image: %w", err)
	}
	step("Checking the image on the SSH host")
	runtimeInfo, wrapperDigest, err := remoteImage(ctx, request)
	if err != nil {
		return err
	}
	step("Checking the prepared Wrappers")
	if _, err := sshScript(ctx, target, nil, preflightInstallation, stage, request.Image); err != nil {
		return err
	}
	step("Creating the BriqueSec identity on the server")
	raw, err := sshScript(ctx, target, nil, `set -eu; cd -- "$2"; BRIQUE_DEPLOY_DIR="$2" exec ./admin security init --instance "$3"`, stage, request.Alias)
	if err != nil {
		return err
	}
	var fingerprint string
	for _, line := range strings.Split(string(raw), "\n") {
		if label, value, found := strings.Cut(line, ":"); found && strings.TrimSpace(label) == "instance signing key" {
			fingerprint = strings.TrimSpace(value)
		}
	}
	imageDigest, _ := deployment.ImageReferenceDigest(request.Image)
	manifest := deployment.Manifest{Format: deployment.Format, Version: deployment.Version, Alias: request.Alias,
		ExpectedPublicKeyFingerprint: fingerprint, Runtime: deployment.Runtime{Commit: runtimeInfo.Provenance.VCSRevision,
			ImageDigest: imageDigest, Platform: request.Platform, WrapperManifestDigest: wrapperDigest},
		Paths: deployment.Paths{Instance: path.Join(target.Directory, "instance"), Security: path.Join(target.Directory, "machine")}}
	if err := request.installWeb(ctx, stage, instance, &manifest); err != nil {
		return err
	}
	if request.gitURL != "" {
		manifest.Git = gitManifest(request.gitURL, request.Alias)
	}
	if err := manifest.Validate(); err != nil {
		return err
	}
	content, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	// What can fail is done in the stage, before the deployment is in place (review F-10): the maintenance launcher,
	// without which backups and switches cannot run, and the Git administration image.
	staged := target
	staged.Directory = stage
	runtimeDirectory, err := deploymentRuntime(request.Platform)
	if err != nil {
		return fmt.Errorf("the maintenance launcher for %s: %w", request.Platform, err)
	}
	step("Installing the maintenance launcher on the server")
	if err := installHostLauncher(ctx, staged, runtimeDirectory); err != nil {
		return err
	}
	if request.gitURL != "" {
		step("Building the Git administration image")
		if request.GitImage, err = installDeploymentGitImage(ctx, staged, instance, request.Alias); err != nil {
			return err
		}
		if _, err := sshScript(ctx, staged, bytes.NewReader(deploymentAdminScript(request)), `set -eu; umask 077; cat > "$1/admin.new"; chmod 700 "$1/admin.new"; mv -f -- "$1/admin.new" "$1/admin"`); err != nil {
			return fmt.Errorf("record the Git image: %w", err)
		}
	}
	if _, err := sshScript(ctx, target, bytes.NewReader(append(content, '\n')), finishInstallation, stage); err != nil {
		return fmt.Errorf("install the prepared deployment: %w", err)
	}
	// BriqueSec checks that the deployment is at the paths of its deployment.json, so the certificate of outerCtx is
	// made in place. When it fails, the deployment goes back to the stage, which is removed: nothing stays installed
	// or registered, and the deployment can be made again.
	step("Preparing the HTTPS interface that sends to other instances")
	if err := request.installOuterInterface(ctx); err != nil {
		if _, undo := sshScript(context.WithoutCancel(ctx), target, nil, undoInstallation, stage); undo != nil {
			return fmt.Errorf("%w; the deployment stays at %s on %s: remove it before deploying again", err, target.Directory, target.Host)
		}
		return err
	}
	entry, err := ui.options.Store.rememberRemote(target, manifest, true, instance.Alias)
	if err != nil {
		return fmt.Errorf("installed on %s at %s; register it from Remote: %w", target.Host, target.Directory, err)
	}
	registered(&entry)
	// The first start is the one step left after the registration: Start in Remote does it again.
	step("Starting the remote instance")
	if _, err := entry.admin(ctx, nil, "start"); err != nil {
		return fmt.Errorf("installed and registered, but the first start failed; Start in Remote tries again: %w", err)
	}
	return nil
}

func remoteImage(ctx context.Context, request deployRequest) (RuntimeManifest, string, error) {
	raw, err := sshScript(ctx, request.deploymentTarget, nil, readImageMetadata, request.Image, request.Platform)
	if err != nil {
		return RuntimeManifest{}, "", err
	}
	digest, manifest, _ := bytes.Cut(raw, []byte("\n"))
	var runtimeInfo RuntimeManifest
	if !strings.HasPrefix(string(digest), "sha256:") || !sha256Pattern.MatchString(strings.TrimPrefix(string(digest), "sha256:")) || json.Unmarshal(manifest, &runtimeInfo) != nil ||
		runtimeInfo.Platform.OS+"/"+runtimeInfo.Platform.Arch != request.Platform {
		return RuntimeManifest{}, "", errors.New("image does not contain a compatible prepared Brique runtime")
	}
	if err := requireColdStateContract(runtimeInfo); err != nil {
		return RuntimeManifest{}, "", err
	}
	return runtimeInfo, string(digest), nil
}

func (ui *WebUI) snapshotDeployment(instance Instance, request deployRequest, work string) (result *os.File, resultErr error) {
	guard := ui.engineLock(instance.Alias)
	guard.Lock()
	defer guard.Unlock()
	lock, err := locking.AcquireDirectoryLock(instance.RootPath)
	if errors.Is(err, locking.ErrDirectoryLocked) && request.PauseSource {
		sourceStatus, statusErr := ui.call(LauncherControlRequest{Operation: "status", Alias: instance.Alias})
		if statusErr != nil || sourceStatus.Status == nil || sourceStatus.Status.State != StateReady || !sourceStatus.Status.Owned {
			return nil, errors.New("the local source can only be paused if it is ready and owned by this Launcher")
		}
		stopped, stopErr := ui.call(LauncherControlRequest{Operation: "stop", Alias: instance.Alias})
		if stopErr != nil {
			return nil, stopErr
		}
		defer func() {
			started, err := ui.call(LauncherControlRequest{Operation: "start", Alias: instance.Alias})
			if err == nil && (started.Status == nil || started.Status.State != StateReady) {
				err = errors.New("the source did not return to ready")
			}
			if err != nil {
				if result != nil {
					result.Close()
					result = nil
				}
				resultErr = errors.Join(resultErr, fmt.Errorf("restore the local source: %w", err))
			}
		}()
		if stopped.Status == nil || stopped.Status.State != StateStopped {
			return nil, errors.New("the local source did not stop for the snapshot")
		}
		lock, err = locking.AcquireDirectoryLock(instance.RootPath)
	}
	if errors.Is(err, locking.ErrDirectoryLocked) {
		return nil, errors.New("stop the local instance or allow the Launcher to pause it for the copy")
	}
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if lock.Identity().Key() != instance.RootObject.Key() {
		return nil, errors.New("the local instance directory changed")
	}

	file, err := os.OpenFile(filepath.Join(work, "snapshot.tar"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	writer := tar.NewWriter(file)
	err = errors.Join(writeDeploymentArchive(writer, instance, request), writer.Close())
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func writeDeploymentArchive(writer *tar.Writer, instance Instance, request deployRequest) error {
	for _, name := range []string{"instance", "instance/security", "deploy"} {
		if err := writer.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeDir, Mode: 0o700}); err != nil {
			return err
		}
	}
	policy, err := deployAccessSource(instance.RootPath, request.Alias)
	if err != nil {
		return err
	}
	if err := writeDeployFile(writer, "instance/security/access.json", policy, 0o600); err != nil {
		return err
	}
	// The root descriptor of every deployed copy is rewritten for the server (deployedRootDescriptor): its outerCtx
	// sends to peers, and receives behind Caddy when an origin is set. The local one stays as it is.
	rootDescriptor := filepath.Join(instance.RootPath, "context.json")
	skipRoot := func(file string, entry fs.DirEntry) bool {
		return file == rootDescriptor || skipDeploymentData(file, entry)
	}
	if err := archiveTreeFiltered(writer, "instance/root", instance.RootPath, skipRoot); err != nil {
		return err
	}
	{
		raw, err := readColdFile(rootDescriptor, 4<<20)
		if err != nil {
			return err
		}
		if raw, err = deployedRootDescriptor(raw); err != nil {
			return err
		}
		if err := writeDeployFile(writer, "instance/root/context.json", raw, 0o600); err != nil {
			return err
		}
	}
	// The deployment definition travels with the deployed copy, so an update builds from it on the server.
	if definition, err := deploymentDefinition(instance); err == nil {
		if err := archiveTreeFiltered(writer, "instance/deploy", definition, skipBuildOutput); err != nil {
			return err
		}
	}
	// A versioned deployment carries the repository, without the local hooks; the server gives it its own configuration.
	if request.gitURL != "" {
		if err := archiveTreeFiltered(writer, "instance/.git", filepath.Join(filepath.Dir(instance.RootPath), ".git"), skipGitHooks); err != nil {
			return err
		}
	}
	// What the image is built from besides root/: the Wrapper libraries and the Python requirements (never a venv).
	instanceDirectory := filepath.Dir(instance.RootPath)
	for _, name := range []string{"wrapper", "envs"} {
		if source := filepath.Join(instanceDirectory, name); isDirectory(source) {
			if err := archiveTreeFiltered(writer, "instance/"+name, source, skipBuildOutput); err != nil {
				return err
			}
		}
	}
	files, err := fs.ReadDir(deploy.Files, ".")
	if err != nil {
		return err
	}
	for _, entry := range files {
		raw, err := deploy.Files.ReadFile(entry.Name())
		if err != nil {
			return err
		}
		if err := writeDeployFile(writer, "deploy/"+entry.Name(), raw, 0o700); err != nil {
			return err
		}
	}
	if err := writeDeployFile(writer, "admin", deploymentAdminScript(request), 0o700); err != nil {
		return err
	}
	return request.archivePublication(writer, instance)
}

// deploymentAdminScript is the deployment's ./admin entry point: the environment brique-admin runs with. An automatic
// deployment writes it again once its image is built, since the image is not known when the instance is archived.
func deploymentAdminScript(request deployRequest) []byte {
	script := "#!/bin/sh\nset -eu\ncd -- \"$(dirname -- \"$0\")\"\n" +
		"export BRIQUE_DEPLOY_DIR=\"${BRIQUE_DEPLOY_DIR:-$(pwd -P)}\"\n" +
		"export BRIQUE_PROJECT=" + shellArgument(deploymentProject(request.Alias, request.Directory)) + "\n" +
		"export BRIQUE_IMAGE=" + shellArgument(request.Image) + "\n"
	if request.WebOrigin != "" {
		script += "export BRIQUE_PUBLICATION_DIR=\"$BRIQUE_DEPLOY_DIR/publication\"\n"
		// During BriqueSec provisioning the proxy and its trust directory are not required.
		script += "export BRIQUE_BIND_IP=" + shellArgument(request.BindIP) + "\nexport BRIQUE_PROXY_IMAGE=" + shellArgument(request.ProxyImage) + "\n"
	}
	if request.GitImage != "" {
		script += "export BRIQUE_GIT_IMAGE=" + shellArgument(request.GitImage) + "\n"
	}
	// The native launcher ./admin uses for backups and runtime switches, installed with the deployment: that of the
	// deployment worked on, else that of the deployment holding this ./admin (a restore names a directory that does
	// not exist yet).
	script += "for launcher in \"$BRIQUE_DEPLOY_DIR/host/brique-launcher\" \"$(pwd -P)/host/brique-launcher\"; do\n" +
		"  if [ -x \"$launcher\" ]; then export BRIQUE_HOST_LAUNCHER=\"${BRIQUE_HOST_LAUNCHER:-$launcher}\"; break; fi\n" +
		"done\n"
	script += "exec ./deploy/brique-admin \"$@\"\n"
	return []byte(script)
}

// skipBuildOutput leaves out what a build produces: the image compiles and installs its own.
func skipBuildOutput(file string, entry fs.DirEntry) bool {
	switch entry.Name() {
	case ".DS_Store", ".git", "target", "venv", ".venv", "node_modules", "__pycache__", ".pytest_cache", "build":
		return true
	}
	return false
}

func skipDeploymentData(file string, entry fs.DirEntry) bool {
	name := entry.Name()
	if name == ".DS_Store" || name == ".git" || strings.HasPrefix(name, ".brique-root.lock") || name == ".brique.lock" {
		return true
	}
	if !entry.IsDir() {
		return false
	}
	switch name {
	case "build", "tmp", "trace", "projection", "venv", "node_modules", ".spark":
		_, err := os.Stat(filepath.Join(filepath.Dir(file), "context.json"))
		return err == nil
	case "target":
		// Cargo's build directory, next to the Wrapper's Cargo.toml: the image compiles the Wrapper itself.
		_, err := os.Stat(filepath.Join(filepath.Dir(file), "Cargo.toml"))
		return err == nil
	case "__pycache__":
		return true
	}
	return false
}

func deployAccessSource(root, alias string) ([]byte, error) {
	policyPath := filepath.Join(hostdir.PolicyDirectory(root), "access.json")
	if _, err := os.Lstat(policyPath); errors.Is(err, os.ErrNotExist) {
		return json.Marshal(&policysrc.Source{Format: policysrc.Format, Version: policysrc.Version,
			InstanceID: alias, PolicyID: "access", Principals: map[string]*policysrc.Principal{}})
	}
	raw, err := readColdFile(policyPath, 1<<20)
	if err != nil {
		return nil, err
	}
	policy, err := policysrc.Decode(raw)
	if err != nil {
		return nil, err
	}
	policy.InstanceID = alias
	for id, principal := range policy.Principals {
		// "local" is trust.PrincipalKindLocal; the launcher does not import the engine core.
		if principal.Kind != "local" {
			delete(policy.Principals, id)
		}
	}
	policy.Peers = nil
	if err := policysrc.Validate(policy); err != nil {
		return nil, err
	}
	return json.MarshalIndent(policy, "", "  ")
}

func writeDeployFile(writer *tar.Writer, name string, value []byte, mode int64) error {
	if err := writer.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(value))}); err != nil {
		return err
	}
	_, err := writer.Write(value)
	return err
}
