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
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	"golang.org/x/net/websocket"
)

// A refused connection and a normal close are known by the kind of the error, not by
// its words (review X3-10).
func TestTransportErrorsAreKnownByTheirKind(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	_, dialErr := websocket.Dial("ws://"+address+"/ws", "", "http://"+address)
	if dialErr == nil {
		t.Skip("the closed port accepted a connection")
	}
	wrapped := fmt.Errorf("transport connect: %w", dialErr)
	if !IsConnectionRefused(wrapped) || !isExpectedClose(wrapped) {
		t.Fatalf("a refused connection was not recognised: %v", dialErr)
	}
	if IsConnectionRefused(errors.New("connection refused")) || isExpectedClose(errors.New("peer said EOF")) {
		t.Fatal("the words of an error were read")
	}
	if !isExpectedClose(fmt.Errorf("receive: %w", io.EOF)) || !isExpectedClose(net.ErrClosed) {
		t.Fatal("a normal close was not recognised")
	}
}
