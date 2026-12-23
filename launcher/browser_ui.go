/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const extensionCopyDirectory = "browser-extension"

// unregisterBrowserNativeManifestHook is replaceable in tests, like browserNativeRegister.
var unregisterBrowserNativeManifestHook = unregisterBrowserNativeManifest

// BrowserDescriptor names a supported browser.
type BrowserDescriptor struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Family string `json:"family"` // chromium or firefox
}

var supportedBrowsers = []BrowserDescriptor{
	{"chrome", "Google Chrome", "chromium"},
	{"brave", "Brave", "chromium"},
	{"firefox", "Firefox", "firefox"},
}

func browserDescriptor(name string) (BrowserDescriptor, bool) {
	for _, browser := range supportedBrowsers {
		if browser.Name == name {
			return browser, true
		}
	}
	return BrowserDescriptor{}, false
}

// ExpectedChromiumExtensionID computes the identifier Chromium gives an unpacked extension loaded
// from a folder: the first 16 bytes of the SHA-256 of the folder path, each hexadecimal digit written
// with the letters a to p. It is an expectation to check in the browser's extensions page, not a proof;
// a page can always be given the real identifier.
func ExpectedChromiumExtensionID(folder string) string {
	folder = resolveExistingPrefix(folder)
	sum := sha256.Sum256([]byte(folder))
	id := make([]byte, 0, 32)
	for _, b := range sum[:16] {
		id = append(id, 'a'+(b>>4), 'a'+(b&0x0f))
	}
	return string(id)
}

// resolveExistingPrefix resolves the symbolic links of the longest existing part of a path and keeps the rest as it
// is: the identifier of a folder is then the same before and after the folder is created (/var is /private/var on macOS).
func resolveExistingPrefix(path string) string {
	path = filepath.Clean(path)
	rest := ""
	for current := path; ; current = filepath.Dir(current) {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			return filepath.Join(resolved, rest)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return path
		}
		rest = filepath.Join(filepath.Base(current), rest)
	}
}

// extensionFolder is where the launcher keeps the extension files one browser loads: a fixed folder per
// browser, so that its extension identifier is its own and does not change when the runtime package is replaced.
func extensionFolder(dataDirectory, browser string) string {
	return filepath.Join(dataDirectory, extensionCopyDirectory, browser)
}

// PrepareBrowserExtension copies the extension files of a runtime package into the folder of a browser.
func PrepareBrowserExtension(dataDirectory, runtimePath, browser string) error {
	component := "browser-extension"
	if browser == "firefox" {
		component = "browser-extension-firefox"
	}
	source := filepath.Join(runtimePath, "lib", component)
	if !isFile(filepath.Join(source, "manifest.json")) {
		return fmt.Errorf("the runtime package has no extension for %s", browser)
	}
	destination := extensionFolder(dataDirectory, browser)
	staging := destination + ".new"
	_ = os.RemoveAll(staging)
	if err := os.MkdirAll(staging, 0o755); err != nil {
		return err
	}
	if err := copyTemplate(source, staging); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	// An unpacked Chromium extension is tied to this directory while the browser is
	// running. Removing and recreating an identical directory during a
	// dissociate/associate cycle can leave Chrome with scripts from the old inode
	// and a native-host manifest from the new association. Keep the loaded tree
	// untouched when the runtime carries exactly the same files.
	if same, err := sameExtensionTree(staging, destination); err == nil && same {
		return os.RemoveAll(staging)
	}
	if err := os.RemoveAll(destination); err != nil {
		return err
	}
	return os.Rename(staging, destination)
}

func sameExtensionTree(left, right string) (bool, error) {
	read := func(root string) (map[string][sha256.Size]byte, error) {
		files := map[string][sha256.Size]byte{}
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if path == root || entry.IsDir() {
				return nil
			}
			if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
				return errors.New("unsupported extension file")
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			relative, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			files[filepath.ToSlash(relative)] = sha256.Sum256(raw)
			return nil
		})
		return files, err
	}
	leftFiles, err := read(left)
	if err != nil {
		return false, err
	}
	rightFiles, err := read(right)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || len(leftFiles) != len(rightFiles) {
		return false, err
	}
	for name, digest := range leftFiles {
		if rightFiles[name] != digest {
			return false, nil
		}
	}
	return true, nil
}

// browserApplication finds the browser on this machine; the second value is false when it cannot tell
// (Windows) or when it is not there.
func browserApplication(browser string) (string, bool) {
	switch runtime.GOOS {
	case "darwin":
		name := map[string]string{"chrome": "Google Chrome", "brave": "Brave Browser", "chromium": "Chromium", "firefox": "Firefox"}[browser]
		home, _ := os.UserHomeDir()
		for _, directory := range []string{"/Applications", filepath.Join(home, "Applications")} {
			if isDirectory(filepath.Join(directory, name+".app")) {
				return name, true
			}
		}
		return name, false
	case "windows":
		path := windowsBrowserPath(browser, os.Getenv, isFile, exec.LookPath)
		return path, path != ""
	default:
		for _, candidate := range map[string][]string{"chrome": {"google-chrome", "google-chrome-stable"}, "brave": {"brave-browser", "brave"},
			"chromium": {"chromium", "chromium-browser"}, "firefox": {"firefox"}}[browser] {
			if path, err := exec.LookPath(candidate); err == nil {
				return path, true
			}
		}
		return "", false
	}
}

// windowsBrowserPath is the executable of a browser on Windows: its usual installation places (per machine, then per
// user), then PATH. Empty when it is not installed.
func windowsBrowserPath(browser string, getenv func(string) string, exists func(string) bool, lookPath func(string) (string, error)) string {
	relative := map[string][]string{
		"chrome":   {`Google\Chrome\Application\chrome.exe`},
		"brave":    {`BraveSoftware\Brave-Browser\Application\brave.exe`},
		"chromium": {`Chromium\Application\chrome.exe`},
		"firefox":  {`Mozilla Firefox\firefox.exe`},
	}[browser]
	for _, root := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "LOCALAPPDATA"} {
		base := getenv(root)
		if base == "" {
			continue
		}
		for _, file := range relative {
			if candidate := strings.TrimRight(base, `\/`) + `\` + file; exists(candidate) {
				return candidate
			}
		}
	}
	name := map[string]string{"chrome": "chrome.exe", "brave": "brave.exe", "chromium": "chromium.exe", "firefox": "firefox.exe"}[browser]
	if name != "" {
		if found, err := lookPath(name); err == nil {
			return found
		}
	}
	return ""
}

// extensionsPage is the browser's own page where an unpacked extension is loaded.
func extensionsPage(browser string) string {
	switch browser {
	case "brave":
		return "brave://extensions"
	case "firefox":
		return "about:debugging#/runtime/this-firefox"
	default:
		return "chrome://extensions"
	}
}

// OpenInBrowser opens a URL in a given browser. Only addresses the launcher builds itself are passed
// here: the page of the extensions of that browser, or the web page of the associated instance.
func OpenInBrowser(browser, url string) error {
	application, ok := browserApplication(browser)
	if !ok {
		return errors.New("this browser is not installed")
	}
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", "-a", application, url).Start()
	default:
		// The browser's executable itself, never through cmd.exe: a URL is an argument, not a command line.
		return exec.Command(application, url).Start()
	}
}
