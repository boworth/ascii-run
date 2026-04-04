package log

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/bo/ascii/proto/logpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// memSampleRate controls how often Profile captures memory stats.
// 0 = never (time-only), N = every Nth call per function.
// Default 0: memory profiling is off.
// When sampling fires, adds ~17µs (ReadMemStats STW).
var memSampleRate atomic.Int64

// SetMemSampleRate controls memory profiling frequency.
// 0 = disabled (default), 1 = every call, 100 = every 100th call.
func SetMemSampleRate(n int64) {
	memSampleRate.Store(n)
}

// profileFlushInterval controls how often aggregated stats are sent to the daemon.
const profileFlushInterval = 5 * time.Second

// profileStats holds rolling aggregation for a single profiled function.
type profileStats struct {
	count   int64
	totalNs int64
	minNs   int64
	maxNs   int64

	memCalls        int64
	totalAllocBytes uint64
	totalAllocs     uint64
}

// profiler is the package-level aggregator.
var prof = &profilerState{}

type profilerState struct {
	once sync.Once

	mu     sync.Mutex
	funcs  map[string]*profileStats
	stopCh chan struct{}
}

func (p *profilerState) init() {
	p.funcs = make(map[string]*profileStats)
	p.stopCh = make(chan struct{})
	go p.flushLoop()
}

func (p *profilerState) record(name string, wallNs int64, hasMem bool, allocBytes uint64, allocs uint64) {
	p.mu.Lock()
	s := p.funcs[name]
	if s == nil {
		s = &profileStats{}
		p.funcs[name] = s
	}
	s.count++
	s.totalNs += wallNs
	if s.count == 1 || wallNs < s.minNs {
		s.minNs = wallNs
	}
	if wallNs > s.maxNs {
		s.maxNs = wallNs
	}
	if hasMem {
		s.memCalls++
		s.totalAllocBytes += allocBytes
		s.totalAllocs += allocs
	}
	p.mu.Unlock()
}

func (p *profilerState) flushLoop() {
	ticker := time.NewTicker(profileFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			p.flush()
		case <-p.stopCh:
			return
		}
	}
}

// stop terminates the flush loop. Safe to call even if init() was never called.
func (p *profilerState) stop() {
	p.once.Do(p.init) // ensure stopCh exists
	select {
	case <-p.stopCh:
		return // already stopped
	default:
		close(p.stopCh)
	}
}

func (p *profilerState) flush() {
	ensureConn()
	if !conn.isConnected() {
		return
	}

	p.mu.Lock()
	snapshot := p.funcs
	p.funcs = make(map[string]*profileStats, len(snapshot))
	p.mu.Unlock()

	for name, s := range snapshot {
		if s.count == 0 {
			continue
		}
		avgNs := s.totalNs / s.count

		fields := []*pb.Field{
			{Key: "count", Value: fmt.Sprintf("%d", s.count)},
			{Key: "avg_ns", Value: fmt.Sprintf("%d", avgNs)},
			{Key: "min_ns", Value: fmt.Sprintf("%d", s.minNs)},
			{Key: "max_ns", Value: fmt.Sprintf("%d", s.maxNs)},
			{Key: "total_ns", Value: fmt.Sprintf("%d", s.totalNs)},
		}

		if s.memCalls > 0 {
			avgAllocBytes := s.totalAllocBytes / uint64(s.memCalls)
			avgAllocs := s.totalAllocs / uint64(s.memCalls)
			fields = append(fields,
				&pb.Field{Key: "mem_samples", Value: fmt.Sprintf("%d", s.memCalls)},
				&pb.Field{Key: "avg_alloc_bytes", Value: fmt.Sprintf("%d", avgAllocBytes)},
				&pb.Field{Key: "avg_allocs", Value: fmt.Sprintf("%d", avgAllocs)},
			)
		}

		entry := &pb.LogEntry{
			Time:    timestamppb.New(time.Now()),
			Level:   pb.Level_DEBUG,
			Type:    pb.EntryType_PROFILE,
			Message: name,
			Fields:  fields,
		}
		conn.enqueue(entry)
	}
}

// ProfileHandle captures the start time of a profiled span.
type ProfileHandle struct {
	name         string
	startTime    time.Time
	startAlloc   uint64
	startMallocs uint64
	hasMem       bool
}

var handlePool = sync.Pool{
	New: func() any { return &ProfileHandle{} },
}

// Profile starts a profiling span for a named function.
// Use with defer:
//
//	defer log.Profile("HandleOrder").Done()
//
// Hot path is two clock reads + a map write under lock.
// Results are aggregated locally and flushed to the daemon every 5s.
func (l *Logger) Profile(name string) *ProfileHandle {
	prof.once.Do(prof.init)

	h := handlePool.Get().(*ProfileHandle)
	h.name = name
	h.hasMem = false

	rate := memSampleRate.Load()
	if rate > 0 {
		prof.mu.Lock()
		s := prof.funcs[name]
		if s == nil {
			s = &profileStats{}
			prof.funcs[name] = s
		}
		count := s.count + 1
		prof.mu.Unlock()

		if count%rate == 0 {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			h.startAlloc = m.TotalAlloc
			h.startMallocs = m.Mallocs
			h.hasMem = true
		}
	}

	h.startTime = time.Now()
	return h
}

// Done completes the profiling span.
func (h *ProfileHandle) Done() {
	wallNs := time.Since(h.startTime).Nanoseconds()

	var allocBytes uint64
	var allocs uint64
	if h.hasMem {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		allocBytes = m.TotalAlloc - h.startAlloc
		allocs = m.Mallocs - h.startMallocs
	}

	prof.record(h.name, wallNs, h.hasMem, allocBytes, allocs)
	handlePool.Put(h)
}
