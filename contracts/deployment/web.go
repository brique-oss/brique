/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package deployment

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

const (
	WebLoopback    = "127.0.0.1:19080"
	MatterLoopback = "127.0.0.1:19091"
	MCPLoopback    = "127.0.0.1:18220"
	SignedLoopback = "127.0.0.1:18443"
	SignedPath     = "/brique/msg"
	ProxyPort      = "8443"
)

var dnsLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func (web *Web) TLSHost() (string, error) {
	if web == nil || (web.Profile != "private" && web.Profile != "server") || web.TrustedProxy != "caddy" {
		return "", errors.New("TLS deployment requires a private or server web profile with the caddy proxy")
	}
	origin, err := url.Parse(web.PublicOrigin)
	if err != nil || origin.Scheme != "https" || origin.Host != origin.Hostname() ||
		web.PublicOrigin != "https://"+origin.Host || len(origin.Host) > 253 {
		return "", errors.New("Compose TLS requires an exact HTTPS hostname on port 443")
	}
	host := origin.Host
	if ip := net.ParseIP(host); ip != nil {
		if web.Profile == "private" && ip.To4() != nil {
			return host, nil
		}
		return "", errors.New("the public TLS profile requires a DNS name")
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if !dnsLabel.MatchString(label) {
			return "", errors.New("invalid TLS hostname")
		}
	}
	if web.Profile == "server" && len(labels) < 2 {
		return "", errors.New("the public TLS profile requires a fully qualified DNS name")
	}
	return host, nil
}

func (web *Web) ValidateBindIP(value string) error {
	address, err := netip.ParseAddr(value)
	if err != nil || !address.Is4() || address.IsMulticast() {
		return errors.New("TLS deployment requires an explicit IPv4 bind address")
	}
	if web.Profile == "private" && !address.IsPrivate() && !address.IsLoopback() &&
		!netip.MustParsePrefix("100.64.0.0/10").Contains(address) {
		return errors.New("private TLS requires a LAN, VPN or loopback bind address")
	}
	return nil
}
