// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package gateway

import (
	"net/http"
	"net/url"
	"testing"
	"time"
)

// A server in JSON mode sends the headers of its answer only with its result. The gateway waits for them as long as
// the call deadline of the server, never less: a shorter wait ended a 40 s call with call_deadline_s 120 as
// outcome_unknown after 30 s (review X2-10, K-04).
func TestTheGatewayWaitsForHeadersAsLongAsTheCallDeadline(t *testing.T) {
	endpoint, _ := url.Parse("https://mcp.example.test/mcp")
	for _, c := range []struct {
		deadlineS int
		want      time.Duration
	}{{0, defaultCallDeadline}, {10, responseHeaderTimeout}, {120, 120 * time.Second}, {300, 300 * time.Second}} {
		server := &Server{endpoint: endpoint}
		server.Limits.CallDeadlineS = c.deadlineS
		client := newServerClient(server, nil)
		base := client.Transport.(*egressTransport).base.(*http.Transport)
		if base.ResponseHeaderTimeout != c.want {
			t.Errorf("call_deadline_s %d: header wait %s, want %s", c.deadlineS, base.ResponseHeaderTimeout, c.want)
		}
		if base.ResponseHeaderTimeout < server.callDeadline() {
			t.Errorf("call_deadline_s %d: header wait %s is shorter than the call deadline %s", c.deadlineS, base.ResponseHeaderTimeout, server.callDeadline())
		}
	}
}
