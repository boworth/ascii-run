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

	inputQueue chan Input
	stopCh     chan struct{}
	wg         sync.WaitGroup

	sinkMu  sync.Mutex
	errMu   sync.Mutex
	lastErr string

	eventSeq atomic.Int64
	received atomic.Int64
	dropped  atomic.Int64
	flushed  atomic.Int64
	errors   atomic.Int64
}

type pendingBatch struct {
	events []CanonicalEvent
	dedup  map[string]*DedupAggregate
}

func newPendingBatch() pendingBatch {
	return pendingBatch{
		events: make([]CanonicalEvent, 0, initialPendingEventsCap),
		dedup:  make(map[string]*DedupAggregate, initialDedupMapCap),
	}
}

func (p *pendingBatch) hasEvents() bool {
	return len(p.events) > 0
}

func (p *pendingBatch) appendEvent(event CanonicalEvent) {
	p.events = append(p.events, event)

	aggregateKey := event.RunID + "|" + event.ProcessName + "|" + event.DedupKey
	aggregate := p.dedup[aggregateKey]
	if aggregate == nil {
		p.dedup[aggregateKey] = &DedupAggregate{
			RunID:            event.RunID,
			ProcessName:      event.ProcessName,
			DedupKey:         event.DedupKey,
			Message:          event.Message,
			SourceFile:       event.SourceFile,
			SourceFunc:       event.SourceFunc,
			Level:            event.Level,
			Component:        event.Component,
			Count:            1,
			FirstSeen:        event.EventTime,
			LastSeen:         event.EventTime,
			SampleFieldsJSON: event.FieldsJSON,
		}
		return
	}

	aggregate.Count++
	if event.EventTime.Before(aggregate.FirstSeen) {
		aggregate.FirstSeen = event.EventTime
	}
	if event.EventTime.After(aggregate.LastSeen) {
		aggregate.LastSeen = event.EventTime
	}
}

func (p *pendingBatch) toBatch() Batch {
	dedupUpserts := make([]DedupAggregate, 0, len(p.dedup))
	for _, aggregate := range p.dedup {
		dedupUpserts = append(dedupUpserts, *aggregate)
	}
	return Batch{Events: p.events, DedupUpserts: dedupUpserts}
}

func (p *pendingBatch) reset() {
	p.events = p.events[:0]
	clear(p.dedup)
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
		cfg:        cfg,
		inputQueue: make(chan Input, cfg.QueueSize),
		stopCh:     make(chan struct{}),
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

func (w *Worker) Ingest(input Input) {
	if input.Entry == nil {
		return
	}
	if input.ReceivedAt.IsZero() {
		input.ReceivedAt = time.Now()
	}

	w.received.Add(1)
	select {
	case w.inputQueue <- input:
	default:
		w.dropped.Add(1)
	}
}

func (w *Worker) SetSink(sink Sink) {
	if sink == nil {
		sink = NoopSink{}
	}
	w.sinkMu.Lock()
	w.cfg.Sink = sink
	w.sinkMu.Unlock()
}

func (w *Worker) BeginRun(run RunMeta) error {
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now()
	}
	return w.withSink(func(sink Sink) error {
		return sink.BeginRun(context.Background(), run)
	})
}

func (w *Worker) EndRun(run RunMeta) error {
	if run.EndedAt.IsZero() {
		run.EndedAt = time.Now()
	}
	return w.withSink(func(sink Sink) error {
		return sink.EndRun(context.Background(), run)
	})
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
		QueueDepth: len(w.inputQueue),
		LastError:  lastErr,
	}
}

func (w *Worker) loop() {
	defer w.wg.Done()

	ticker := time.NewTicker(w.cfg.BatchInterval)
	defer ticker.Stop()

	pending := newPendingBatch()

	for {
		select {
		case <-w.stopCh:
			w.drainInputQueue(&pending)
			w.flushPending(&pending)
			return
		case <-ticker.C:
			w.flushPending(&pending)
		case input := <-w.inputQueue:
			w.applyInput(&pending, input)
		}
	}
}

func (w *Worker) drainInputQueue(pending *pendingBatch) {
	for {
		select {
		case input := <-w.inputQueue:
			w.applyInput(pending, input)
		default:
			return
		}
	}
}

func (w *Worker) applyInput(pending *pendingBatch, input Input) {
	event := w.normalize(input)
	pending.appendEvent(event)
}

func (w *Worker) flushPending(pending *pendingBatch) {
	if !pending.hasEvents() {
		return
	}

	batch := pending.toBatch()
	if err := w.withSink(func(sink Sink) error {
		return sink.Flush(context.Background(), batch)
	}); err != nil {
		return
	}

	w.flushed.Add(int64(len(batch.Events)))
	pending.reset()
}

func (w *Worker) withSink(op func(sink Sink) error) error {
	w.sinkMu.Lock()
	err := op(w.cfg.Sink)
	w.sinkMu.Unlock()
	if err != nil {
		w.errors.Add(1)
		w.setLastError(err)
		return err
	}
	return nil
}

func (w *Worker) setLastError(err error) {
	if err == nil {
		return
	}
	w.errMu.Lock()
	w.lastErr = err.Error()
	w.errMu.Unlock()
}

func (w *Worker) normalize(input Input) CanonicalEvent {
	entry := input.Entry
	eventTime := input.ReceivedAt
	if entry.Time != nil {
		eventTime = entry.Time.AsTime()
	}

	lineSourceFile := ""
	lineSourceLine := 0
	lineSourceFunc := ""
	if entry.Source != nil {
		lineSourceFile = entry.Source.File
		lineSourceLine = int(entry.Source.Line)
		lineSourceFunc = entry.Source.Func
	}

	fields := map[string]string{}
	for _, field := range entry.Fields {
		if field == nil {
			continue
		}
		fields[field.Key] = field.Value // duplicate keys: last write wins
	}

	fieldsJSON := constants.EmptyJSON
	if payload, err := json.Marshal(fields); err == nil {
		fieldsJSON = string(payload)
	}

	runID := input.RunID
	if runID == "" {
		runID = fallbackRunID
	}

	return CanonicalEvent{
		EventID:     w.eventSeq.Add(1),
		RunID:       runID,
		ProcessName: input.ProcessName,
		ProcessPID:  int64(input.ProcessPID),
		EventTime:   eventTime,
		IngestedAt:  input.ReceivedAt,
		Level:       strings.ToLower(entry.Level.String()),
		EntryType:   strings.ToLower(entry.Type.String()),
		Component:   entry.Component,
		Message:     entry.Message,
		SourceFile:  lineSourceFile,
		SourceLine:  lineSourceLine,
		SourceFunc:  lineSourceFunc,
		FieldsJSON:  fieldsJSON,
		DedupKey:    fmt.Sprintf("%s|%s", entry.Message, lineSourceFile),
	}
}
