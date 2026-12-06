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
