package context

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/gorilla/websocket"

	"brique_engine/engine/circulation"
	comm "brique_engine/engine/communication"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
	"brique_engine/engine/template"
)

// Run with -benchtime=1x in a separate process for each world size. The
// benchmark measures real recursively started Contexts with all five families.
func BenchmarkContextWorld(b *testing.B) {
	// Measure under the collector target the engine itself runs with.
	shared.ApplyEngineGC()
	count := 100
	if value := os.Getenv("BRIQUE_BENCH_CONTEXTS"); value != "" {
		var err error
		count, err = strconv.Atoi(value)
		if err != nil || count < 1 {
			b.Fatal("BRIQUE_BENCH_CONTEXTS must be a positive integer")
		}
	}
	idle := 6 * time.Second
	if value := os.Getenv("BRIQUE_BENCH_IDLE"); value != "" {
		var err error
		idle, err = time.ParseDuration(value)
		if err != nil || idle <= 0 {
			b.Fatal("BRIQUE_BENCH_IDLE must be a positive duration")
		}
	}
	fanout := count
	if value := os.Getenv("BRIQUE_BENCH_FANOUT"); value != "" {
		var err error
		fanout, err = strconv.Atoi(value)
		if err != nil || fanout < 1 {
			b.Fatal("BRIQUE_BENCH_FANOUT must be a positive integer")
		}
	}
	scenario := os.Getenv("BRIQUE_BENCH_SCENARIO")
	switch scenario {
	case "", "minimal", "documents", "dsl", "interfaces", "trace", "matter":
	default:
		b.Fatal("unknown BRIQUE_BENCH_SCENARIO")
	}
	requests := 0
	if value := os.Getenv("BRIQUE_BENCH_REQUESTS"); value != "" {
		var err error
		requests, err = strconv.Atoi(value)
		if err != nil || requests < 0 {
			b.Fatal("BRIQUE_BENCH_REQUESTS must be a non-negative integer")
		}
	}
	b.StopTimer()
	for range b.N {
		dir := filepath.Join(b.TempDir(), "root")
		writeContextBenchmarkWorld(b, dir, count, fanout, scenario)
		before := measureContextWorld()
		reg := junction.NewContextCommRegistry()
		b.StartTimer()
		start := time.Now()
		root, err := NewContextLoop(dir, shared.RootContextID, reg)
		startup := time.Since(start)
		b.StopTimer()
		if err != nil {
			b.Fatal(err)
		}
		contexts := reg.ActiveContextIDs()
		if got := len(contexts); got != count {
			root.Stop()
			b.Fatalf("started %d Contexts, want %d", got, count)
		}
		verifyContextBenchmarkFamilies(b, root)
		ready := measureContextWorld()
		if os.Getenv("BRIQUE_BENCH_IDLE_MARKERS") == "1" {
			start := time.Now()
			fmt.Printf("idle-start %d.%09d\n", start.Unix(), start.Nanosecond())
		}
		usageBefore := contextBenchmarkUsage()
		time.Sleep(idle)
		usageAfter := contextBenchmarkUsage()
		if os.Getenv("BRIQUE_BENCH_IDLE_MARKERS") == "1" {
			end := time.Now()
			fmt.Printf("idle-end %d.%09d\n", end.Unix(), end.Nanosecond())
		}
		idling := measureContextWorld()
		if profileDir := os.Getenv("BRIQUE_BENCH_PROFILE_DIR"); profileDir != "" {
			writeContextBenchmarkProfiles(b, profileDir)
		}
		if requests > 0 {
			benchmarkContextRequests(b, reg, contexts, requests, scenario)
		}
		root.Stop()
		root, reg = nil, nil
		stopped := measureContextWorld()
		b.ReportMetric(float64(count), "contexts")
		b.ReportMetric(float64(startup.Microseconds()), "startup-us")
		b.ReportMetric(float64(ready.heap-before.heap), "heap-B")
		b.ReportMetric(float64(ready.heap-before.heap)/float64(count), "heap-B/context")
		b.ReportMetric(float64(stopped.heap-before.heap), "stopped-heap-B")
		b.ReportMetric(float64(ready.goroutines-before.goroutines), "goroutines")
		b.ReportMetric(float64(stopped.goroutines-before.goroutines), "stopped-goroutines")
		if before.fds >= 0 && ready.fds >= 0 && stopped.fds >= 0 {
			b.ReportMetric(float64(ready.fds-before.fds), "fd-delta")
			b.ReportMetric(float64(stopped.fds-before.fds), "stopped-fd-delta")
		}
		if usageBefore.valid && usageAfter.valid {
			b.ReportMetric(float64((usageAfter.cpu-usageBefore.cpu).Microseconds())/1000, "idle-cpu-ms")
			b.ReportMetric(float64(usageAfter.readBlocks-usageBefore.readBlocks), "idle-block-in")
			b.ReportMetric(float64(usageAfter.writtenBlocks-usageBefore.writtenBlocks), "idle-block-out")
			b.ReportMetric(float64(usageAfter.peakRSS), "peak-RSS-B")
		}
		b.ReportMetric(float64(idling.gcCycles-ready.gcCycles-1), "idle-GCs")
		b.ReportMetric(idling.gcCPU-ready.gcCPU, "GC-cpu-s")
		b.ReportMetric(float64(unsafe.Sizeof(circulation.Message{})), "B/message")
		b.ReportMetric(float64(unsafe.Sizeof(junction.Delivery{})), "B/delivery")
		b.ReportMetric(float64(unsafe.Sizeof(circulation.TraceWire{})), "B/trace-event")
		b.ReportMetric(float64(unsafe.Sizeof(comm.IngressItem{})), "B/ingress-item")
	}
}

func writeContextBenchmarkWorld(b *testing.B, root string, count, fanout int, scenario string) {
	b.Helper()
	var profile map[string]map[string]any
	if name := os.Getenv("BRIQUE_BENCH_PROFILE"); name != "" {
		data, err := template.FS.ReadFile("context.resource_profiles.json")
		if err != nil {
			b.Fatal(err)
		}
		var profiles map[string]map[string]map[string]any
		if err := json.Unmarshal(data, &profiles); err != nil {
			b.Fatal(err)
		}
		profile = profiles[name]
		if profile == nil {
			b.Fatalf("unknown BRIQUE_BENCH_PROFILE %q", name)
		}
	}
	dirs := make([]string, count)
	dirs[0] = root
	for index := 0; index < count; index++ {
		first := index*fanout + 1
		last := min(first+fanout, count)
		children := make([]string, 0)
		for child := first; child < last; child++ {
			name := fmt.Sprintf("ctx_%06d", child)
			children = append(children, name)
			dirs[child] = filepath.Join(dirs[index], name)
		}
		name := filepath.Base(dirs[index])
		commConfig := map[string]any{}
		execConfig := map[string]any{}
		traceConfig := map[string]any{"enabled": false}
		reflexiveConfig := map[string]any{}
		matterConfig := map[string]any{}
		maps.Copy(commConfig, profile["communication"])
		maps.Copy(execConfig, profile["execution"])
		maps.Copy(matterConfig, profile["matter"])
		maps.Copy(reflexiveConfig, profile["reflexive"])
		if index == 0 && os.Getenv("BRIQUE_BENCH_ROOT_PROJECTION") == "off" {
			reflexiveConfig = map[string]any{
				"projection_sync_interval_ms": 0, "projection_verify_interval_ms": 0, "projection_sync_on_edit": false,
			}
		}
		switch scenario {
		case "documents":
			writeContextBenchmarkFile(b, dirs[index], "document/overview.json", `{"brique":{"kind":"document","file":"document/overview.md"},"objective":{"name":"overview","description":"An example context document"},"functional":{"content_kind":"markdown","source_kind":"local","mime_type":"text/markdown"},"subjective":{}}`)
			writeContextBenchmarkFile(b, dirs[index], "document/overview.md", "# Context overview\nA repeatable document for projection and storage benchmarks.\n")
		case "dsl":
			writeContextBenchmarkFile(b, dirs[index], "capacity/benchmark.state.json", `{"brique":{"cap_name":"benchmark.state","kind":"dsl","lang":"brique_dsl"},"objective":{"name":"benchmark.state"},"functional":{"#root":{"role":"Read root state","inputs":{"params":{}},"outputs":{"payload":{"context":{"type":"object"}}},"transformation_contract":{"morphing":"Return the addressed root state"},"resolution":{"invoke":{"@capacity":"/root/read.state","to_type":"reflexive","with":{"include":["context"]},"as":"state","await_response":true}}}},"subjective":{}}`)
		case "interfaces":
			if index == 0 {
				commConfig["websocket_listener"] = map[string]any{"addr": "127.0.0.1:0"}
			}
			if commConfig["ingress_buffer"] == nil {
				commConfig["ingress_buffer"] = 16
			}
			commConfig["interfaces"] = []any{map[string]any{"name": "bench_" + name, "type": "ui", "driver": "ws",
				"config": map[string]any{"ingress_enabled": true, "egress_enabled": true, "path": "/bench/" + name}}}
			// A declared late wrapper exercises allocation of its local runtime;
			// no external process starts in a Context at rest.
			wrapper := "bench_" + name
			execConfig["wrappers"] = []any{map[string]any{"wrapper_name": wrapper, "mode": "interpreted", "run": map[string]any{"cmd": []string{"python3", "wrapper.py"}}}}
			commConfig["wrapper_boundary"] = []string{wrapper}
		case "trace":
			traceConfig = map[string]any{"enabled": true, "level": "debug", "inchan_capacity": 64, "ring_capacity": 64}
		case "matter":
			target := `{"context":"/root","type":"reflexive","cap":"read.state"}`
			writeContextBenchmarkFile(b, dirs[index], "matter/.events/subscriptions.json", `{"format":"brique.matter-subscriptions/2","subscriptions":[{"sub_id":"bench","matter_id":"journal","target":`+target+`,"durable":true}]}`)
			writeContextBenchmarkFile(b, dirs[index], "matter/.events/outbox.json", `{"format":"brique.matter-outbox/3","directory":"outbox"}`)
			writeContextBenchmarkFile(b, dirs[index], "matter/.events/outbox/00000000000000000001.json",
				fmt.Sprintf(`{"format":"brique.matter-outbox-event/3","seq":1,"event":{"event_id":"bench","sub_id":"bench","matter_id":"journal","target":%s,"params":{},"created_at":%d}}`, target, time.Now().UnixNano()))
		}
		data, err := json.Marshal(map[string]any{
			"brique": map[string]any{
				"ctx_name": name, "ctx_version": "1", "engine_version": "0.0.0",
				"children_list": children,
				"engine_config": map[string]any{
					"communication": commConfig,
					"execution":     execConfig,
					"matter":        matterConfig,
					"reflexive":     reflexiveConfig,
					"trace":         traceConfig,
				},
			},
			"objective":  map[string]any{"name": name},
			"functional": map[string]any{},
			"subjective": map[string]any{},
		})
		if err != nil {
			b.Fatal(err)
		}
		writeContextBenchmarkFile(b, dirs[index], "context.json", string(data))
	}
}

func writeContextBenchmarkFile(b *testing.B, dir, name, content string) {
	b.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		b.Fatal(err)
	}
}

func verifyContextBenchmarkFamilies(b *testing.B, loop *ContextLoop) {
	b.Helper()
	for name, family := range loop.families {
		if family.State() != shared.FamilyRunning {
			b.Fatalf("%s/%s stayed in state %v", loop.frame.CtxId, name, family.State())
		}
	}
	for _, child := range loop.childLoops {
		verifyContextBenchmarkFamilies(b, child)
	}
}

func benchmarkContextRequests(b *testing.B, registry *junction.ContextCommRegistry, contexts []shared.ContextAddr, count int, scenario string) {
	b.Helper()
	clients := min(8, count, len(contexts))
	latency := make([]time.Duration, count)
	failures := make(chan error, clients)
	var wait sync.WaitGroup
	start := time.Now()
	for client := range clients {
		wait.Go(func() {
			if scenario == "interfaces" {
				if err := benchmarkContextWebSocket(registry, contexts[client], latency, client, clients); err != nil {
					failures <- err
				}
				return
			}
			origin := shared.ContextAddr(fmt.Sprintf("/root/benchmark_client_%d", client))
			replies := make(chan junction.Delivery, 1)
			registry.Register(origin, replies, "")
			defer registry.Unregister(origin, "")
			for index := client; index < count; index += clients {
				destination := contexts[index%len(contexts)]
				elapsed, err := benchmarkContextRequest(registry, origin, destination, index, scenario, replies)
				if err != nil {
					failures <- err
					return
				}
				latency[index] = elapsed
			}
		})
	}
	wait.Wait()
	close(failures)
	for err := range failures {
		b.Error(err)
	}
	if b.Failed() {
		return
	}
	b.ReportMetric(float64(count)/time.Since(start).Seconds(), "exchanges/s")
	slices.Sort(latency)
	b.ReportMetric(float64(latency[(count-1)/2].Nanoseconds())/1000, "p50-us")
	b.ReportMetric(float64(latency[(count-1)*95/100].Nanoseconds())/1000, "p95-us")
}

func benchmarkContextWebSocket(registry *junction.ContextCommRegistry, target shared.ContextAddr, latency []time.Duration, client, clients int) error {
	address := "ws://" + registry.WebSocketListenerAddr() + "/bench/" + filepath.Base(string(target))
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, _, err := dialer.Dial(address, nil)
	if err != nil {
		return fmt.Errorf("connect benchmark WebSocket: %w", err)
	}
	defer conn.Close()
	defer func() {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	}()
	for index := client; index < len(latency); index += clients {
		id := fmt.Sprintf("bench-%d", index)
		start := time.Now()
		if err := conn.SetWriteDeadline(start.Add(5 * time.Second)); err != nil {
			return err
		}
		if err := conn.SetReadDeadline(start.Add(5 * time.Second)); err != nil {
			return err
		}
		if err := conn.WriteJSON(circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
			IntentionID: id, AwaitResponse: true, From: circulation.Address{Type: circulation.ValueTypeUser},
			To: circulation.Address{Context: circulation.ContextID(target), Type: circulation.ValueTypeReflexive, Cap: "read.state"},
		}}); err != nil {
			return err
		}
		var reply circulation.Message
		if err := conn.ReadJSON(&reply); err != nil {
			return err
		}
		if reply.Kind != circulation.ValueKindResponse || reply.Response.IntentionID != id || reply.Response.Status != circulation.ValueStatusOK {
			return fmt.Errorf("benchmark WebSocket request %s: unexpected response %+v", id, reply.Response.Error)
		}
		latency[index] = time.Since(start)
	}
	return nil
}

func benchmarkContextRequest(registry *junction.ContextCommRegistry, origin, target shared.ContextAddr, index int, scenario string, replies <-chan junction.Delivery) (time.Duration, error) {
	start := time.Now()
	ingress, exists := registry.ResolveCh(target)
	if !exists {
		return 0, fmt.Errorf("benchmark Context %s is unavailable", target)
	}
	id := fmt.Sprintf("bench-%d", index)
	to := circulation.Address{Context: circulation.ContextID(target), Type: circulation.ValueTypeReflexive, Cap: "read.state"}
	params := map[string]any{"include": []any{"context"}}
	if scenario == "dsl" && target != shared.ContextAddr(shared.RootContextID) {
		to.Type, to.Cap = circulation.ValueTypeUser, "benchmark.state"
		params = nil
	} else if scenario == "trace" {
		to.Type, to.Cap = circulation.ValueTypeTrace, "trace.user"
		params = map[string]any{"user_text": "benchmark event"}
	} else if scenario == "documents" {
		to.Cap = "read.document"
		params = map[string]any{"items": []any{map[string]any{"name": "overview"}}}
	}
	message := circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
		IntentionID: id, AwaitResponse: true, From: circulation.Address{Context: circulation.ContextID(origin), Type: circulation.ValueTypeUser},
		To: to, Params: params,
	}}
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	select {
	case ingress <- contextTestEnvelope(message):
	case <-timeout.C:
		return 0, fmt.Errorf("benchmark request %s could not reach %s", id, target)
	}
	select {
	case delivery := <-replies:
		reply, ok := delivery.Message()
		if !ok || reply.Kind != circulation.ValueKindResponse || reply.Response.IntentionID != id || reply.Response.Status != circulation.ValueStatusOK {
			return 0, fmt.Errorf("benchmark request %s: unexpected response %+v", id, reply.Response.Error)
		}
		if scenario == "trace" && reply.Response.Payload["accepted"] != true {
			return 0, fmt.Errorf("benchmark trace %s was not recorded", id)
		}
		return time.Since(start), nil
	case <-timeout.C:
		return 0, fmt.Errorf("benchmark request %s to %s timed out", id, target)
	}
}

type contextWorldResources struct {
	heap       int64
	goroutines int
	fds        int
	gcCycles   uint32
	gcCPU      float64
}

type contextWorldUsage struct {
	valid                              bool
	cpu                                time.Duration
	readBlocks, writtenBlocks, peakRSS int64
}

func measureContextWorld() contextWorldResources {
	runtime.GC()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	result := contextWorldResources{heap: int64(mem.HeapAlloc), goroutines: runtime.NumGoroutine(), fds: -1, gcCycles: mem.NumGC}
	samples := []metrics.Sample{{Name: "/cpu/classes/gc/total:cpu-seconds"}}
	metrics.Read(samples)
	result.gcCPU = samples[0].Value.Float64()
	if entries, err := os.ReadDir("/proc/self/fd"); err == nil {
		result.fds = len(entries)
	} else if runtime.GOOS == "darwin" {
		data, err := exec.Command("/usr/sbin/lsof", "-nP", "-a", "-p", strconv.Itoa(os.Getpid()), "-Fd").Output()
		if err == nil {
			result.fds = 0
			for line := range strings.SplitSeq(string(data), "\n") {
				if len(line) > 1 && line[0] == 'f' && line[1] >= '0' && line[1] <= '9' {
					result.fds++
				}
			}
		}
	}
	return result
}

func writeContextBenchmarkProfiles(b *testing.B, dir string) {
	b.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		b.Fatal(err)
	}
	for _, name := range []string{"heap", "goroutine"} {
		file, err := os.Create(filepath.Join(dir, name+".pprof"))
		if err != nil {
			b.Fatal(err)
		}
		if err := pprof.Lookup(name).WriteTo(file, 0); err != nil {
			_ = file.Close()
			b.Fatal(err)
		}
		if err := file.Close(); err != nil {
			b.Fatal(err)
		}
	}
}
