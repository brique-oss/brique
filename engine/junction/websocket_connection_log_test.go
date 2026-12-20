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

package junction

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// captureConnectionLog collects the diagnostic lines of the WebSocket routes and shortens the quiet delay.
func captureConnectionLog(t *testing.T, quiet time.Duration) func() []string {
	t.Helper()
	var mu sync.Mutex
	var lines []string
	previousSink, previousQuiet := connectionLogSink, quietConnection
	connectionLogSink = func(line string) {
		mu.Lock()
		lines = append(lines, strings.TrimSpace(line))
		mu.Unlock()
	}
	quietConnection = quiet
	t.Cleanup(func() { connectionLogSink, quietConnection = previousSink, previousQuiet })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), lines...)
	}
}

func closeNormally(t *testing.T, client *websocket.Conn) {
	t.Helper()
	_ = client.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	_ = client.Close()
}

func routeLines(lines []string, word string) []string {
	var found []string
	for _, line := range lines {
		if strings.Contains(line, " "+word+" route=/ui ") {
			found = append(found, line)
		}
	}
	return found
}

// A connection opened for one call and closed normally leaves no line; a longer one, or one that was lost, is
// written with its open and its close, and a normal close says closed instead of read_error.
func TestTheConnectionLogKeepsQuietAboutShortNormalConnections(t *testing.T) {
	lines := captureConnectionLog(t, 400*time.Millisecond)
	url, _ := ingressWaitTestRoute(t, time.Second, 4)

	short, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	closeNormally(t, short)
	time.Sleep(700 * time.Millisecond)
	if got := lines(); len(routeLines(got, "open")) != 0 || len(routeLines(got, "close")) != 0 {
		t.Fatalf("a short connection closed normally was written: %q", got)
	}

	long, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(600 * time.Millisecond)
	closeNormally(t, long)
	time.Sleep(200 * time.Millisecond)
	got := lines()
	opens, closes := routeLines(got, "open"), routeLines(got, "close")
	if len(opens) != 1 || len(closes) != 1 || !strings.Contains(closes[0], "reason=closed: websocket: close 1000") {
		t.Fatalf("a longer connection closed normally: %q", got)
	}

	lost, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = lost.UnderlyingConn().Close() // no close frame: the connection is lost
	time.Sleep(200 * time.Millisecond)
	got = lines()
	opens, closes = routeLines(got, "open"), routeLines(got, "close")
	if len(opens) != 2 || len(closes) != 2 || !strings.Contains(closes[1], "reason=read_error:") {
		t.Fatalf("a short lost connection must be written at once with read_error: %q", got)
	}
	openAt, closeAt := indexOf(got, opens[1]), indexOf(got, closes[1])
	if openAt > closeAt || opens[1][:24] > closes[1][:24] {
		t.Fatalf("the open line of the lost connection must come first and carry its own time: %q", got)
	}
}

func indexOf(lines []string, line string) int {
	for index, candidate := range lines {
		if candidate == line {
			return index
		}
	}
	return -1
}
