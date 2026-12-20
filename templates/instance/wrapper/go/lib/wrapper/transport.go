/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package wrapper

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	neturl "net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/websocket"
)

// TransportClient manages the WebSocket connection to the Brique engine boundary.
type TransportClient struct {
	url  string
	conn *websocket.Conn
	mu   sync.Mutex
}

func NewTransportClient(url string) *TransportClient {
	return &TransportClient{url: url}
}

// dialOrigin is the Origin header of the WebSocket handshake. golang.org/x/net/websocket
// requires one; the engine accepts a client that sends none or one whose host is the
// listener's own, and refuses any other web origin. The wrapper is not a web page, so it
// presents the origin of the engine it dials, which the default policy accepts without
// widening allowed_origins.
func dialOrigin(rawURL string) string {
	parsed, err := neturl.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return "http://localhost"
	}
	return "http://" + parsed.Host
}

func (t *TransportClient) Connect(ctx context.Context) error {
	delay := 100 * time.Millisecond
	for attempt := 1; attempt <= 5; attempt++ {
		conn, err := websocket.Dial(t.url, "", dialOrigin(t.url))
		if err == nil {
			t.conn = conn
			return nil
		}
		// The URL carries the launch secret in /k/<secret>/: only the cause is kept, never the URL (vector V12).
		var dialErr *websocket.DialError
		if errors.As(err, &dialErr) {
			err = dialErr.Err
		}
		if attempt == 5 || !isRefused(err) {
			return fmt.Errorf("transport connect: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		if delay < time.Second {
			delay *= 2
		}
	}
	return fmt.Errorf("transport connect failed")
}

func (t *TransportClient) Send(msg any) error {
	return t.SendWithDelegation(msg, "")
}

func (t *TransportClient) SendWithDelegation(msg any, delegation string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn == nil {
		return fmt.Errorf("transport: not connected")
	}
	wire := msg
	if delegation != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(delegation)
		if err != nil || len(decoded) != 32 {
			return fmt.Errorf("transport: invalid wrapper delegation handle")
		}
		envelope, err := envelopeFrom(msg)
		if err != nil || (envelope.Kind != KindIntention && envelope.Kind != KindResponse) {
			return fmt.Errorf("transport: delegated payload is not a Brique envelope")
		}
		wire = WrapperFrame{Format: WrapperFrameFormat, Message: envelope, Delegation: delegation}
	}
	data, err := marshalControlMessage(wire)
	if err != nil {
		return err
	}
	return websocket.Message.Send(t.conn, string(data))
}

func envelopeFrom(msg any) (Envelope, error) {
	switch value := msg.(type) {
	case Envelope:
		return value, nil
	case *Envelope:
		if value != nil {
			return *value, nil
		}
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return Envelope{}, err
	}
	var envelope Envelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return Envelope{}, err
	}
	return envelope, nil
}

func marshalControlMessage(msg any) ([]byte, error) {
	data, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("transport marshal: %w", err)
	}
	if len(data) > ControlMessageLimitBytes {
		return nil, fmt.Errorf("control message is %d bytes, limit is %d; store large payloads in Matter substance", len(data), ControlMessageLimitBytes)
	}
	return data, nil
}

// ReceiveLoop calls handler for each received raw JSON message until the connection closes.
func (t *TransportClient) ReceiveLoop(ctx context.Context, handler func(raw []byte)) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		var raw string
		if err := websocket.Message.Receive(t.conn, &raw); err != nil {
			if isExpectedClose(err) {
				return nil
			}
			return err
		}
		if len(raw) > ControlMessageLimitBytes {
			return fmt.Errorf("control message is %d bytes, limit is %d", len(raw), ControlMessageLimitBytes)
		}
		handler([]byte(raw))
	}
}

func (t *TransportClient) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.conn != nil {
		_ = t.conn.Close()
		t.conn = nil
	}
}

func isExpectedClose(err error) bool {
	if err == nil {
		return false
	}
	err = dialCause(err)
	return errors.Is(err, net.ErrClosed) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNREFUSED)
}

// dialCause returns the network error inside a websocket.DialError, which does not unwrap it
// itself; any other error is returned unchanged. The kind of an error is read, never its words.
func dialCause(err error) error {
	var dial *websocket.DialError
	if errors.As(err, &dial) && dial.Err != nil {
		return dial.Err
	}
	return err
}

// ResolveWrapperURL reads context.json from ctxDir and returns the WebSocket URL
// for the named wrapper interface.
func ResolveWrapperURL(ctxDir, wrapperName string) (string, error) {
	data, err := os.ReadFile(ctxDir + "/context.json")
	if err != nil {
		return "", fmt.Errorf("resolve wrapper url: %w", err)
	}
	var doc struct {
		Brique struct {
			EngineConfig struct {
				Communication struct {
					Interfaces []struct {
						Name   string `json:"name"`
						Type   string `json:"type"`
						Driver string `json:"driver"`
						Config struct {
							Addr string `json:"addr"`
							Path string `json:"path"`
						} `json:"config"`
					} `json:"interfaces"`
				} `json:"communication"`
			} `json:"engine_config"`
		} `json:"brique"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", fmt.Errorf("resolve wrapper url parse: %w", err)
	}
	for _, iface := range doc.Brique.EngineConfig.Communication.Interfaces {
		if iface.Type != "wrapper" || iface.Name != wrapperName || iface.Driver != "ws" {
			continue
		}
		addr := strings.TrimSpace(iface.Config.Addr)
		path := iface.Config.Path
		if path == "" {
			path = "/ws"
		}
		if baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("BRIQUE_WS_URL")), "/"); baseURL != "" {
			return baseURL + path, nil
		}
		if addr == "" {
			addr = strings.TrimSpace(os.Getenv("BRIQUE_WS_ADDR"))
		}
		if addr == "" {
			return "", fmt.Errorf("shared websocket listener addr not provided")
		}
		host := "127.0.0.1"
		if strings.HasPrefix(addr, ":") {
			return fmt.Sprintf("ws://%s%s%s", host, addr, path), nil
		}
		h, port, err := net.SplitHostPort(addr)
		if err != nil {
			return "", fmt.Errorf("resolve wrapper url addr: %w", err)
		}
		if h == "" || h == "0.0.0.0" {
			h = host
		}
		return fmt.Sprintf("ws://%s:%s%s", h, port, path), nil
	}
	return "", fmt.Errorf("wrapper interface %q not found in context.json", wrapperName)
}

// IsConnectionRefused reports whether err is a refused connection to the engine: the wrapper was
// started while its context was not listening, and exits quietly. Used by the generated main.go.
func IsConnectionRefused(err error) bool {
	return err != nil && errors.Is(dialCause(err), syscall.ECONNREFUSED)
}

// isRefused checks for connection refused — used at startup to retry, then to exit cleanly.
func isRefused(err error) bool { return IsConnectionRefused(err) }
