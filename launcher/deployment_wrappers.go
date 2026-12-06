/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/engine/execution"
)

type wrapperBuildEntry struct {
	context  string
	options  execution.WrapperRuntimeCfg
	manifest deployment.Wrapper
}

// collectDeploymentWrappers follows the declared Context tree. Capacity bindings can
// point at a Wrapper owned by a different Context.
func collectDeploymentWrappers(root string, copySources func(context string) error) ([]*wrapperBuildEntry, error) {
	var ordered []*wrapperBuildEntry
	wrappers := map[string]*wrapperBuildEntry{}
	type binding struct{ context, name, mode, owner string }
	var bindings []binding
	err := walkDeclaredContexts(root, func(context, directory string, config execution.ExecutionCfg) error {
		if err := copySources(context); err != nil {
			return err
		}
		for _, options := range config.Wrappers {
			if !fs.ValidPath(options.Name) || path.Base(options.Name) != options.Name || options.Name == "." || wrappers[options.Name] != nil {
				return fmt.Errorf("%s: invalid or duplicate Wrapper %s", context, options.Name)
			}
			entry := &wrapperBuildEntry{context: context, options: options, manifest: deployment.Wrapper{
				Context: context, Name: options.Name, Mode: options.Mode, Environment: options.Run.EnvName,
				Bindings: []deployment.Binding{},
			}}
			for _, need := range options.Run.Secrets {
				entry.manifest.Secrets = append(entry.manifest.Secrets, deployment.SecretNeed{Name: need.Name, Env: need.Env, Optional: need.Optional})
			}
			ordered = append(ordered, entry)
			wrappers[options.Name] = entry
		}
		capacityDir := filepath.Join(directory, "capacity")
		files, err := os.ReadDir(capacityDir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for _, file := range files {
			name, ok := strings.CutSuffix(file.Name(), ".json")
			if !ok || file.IsDir() {
				continue
			}
			raw, err := readColdFile(filepath.Join(capacityDir, file.Name()), 1<<20)
			if err != nil {
				return err
			}
			var capacity struct {
				Brique struct{ Kind, Wrapper string } `json:"brique"`
			}
			if err := json.Unmarshal(raw, &capacity); err != nil {
				return fmt.Errorf("%s/%s: %w", context, name, err)
			}
			switch capacity.Brique.Kind {
			case "compiled", "interpreted":
				bindings = append(bindings, binding{context, name, capacity.Brique.Kind, capacity.Brique.Wrapper})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, binding := range bindings {
		entry := wrappers[binding.owner]
		if entry == nil || entry.options.Mode != binding.mode {
			return nil, fmt.Errorf("%s/%s: no matching Wrapper %q", binding.context, binding.name, binding.owner)
		}
		entry.manifest.Bindings = append(entry.manifest.Bindings, deployment.Binding{Context: binding.context, Capacity: binding.name})
	}
	return ordered, nil
}

func (build *deploymentBuild) prepareWrappers(ctx context.Context, instance Instance, platform, work string) error {
	if err := validateImageReference(build.BuilderImage); err != nil {
		return fmt.Errorf("Linux build image: %w", err)
	}
	plan, artifacts, err := PrepareDeploymentWrappers(ctx, instance.RootPath, platform, work,
		&dockerWrapperEnvironment{image: build.BuilderImage, platform: platform})
	if err != nil {
		return err
	}
	build.Plan, build.Artifacts = plan, artifacts
	return nil
}

// wrapperEnvironment is where the Wrappers are compiled and their Python dependencies installed: a container this
// computer drives through Docker, or, inside the builder image on a deployment server, the process itself.
type wrapperEnvironment interface {
	// open makes the staged sources available and returns where the sources and the artifacts are inside it.
	open(ctx context.Context, source string) (sourceRoot, artifactRoot string, err error)
	// run executes script with /bin/sh in cwd, its arguments following.
	run(ctx context.Context, cwd, script string, args ...string) error
	// stage puts a local file at target inside the environment.
	stage(ctx context.Context, local, target string) error
	// collect brings what the environment wrote under its artifact root into the local artifacts directory.
	collect(ctx context.Context, artifacts string) error
	close()
}

type dockerWrapperEnvironment struct {
	image, platform, container string
}

func (env *dockerWrapperEnvironment) docker(ctx context.Context, args ...string) ([]byte, error) {
	return commandOutput(exec.CommandContext(ctx, "docker", args...))
}

func (env *dockerWrapperEnvironment) open(ctx context.Context, source string) (string, string, error) {
	raw, err := env.docker(ctx, "create", "--platform", env.platform, "--user", "0:0", "--entrypoint", "/bin/sh", env.image, "-ec", "exec sleep 3600")
	if err != nil {
		return "", "", err
	}
	env.container = strings.TrimSpace(string(raw))
	if _, err := env.docker(ctx, "start", env.container); err != nil {
		return "", "", err
	}
	if _, err := env.docker(ctx, "exec", env.container, "mkdir", "-p", "/source", "/artifacts"); err != nil {
		return "", "", err
	}
	if _, err := env.docker(ctx, "cp", source+string(os.PathSeparator)+".", env.container+":/source/"); err != nil {
		return "", "", err
	}
	return "/source", "/artifacts", nil
}

func (env *dockerWrapperEnvironment) run(ctx context.Context, cwd, script string, args ...string) error {
	_, err := env.docker(ctx, append([]string{"exec", "--workdir", cwd, env.container, "/bin/sh", "-eu", "-c", script, "wrapper-build"}, args...)...)
	return err
}

func (env *dockerWrapperEnvironment) stage(ctx context.Context, local, target string) error {
	_, err := env.docker(ctx, "cp", local, env.container+":"+target)
	return err
}

func (env *dockerWrapperEnvironment) collect(ctx context.Context, artifacts string) error {
	_, err := env.docker(ctx, "cp", env.container+":/artifacts/.", artifacts)
	return err
}

func (env *dockerWrapperEnvironment) close() {
	if env.container == "" {
		return
	}
	cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = exec.CommandContext(cleanup, "docker", "rm", "-f", env.container).Run()
}

// localWrapperEnvironment prepares in the current process: the builder image of a deployment runs the Linux
// brique-launcher in it (deployment prepare-wrappers), with the toolchains its deploy/Dockerfile.builder provides.
type localWrapperEnvironment struct{ artifacts string }

func (env *localWrapperEnvironment) open(_ context.Context, source string) (string, string, error) {
	return source, env.artifacts, nil
}

func (env *localWrapperEnvironment) run(ctx context.Context, cwd, script string, args ...string) error {
	command := exec.CommandContext(ctx, "/bin/sh", append([]string{"-eu", "-c", script, "wrapper-build"}, args...)...)
	command.Dir = cwd
	_, err := commandOutput(command)
	return err
}

func (env *localWrapperEnvironment) stage(_ context.Context, local, target string) error {
	if local == target {
		return nil
	}
	raw, err := readColdFile(local, 1<<20)
	if err != nil {
		return err
	}
	return os.WriteFile(target, raw, 0o600)
}

func (env *localWrapperEnvironment) collect(context.Context, string) error { return nil }
func (env *localWrapperEnvironment) close()                                {}

// PrepareDeploymentWrappers compiles the compiled Wrappers of the instance whose root/ is instanceRoot, installs the
// Python environments of the interpreted ones, and writes their launch shims, for platform. It returns the
// preparation plan and the artifacts directory, both under work, ready for deployment seal-wrappers.
func PrepareDeploymentWrappers(ctx context.Context, instanceRoot, platform, work string, env wrapperEnvironment) (string, string, error) {
	plan, artifacts, err := prepareDeploymentWrappers(ctx, instanceRoot, platform, work, env)
	env.close()
	return plan, artifacts, err
}

// PrepareDeploymentWrappersHere is PrepareDeploymentWrappers in the current process.
func PrepareDeploymentWrappersHere(ctx context.Context, instanceRoot, platform, work string) (string, string, error) {
	return PrepareDeploymentWrappers(ctx, instanceRoot, platform, work, &localWrapperEnvironment{artifacts: filepath.Join(work, "wrapper-artifacts")})
}

func prepareDeploymentWrappers(ctx context.Context, instanceRoot, platform, work string, env wrapperEnvironment) (string, string, error) {
	source := filepath.Join(work, "source")
	artifacts := filepath.Join(work, "wrapper-artifacts")
	if err := os.Mkdir(artifacts, 0o700); err != nil {
		return "", "", err
	}
	instanceDirectory := filepath.Dir(instanceRoot)
	entries, err := collectDeploymentWrappers(instanceRoot, func(context string) error {
		for _, name := range []string{"code", "schema"} {
			relative := filepath.FromSlash(path.Join(strings.TrimPrefix(context, "/"), name))
			if err := copyBuildTree(filepath.Join(instanceRoot, filepath.FromSlash(path.Join(strings.TrimPrefix(context, "/root"), name))), filepath.Join(source, relative)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	if err := copyBuildTree(filepath.Join(instanceDirectory, "wrapper"), filepath.Join(source, "wrapper")); err != nil {
		return "", "", err
	}

	manifest := deployment.WrapperManifest{Format: deployment.WrapperFormat, Version: deployment.Version, Platform: platform, Wrappers: []deployment.Wrapper{}}
	environments := map[string]bool{}
	hasPython := false
	if err := os.MkdirAll(source, 0o700); err != nil {
		return "", "", err
	}
	sourceRoot, artifactRoot := source, artifacts
	if len(entries) != 0 {
		if sourceRoot, artifactRoot, err = env.open(ctx, source); err != nil {
			return "", "", err
		}
	}
	for _, entry := range entries {
		wrapper := entry.options
		contextPath := strings.TrimPrefix(entry.context, "/")
		src := path.Join(sourceRoot, contextPath, "code", wrapper.Name)
		if len(wrapper.Run.Cmd) == 0 || wrapper.Run.Shell {
			return "", "", fmt.Errorf("%s/%s: supply prepared artifacts for this run command", entry.context, wrapper.Name)
		}
		run := func(cwd, script string, args ...string) error {
			if err := env.run(ctx, cwd, script, args...); err != nil {
				return fmt.Errorf("prepare %s/%s: %w", entry.context, wrapper.Name, err)
			}
			return nil
		}
		switch wrapper.Mode {
		case "compiled":
			binary := strings.TrimPrefix(wrapper.Run.Cmd[0], "./")
			if wrapper.Build == nil || len(wrapper.Build.Cmd) == 0 || !fs.ValidPath(binary) || binary == "." {
				return "", "", fmt.Errorf("%s/%s: expected a build command and a relative executable", entry.context, wrapper.Name)
			}
			output := path.Join(sourceRoot, contextPath, "build", wrapper.Name)
			artifact := path.Join("compiled", wrapper.Name, binary)
			args := []string{path.Join(sourceRoot, contextPath), output, binary, path.Join(artifactRoot, artifact)}
			if wrapper.Build.Shell {
				if len(wrapper.Build.Cmd) != 1 {
					return "", "", fmt.Errorf("%s/%s: expected one shell build command", entry.context, wrapper.Name)
				}
				args = append(args, "/bin/sh", "-ec", wrapper.Build.Cmd[0])
			} else {
				args = append(args, wrapper.Build.Cmd...)
			}
			if err := run(src, compileDeploymentWrapper, args...); err != nil {
				return "", "", err
			}
			entry.manifest.Command = append([]string{path.Join(deployment.WrapperImageRoot, artifact)}, wrapper.Run.Cmd[1:]...)
		case "interpreted":
			if interp := path.Base(wrapper.Run.Cmd[0]); interp != "python" && interp != "python3" {
				return "", "", fmt.Errorf("%s/%s: supply prepared artifacts for interpreter %s", entry.context, wrapper.Name, interp)
			}
			index := 1
			for index < len(wrapper.Run.Cmd) && (wrapper.Run.Cmd[index] == "-B" || wrapper.Run.Cmd[index] == "-S" || wrapper.Run.Cmd[index] == "-u") {
				index++
			}
			if index == len(wrapper.Run.Cmd) || !fs.ValidPath(strings.TrimPrefix(wrapper.Run.Cmd[index], "./")) {
				return "", "", fmt.Errorf("%s/%s: expected a Python script path", entry.context, wrapper.Name)
			}
			relative := path.Join("python", contextPath, "code", wrapper.Name)
			if err := copyBuildTree(filepath.Join(source, contextPath, "code", wrapper.Name), filepath.Join(artifacts, relative)); err != nil {
				return "", "", err
			}
			shim := path.Join(relative, ".brique-python")
			content := "#!/bin/sh\nset -eu\n"
			if envName := wrapper.Run.EnvName; envName != "" {
				if !fs.ValidPath(envName) || path.Base(envName) != envName || envName == "." {
					return "", "", fmt.Errorf("invalid Python environment %q", envName)
				}
				requirements := filepath.Join("envs", envName, "requirements.txt")
				if !environments[envName] {
					sourcePath := filepath.Join(instanceDirectory, requirements)
					if actual, err := filepath.EvalSymlinks(sourcePath); err == nil && actual != sourcePath {
						return "", "", fmt.Errorf("Python environment %s uses a symbolic link for requirements.txt", envName)
					}
					raw, err := readColdFile(sourcePath, 1<<20)
					if err != nil {
						return "", "", fmt.Errorf("Python environment %s needs requirements.txt: %w", envName, err)
					}
					staged := filepath.Join(source, requirements)
					if err := os.MkdirAll(filepath.Dir(staged), 0o700); err != nil {
						return "", "", err
					}
					if err := os.WriteFile(staged, raw, 0o600); err != nil {
						return "", "", err
					}
					if err := env.stage(ctx, staged, path.Join(sourceRoot, "requirements.txt")); err != nil {
						return "", "", err
					}
					if err := run(sourceRoot, `python3 -m pip install --no-cache-dir --no-compile --disable-pip-version-check --target "$1" -r "$2"`,
						path.Join(artifactRoot, "envs", envName), path.Join(sourceRoot, "requirements.txt")); err != nil {
						return "", "", err
					}
					environments[envName] = true
				}
				content += "export PYTHONPATH=" + shellArgument(path.Join(deployment.WrapperImageRoot, "envs", envName)) + "\n"
			}
			content += "exec /usr/local/bin/python3"
			for _, flag := range wrapper.Run.Cmd[1:index] {
				content += " " + shellArgument(flag)
			}
			content += " \"$@\"\n"
			if err := os.WriteFile(filepath.Join(artifacts, shim), []byte(content), 0o755); err != nil {
				return "", "", err
			}
			entry.manifest.Command = append([]string{path.Join(deployment.WrapperImageRoot, shim),
				path.Join(deployment.WrapperImageRoot, relative, wrapper.Run.Cmd[index])}, wrapper.Run.Cmd[index+1:]...)
			hasPython = true
		default:
			return "", "", fmt.Errorf("unsupported Wrapper mode %s", wrapper.Mode)
		}
		manifest.Wrappers = append(manifest.Wrappers, entry.manifest)
	}
	if hasPython {
		if err := copyBuildTree(filepath.Join(source, "wrapper", "python"), filepath.Join(artifacts, "python", "wrapper", "python")); err != nil {
			return "", "", err
		}
	}
	if len(entries) != 0 {
		if err := env.collect(ctx, artifacts); err != nil {
			return "", "", err
		}
	}
	plan := struct {
		Format   string               `json:"format"`
		Version  string               `json:"version"`
		Platform string               `json:"platform"`
		Wrappers []deployment.Wrapper `json:"wrappers"`
	}{manifest.Format, manifest.Version, manifest.Platform, manifest.Wrappers}
	raw, err := json.Marshal(plan)
	if err != nil {
		return "", "", err
	}
	planPath := filepath.Join(work, "plan.json")
	return planPath, artifacts, os.WriteFile(planPath, raw, 0o600)
}

const compileDeploymentWrapper = `export BRIQUE_CTX_DIR=$1 BRIQUE_WRAPPER_SRC_DIR=$PWD BRIQUE_WRAPPER_BUILD_DIR=$2
binary=$2/$3
artifact=$4
shift 4
mkdir -p "$BRIQUE_WRAPPER_BUILD_DIR" "$(dirname "$artifact")"
"$@"
test -f "$binary" && test -x "$binary"
cp -- "$binary" "$artifact"
`

func copyBuildTree(source, target string) error {
	if _, err := os.Lstat(source); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(source, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "target", "venv", "node_modules", "__pycache__", ".pytest_cache":
				return filepath.SkipDir
			}
		}
		if entry.Name() == ".DS_Store" || strings.HasSuffix(entry.Name(), ".pyc") {
			return nil
		}
		relative, err := filepath.Rel(source, file)
		if err != nil {
			return err
		}
		out := filepath.Join(target, relative)
		if entry.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("prepare Wrappers: %s is not a regular file", file)
		}
		input, err := os.Open(file)
		if err != nil {
			return err
		}
		defer input.Close()
		output, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			return err
		}
		_, err = io.Copy(output, input)
		return errors.Join(err, output.Close())
	})
}
