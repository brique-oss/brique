/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package deployment

import (
	"fmt"
	"net"
	"strings"
)

const ContainerCaddyfile = "/etc/caddy/Caddyfile"

func Caddyfile(web *Web) (string, error) {
	host, err := web.TLSHost()
	if err != nil {
		return "", err
	}
	var config strings.Builder
	// HTTPS clients omit SNI for an IP literal. The exact site address
	// still matches the HTTP Host and the catch-all site rejects others.
	defaultSNI, strictSNI := "", "\t\tstrict_sni_host\n"
	if net.ParseIP(host) != nil {
		defaultSNI, strictSNI = "\tdefault_sni "+host+"\n", ""
	}
	fmt.Fprintf(&config, `{
	admin off
	auto_https disable_redirects
	skip_install_trust
	https_port %s
%s	servers {
		protocols h1 h2
%s		max_header_size 32KB
		timeouts {
			read_header 5s
			idle 60s
		}
	}
	log {
		exclude http.log.error http.handlers.reverse_proxy
	}
}

https://%s {
	header -Server
	header -Via
	header -Proxy-Status
`, ProxyPort, defaultSNI, strictSNI, host)
	// TLS 1.3 only (D55 in engine/SECURITY.md). The relay to outerCtx needs no setting: outerCtx itself accepts only
	// TLS 1.3.
	if web.Profile == "private" {
		config.WriteString(`	tls internal {
		protocols tls1.3
	}
`)
	} else {
		config.WriteString(`	tls {
		protocols tls1.3
		issuer acme {
			disable_http_challenge
		}
	}
`)
	}
	writeRoute := func(paths, upstream, rewrite string, tls bool) {
		fmt.Fprintf(&config, "\thandle %s {\n", paths)
		if upstream == "" {
			config.WriteString("\t\trespond 404\n\t}\n")
			return
		}
		fmt.Fprintf(&config, `		route {
			forward_auth %s {
				uri /__brique/health
				header_up -Authorization
				header_up -Cookie
			}
`, WebLoopback)
		if rewrite != "" {
			fmt.Fprintf(&config, "\t\t\trewrite * %s\n", rewrite)
		}
		// The signed listener budgets each client address (B-02): Caddy names it in
		// X-Brique-Client-Address, which the engine trusts from 127.0.0.1 only (trusted_proxy).
		// Every other upstream gets no client address.
		clientAddress := "-X-Brique-Client-Address"
		if tls {
			clientAddress = "X-Brique-Client-Address {remote_host}"
		}
		fmt.Fprintf(&config, `			reverse_proxy %s {
				header_up %s
				header_up -X-Brique-Observed-Address
`, upstream, clientAddress)
		if upstream == MCPLoopback {
			fmt.Fprintf(&config, "\t\t\t\theader_up Host %s\n", MCPLoopback)
		}
		if tls {
			config.WriteString(`				header_up Host {hostport}
				transport http {
					tls_trust_pool file /etc/caddy/trust/signed-upstream.pem
					dial_timeout 3s
				}
`)
		}
		config.WriteString("\t\t\t}\n\t\t}\n\t}\n")
	}
	writeRoute("/substance/*", MatterLoopback, "", false)
	mcp := ""
	if web.RemoteMCP {
		mcp = MCPLoopback
	}
	writeRoute("/mcp", mcp, "", false)
	signed := ""
	if web.SignedIngress {
		signed = "https://" + SignedLoopback
	}
	writeRoute(SignedPath, signed, "", web.SignedIngress)
	browser := ""
	if web.IdentifiedBrowser {
		browser = "https://" + SignedLoopback
	}
	writeRoute("/.well-known/brique/instance-descriptor", browser, "/brique/descriptor", web.IdentifiedBrowser)
	writeRoute("/brique/ui", browser, "", web.IdentifiedBrowser)
	config.WriteString(`	@reserved path /mcp/* /brique /brique/* /__brique/health /.well-known/brique/*
	handle @reserved {
		respond 404
	}
`)
	// An upstream that does not answer (502) is an instance that is stopped or not ready yet: it says so, as a 503
	// with Retry-After, rather than as a gateway failure.
	fmt.Fprintf(&config, `	handle {
		reverse_proxy %s {
			header_up X-Brique-Client-Address {remote_host}
			header_up -X-Brique-Observed-Address
		}
	}
	handle_errors 502 {
		header Retry-After 10
		respond "Brique instance unavailable: stopped, starting or restarting." 503
	}
	handle_errors {
		respond "Service unavailable" {err.status_code}
	}
}

https:// {
	respond 421
}
`, WebLoopback)
	return config.String(), nil
}
