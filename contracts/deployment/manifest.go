/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// Package deployment describes the files shared by the deployment builder and
// the Launcher. Validation is independent of the platform doing the build.
package deployment

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	Format           = "brique.deployment"
	WrapperFormat    = "brique.deployment.wrappers"
	Version          = "1"
	ManifestLimit    = 64 << 10
	WrapperLimit     = 4 << 20
	WrapperImageRoot = "/opt/brique/wrappers"
)

var (
	aliasPattern  = regexp.MustCompile("^[a-z0-9][a-z0-9._-]{0,63}$")
	namePattern   = regexp.MustCompile("^[a-z0-9_][a-z0-9_.-]{0,127}$")
	fieldPattern  = regexp.MustCompile("^[a-z][a-z0-9_]*$")
	envPattern    = regexp.MustCompile("^[A-Z_][A-Z0-9_]{0,127}$")
	commitPattern = regexp.MustCompile("^([0-9a-f]{40}|[0-9a-f]{64})$")
	digestPattern = regexp.MustCompile("^sha256:[0-9a-f]{64}$")
)

type Manifest struct {
	Format                       string       `json:"format"`
	Version                      string       `json:"version"`
	Alias                        string       `json:"alias"`
	ExpectedPublicKeyFingerprint string       `json:"expected_public_key_fingerprint"`
	Runtime                      Runtime      `json:"runtime"`
	Paths                        Paths        `json:"paths"`
	Web                          *Web         `json:"web,omitempty"`
	Git                          *Git         `json:"git,omitempty"`
	Publication                  *Publication `json:"publication,omitempty"`
	// Retention is what the server keeps of its history; absent fields take the defaults.
	Retention *Retention `json:"retention,omitempty"`
}

// Retention bounds what a deployment keeps on its server: cold backups, runtime images and web
// publications. The newest are kept; what is in use (the selected publication, the active and the
// previous image) always is.
type Retention struct {
	Backups      int `json:"backups,omitempty"`
	Images       int `json:"images,omitempty"`
	Publications int `json:"publications,omitempty"`
}

// Default retention of a deployment (decision D of F-11).
const (
	DefaultKeptBackups      = 5
	DefaultKeptImages       = 2 // the active image and the previous one
	DefaultKeptPublications = 3
	maxKept                 = 1000
)

// Kept is the effective retention: the declared values, defaults for the absent ones.
func (m Manifest) Kept() Retention {
	kept := Retention{Backups: DefaultKeptBackups, Images: DefaultKeptImages, Publications: DefaultKeptPublications}
	if m.Retention != nil {
		if m.Retention.Backups > 0 {
			kept.Backups = m.Retention.Backups
		}
		if m.Retention.Images > 0 {
			kept.Images = m.Retention.Images
		}
		if m.Retention.Publications > 0 {
			kept.Publications = m.Retention.Publications
		}
	}
	return kept
}

type Runtime struct {
	Commit                string `json:"commit"`
	ImageDigest           string `json:"image_digest"`
	Platform              string `json:"platform"`
	WrapperManifestDigest string `json:"wrapper_manifest_digest"`
}

type Paths struct {
	Instance    string `json:"instance"`
	Security    string `json:"security"`
	Publication string `json:"publication,omitempty"`
}

type Web struct {
	Profile           string `json:"profile"`
	PublicOrigin      string `json:"public_origin,omitempty"`
	TrustedProxy      string `json:"trusted_proxy,omitempty"`
	RemoteMCP         bool   `json:"remote_mcp,omitempty"`
	SignedIngress     bool   `json:"signed_ingress,omitempty"`
	IdentifiedBrowser bool   `json:"identified_browser,omitempty"`
}

type Git struct {
	Remote               string `json:"remote"`
	Branch               string `json:"branch"`
	Policy               string `json:"policy"`
	URL                  string `json:"url,omitempty"`
	RequireSignedCommits bool   `json:"require_signed_commits,omitempty"`
}

type Publication struct {
	Strategy   string `json:"strategy"`
	Generation string `json:"generation"`
}

// WrapperManifest lists prepared executables and their immutable files. Paths
// in this inventory are relative to WrapperImageRoot regardless of build host.
type WrapperManifest struct {
	Format   string    `json:"format"`
	Version  string    `json:"version"`
	Platform string    `json:"platform"`
	Files    []File    `json:"files"`
	Wrappers []Wrapper `json:"wrappers"`
}

type File struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

type Wrapper struct {
	Context          string       `json:"context"`
	Name             string       `json:"name"`
	Mode             string       `json:"mode"`
	Command          []string     `json:"command"`
	DefinitionDigest string       `json:"definition_digest"`
	Environment      string       `json:"environment,omitempty"`
	Bindings         []Binding    `json:"bindings"`
	Dependencies     []Dependency `json:"dependencies,omitempty"`
	Secrets          []SecretNeed `json:"secrets,omitempty"`
}

type Binding struct {
	Context  string `json:"context"`
	Capacity string `json:"capacity"`
}

type Dependency struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

type SecretNeed struct {
	Name     string `json:"name"`
	Env      string `json:"env"`
	Optional bool   `json:"optional,omitempty"`
}

// ReadBundle validates both documents and their binding. It neither contacts an
// image registry nor claims that the inventory files exist on a deployment host.
func ReadBundle(manifestReader, wrapperReader io.Reader) (Manifest, WrapperManifest, error) {
	manifest, err := ReadManifest(manifestReader)
	if err != nil {
		return Manifest{}, WrapperManifest{}, err
	}
	var wrappers WrapperManifest
	raw, err := decode(wrapperReader, WrapperLimit, &wrappers)
	if err != nil {
		return Manifest{}, WrapperManifest{}, fmt.Errorf("wrapper manifest: %w", err)
	}
	if Digest(raw) != manifest.Runtime.WrapperManifestDigest {
		return Manifest{}, WrapperManifest{}, errors.New("wrapper manifest digest does not match deployment")
	}
	if wrappers.Platform != manifest.Runtime.Platform {
		return Manifest{}, WrapperManifest{}, errors.New("wrapper platform does not match deployment")
	}
	if err := wrappers.Validate(); err != nil {
		return Manifest{}, WrapperManifest{}, err
	}
	return manifest, wrappers, nil
}

func ReadManifest(reader io.Reader) (Manifest, error) {
	var manifest Manifest
	if _, err := decode(reader, ManifestLimit, &manifest); err != nil {
		return Manifest{}, fmt.Errorf("deployment manifest: %w", err)
	}
	return manifest, manifest.Validate()
}

func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (m Manifest) Validate() error {
	switch {
	case m.Format != Format || m.Version != Version:
		return errors.New("invalid deployment format or version")
	case !aliasPattern.MatchString(m.Alias):
		return errors.New("invalid deployment alias")
	case !digestID(m.ExpectedPublicKeyFingerprint, "bk1_"):
		return errors.New("invalid deployment identity: expected_public_key_fingerprint must be bk1_ and the 43-character key ID of machine/keys/message-signer.pem")
	}
	if !supportedPlatform(m.Runtime.Platform) || !commitPattern.MatchString(m.Runtime.Commit) ||
		!digestPattern.MatchString(m.Runtime.ImageDigest) || !digestPattern.MatchString(m.Runtime.WrapperManifestDigest) {
		return errors.New("invalid deployment runtime")
	}
	paths := []string{m.Paths.Instance, m.Paths.Security}
	if m.Paths.Publication != "" {
		paths = append(paths, m.Paths.Publication)
	}
	for i, value := range paths {
		if !absolutePath(value) {
			return errors.New("deployment paths must be canonical absolute Linux paths")
		}
		for _, other := range paths[:i] {
			if containsPath(value, other) || containsPath(other, value) {
				return errors.New("deployment paths overlap")
			}
		}
	}
	if r := m.Retention; r != nil && (r.Backups < 0 || r.Backups > maxKept || r.Images < 0 || r.Images > maxKept ||
		r.Publications < 0 || r.Publications > maxKept || (r.Images > 0 && r.Images < 2)) {
		return errors.New("invalid deployment retention: counts from 1 to 1000, images at least 2 (active and previous)")
	}
	if (m.Publication == nil) != (m.Paths.Publication == "") {
		return errors.New("publication and its path must be declared together")
	}
	if m.Publication != nil && ((m.Publication.Strategy != "prebuilt" && m.Publication.Strategy != "server-build") ||
		!digestID(m.Publication.Generation, "spub1_")) {
		return errors.New("invalid deployment publication")
	}
	if m.Web != nil {
		if m.Publication == nil {
			return errors.New("web profile requires a publication")
		}
		if err := m.Web.validate(); err != nil {
			return err
		}
	}
	if m.Git != nil && (!aliasPattern.MatchString(m.Git.Remote) || !validBranch(m.Git.Branch) ||
		m.Git.Policy != "admin-only-fast-forward") {
		return errors.New("invalid deployment Git selection")
	}
	if m.Git != nil && (m.Git.URL != "" || m.Git.RequireSignedCommits) {
		if _, err := m.Git.Transport(); err != nil {
			return err
		}
	}
	return nil
}

func (w Web) validate() error {
	switch w.Profile {
	case "local":
		if w.PublicOrigin != "" || w.TrustedProxy != "" || w.RemoteMCP || w.SignedIngress || w.IdentifiedBrowser {
			return errors.New("local web profile only allows loopback access")
		}
	case "private", "server":
		origin, err := url.Parse(w.PublicOrigin)
		if err != nil || origin.Hostname() == "" || w.PublicOrigin != "https://"+origin.Host ||
			strings.ContainsAny(origin.Host, "%*\\") || !aliasPattern.MatchString(w.TrustedProxy) {
			return errors.New("private or server web profile requires an exact HTTPS origin and a proxy")
		}
		if strings.HasSuffix(origin.Host, ":") {
			return errors.New("invalid HTTPS origin port")
		}
		if port := origin.Port(); port != "" {
			number, err := strconv.ParseUint(port, 10, 16)
			if err != nil || number == 0 {
				return errors.New("invalid HTTPS origin port")
			}
		}
	default:
		return errors.New("unknown deployment web profile")
	}
	return nil
}

func (m WrapperManifest) Validate() error {
	if m.Format != WrapperFormat || m.Version != Version || !supportedPlatform(m.Platform) ||
		m.Wrappers == nil || m.Files == nil || len(m.Wrappers) > 1024 || len(m.Files) > 32768 ||
		len(m.Wrappers) == 0 && len(m.Files) != 0 {
		return errors.New("invalid wrapper manifest format or inventory bounds")
	}
	files := make(map[string]bool, len(m.Files))
	previous := ""
	for _, file := range m.Files {
		if !relativePath(file.Path) || file.Path <= previous || !digestPattern.MatchString(file.Digest) || file.Size < 0 {
			return errors.New("invalid or unsorted wrapper file inventory")
		}
		for parent := path.Dir(file.Path); parent != "."; parent = path.Dir(parent) {
			if files[parent] {
				return errors.New("overlapping wrapper file paths")
			}
		}
		files[file.Path] = true
		previous = file.Path
	}
	owners := make(map[string]bool, len(m.Wrappers))
	for i, wrapper := range m.Wrappers {
		id := wrapper.Context + "/" + wrapper.Name
		if owners[id] {
			return fmt.Errorf("wrapper[%d]: duplicate situated wrapper", i)
		}
		if err := wrapper.validate(files); err != nil {
			return fmt.Errorf("wrapper[%d]: %w", i, err)
		}
		owners[id] = true
	}
	return nil
}

func (w Wrapper) validate(files map[string]bool) error {
	if !contextPath(w.Context) || !elementName(w.Name) || (w.Mode != "compiled" && w.Mode != "interpreted") ||
		!digestPattern.MatchString(w.DefinitionDigest) ||
		(w.Environment != "" && (w.Mode != "interpreted" || !elementName(w.Environment))) {
		return errors.New("invalid wrapper identity, definition or environment")
	}
	if len(w.Command) == 0 || len(w.Command) > 64 || !imageFile(w.Command[0], files) {
		return errors.New("wrapper command must start with an inventoried image executable")
	}
	if w.Mode == "interpreted" && (len(w.Command) < 2 || !imageFile(w.Command[1], files)) {
		return errors.New("interpreted wrapper must name an inventoried image script")
	}
	for _, arg := range w.Command[1:] {
		relative, imagePath := strings.CutPrefix(arg, WrapperImageRoot+"/")
		if len(arg) > 4096 || strings.ContainsRune(arg, 0) || imagePath && !relativePath(relative) {
			return errors.New("invalid wrapper argument")
		}
	}
	if w.Bindings == nil || len(w.Bindings) > 1024 || len(w.Dependencies) > 1024 || len(w.Secrets) > 128 {
		return errors.New("invalid wrapper declaration bounds")
	}
	bindings := make(map[Binding]bool, len(w.Bindings))
	for _, binding := range w.Bindings {
		if !contextPath(binding.Context) || !elementName(binding.Capacity) || bindings[binding] {
			return errors.New("invalid or duplicate wrapper binding")
		}
		bindings[binding] = true
	}
	dependencies := make(map[string]bool, len(w.Dependencies))
	for _, dep := range w.Dependencies {
		key := dep.Kind + ":" + dep.Name
		if (dep.Kind != "system" && dep.Kind != "language" && dep.Kind != "program") ||
			!boundedText(dep.Name, 256) || !boundedText(dep.Version, 256) || dependencies[key] {
			return errors.New("invalid or duplicate wrapper dependency")
		}
		dependencies[key] = true
	}
	secretNames, envNames := make(map[string]bool), make(map[string]bool)
	for _, secret := range w.Secrets {
		if !elementName(secret.Name) || !envPattern.MatchString(secret.Env) ||
			strings.HasPrefix(secret.Env, "BRIQUE_") || secretNames[secret.Name] || envNames[secret.Env] {
			return errors.New("invalid or duplicate wrapper secret declaration")
		}
		secretNames[secret.Name], envNames[secret.Env] = true, true
	}
	return nil
}

func supportedPlatform(value string) bool { return value == "linux/amd64" || value == "linux/arm64" }

func imageFile(value string, files map[string]bool) bool {
	name, ok := strings.CutPrefix(value, WrapperImageRoot+"/")
	return ok && files[name]
}

func digestID(value, prefix string) bool {
	if !strings.HasPrefix(value, prefix) || len(value) != len(prefix)+43 || strings.ContainsAny(value, "\r\n") {
		return false
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(value[len(prefix):])
	return err == nil && len(data) == sha256.Size
}

func absolutePath(value string) bool {
	return strings.HasPrefix(value, "/") && relativePath(strings.TrimPrefix(value, "/"))
}

func relativePath(value string) bool {
	return boundedText(value, 4095) && value != "." && !strings.Contains(value, "\\") && fs.ValidPath(value)
}

func containsPath(parent, child string) bool {
	return parent == child || strings.HasPrefix(child, parent+"/")
}

func contextPath(value string) bool {
	if value == "/root" {
		return true
	}
	if !absolutePath(value) || !strings.HasPrefix(value, "/root/") {
		return false
	}
	for _, component := range strings.Split(strings.TrimPrefix(value, "/root/"), "/") {
		if !elementName(component) {
			return false
		}
	}
	return true
}

func elementName(value string) bool {
	return value != "." && !strings.Contains(value, "..") && namePattern.MatchString(value)
}

func validBranch(value string) bool {
	if !relativePath(value) || strings.ContainsAny(value, " ~^:?*[") ||
		strings.Contains(value, "..") || strings.Contains(value, "@{") || value == "@" ||
		strings.HasPrefix(value, "-") || strings.HasSuffix(value, ".") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func boundedText(value string, limit int) bool {
	return value != "" && len(value) <= limit && strings.TrimSpace(value) == value &&
		strings.IndexFunc(value, unicode.IsControl) < 0
}

// DecodeDocument applies deployment JSON rules to a bounded administrative record.
func DecodeDocument(reader io.Reader, limit int64, target any) error {
	_, err := decode(reader, limit, target)
	return err
}

func decode(reader io.Reader, limit int64, target any) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil || len(raw) == 0 || int64(len(raw)) > limit || !utf8.Valid(raw) {
		return nil, errors.New("invalid document size or encoding")
	}
	if err := checkMembers(json.NewDecoder(bytes.NewReader(raw)), 0); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return nil, errors.New("invalid JSON or unknown field")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("unexpected trailing JSON")
	}
	return raw, nil
}

// encoding/json accepts repeated keys and case-insensitive field names. Check
// object members before decoding to keep the manifest unambiguous.
func checkMembers(decoder *json.Decoder, depth int) error {
	if depth > 16 {
		return errors.New("JSON nesting exceeds limit")
	}
	token, err := decoder.Token()
	if err != nil {
		return errors.New("invalid JSON")
	}
	switch token {
	case nil:
		return errors.New("null is not allowed in deployment documents")
	case json.Delim('{'):
		seen := map[string]bool{}
		for decoder.More() {
			member, err := decoder.Token()
			name, ok := member.(string)
			if err != nil || !ok || !fieldPattern.MatchString(name) || seen[name] {
				return errors.New("invalid or duplicate JSON field")
			}
			seen[name] = true
			if err := checkMembers(decoder, depth+1); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for decoder.More() {
			if err := checkMembers(decoder, depth+1); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	if _, err := decoder.Token(); err != nil {
		return errors.New("invalid or unfinished JSON")
	}
	return nil
}
