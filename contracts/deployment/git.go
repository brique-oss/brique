/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package deployment

import (
	"errors"
	"net/url"
	"strings"
)

func (git *Git) Transport() (string, error) {
	if git == nil || !boundedText(git.URL, 2048) || strings.ContainsAny(git.URL, " \\?#") {
		return "", errors.New("Git requires an exact HTTPS or SSH URL")
	}
	target, err := url.Parse(git.URL)
	if err != nil || target.Hostname() == "" || target.Path == "" || target.Path == "/" || target.Opaque != "" ||
		strings.ContainsAny(target.Path, "\\\x00\r\n") {
		return "", errors.New("Git requires an exact HTTPS or SSH URL")
	}
	switch target.Scheme {
	case "https":
		if target.User == nil {
			return target.Scheme, nil
		}
	case "ssh":
		if target.User != nil && aliasPattern.MatchString(target.User.Username()) {
			if _, password := target.User.Password(); !password {
				return target.Scheme, nil
			}
		}
	}
	return "", errors.New("Git URL must use HTTPS without credentials or SSH with an explicit user")
}

// NormalizeGitURL is the URL a deployment records for an origin, the one parser of Git URLs (review F-03, X7-02).
// The scp form Git hosts offer by default, user@host:owner/repository.git, becomes
// ssh://user@host/owner/repository.git: a Git host reads the path as the repository either way; a server where the
// path is relative to the account's home needs the full ssh:// URL. The result is accepted by Transport.
func NormalizeGitURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		user, rest, hasUser := strings.Cut(raw, "@")
		host, repository, found := strings.Cut(rest, ":")
		if !hasUser || !found || host == "" || repository == "" || strings.ContainsAny(host, "/@[]") {
			return "", errors.New("Git URL must use HTTPS without credentials or SSH with an explicit user (user@host:path or ssh://user@host/path)")
		}
		raw = "ssh://" + user + "@" + host + "/" + strings.TrimPrefix(repository, "/")
	}
	if _, err := (&Git{URL: raw}).Transport(); err != nil {
		return "", err
	}
	return raw, nil
}

// SSHHost is the host and port an SSH Git URL connects to.
func (git *Git) SSHHost() (string, string, error) {
	transport, err := git.Transport()
	if err != nil {
		return "", "", err
	}
	if transport != "ssh" {
		return "", "", errors.New("the Git URL is not an SSH URL")
	}
	target, _ := url.Parse(git.URL)
	port := target.Port()
	if port == "" {
		port = "22"
	}
	return target.Hostname(), port, nil
}
