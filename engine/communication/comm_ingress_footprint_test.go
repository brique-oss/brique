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

package comm

import (
	"reflect"
	"testing"
	"unsafe"
)

// The interface ingress queue reserves ingress_buffer places (4,096 in the
// intensive profile) as soon as a Context has an interface. Each place must
// cost a pointer, not a whole item with its message.
func TestTheInterfaceIngressQueueReservesPointerSizedPlaces(t *testing.T) {
	limit := unsafe.Sizeof(uintptr(0))
	queues := map[string]reflect.Type{}
	if field, ok := reflect.TypeOf(CommLoop{}).FieldByName("ingress"); ok {
		queues["CommLoop.ingress"] = field.Type
	}
	if field, ok := reflect.TypeOf(InterfaceRuntime{}).FieldByName("Ingress"); ok {
		queues["InterfaceRuntime.Ingress"] = field.Type
	}
	if len(queues) != 2 {
		t.Fatalf("ingress queues not found: %v", queues)
	}
	for name, queue := range queues {
		if size := queue.Elem().Size(); size > limit {
			t.Fatalf("each %s place is %d bytes, want at most %d: 4,096 empty places would cost %d bytes per Context",
				name, size, limit, int(size)*4096)
		}
	}
}
