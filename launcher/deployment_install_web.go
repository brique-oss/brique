/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"strings"

	"brique_engine/contracts/deployment"
)

func (request deployRequest) web() *deployment.Web {
	if request.WebOrigin == "" {
		return nil
	}
	profile := "server"
	if u, err := url.Parse(request.WebOrigin); err == nil && net.ParseIP(u.Hostname()) != nil {
		profile = "private"
	}
	// A server instance served at an origin is reachable by other instances, at <origin>/brique/msg.
	return &deployment.Web{Profile: profile, PublicOrigin: request.WebOrigin, TrustedProxy: "caddy", SignedIngress: true}
}

func (request deployRequest) validateWeb(instance Instance) error {
	if request.WebOrigin == "" {
		if request.ProxyImage != "" || request.BindIP != "" {
			return errors.New("set an HTTPS origin to expose the Web UI")
		}
		return nil
	}
	if instance.PublicationPath == "" {
		return errors.New("publish the local Web UI before deploying it")
	}
	if ip := net.ParseIP(request.BindIP); ip == nil || ip.To4() == nil || request.BindIP != ip.To4().String() {
		return errors.New("enter the server IPv4 address that should listen on port 443")
	}
	origin, err := url.Parse(request.WebOrigin)
	if err != nil || origin.Port() != "" && origin.Port() != "443" {
		return errors.New("use a public or private HTTPS origin on port 443")
	}
	if _, err := deployment.Caddyfile(request.web()); err != nil {
		return err
	}
	// A private origin (an IP address, served with Caddy's internal CA) listens only on a LAN, VPN or loopback
	// address (review F-16).
	if err := request.web().ValidateBindIP(request.BindIP); err != nil {
		return err
	}
	return validateImageReference(request.ProxyImage)
}

func (request deployRequest) archivePublication(writer *tar.Writer, instance Instance) error {
	if request.WebOrigin == "" {
		return nil
	}
	for _, name := range []string{"publication", "proxy", "proxy/data", "proxy/trust"} {
		if err := writer.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeDir, Mode: 0o700}); err != nil {
			return err
		}
	}
	config, err := deployment.Caddyfile(request.web())
	if err != nil {
		return err
	}
	if err := writeDeployFile(writer, "proxy/Caddyfile", []byte(config), 0o600); err != nil {
		return err
	}
	return archiveTree(writer, path.Join("publication", instance.PublicationID), instance.PublicationPath)
}

func (request deployRequest) installWeb(ctx context.Context, stage string, instance Instance, manifest *deployment.Manifest) error {
	if request.WebOrigin == "" {
		return nil
	}
	manifest.Web = request.web()
	manifest.Paths.Publication = path.Join(request.Directory, "publication")
	manifest.Publication = &deployment.Publication{Strategy: "prebuilt", Generation: instance.PublicationID}
	if err := manifest.Validate(); err != nil {
		return err
	}
	if _, err := sshScript(ctx, request.deploymentTarget, nil, `set -eu
image=$2
platform=$3
docker image inspect "$image" >/dev/null 2>&1 || docker pull --platform "$platform" "$image"
test "$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "$image")" = "$platform"
`, strings.TrimSpace(request.ProxyImage), request.Platform); err != nil {
		return err
	}
	return nil
}

// installOuterInterface prepares, before the first start of an installed deployment, the root outerCtx of its deployed
// copy: it listens on the signed loopback with a certificate made on the server for 127.0.0.1, and sends to the peers
// the policy declares. With an origin, Caddy trusts that certificate and relays <origin>/brique/msg to it
// (engine/README.md, "A reachable server instance"). BriqueSec needs the deployment manifest, so this runs once the
// installation is in place.
func (request deployRequest) installOuterInterface(ctx context.Context) error {
	relay := "0"
	if request.WebOrigin != "" {
		relay = "1"
	}
	_, err := sshScript(ctx, request.deploymentTarget, nil, `set -eu
cd -- "$1"
./admin security --offline tls init --host 127.0.0.1 --addr "$2" >&2
if [ "$3" = 1 ]; then
    umask 022
    cp -- machine/tls/cert.pem proxy/trust/signed-upstream.pem
fi
`, deployment.SignedLoopback, relay)
	if err != nil {
		return fmt.Errorf("prepare the HTTPS interface: %w", err)
	}
	return nil
}

// deployedRootDescriptor is the root context.json of a deployed copy: its signed HTTPS interface (outerCtx) listens on
// the signed loopback, behind Caddy when an origin is set, added when the instance has none. Every other
// field is kept as it is; the local instance is not changed.
func deployedRootDescriptor(raw []byte) ([]byte, error) {
	var descriptor map[string]any
	if err := json.Unmarshal(raw, &descriptor); err != nil {
		return nil, fmt.Errorf("root context.json: %w", err)
	}
	brique, _ := descriptor["brique"].(map[string]any)
	if brique == nil {
		return nil, errors.New("root context.json has no brique section")
	}
	engine, _ := brique["engine_config"].(map[string]any)
	if engine == nil {
		engine = map[string]any{}
		brique["engine_config"] = engine
	}
	communication, _ := engine["communication"].(map[string]any)
	if communication == nil {
		communication = map[string]any{}
		engine["communication"] = communication
	}
	interfaces, _ := communication["interfaces"].([]any)
	found := false
	for _, item := range interfaces {
		entry, _ := item.(map[string]any)
		if entry == nil || entry["name"] != "outerCtx" {
			continue
		}
		if entry["driver"] != "https" {
			return nil, errors.New("the root outerCtx interface is not an HTTPS interface")
		}
		config, _ := entry["config"].(map[string]any)
		if config == nil {
			config = map[string]any{}
			entry["config"] = config
		}
		config["addr"] = deployment.SignedLoopback
		if config["path"] == nil {
			config["path"] = "/brique"
		}
		config["ingress_enabled"], config["egress_enabled"] = true, true
		// Caddy relays every request from 127.0.0.1 and names the client address (B-02).
		config["trusted_proxy"] = []any{"127.0.0.1"}
		found = true
	}
	if !found {
		communication["interfaces"] = append(interfaces, map[string]any{"name": "outerCtx", "driver": "https", "type": "outerCtx",
			"config": map[string]any{"addr": deployment.SignedLoopback, "path": "/brique", "ingress_enabled": true, "egress_enabled": true,
				"trusted_proxy": []any{"127.0.0.1"}}})
	}
	content, err := json.MarshalIndent(descriptor, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(content, '\n'), nil
}
