// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package wrapper

import (
	"context"
	"net"
	"strings"
	"testing"
)

// A failed connection never writes the launch secret: the wrapper URL carries it in /k/<secret>/, and the error, which the
// wrapper logs, keeps only the cause (Wrapper.md section 14, vector V12).
func TestAConnectionFailureNeverCarriesTheLaunchSecret(t *testing.T) {
	const secret = "v12-launch-secret-0123456789abcdef"
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refusedAt := closed.Addr().String()
	closed.Close()
	rejecting, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer rejecting.Close()
	go func() {
		for {
			conn, err := rejecting.Accept()
			if err != nil {
				return
			}
			buffer := make([]byte, 4096)
			_, _ = conn.Read(buffer)
			_, _ = conn.Write([]byte("HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"))
			conn.Close()
		}
	}()
	for name, url := range map[string]string{
		"refused":           "ws://" + refusedAt + "/k/" + secret + "/ws",
		"handshake refused": "ws://" + rejecting.Addr().String() + "/k/" + secret + "/ws",
		"no port":           "ws://engine.invalid/k/" + secret + "/ws",
		"not ws":            "wss://127.0.0.1:1/k/" + secret + "/ws",
	} {
		err := NewTransportClient(url).Connect(context.Background())
		if err == nil {
			t.Fatalf("%s: the connection succeeded", name)
		}
		if text := err.Error(); strings.Contains(text, "/k/") || strings.Contains(text, secret) {
			t.Fatalf("%s: the error carries the launch secret: %s", name, text)
		}
	}
}
