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

package trace

import (
	"reflect"
	"testing"
	"unsafe"
)

// The trace.user answer queue reserves its places in every Context, trace on or
// off. Each place must cost a pointer, not a whole message.
func TestTheTraceAnswerQueueReservesPointerSizedPlaces(t *testing.T) {
	field, ok := reflect.TypeOf(TraceLoop{}).FieldByName("respQ")
	if !ok {
		t.Fatal("TraceLoop has no respQ")
	}
	if size, limit := field.Type.Elem().Size(), unsafe.Sizeof(uintptr(0)); size > limit {
		t.Fatalf("each respQ place is %d bytes, want at most %d: %d empty places would cost %d bytes per Context",
			size, limit, responseQueueSize, int(size)*responseQueueSize)
	}
}
