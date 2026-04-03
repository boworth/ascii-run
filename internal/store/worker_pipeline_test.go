package store

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/bo/ascii/proto/logpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type recordingSink struct {
	mu sync.Mutex

	beginRuns []RunMeta
	endRuns   []RunMeta
	batches   []Batch

	failFlushes int64
}

func (s *recordingSink) BeginRun(_ context.Context, run RunMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beginRuns = append(s.beginRuns, run)
	return nil
}

func (s *recordingSink) EndRun(_ context.Context, run RunMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.endRuns = append(s.endRuns, run)
	return nil
}

func (s *recordingSink) Flush(_ context.Context, b Batch) error {
	if atomic.LoadInt64(&s.failFlushes) > 0 {
		atomic.AddInt64(&s.failFlushes, -1)
		return errors.New("flush failed")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	evs := make([]CanonicalEvent, len(b.Events))
	copy(evs, b.Events)
	ups := make([]DedupAggregate, len(b.DedupUpserts))
	copy(ups, b.DedupUpserts)
	s.batches = append(s.batches, Batch{Events: evs, DedupUpserts: ups})
	return nil
}

func (s *recordingSink) snapshot() (begins, ends int, batches []Batch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Batch, len(s.batches))
	copy(out, s.batches)
	return len(s.beginRuns), len(s.endRuns), out
}

func TestWorkerPipeline_StopFlushesAndDedups(t *testing.T) {
	sink := &recordingSink{}
	w := NewWorker(Config{BatchInterval: 5 * time.Second, QueueSize: 64, Sink: sink})
	w.Start()

	start := time.Now()
	if err := w.BeginRun(RunMeta{RunID: "run-1", ProcessName: "svc", StartedAt: start, Status: "running"}); err != nil {
		t.Fatalf("begin run: %v", err)
	}

	mk := func(msg, src string, lvl pb.Level, ts time.Time) *pb.LogEntry {
		return &pb.LogEntry{
			Time:      timestamppb.New(ts),
			Level:     lvl,
			Type:      pb.EntryType_STANDARD,
			Component: "svc/core",
			Message:   msg,
			Fields:    []*pb.Field{{Key: "k", Value: "v"}},
			Source:    &pb.SourceLocation{File: src, Line: 10, Func: "Fn"},
		}
	}

	w.Ingest(Input{RunID: "run-1", ProcessName: "svc", ProcessPID: 123, ReceivedAt: start.Add(1 * time.Millisecond), Entry: mk("same", "a.go", pb.Level_ERROR, start.Add(1*time.Millisecond))})
	w.Ingest(Input{RunID: "run-1", ProcessName: "svc", ProcessPID: 123, ReceivedAt: start.Add(2 * time.Millisecond), Entry: mk("same", "a.go", pb.Level_ERROR, start.Add(2*time.Millisecond))})
	w.Ingest(Input{RunID: "run-1", ProcessName: "svc", ProcessPID: 123, ReceivedAt: start.Add(3 * time.Millisecond), Entry: mk("other", "b.go", pb.Level_WARN, start.Add(3*time.Millisecond))})

	w.Stop() // should drain queue and flush once

	if err := w.EndRun(RunMeta{RunID: "run-1", ProcessName: "svc", EndedAt: time.Now(), Status: "stopped"}); err != nil {
		t.Fatalf("end run: %v", err)
	}

	begins, ends, batches := sink.snapshot()
	if begins != 1 || ends != 1 {
		t.Fatalf("expected 1 begin/1 end, got begin=%d end=%d", begins, ends)
	}
	if len(batches) == 0 {
		t.Fatalf("expected at least one flushed batch")
	}

	var totalEvents int
	dedup := map[string]int64{}
	for _, b := range batches {
		totalEvents += len(b.Events)
		for _, d := range b.DedupUpserts {
			dedup[d.DedupKey] += d.Count
		}
	}
	if totalEvents != 3 {
		t.Fatalf("expected 3 events flushed, got %d", totalEvents)
	}
	if dedup["same|a.go"] != 2 {
		t.Fatalf("expected dedup count 2 for same|a.go, got %d", dedup["same|a.go"])
	}
	if dedup["other|b.go"] != 1 {
		t.Fatalf("expected dedup count 1 for other|b.go, got %d", dedup["other|b.go"])
	}

	stats := w.Stats()
	if stats.Errors != 0 || stats.Flushed != 3 {
		t.Fatalf("unexpected worker stats: %+v", stats)
	}
}

func TestWorkerPipeline_RetriesAfterFlushError(t *testing.T) {
	sink := &recordingSink{failFlushes: 1}
	w := NewWorker(Config{BatchInterval: 30 * time.Millisecond, QueueSize: 64, Sink: sink})
	w.Start()
	defer w.Stop()

	now := time.Now()
	w.Ingest(Input{
		RunID: "run-2", ProcessName: "svc", ProcessPID: 1, ReceivedAt: now,
		Entry: &pb.LogEntry{Time: timestamppb.New(now), Level: pb.Level_INFO, Type: pb.EntryType_STANDARD, Message: "x", Source: &pb.SourceLocation{File: "x.go"}},
	})

	deadline := time.Now().Add(1 * time.Second)
	for {
		stats := w.Stats()
		_, _, batches := sink.snapshot()
		if stats.Errors >= 1 && len(batches) >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for retry success, stats=%+v", stats)
		}
		time.Sleep(20 * time.Millisecond)
	}

	stats := w.Stats()
	if stats.Flushed < 1 {
		t.Fatalf("expected successful flush after retry, stats=%+v", stats)
	}
}
