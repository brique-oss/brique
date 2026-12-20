package matter

import (
	"sync"
	"time"

	"brique_engine/engine/shared"
)

const (
	matterMaintenanceInterval = 5 * time.Second
	matterMaintenanceWorkers  = 4
)

// MatterMaintenance schedules retries for one instance. The MatterLoop still
// owns its outbox, reconciliation, authorization and file operations.
type MatterMaintenance struct {
	mu       sync.Mutex
	entries  map[*MatterLoop]*matterMaintenanceEntry
	started  bool
	closed   bool
	done     chan struct{}
	finished chan struct{}
	interval time.Duration
}

type matterMaintenanceEntry struct {
	generation uint64
	markers    bool
	running    chan struct{}
}

func NewMatterMaintenance() *MatterMaintenance {
	return &MatterMaintenance{
		entries: make(map[*MatterLoop]*matterMaintenanceEntry),
		done:    make(chan struct{}), finished: make(chan struct{}),
		interval: matterMaintenanceInterval,
	}
}

func (s *MatterMaintenance) request(loop *MatterLoop, markers bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	select {
	case <-loop.done:
		return
	default:
	}
	entry := s.entries[loop]
	if entry == nil {
		entry = &matterMaintenanceEntry{}
		s.entries[loop] = entry
	}
	entry.markers = entry.markers || markers
	entry.generation++
	if !s.started {
		s.started = true
		go s.run()
	}
}

// unregister prevents fresh work and returns a completion channel if a job
// already owns this Loop. The Loop closes its done channel before unregistering.
func (s *MatterMaintenance) unregister(loop *MatterLoop) <-chan struct{} {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.entries[loop]; entry != nil {
		delete(s.entries, loop)
		return entry.running
	}
	return nil
}

func (s *MatterMaintenance) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		clear(s.entries)
		close(s.done)
		if !s.started {
			close(s.finished)
		}
	}
	s.mu.Unlock()
	select {
	case <-s.finished:
	case <-time.After(5 * time.Second):
	}
}

func (s *MatterMaintenance) run() {
	ticker := time.NewTicker(s.interval)
	var workers sync.WaitGroup
	defer close(s.finished)
	defer workers.Wait()
	defer ticker.Stop()
	slots := make(chan struct{}, matterMaintenanceWorkers)
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			for _, loop := range s.ready() {
				select {
				case <-s.done:
					return
				case slots <- struct{}{}:
				}
				entry, generation, markers := s.claim(loop)
				if entry == nil {
					<-slots
					continue
				}
				workers.Go(func() {
					defer func() { <-slots }()
					// Keep the entry after a panic so durable work can be retried.
					keepMarkers, keepOutbox := markers, true
					defer func() { s.complete(loop, entry, generation, keepMarkers, keepOutbox) }()
					defer shared.Recover(func(reason string) {
						loop.traceResponseError("", "matter_maintenance_panic", reason)
					})
					keepMarkers, keepOutbox = loop.runMatterMaintenance(markers)
				})
			}
		}
	}
}

func (s *MatterMaintenance) ready() []*MatterLoop {
	s.mu.Lock()
	defer s.mu.Unlock()
	loops := make([]*MatterLoop, 0, len(s.entries))
	for loop, entry := range s.entries {
		if entry.running == nil {
			loops = append(loops, loop)
		}
	}
	return loops
}

func (s *MatterMaintenance) claim(loop *MatterLoop) (*matterMaintenanceEntry, uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.entries[loop]
	if s.closed || entry == nil || entry.running != nil {
		return nil, 0, false
	}
	select {
	case <-loop.done:
		return nil, 0, false
	default:
	}
	entry.running = make(chan struct{})
	return entry, entry.generation, entry.markers
}

func (s *MatterMaintenance) complete(loop *MatterLoop, entry *matterMaintenanceEntry, generation uint64, markers, outbox bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(entry.running)
	entry.running = nil
	if s.entries[loop] != entry {
		return
	}
	if entry.generation != generation {
		// A producer registered more work while this pass was running.
		entry.markers = entry.markers || markers
		return
	}
	entry.markers = markers
	if !markers && !outbox {
		delete(s.entries, loop)
	}
}
