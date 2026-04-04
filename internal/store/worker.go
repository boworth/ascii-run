package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bo/ascii/internal/constants"
	pb "github.com/bo/ascii/proto/logpb"
)

const (
	defaultBatchInterval    = 100 * time.Millisecond
	defaultQueueSize        = 4096
	initialPendingEventsCap = 512
	initialDedupMapCap      = 256
	fallbackRunID           = "active"
)

type Input struct {
	RunID       string
	ProcessName string
	ProcessPID  int
	Entry       *pb.LogEntry
	ReceivedAt  time.Time
}

type Config struct {
	BatchInterval time.Duration
	QueueSize     int
	Sink          Sink
}

type Stats struct {
	Received   int64
	Dropped    int64
	Flushed    int64
	Errors     int64
	QueueDepth int
	LastError  string
}

type Worker struct {
	cfg Config

	ch      chan Input
	stopCh  chan struct{}
	wg      sync.WaitGroup
	sinkMu  sync.Mutex
	errMu   sync.Mutex
	lastErr string

	eventSeq atomic.Int64
	received atomic.Int64
	dropped  atomic.Int64
	flushed  atomic.Int64
	errors   atomic.Int64
}

func NewWorker(cfg Config) *Worker {
	if cfg.BatchInterval <= 0 {
		cfg.BatchInterval = defaultBatchInterval
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = defaultQueueSize
	}
	if cfg.Sink == nil {
		cfg.Sink = NoopSink{}
	}
	return &Worker{
		cfg:    cfg,
		ch:     make(chan Input, cfg.QueueSize),
		stopCh: make(chan struct{}),
	}
}

func (w *Worker) Start() {
	w.wg.Add(1)
	go w.loop()
}

func (w *Worker) Stop() {
	select {
	case <-w.stopCh:
		return
	default:
		close(w.stopCh)
	}
	w.wg.Wait()
}

func (w *Worker) Ingest(in Input) {
	if in.Entry == nil {
		return
	}
	if in.ReceivedAt.IsZero() {
		in.ReceivedAt = time.Now()
	}
	w.received.Add(1)
	select {
	case w.ch <- in:
	default:
		w.dropped.Add(1)
	}
}

func (w *Worker) SetSink(s Sink) {
	if s == nil {
		s = NoopSink{}
	}
	w.sinkMu.Lock()
	w.cfg.Sink = s
	w.sinkMu.Unlock()
}

func (w *Worker) BeginRun(run RunMeta) error {
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now()
	}
	w.sinkMu.Lock()
	defer w.sinkMu.Unlock()
	if err := w.cfg.Sink.BeginRun(context.Background(), run); err != nil {
		w.errors.Add(1)
		w.setLastError(err)
		return err
	}
	return nil
}

func (w *Worker) EndRun(run RunMeta) error {
	if run.EndedAt.IsZero() {
		run.EndedAt = time.Now()
	}
	w.sinkMu.Lock()
	defer w.sinkMu.Unlock()
	if err := w.cfg.Sink.EndRun(context.Background(), run); err != nil {
		w.errors.Add(1)
		w.setLastError(err)
		return err
	}
	return nil
}

func (w *Worker) Stats() Stats {
	w.errMu.Lock()
	lastErr := w.lastErr
	w.errMu.Unlock()
	return Stats{
		Received:   w.received.Load(),
		Dropped:    w.dropped.Load(),
		Flushed:    w.flushed.Load(),
		Errors:     w.errors.Load(),
		QueueDepth: len(w.ch),
		LastError:  lastErr,
	}
}

func (w *Worker) loop() {
	defer w.wg.Done()
	ticker := time.NewTicker(w.cfg.BatchInterval)
	defer ticker.Stop()

	pendingEvents := make([]CanonicalEvent, 0, initialPendingEventsCap)
	dedup := make(map[string]*DedupAggregate, initialDedupMapCap)

	flush := func() {
		if len(pendingEvents) == 0 {
			return
		}
		upserts := make([]DedupAggregate, 0, len(dedup))
		for _, agg := range dedup {
			upserts = append(upserts, *agg)
		}
		w.sinkMu.Lock()
		err := w.cfg.Sink.Flush(context.Background(), Batch{Events: pendingEvents, DedupUpserts: upserts})
		w.sinkMu.Unlock()
		if err != nil {
			w.errors.Add(1)
			w.setLastError(err)
			return
		}
		w.flushed.Add(int64(len(pendingEvents)))
		pendingEvents = pendingEvents[:0]
		clear(dedup)
	}

	apply := func(in Input) {
		ev := w.normalize(in)
		pendingEvents = append(pendingEvents, ev)

		dk := ev.RunID + "|" + ev.ProcessName + "|" + ev.DedupKey
		agg := dedup[dk]
		if agg == nil {
			dedup[dk] = &DedupAggregate{
				RunID:            ev.RunID,
				ProcessName:      ev.ProcessName,
				DedupKey:         ev.DedupKey,
				Message:          ev.Message,
				SourceFile:       ev.SourceFile,
				SourceFunc:       ev.SourceFunc,
				Level:            ev.Level,
				Component:        ev.Component,
				Count:            1,
				FirstSeen:        ev.EventTime,
				LastSeen:         ev.EventTime,
				SampleFieldsJSON: ev.FieldsJSON,
			}
			return
		}
		agg.Count++
		if ev.EventTime.Before(agg.FirstSeen) {
			agg.FirstSeen = ev.EventTime
		}
		if ev.EventTime.After(agg.LastSeen) {
			agg.LastSeen = ev.EventTime
		}
	}

	for {
		select {
		case <-w.stopCh:
			for {
				select {
				case in := <-w.ch:
					apply(in)
				default:
					flush()
					return
				}
			}
		case <-ticker.C:
			flush()
		case in := <-w.ch:
			apply(in)
		}
	}
}

func (w *Worker) setLastError(err error) {
	if err == nil {
		return
	}
	w.errMu.Lock()
	w.lastErr = err.Error()
	w.errMu.Unlock()
}

func (w *Worker) normalize(in Input) CanonicalEvent {
	e := in.Entry
	eventTime := in.ReceivedAt
	if e.Time != nil {
		eventTime = e.Time.AsTime()
	}

	sourceFile := ""
	sourceLine := 0
	sourceFunc := ""
	if e.Source != nil {
		sourceFile = e.Source.File
		sourceLine = int(e.Source.Line)
		sourceFunc = e.Source.Func
	}

	fields := map[string]string{}
	for _, f := range e.Fields {
		if f == nil {
			continue
		}
		fields[f.Key] = f.Value // duplicate keys: last write wins
	}
	fieldsJSON := constants.EmptyJSON
	if b, err := json.Marshal(fields); err == nil {
		fieldsJSON = string(b)
	}

	runID := in.RunID
	if runID == "" {
		runID = fallbackRunID
	}

	return CanonicalEvent{
		EventID:     w.eventSeq.Add(1),
		RunID:       runID,
		ProcessName: in.ProcessName,
		ProcessPID:  int64(in.ProcessPID),
		EventTime:   eventTime,
		IngestedAt:  in.ReceivedAt,
		Level:       strings.ToLower(e.Level.String()),
		EntryType:   strings.ToLower(e.Type.String()),
		Component:   e.Component,
		Message:     e.Message,
		SourceFile:  sourceFile,
		SourceLine:  sourceLine,
		SourceFunc:  sourceFunc,
		FieldsJSON:  fieldsJSON,
		DedupKey:    fmt.Sprintf("%s|%s", e.Message, sourceFile),
	}
}
