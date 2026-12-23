/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"brique_engine/deploy"
)

// The automatic image of a deployment (engine/README.md, "Deploy from Brique Launcher"): the instance's deploy/
// definition, or the template's, is applied on the destination; nothing about images is asked.

const deploymentImagesFormat = "brique.deployment.images"

// deploymentImages is deploy/images.json: the images the recipes start from, pinned by digest.
type deploymentImages struct {
	Format  string            `json:"format"`
	Version string            `json:"version"`
	Images  map[string]string `json:"images"`
	// Build is where the image is built by default: "destination" (the default) or "local", this computer.
	Build string `json:"build,omitempty"`
}

const (
	buildOnDestination = "destination"
	buildHere          = "local"
)

func (images deploymentImages) buildOn(requested string) string {
	if requested != "" {
		return requested
	}
	if images.Build != "" {
		return images.Build
	}
	return buildOnDestination
}

var deploymentImageRoles = []string{"base", "builder", "go", "rust"}

func readDeploymentImages(definition string) (deploymentImages, error) {
	raw, err := readColdFile(filepath.Join(definition, "images.json"), 1<<20)
	if err != nil {
		return deploymentImages{}, fmt.Errorf("deploy/images.json: %w", err)
	}
	var images deploymentImages
	if err := json.Unmarshal(raw, &images); err != nil || images.Format != deploymentImagesFormat || images.Version != "1" {
		return deploymentImages{}, errors.New("deploy/images.json is not a brique.deployment.images version 1 document")
	}
	if images.Build != "" && images.Build != buildOnDestination && images.Build != buildHere {
		return deploymentImages{}, errors.New(`deploy/images.json: "build" is "destination" or "local"`)
	}
	for _, role := range deploymentImageRoles {
		if err := validateImageReference(images.Images[role]); err != nil {
			return deploymentImages{}, fmt.Errorf("deploy/images.json, image %q: %w", role, err)
		}
	}
	if proxy := images.Images["web_proxy"]; proxy != "" {
		if err := validateImageReference(proxy); err != nil {
			return deploymentImages{}, fmt.Errorf("deploy/images.json, image %q: %w", "web_proxy", err)
		}
	}
	for _, name := range []string{"Dockerfile", "Dockerfile.builder"} {
		if !isFile(filepath.Join(definition, name)) {
			return deploymentImages{}, fmt.Errorf("the deployment definition has no %s", name)
		}
	}
	return images, nil
}

// launcherDirectoryForTests replaces launcherDirectory in the tests of this package: a test binary does not live in
// a bin/ with the Linux runtimes next to it. Nothing else sets it.
var launcherDirectoryForTests string

// launcherDirectory is the directory that holds the launcher's bin/: the repository built by npm run setup, or the
// support directory of the installed application. The template and the Linux runtimes live next to bin/ in both.
func launcherDirectory() (string, error) {
	if launcherDirectoryForTests != "" {
		return launcherDirectoryForTests, nil
	}
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	return filepath.Dir(filepath.Dir(executable)), nil
}

// deploymentDefinition is the deploy/ directory of the instance, or the template's when the instance has none.
func deploymentDefinition(instance Instance) (string, error) {
	own := filepath.Join(filepath.Dir(instance.RootPath), "deploy")
	if isFile(filepath.Join(own, "images.json")) {
		return own, nil
	}
	base, err := launcherDirectory()
	if err != nil {
		return "", err
	}
	template := filepath.Join(base, "templates", "instance", "deploy")
	if !isFile(filepath.Join(template, "images.json")) {
		return "", errors.New("the instance has no deploy/ definition and the launcher carries no template one")
	}
	return template, nil
}

// deploymentRuntime is the Linux runtime package the launcher carries for platform (npm run setup builds it).
func deploymentRuntime(platform string) (string, error) {
	base, err := launcherDirectory()
	if err != nil {
		return "", err
	}
	directory := filepath.Join(base, "runtime", strings.ReplaceAll(platform, "/", "-"))
	if !isFile(filepath.Join(directory, "brique-runtime.json")) {
		return "", fmt.Errorf("this launcher carries no %s runtime: run npm run setup", platform)
	}
	return directory, nil
}

// writeDeploymentBuildContext streams, as a tar, what the destination builds from: runtime/ (the Linux runtime),
// deploy/ (the definition, with the launcher's prepared-entrypoint.sh) and the build script.
func writeDeploymentBuildContext(output io.Writer, runtimeDirectory, definition string) error {
	archive := tar.NewWriter(output)
	// Every entry carries a real modification time. Docker's builder decides from size and time whether a file of a
	// build context changed: with one fixed time, a rebuilt binary of the same size was taken from its cache with its
	// old content, and the image failed its runtime integrity check.
	now := time.Now()
	add := func(name string, mode int64, content []byte) error {
		if err := archive.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(content)), Typeflag: tar.TypeReg, ModTime: now}); err != nil {
			return err
		}
		_, err := archive.Write(content)
		return err
	}
	tree := func(source, prefix string) error {
		return filepath.WalkDir(source, func(file string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			relative, err := filepath.Rel(source, file)
			if err != nil || relative == "." {
				return err
			}
			name := prefix + "/" + filepath.ToSlash(relative)
			info, err := entry.Info()
			if err != nil {
				return err
			}
			switch {
			case entry.IsDir():
				return archive.WriteHeader(&tar.Header{Name: name + "/", Mode: 0o755, Typeflag: tar.TypeDir, ModTime: info.ModTime()})
			case info.Mode().IsRegular():
				content, err := os.ReadFile(file)
				if err != nil {
					return err
				}
				// From Windows no file has an executable bit: the program is recognised by its content.
				mode := int64(0o644)
				if info.Mode()&0o111 != 0 || runtime.GOOS == "windows" && looksExecutable(content) {
					mode = 0o755
				}
				if err := archive.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(content)), Typeflag: tar.TypeReg, ModTime: info.ModTime()}); err != nil {
					return err
				}
				_, err = archive.Write(content)
				return err
			default:
				return fmt.Errorf("%s is not a regular file", file)
			}
		})
	}
	if err := tree(runtimeDirectory, "runtime"); err != nil {
		return err
	}
	if err := tree(definition, "deploy"); err != nil {
		return err
	}
	entrypoint, err := deploy.Files.ReadFile("prepared-entrypoint.sh")
	if err != nil {
		return err
	}
	if err := add("deploy/prepared-entrypoint.sh", 0o755, entrypoint); err != nil {
		return err
	}
	if err := add("build.sh", 0o755, []byte(buildDeploymentImage)); err != nil {
		return err
	}
	return archive.Close()
}

// buildDeploymentImage builds the image from <stage>: instance/ and build/ (runtime/, deploy/). It runs on the
// destination, or on this computer for a local build. The containers receive their files through a Docker volume
// filled and emptied by tar, never through a bind mount, so it works whatever machine the Docker daemon runs on (on
// macOS, a virtual machine that does not see every directory). Its last line is the image reference:
// brique-local/<alias>@sha256:<id>.
const buildDeploymentImage = "set -eu\n" + buildProgressScript + `# $1 is the deployment directory (sshScript); the arguments follow.
stage=$2; platform=$3; alias=$4; builder=$5; base=$6; go=$7; rust=$8; key=$9; project=${10}
export COPYFILE_DISABLE=1 # macOS tar: no AppleDouble files in the archives
cd -- "$stage/build"
progress 'Preparing the builder image'
docker build -q --platform "$platform" -f deploy/Dockerfile.builder \
  --build-arg BUILDER_IMAGE="$builder" --build-arg GO_IMAGE="$go" --build-arg RUST_IMAGE="$rust" \
  -t "brique-builder:$key" deploy >&2
volume=$(docker volume create)
trap 'docker volume rm -f "$volume" >/dev/null 2>&1 || true' EXIT
in_builder() { docker run --rm -i --platform "$platform" --user 0:0 --mount "type=volume,src=$volume,dst=/stage" --entrypoint /bin/sh "brique-builder:$key" -ec "$@"; }
progress 'Copying the instance into the builder'
tar --no-xattrs -C "$stage" -cf - instance build/runtime | in_builder 'tar -xf - -C /stage && mkdir -p /stage/work'
in_builder '/stage/build/runtime/bin/brique-launcher deployment prepare-wrappers /stage/instance/root /stage/work "$1"' sh "$platform" >&2
mkdir -p work manifest
progress 'Sealing the Wrapper inventory'
in_builder '/stage/build/runtime/bin/brique-launcher deployment seal-wrappers /stage/instance/root /stage/work/plan.json /stage/work/wrapper-artifacts' > manifest/wrappers.json
in_builder 'tar -cf - -C /stage/work wrapper-artifacts' | tar -xf - -C work
` + assembleRuntimeImage

// assembleRuntimeImage is the end of an image build, from <stage>/build with runtime/, deploy/,
// work/wrapper-artifacts/ and manifest/wrappers.json: the runtime image from deploy/Dockerfile, labelled with its
// deployment ($project, deploymentImageLabel) so the retention of another deployment of the same alias on the server
// leaves it alone, a tag of its own digest, the build files removed, and its reference printed last.
const assembleRuntimeImage = `progress 'Assembling the runtime image'
if command -v sha256sum >/dev/null; then sum=$(sha256sum manifest/wrappers.json); else sum=$(shasum -a 256 manifest/wrappers.json); fi
digest="sha256:${sum%% *}"
docker buildx build --progress plain --load --platform "$platform" -t "brique-local/$alias:$key" \
  --label "brique.deployment=$project" --build-arg BASE_IMAGE="$base" --build-arg WRAPPER_MANIFEST_DIGEST="$digest" \
  --build-context runtime-package=runtime --build-context wrapper-artifacts=work/wrapper-artifacts \
  --build-context wrapper-manifest=manifest deploy >&2
# Each image keeps a tag of its own digest, so a later build never takes the name of the installed one, which a
# runtime switch and a return to the previous image need.
id=$(docker image inspect --format '{{.Id}}' "brique-local/$alias:$key")
short=${id#sha256:}
short=$(printf '%.12s' "$short")
docker tag "brique-local/$alias:$key" "brique-local/$alias:$short"
docker rmi "brique-local/$alias:$key" >/dev/null
reference=$(docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "brique-local/$alias:$short" | grep "^brique-local/$alias@" | head -n 1)
case "$reference" in brique-local/*@sha256:*) ;; *) echo 'Docker gave the image no digest: use the containerd image store (the default since Docker 29).' >&2; exit 1 ;; esac
# The deployment keeps none of the build files.
cd -- "$stage"
rm -rf -- build
printf '%s\n' "$reference"
`

// rebuildRuntimeImage builds, for an update, the image of a new runtime with the Wrappers of the installed image
// ($6) taken out of it unchanged with their sealed inventory, so the runtime switch keeps the same Wrapper inventory.
const rebuildRuntimeImage = "set -eu\n" + buildProgressScript + `# $1 is the deployment directory (sshScript); the arguments follow.
stage=$2; platform=$3; alias=$4; base=$5; installed=$6; project=$7; key=update
cd -- "$stage/build"
mkdir -p work/wrapper-artifacts manifest
progress 'Taking the Wrappers of the installed image'
docker run --rm --platform "$platform" --network none --entrypoint /bin/sh "$installed" -ec 'tar -cf - -C /opt/brique/wrappers .' | tar -xf - -C work/wrapper-artifacts
docker run --rm --platform "$platform" --network none --entrypoint /bin/cat "$installed" /opt/brique/wrappers.json > manifest/wrappers.json
` + assembleRuntimeImage

var localImageReference = regexp.MustCompile(`^brique-local/[a-z0-9_-]+@sha256:[a-f0-9]{64}$`)

// buildAutomaticImage builds the image of the instance already transferred to stage, on the destination or on this
// computer as the request or the definition says, and returns its reference on the destination. archive is the
// instance archive that was transferred, read again when the image is built here.
func buildAutomaticImage(ctx context.Context, target deploymentTarget, stage string, instance Instance, request deployRequest, archive io.ReadSeeker, step func(string)) (string, error) {
	definition, err := deploymentDefinition(instance)
	if err != nil {
		return "", err
	}
	images, err := readDeploymentImages(definition)
	if err != nil {
		return "", err
	}
	runtimeDirectory, err := deploymentRuntime(request.Platform)
	if err != nil {
		return "", err
	}
	arguments := imageBuildArguments(images, definition, request.Platform, request.Alias, deploymentProject(request.Alias, request.Directory))
	var raw []byte
	switch images.buildOn(request.BuildOn) {
	case buildHere:
		if raw, err = buildImageHere(ctx, target, runtimeDirectory, definition, archive, arguments, step); err != nil {
			return "", err
		}
	case buildOnDestination:
		if raw, err = buildImageOnDestination(ctx, target, stage, runtimeDirectory, definition, arguments, step); err != nil {
			return "", err
		}
	default:
		return "", errors.New(`build the image on "destination" or "local"`)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	reference := lines[len(lines)-1]
	if !localImageReference.MatchString(reference) {
		return "", errors.New("the destination returned an unexpected image reference")
	}
	return reference, nil
}

// imageBuildArguments are the arguments of buildDeploymentImage after the stage. The same definition and images give
// the same builder key, which Docker's cache then reuses.
func imageBuildArguments(images deploymentImages, definition, platform, alias, project string) []string {
	sum := sha256.New()
	for _, role := range deploymentImageRoles {
		sum.Write([]byte(role + "=" + images.Images[role] + "\n"))
	}
	if raw, err := os.ReadFile(filepath.Join(definition, "Dockerfile.builder")); err == nil {
		sum.Write(raw)
	}
	key := hex.EncodeToString(sum.Sum(nil))[:16]
	return []string{platform, alias, images.Images["builder"], images.Images["base"], images.Images["go"], images.Images["rust"], key, project}
}

// buildImageOnDestination sends the runtime and the definition into <stage>/build on the destination and builds the
// image there from <stage>/instance. It returns the script's output, whose last line is the image reference.
func buildImageOnDestination(ctx context.Context, target deploymentTarget, stage, runtimeDirectory, definition string, arguments []string, step func(string)) ([]byte, error) {
	if err := sendBuildContext(ctx, target, stage, runtimeDirectory, definition, step); err != nil {
		return nil, err
	}
	const building = "Building the image on the destination"
	step(building + " (Wrappers compiled there; the first time takes a few minutes)")
	raw, err := sshScriptReporting(ctx, target, func(progress string) { step(building + " · " + progress) },
		buildDeploymentImage, append([]string{stage}, arguments...)...)
	if err != nil {
		return nil, fmt.Errorf("build the image on the destination (fix the instance's deploy/ if a Wrapper cannot be built): %w", err)
	}
	return raw, nil
}

// sendBuildContext puts the runtime and the definition into <stage>/build on the destination.
func sendBuildContext(ctx context.Context, target deploymentTarget, stage, runtimeDirectory, definition string, step func(string)) error {
	step("Sending the runtime and the deployment definition")
	produce := func(writer io.Writer) error { return writeDeploymentBuildContext(writer, runtimeDirectory, definition) }
	if err := sshPipe(ctx, target, produce, `set -eu; mkdir -m 700 -- "$2/build"; cd -- "$2/build"; tar --extract --file=- --no-same-owner`, stage); err != nil {
		return fmt.Errorf("send the build context: %w", err)
	}
	return nil
}

// buildImageHere builds the image with this computer's Docker, from the same archive and build context the
// destination would use, then loads it on the destination, where it keeps its digest. It returns the reference.
func buildImageHere(ctx context.Context, target deploymentTarget, runtimeDirectory, definition string, archive io.ReadSeeker, arguments []string, step func(string)) ([]byte, error) {
	const building = "Building the image on this computer"
	shell, err := localPOSIXShell()
	if err != nil {
		return nil, err
	}
	step(building + " (Wrappers compiled here; the first time takes a few minutes)")
	// Under the user's directory: on macOS, Docker runs in a virtual machine that shares the home directory, not
	// the system temporary directory, and the build mounts the stage into its containers.
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(cache, "brique", "image-builds"), 0o700); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(filepath.Join(cache, "brique", "image-builds"), "build-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	// Both archives are the launcher's own, the very bytes the destination extracts with tar.
	extract := func(input io.Reader, directory string) error {
		command := exec.CommandContext(ctx, "tar", "-x", "-f", "-", "-C", directory)
		command.Stdin = input
		_, err := commandOutput(command)
		return err
	}
	if err := extract(archive, stage); err != nil {
		return nil, fmt.Errorf("stage the instance: %w", err)
	}
	if err := os.Mkdir(filepath.Join(stage, "build"), 0o700); err != nil {
		return nil, err
	}
	reader, writer := io.Pipe()
	go func() { writer.CloseWithError(writeDeploymentBuildContext(writer, runtimeDirectory, definition)) }()
	if err := extract(reader, filepath.Join(stage, "build")); err != nil {
		reader.CloseWithError(err)
		return nil, fmt.Errorf("stage the build context: %w", err)
	}
	// The same script as on a destination: $1 is unused here, the stage and the arguments follow.
	build := shell.command(ctx, buildDeploymentImage, append([]string{"sh", shell.scriptPath(stage), shell.scriptPath(stage)}, arguments...)...)
	raw, err := commandOutputReporting(build, func(progress string) { step(building + " · " + progress) })
	if err != nil {
		return nil, fmt.Errorf("build the image on this computer (fix the instance's deploy/ if a Wrapper cannot be built): %w", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	reference := lines[len(lines)-1]
	if !localImageReference.MatchString(reference) {
		return nil, errors.New("this computer's Docker gave the image no digest: use the containerd image store")
	}
	// The image's own tag, from its digest (buildDeploymentImage).
	tag := "brique-local/" + arguments[1] + ":" + strings.TrimPrefix(reference[strings.Index(reference, "@")+1:], "sha256:")[:12]
	step("Sending the image to the destination (docker save, about 200 MB)")
	save := exec.CommandContext(ctx, "docker", "save", tag)
	if err := sshStream(ctx, target, save, `set -eu
docker load >&2
test "$(docker image inspect --format '{{index .RepoDigests 0}}' "$2")" = "$3"
`, tag, reference); err != nil {
		return nil, fmt.Errorf("send the image to the destination: %w", err)
	}
	return []byte(reference + "\n"), nil
}

// localDocker is the platform of this computer's Docker, or "" when it does not answer.
func localDocker(parent context.Context) string {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.OSType}}/{{.Architecture}}").Output()
	if err != nil {
		return ""
	}
	switch strings.TrimSpace(string(raw)) {
	case "linux/x86_64", "linux/amd64":
		return "linux/amd64"
	case "linux/aarch64", "linux/arm64":
		return "linux/arm64"
	}
	return ""
}
