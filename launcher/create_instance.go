/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"context"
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

	"brique_engine/engine/security/hostdir"
	"brique_engine/engine/security/policysrc"
	"brique_engine/engine/security/secadmin"
	"brique_engine/engine/shared"
	"brique_engine/platform/locking"
	"brique_engine/platform/python"
)

const templateInstanceName = "my-brique-instance" // the name the template carries; init refuses it for a real instance

var instanceNamePattern = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)

// validNewInstanceName: the name of a new instance is the name of its folder, so it must be one on every system
// (shared.ValidElementName: no name Windows reserves such as con or nul, no trailing '.', which Windows drops).
func validNewInstanceName(name string) bool {
	return instanceNamePattern.MatchString(name) && shared.ValidElementName(name) == nil && name != templateInstanceName
}

// CreateInstanceOptions describes a new local instance or the activation of an existing checkout.
type CreateInstanceOptions struct {
	// Name is the registry alias and the preferred name for a new security identity.
	Name string
	// ParentDirectory is an absolute folder; the instance is created in <ParentDirectory>/<Name>.
	ParentDirectory   string
	ExistingDirectory string // an instance folder (or its root/ folder) to initialize in place
	TemplateDirectory string // the instance template (templates/instance of the repository)
	SecurityBinary    string // brique-sec
	// RuntimePath is the runtime package the instance runs from (preferred: only a package can serve
	// a web page); EnginePath is the bare engine used when there is no package.
	RuntimePath string
	EnginePath  string

	// prepare runs before registration and can supply the instance's first Web publication.
	prepare func(ctx context.Context, root string) (publicationPath string)
	stage   func(string)
	// reserved is told the BriqueSec directory reserved for a new instance, before BriqueSec writes into it.
	reserved func(machine string) error
}

// CreationDefaults says whether this launcher can create instances (it is run from a built
// repository) and with which tools.
type CreationDefaults struct {
	Available           bool   `json:"available"`
	ActivationAvailable bool   `json:"activation_available"`
	Reason              string `json:"reason,omitempty"`
	Parent              string `json:"parent"`

	template, security, engine, runtime string
}

// DetectCreationDefaults finds the template, brique-sec and the engine next to the launcher
// binary: bin/ and templates/ of the repository that `npm run setup` built.
func DetectCreationDefaults(executable string) CreationDefaults {
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	binDirectory := filepath.Dir(executable)
	result := CreationDefaults{
		template: filepath.Join(binDirectory, "..", "templates", "instance"),
		security: filepath.Join(binDirectory, "brique-sec"+suffix),
		engine:   filepath.Join(binDirectory, "brique"+suffix),
	}
	result.runtime = currentRuntimePackage(filepath.Join(binDirectory, ".."))
	if home, err := os.UserHomeDir(); err == nil {
		result.Parent = filepath.Join(home, "Brique")
	}
	result.ActivationAvailable = isFile(result.security) && (isFile(result.engine) || result.runtime != "")
	switch {
	case !result.ActivationAvailable:
		result.Reason = "brique and brique-sec are not built: run npm run setup"
	case !isDirectory(result.template):
		result.Reason = "the instance template (templates/instance) was not found next to the launcher"
	case result.Parent == "":
		result.Reason = "home directory not found"
	default:
		result.Available = true
	}
	return result
}

func isDirectory(path string) bool { info, err := os.Stat(path); return err == nil && info.IsDir() }
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// CreateInstance initializes and registers an instance. With ExistingDirectory it prepares
// the checkout in place. Otherwise it copies the template into a newly created directory
// that it removes if setup fails.
func (s Store) CreateInstance(ctx context.Context, options CreateInstanceOptions) (Instance, error) {
	name := options.Name
	if !validNewInstanceName(name) || !validAlias(name) {
		return Instance{}, errors.New("instance name: lowercase letters, digits, '.', '_' or '-', starting with a letter, not ending with '.', and not a name Windows reserves (con, nul, aux…)")
	}
	if !isFile(options.SecurityBinary) ||
		(options.RuntimePath == "" && !isFile(options.EnginePath)) || (options.RuntimePath != "" && !isDirectory(options.RuntimePath)) {
		return Instance{}, errors.New("brique-sec or engine/runtime package not found")
	}
	registry, err := s.List()
	if err != nil {
		return Instance{}, err
	}
	for _, registered := range registry.Instances {
		if registered.Alias == name {
			return Instance{}, fmt.Errorf("instance %q is already registered", name)
		}
	}
	if options.ExistingDirectory != "" {
		root, err := activationRoot(options.ExistingDirectory)
		if err != nil {
			return Instance{}, err
		}
		return s.initializeInstance(ctx, root, options, registry)
	}
	if !filepath.IsAbs(options.ParentDirectory) {
		return Instance{}, errors.New("the parent folder must be an absolute path")
	}
	if !isDirectory(options.TemplateDirectory) {
		return Instance{}, errors.New("instance template not found")
	}
	if err := os.MkdirAll(options.ParentDirectory, 0o755); err != nil {
		return Instance{}, err
	}
	mark, err := s.beginCreation(name)
	if err != nil {
		return Instance{}, err
	}
	target := filepath.Join(options.ParentDirectory, name)
	if err := os.Mkdir(target, 0o755); err != nil {
		mark.finish()
		if errors.Is(err, fs.ErrExist) {
			return Instance{}, fmt.Errorf("%s already exists", target)
		}
		return Instance{}, err
	}
	if err := mark.noteTarget(target); err != nil {
		_ = os.RemoveAll(target)
		mark.finish()
		return Instance{}, err
	}
	// The BriqueSec directory this creation reserves is removed with the instance folder if the creation fails
	// (review A1-05): nothing else can use its keys.
	options.reserved = mark.noteMachine
	instance, err := s.copyAndInitialize(ctx, target, options, registry)
	if err != nil {
		mark.abandon()
		return Instance{}, err
	}
	mark.finish()
	return instance, nil
}

func (s Store) copyAndInitialize(ctx context.Context, target string, options CreateInstanceOptions, registered Registry) (Instance, error) {
	if err := copyTemplate(options.TemplateDirectory, target); err != nil {
		return Instance{}, fmt.Errorf("copy the template: %w", err)
	}
	return s.initializeInstance(ctx, filepath.Join(target, "root"), options, registered)
}

func activationRoot(directory string) (string, error) {
	if !filepath.IsAbs(directory) {
		return "", errors.New("the instance folder must be an absolute path")
	}
	directory = filepath.Clean(directory)
	root := filepath.Join(directory, "root")
	if filepath.Base(directory) == "root" && isFile(filepath.Join(directory, "context.json")) {
		root = directory
	}
	if info, err := os.Lstat(root); err != nil || !info.IsDir() {
		return "", errors.New("choose the instance folder containing root/context.json, or its root folder")
	}
	canonical, _, err := resolveDirectory(root)
	if err != nil {
		return "", errors.New("choose the instance folder containing root/context.json, or its root folder")
	}
	raw, err := readColdFile(filepath.Join(canonical, "context.json"), maxContextDescriptor)
	if err != nil {
		return "", fmt.Errorf("invalid root Context: %w", err)
	}
	var descriptor struct {
		Brique struct {
			ContextType string `json:"ctx_type"`
		} `json:"brique"`
	}
	if err := json.Unmarshal(raw, &descriptor); err != nil || descriptor.Brique.ContextType != "root" {
		return "", errors.New("root/context.json must describe a root Context")
	}
	return canonical, nil
}

func (s Store) initializeInstance(ctx context.Context, root string, options CreateInstanceOptions, registered Registry) (Instance, error) {
	lock, err := locking.AcquireDirectoryLock(root)
	if err != nil {
		if errors.Is(err, locking.ErrDirectoryLocked) && options.ExistingDirectory != "" {
			return Instance{}, errors.New("this instance is in use. Use Add existing for a running instance")
		}
		return Instance{}, fmt.Errorf("lock the instance root: %w", err)
	}
	defer lock.Close()
	for _, current := range registered.Instances {
		if current.RootObject.Key() == lock.Identity().Key() {
			return Instance{}, fmt.Errorf("this folder is already registered as %q", current.Alias)
		}
	}
	if options.stage != nil {
		options.stage("security")
	}
	runContext, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	policyDir := hostdir.PolicyDirectory(root)
	accessFile := filepath.Join(policyDir, hostdir.AccessFile)
	seedOwner := true
	instanceID := options.Name
	fixedIdentity := false
	if options.ExistingDirectory != "" {
		if err := checkActivationPolicyPath(policyDir, accessFile); err != nil {
			return Instance{}, err
		}
	}
	if raw, err := os.ReadFile(accessFile); err == nil {
		source, err := policysrc.Decode(raw)
		if err != nil {
			return Instance{}, fmt.Errorf("read instance security policy: %w", err)
		}
		if err := policysrc.Validate(source); err != nil {
			return Instance{}, fmt.Errorf("validate instance security policy: %w", err)
		}
		_, hasOwner := source.Principals["local.ui"]
		seedOwner = !hasOwner
		if options.ExistingDirectory != "" && source.InstanceID != templateInstanceName {
			instanceID = source.InstanceID
			fixedIdentity = true
			seedOwner = false
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Instance{}, fmt.Errorf("read instance security policy: %w", err)
	}
	if options.ExistingDirectory != "" && hostdir.CarriesGenerations(root) {
		return Instance{}, errors.New("this checkout carries signed policies. Initialize it with its policy authority in BriqueSec, then use Add existing")
	}
	if fixedIdentity || os.Getenv(hostdir.Environment) != "" {
		if err := checkUninitializedSecurity(instanceID); err != nil {
			return Instance{}, err
		}
	} else {
		var machine string
		instanceID, machine, err = reserveSecurityIdentity(instanceID, registered.Instances)
		if err != nil {
			return Instance{}, err
		}
		// If setup aborts before BriqueSec writes anything, release the empty reservation.
		defer func() { _ = os.Remove(machine) }()
		if options.reserved != nil {
			if err := options.reserved(machine); err != nil {
				return Instance{}, err
			}
		}
	}
	steps := [][]string{{"init", "--instance", instanceID, "--solo"}}
	// Older templates rely on the Launcher to add the owner's browser principal.
	// Init already signs the source when the template provides it.
	if seedOwner {
		steps = append(steps, []string{"principal", "add", "local.ui", "--kind", "local"})
		for _, verb := range []string{"read", "write", "create", "call", "control", "define"} {
			steps = append(steps, []string{"grant", "add", "local.ui", verb, "/root/**"})
		}
		steps = append(steps, []string{"apply"})
	}
	for _, step := range steps {
		command := exec.CommandContext(runContext, options.SecurityBinary, append([]string{"--root", root}, step...)...)
		var output bytes.Buffer
		command.Stdout, command.Stderr = &output, &output
		if err := command.Run(); err != nil {
			message := strings.TrimSpace(output.String())
			if len(message) > 2000 {
				message = message[len(message)-2000:]
			}
			return Instance{}, fmt.Errorf("brique-sec %s failed: %v: %s", step[0], err, message)
		}
	}
	var publicationPath string
	if options.prepare != nil {
		canonicalRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			return Instance{}, err
		}
		publicationPath = options.prepare(ctx, canonicalRoot)
		if err := ctx.Err(); err != nil {
			return Instance{}, err
		}
	}
	return s.Add(ctx, AddOptions{Alias: options.Name, RootPath: root, RuntimePath: options.RuntimePath,
		EnginePath: runtimeFreeEngine(options), PublicationPath: publicationPath, Supervision: SupervisionManaged})
}

func checkActivationPolicyPath(policyDir, accessFile string) error {
	if info, err := os.Lstat(policyDir); err == nil && !info.IsDir() {
		return errors.New("the instance security folder must be a directory in the checkout")
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if info, err := os.Lstat(accessFile); err == nil && !info.Mode().IsRegular() {
		return errors.New("security/access.json must be a regular file in the checkout")
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func checkUninitializedSecurity(instanceID string) error {
	machine := os.Getenv(hostdir.Environment)
	if machine == "" {
		var err error
		machine, err = hostdir.Default(instanceID)
		if err != nil {
			return err
		}
	}
	for _, name := range []string{secadmin.MessageKeyFile, secadmin.BootstrapFile, "source/bootstrap.template.json"} {
		if _, err := os.Lstat(filepath.Join(machine, filepath.FromSlash(name))); err == nil {
			return fmt.Errorf("a local security identity already exists for %q. Use Add existing for the instance that owns it", instanceID)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// reserveSecurityIdentity claims a new default directory atomically. An old alias
// can be reused while a detached or renamed instance keeps its original identity.
func reserveSecurityIdentity(preferred string, registered []Instance) (string, string, error) {
	assigned := make(map[string]bool, len(registered))
	for _, instance := range registered {
		if id, err := hostdir.InstanceID(instance.RootPath); err == nil {
			assigned[id] = true
		}
	}
	for number := 1; ; number++ {
		id := preferred
		if number > 1 {
			suffix := fmt.Sprintf("-%d", number)
			id = preferred[:min(len(preferred), 64-len(suffix))] + suffix
		}
		if assigned[id] {
			continue
		}
		machine, err := hostdir.Default(id)
		if err != nil {
			return "", "", err
		}
		if err := os.MkdirAll(filepath.Dir(machine), 0o700); err != nil {
			return "", "", fmt.Errorf("prepare the BriqueSec directory: %w", err)
		}
		if err := os.Mkdir(machine, 0o700); err == nil {
			return id, machine, nil
		} else if !errors.Is(err, fs.ErrExist) {
			return "", "", fmt.Errorf("reserve a BriqueSec directory: %w", err)
		}
	}
}

// copyTemplate copies source files and refuses links. Generated build,
// projection and dependency folders belong to the instance that produced them.
func copyTemplate(source, target string) error {
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil || relative == "." {
			return err
		}
		switch entry.Name() {
		case "build", "tmp", "projection":
			if entry.IsDir() {
				// Exclude generated Context directories, including artifacts from previous local builds.
				if info, err := os.Stat(filepath.Join(filepath.Dir(path), "context.json")); err == nil && info.Mode().IsRegular() {
					return filepath.SkipDir
				}
			}
		case "node_modules", "target", ".venv", "venv", "__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache", ".DS_Store":
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		destination := filepath.Join(target, relative)
		switch {
		case entry.IsDir():
			return os.MkdirAll(destination, 0o755)
		case entry.Type().IsRegular():
			return copyTemplateFile(path, destination)
		default:
			return fmt.Errorf("%s is not a regular file", relative)
		}
	})
}

func copyTemplateFile(source, destination string) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// runtimeFreeEngine is the bare engine, only when no runtime package is used (the two are exclusive).
func runtimeFreeEngine(options CreateInstanceOptions) string {
	if options.RuntimePath != "" {
		return ""
	}
	return options.EnginePath
}

var runtimeNamePattern = regexp.MustCompile(`^[0-9a-z]+$`)

// currentRuntimePackage returns the runtime package `npm run setup` last built (named in
// <repository>/runtime/CURRENT), or "" when there is none or it is not a package.
func currentRuntimePackage(repository string) string {
	raw, err := os.ReadFile(filepath.Join(repository, "runtime", "CURRENT"))
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(string(raw))
	if !runtimeNamePattern.MatchString(name) {
		return ""
	}
	directory := filepath.Join(repository, "runtime", name)
	if !isFile(filepath.Join(directory, RuntimeManifestName)) {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(directory); err == nil {
		return resolved
	}
	return directory
}

// PrepareEnvironments prepares the environments declared in envs/<name>/environment.json.
// Failures are reported without failing instance creation.
func PrepareEnvironments(ctx context.Context, instanceDirectory string) []string {
	return prepareEnvironments(ctx, instanceDirectory, func(string, int, int) {})
}

type environmentPreparation struct {
	Type         string     `json:"type"`
	Requirements string     `json:"requirements"`
	Commands     [][]string `json:"commands"`
}

func readEnvironmentPreparation(directory string) (environmentPreparation, error) {
	file := filepath.Join(directory, "environment.json")
	raw, err := readColdFile(file, 1<<20)
	if err != nil {
		return environmentPreparation{}, err
	}
	var descriptor struct {
		Prepare environmentPreparation `json:"prepare"`
	}
	if err := json.Unmarshal(raw, &descriptor); err != nil {
		return environmentPreparation{}, fmt.Errorf("invalid environment.json: %w", err)
	}
	preparation := descriptor.Prepare
	switch preparation.Type {
	case "python-venv":
		if !filepath.IsLocal(preparation.Requirements) || filepath.Clean(preparation.Requirements) == "." || len(preparation.Commands) != 0 {
			return environmentPreparation{}, errors.New("python-venv requires a relative requirements file")
		}
	case "commands":
		if len(preparation.Commands) == 0 || preparation.Requirements != "" {
			return environmentPreparation{}, errors.New("commands requires a nonempty list of commands")
		}
		for _, command := range preparation.Commands {
			if len(command) == 0 || strings.TrimSpace(command[0]) == "" {
				return environmentPreparation{}, errors.New("an environment preparation command is empty")
			}
		}
	default:
		return environmentPreparation{}, fmt.Errorf("unknown environment preparation type %q", preparation.Type)
	}
	return preparation, nil
}

func prepareEnvironments(ctx context.Context, instanceDirectory string, progress func(string, int, int)) []string {
	instanceDirectory, err := filepath.Abs(instanceDirectory)
	if err != nil {
		return []string{fmt.Sprintf("Could not resolve instance directory (%v).", err)}
	}
	entries, err := os.ReadDir(filepath.Join(instanceDirectory, "envs"))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return []string{fmt.Sprintf("Could not read environments (%v).", err)}
		}
		return nil
	}
	var environments []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		directory := filepath.Join(instanceDirectory, "envs", entry.Name())
		_, err := os.Lstat(filepath.Join(directory, "environment.json"))
		if !errors.Is(err, fs.ErrNotExist) {
			environments = append(environments, entry.Name())
		}
	}
	var warnings []string
	for index, name := range environments {
		if ctx.Err() != nil {
			break
		}
		progress(name, index+1, len(environments))
		directory := filepath.Join(instanceDirectory, "envs", name)
		preparation, err := readEnvironmentPreparation(directory)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("Environment %q was not prepared (%v).", name, err))
			continue
		}
		switch preparation.Type {
		case "python-venv":
			requirements := filepath.Join(directory, preparation.Requirements)
			if err := buildPythonEnvironment(ctx, directory, requirements); err != nil {
				warnings = append(warnings, fmt.Sprintf("Python environment %q was not built (%v). The wrappers written in Python need it: run %s -m venv %s, then %s install -r %s",
					name, err, pythonVenvHint(runtime.GOOS), filepath.Join(directory, "venv"), filepath.Join(directory, "venv", pythonVenvBin(), "pip"), requirements))
			}
		case "commands":
			if err := prepareEnvironmentCommands(ctx, directory, preparation.Commands); err != nil {
				warnings = append(warnings, fmt.Sprintf("Environment %q was not prepared (%v). See its environment.json.", name, err))
			}
		}
	}
	return warnings
}

// lookNPM finds npm; a variable so that tests can make it absent.
var lookNPM = func() (string, error) { return exec.LookPath("npm") }

// prepareNodeDependencies installs the npm dependencies of the instance (its package.json): the editor
// (Spark) takes Electron from there, and the postinstall of that package.json downloads the Electron
// binary, which Electron 42+ no longer does during npm install. With a package-lock.json, npm ci installs
// exactly the locked versions. A failure is reported without failing instance creation.
func prepareNodeDependencies(ctx context.Context, instanceDirectory string) []string {
	if !isFile(filepath.Join(instanceDirectory, "package.json")) {
		return nil
	}
	args := []string{"install", "--no-audit", "--no-fund"}
	if isFile(filepath.Join(instanceDirectory, "package-lock.json")) {
		args[0] = "ci"
	}
	hint := fmt.Sprintf("The editor (Spark) needs them: run npm %s in %s.", args[0], instanceDirectory)
	npm, err := lookNPM()
	if err != nil {
		return []string{"The npm dependencies of the instance were not installed (npm was not found; install Node.js). " + hint}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err := runEnvironmentCommand(ctx, instanceDirectory, npm, args...); err != nil {
		return []string{fmt.Sprintf("The npm dependencies of the instance were not installed (%v). %s", err, hint)}
	}
	return nil
}

func prepareEnvironmentCommands(ctx context.Context, directory string, commands [][]string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	for index, command := range commands {
		if err := runEnvironmentCommand(ctx, directory, command[0], command[1:]...); err != nil {
			return fmt.Errorf("command %d: %w", index+1, err)
		}
	}
	return nil
}

func runEnvironmentCommand(ctx context.Context, directory, name string, args ...string) error {
	command := exec.CommandContext(ctx, name, args...)
	command.Dir = directory
	command.WaitDelay = 2 * time.Second
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	if err := command.Run(); err != nil {
		message := strings.TrimSpace(output.String())
		if len(message) > 400 {
			message = message[len(message)-400:]
		}
		return fmt.Errorf("%v: %s", err, message)
	}
	return nil
}

func pythonVenvBin() string {
	if runtime.GOOS == "windows" {
		return "Scripts"
	}
	return "bin"
}

// pythonInterpreter, minimumPythonMinor, pythonVersion and parsePythonVersion are those of platform/python, shared with the
// engine.
func pythonInterpreter(goos string, lookPath func(string) (string, error), version func([]string) (int, int, bool)) ([]string, error) {
	return python.Interpreter(goos, lookPath, version)
}

const minimumPythonMinor = python.MinimumMinor

func pythonVersion(command []string) (int, int, bool) { return python.Version(command) }

func parsePythonVersion(text string) (int, int, bool) { return python.ParseVersion(text) }

// venvPythonVersion reads the version a virtual environment was made with (the "version" line of pyvenv.cfg).
func venvPythonVersion(venv string) (int, int, bool) {
	data, err := os.ReadFile(filepath.Join(venv, "pyvenv.cfg"))
	if err != nil {
		return 0, 0, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok && strings.TrimSpace(key) == "version" {
			return parsePythonVersion(strings.TrimSpace(value))
		}
	}
	return 0, 0, false
}

// pythonVenvHint is how the warning tells the user to start Python by hand.
func pythonVenvHint(goos string) string {
	if goos == "windows" {
		return "py -3"
	}
	return "python3"
}

func buildPythonEnvironment(ctx context.Context, directory, requirements string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	venv := filepath.Join(directory, "venv")
	run := func(name string, args ...string) error {
		return runEnvironmentCommand(ctx, directory, name, args...)
	}
	info, err := os.Lstat(venv)
	created := errors.Is(err, fs.ErrNotExist)
	if created {
		python, err := pythonInterpreter(runtime.GOOS, exec.LookPath, pythonVersion)
		if err != nil {
			return err
		}
		if err := run(python[0], append(python[1:], "-m", "venv", venv)...); err != nil {
			_ = os.RemoveAll(venv)
			return err
		}
	} else if err != nil {
		return err
	} else if !info.IsDir() || !isFile(filepath.Join(venv, "pyvenv.cfg")) {
		return errors.New("venv already exists and is not a local Python virtual environment")
	}
	if !created {
		if major, minor, ok := venvPythonVersion(venv); ok && (major != 3 || minor < minimumPythonMinor) {
			// never removed here: the user deletes it, and the next preparation makes it again with a newer Python
			return fmt.Errorf("%s was made with Python %d.%d; Python 3.%d or newer is required: delete it to make it again", venv, major, minor, minimumPythonMinor)
		}
	}
	err = run(filepath.Join(venv, pythonVenvBin(), "python"), "-m", "pip", "install", "--disable-pip-version-check", "-q", "-r", requirements)
	if err != nil && created {
		_ = os.RemoveAll(venv)
	}
	return err
}
